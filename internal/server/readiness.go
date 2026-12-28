package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/max-zit/backupzit/internal/domain/readiness"
	"github.com/max-zit/backupzit/internal/server/core"
)

// Recovery readiness: can each computer be restored with the recovery
// media when this console is gone? The rule is internal/domain/readiness;
// this file gathers what it needs. The Recovery media page, the dashboard,
// the REST API and the metrics all read recoveryReadiness.

// settingRecoverySheets remembers, per storage target, when a recovery
// sheet was downloaded last and a fingerprint of what it says. Sealed like
// the access packages: the fingerprint covers the recovery key.
const settingRecoverySheets = "recovery_sheets"

type sheetRecord struct {
	Created     time.Time `json:"created"`
	Fingerprint string    `json:"fingerprint"`
}

// sheetFingerprint changes whenever something printed on the target's
// recovery sheet changes. The storage's own credentials are not on it.
func sheetFingerprint(t Target) string {
	h := sha256.New()
	for _, v := range []string{t.Kind, t.URL, t.RecoveryKey, t.SFTPHostKey, t.S3Region, t.SMBDomain, t.HardenedFingerprint} {
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (s *Store) loadSheetRecords(ctx context.Context) (map[int64]sheetRecord, error) {
	out := map[int64]sheetRecord{}
	err := s.GetSetting(ctx, settingRecoverySheets, &out)
	return out, err
}

func (s *Store) noteRecoverySheet(ctx context.Context, t Target, now time.Time) error {
	sheets, err := s.loadSheetRecords(ctx)
	if err != nil {
		return err
	}
	sheets[t.ID] = sheetRecord{Created: now, Fingerprint: sheetFingerprint(t)}
	return s.SetSetting(ctx, settingRecoverySheets, sheets)
}

// untestedLimit is how old a successful restore test may be when the
// automatic tests are off; with them on it is two of their intervals.
const untestedLimit = 90 * 24 * time.Hour

// machineBackup is the newest restorable backup of one kind that an agent
// has on one storage target. An older one in another folder there (the
// target moved) does not count: the medium would restore an old state.
type machineBackup struct {
	RunID, AgentID, TargetID int64
	JobID                    *int64
	Target, URL, Kind        string
	RepoID                   string
	At                       time.Time
}

func (s *Store) machineBackups(ctx context.Context) ([]machineBackup, error) {
	// One look into the index runs_recovery per agent, target and kind;
	// sorting the whole history took 230 ms at 100 000 runs.
	rows, err := s.db.Query(ctx, `SELECT r.id, a.id, t.id, r.job_id, t.name, r.repo_url, k.kind, r.repo_id, r.finished_at
		FROM agents a CROSS JOIN storage_targets t CROSS JOIN (VALUES ('image-backup'), ('vm-backup'), ('system-backup')) k(kind)
		CROSS JOIN LATERAL (SELECT id, job_id, repo_url, repo_id, finished_at FROM runs
			WHERE agent_id=a.id AND target_id=t.id AND kind=k.kind
			  AND kind IN ('image-backup','vm-backup','system-backup') AND status IN ('success','warning')
			  AND snapshot_id<>'' AND repo_url<>'' AND NOT expired AND finished_at IS NOT NULL
			ORDER BY finished_at DESC, id DESC LIMIT 1) r
		WHERE a.removed_at IS NULL ORDER BY a.id, t.id, k.kind`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (machineBackup, error) {
		var b machineBackup
		err := r.Scan(&b.RunID, &b.AgentID, &b.TargetID, &b.JobID, &b.Target, &b.URL, &b.Kind, &b.RepoID, &b.At)
		return b, err
	})
}

// backupAccess tells what somebody holds outside the console to open b:
// the best of the access packages and the recovery sheet.
func backupAccess(b machineBackup, t Target, packages []accessRecord, sheets map[int64]sheetRecord) readiness.Access {
	stale, unproven := false, false
	key, now := recoveryRepo{TargetID: b.TargetID, URL: b.URL}.Key(), credentialsFingerprint(t)
	for _, p := range packages {
		fp, ok := p.Targets[b.TargetID]
		if !ok {
			continue
		}
		id, listed := p.Entries[key]
		switch {
		case p.Entries != nil && !listed: // made for other computers
		case fp != now || id != "" && validRepoID(b.RepoID) && id != b.RepoID:
			stale = true
		case !listed:
			unproven = true // made before the entries were recorded
		default:
			return readiness.AccessPackage
		}
	}
	if x, ok := sheets[b.TargetID]; ok && t.Encrypted {
		if x.Fingerprint == sheetFingerprint(t) {
			return readiness.AccessSheet
		}
		stale = true
	}
	switch {
	case unproven:
		return readiness.AccessUnproven
	case stale:
		return readiness.AccessStale
	}
	return readiness.AccessNone
}

// recoveryReadiness returns the standing of every enrolled computer, in
// the order of ListAgents. An error means nothing can be said: callers
// must not show it as an empty, healthy list.
func (s *Server) recoveryReadiness(ctx context.Context, now time.Time) ([]core.Readiness, error) {
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the agents: %w", err)
	}
	backups, err := s.store.machineBackups(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the backups: %w", err)
	}
	targets, err := s.store.ListTargets(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the storage targets: %w", err)
	}
	tests, err := s.store.latestRestoreTests(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the restore tests: %w", err)
	}
	packages, err := s.store.loadAccessRecords(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the access packages: %w", err)
	}
	sheets, err := s.store.loadSheetRecords(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the recovery sheets: %w", err)
	}
	maxAge := untestedLimit
	if x := s.store.restoreTestSettings(ctx); x.Enabled {
		maxAge = 2 * x.interval()
	}
	byTarget := map[int64]Target{}
	for _, t := range targets {
		byTarget[t.ID] = t
	}
	byAgent := map[int64][]machineBackup{}
	for _, b := range backups {
		byAgent[b.AgentID] = append(byAgent[b.AgentID], b)
	}
	out := []core.Readiness{}
	for _, a := range agents {
		if a.Recovery {
			continue // the recovery medium itself
		}
		mine := byAgent[a.ID]
		in := make([]readiness.Backup, len(mine))
		for i, b := range mine {
			x := readiness.Backup{Kind: readiness.Kind(b.Kind), At: b.At, Named: validRepoID(b.RepoID),
				Access: backupAccess(b, byTarget[b.TargetID], packages, sheets)}
			if b.JobID != nil {
				if t := tests[*b.JobID]; t != nil {
					x.TestedAt, x.TestFailed = t.LastOKAt, t.Status == "failed"
				}
			}
			in[i] = x
		}
		system := agentPlatform(a)
		r := readiness.Evaluate(readiness.System(system), in, maxAge, now)
		m := core.Readiness{AgentID: a.ID, Agent: a.Name(), System: system, State: r.State, Reasons: r.Reasons}
		if r.Backup >= 0 {
			b := mine[r.Backup]
			m.Access, m.TestedAt = in[r.Backup].Access, in[r.Backup].TestedAt
			m.Backup = &core.ReadinessBackup{RunID: b.RunID, Kind: b.Kind, At: b.At, JobID: b.JobID, TargetID: b.TargetID, Target: b.Target}
			if b.JobID != nil {
				if t := tests[*b.JobID]; t != nil {
					m.TestRunID = t.RunID
				}
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// readinessRow is a computer on the Recovery media page.
type readinessRow struct {
	core.Readiness
	Todo []readinessTodo
}

// readinessTodo is a reason in words with the page that helps.
type readinessTodo struct {
	Text string // an English key of the catalogs
	Link string
}

// readinessTexts are the reasons as the console words them.
var readinessTexts = map[readiness.Reason]string{
	readiness.NoBackup:          "no backup of the whole machine: the recovery media restore disk images of Windows and Linux system backups",
	readiness.NoMedium:          "no recovery medium exists for this system; its files can be restored with an agent",
	readiness.NoAccess:          "no access package or recovery sheet was created for this backup",
	readiness.AccessOutdated:    "the access package or recovery sheet is out of date: the credentials of the storage or the repository changed",
	readiness.TestFailed:        "the last restore test failed",
	readiness.SystemUnknown:     "the agent has not reported its operating system yet",
	readiness.AccessUnknown:     "an access package exists for this storage, but not whether it holds this computer: create a new one",
	readiness.NotTested:         "no successful restore test yet",
	readiness.VMsOnly:           "only its virtual machines are backed up, not the computer itself",
	readiness.RepositoryUnnamed: "the backup does not name its repository: update the agent and run a backup",
	readiness.TestOld:           "the last successful restore test is too long ago",
}

// readinessRows adds words and links to list, the computers that need
// something first.
func readinessRows(list []core.Readiness) []readinessRow {
	var bad, good []readinessRow
	for _, m := range list {
		row := readinessRow{Readiness: m}
		agent := fmt.Sprintf("/agents#agent-%d", m.AgentID)
		job := agent
		if m.Backup != nil && m.Backup.JobID != nil {
			job = fmt.Sprintf("/jobs/%d", *m.Backup.JobID)
		}
		for _, r := range m.Reasons {
			link := agent
			switch r {
			case readiness.NoBackup, readiness.VMsOnly:
				link = "/jobs#newjob"
			case readiness.NoMedium:
				link = "/docs/macos"
			case readiness.NoAccess, readiness.AccessOutdated, readiness.AccessUnknown:
				link = "#access-package"
			case readiness.NotTested, readiness.TestOld:
				link = job
			case readiness.TestFailed:
				link = fmt.Sprintf("/runs/%d", m.TestRunID)
			}
			row.Todo = append(row.Todo, readinessTodo{Text: readinessTexts[r], Link: link})
		}
		if m.State == readiness.Ready {
			good = append(good, row)
		} else {
			bad = append(bad, row)
		}
	}
	return append(bad, good...)
}

// readinessCount is what the dashboard shows of the list.
type readinessCount struct{ Ready, All int }

func countReady(list []core.Readiness) readinessCount {
	c := readinessCount{All: len(list)}
	for _, m := range list {
		if m.State == readiness.Ready {
			c.Ready++
		}
	}
	return c
}
