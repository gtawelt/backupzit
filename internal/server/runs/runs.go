// Package runs owns writing run rows to the console database. Callers
// describe the run as data; the SQL columns, defaults and the one-active-run
// check live here.
package runs

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/max-zit/backupzit/internal/domain/runstate"
)

// onceLock is the first key of the advisory locks that serialise the
// "no such run queued or running yet" check and the insert of a new run
// (T1 pentest, 0.76). An INSERT … WHERE NOT EXISTS alone does not do it:
// under READ COMMITTED two starts at the same moment (a double click, a
// script, the schedule and a button) each see no run and both insert one.
const onceLock int32 = 7316543

// Spec describes the fields of a run. The zero values are the defaults of
// the runs table (no job, no target, empty paths/URL, status queued).
type Spec struct {
	AgentID         int64
	JobID           *int64
	Kind            string
	Trigger         string
	RepoURL         string
	TargetID        *int64
	SnapshotID      string
	Paths           []string
	Notified        bool
	ChatNotify      bool
	VMwareHost      *int64
	SourceTarget    *int64
	SourceRepoURL   string
	Excludes        []string
	ImageDisk       *int
	ImagePartitions []int
	RestoreTarget   string
	RestoreVerify   bool
	Status          string
	JobName         string
	RecoverOf       *int64
	TargetDisk      *int
	KeepOffline     bool
	NewHardware     bool
	DriverPath      string
	// The JSON payloads stay any: their concrete types differ per run kind
	// and are encoded by the same pgx JSONB codec as before.
	TargetIdentity any
	VMRestore      any
	SystemRestore  any
	Part           string
	Batch          *int64
	// SourceKind and SourceRef say what the backup holds: the kind of the
	// job backed up, and the share or tenant (migration 100).
	SourceKind string
	SourceRef  string
}

// Conflict says which queued or running runs block another one. The listed
// fields are ANDed; empty fields are ignored.
type Conflict struct {
	AgentID    *int64
	JobID      *int64
	Kinds      []string
	TargetID   *int64
	RepoURL    *string
	VMwareHost *int64
	RecoverOf  *int64
	// Statuses selects the active states that block another run. Empty
	// means queued and running, the usual rule.
	Statuses []string
	// MatchVMwareHost also matches SQL NULL when VMwareHost is nil. A plain
	// nil VMwareHost otherwise leaves the condition out.
	MatchVMwareHost bool
	// InstantRun matches the runs that end this instant VM. The new run is
	// then also refused when the VM is not running any more.
	InstantRun *int64
}

// QueryRower is satisfied by the pool and a transaction.
type QueryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Beginner is satisfied by the pool; tests can supply a transaction factory.
type Beginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

func nullableInt64(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

const insertColumns = `agent_id, job_id, kind, trigger, repo_url, target_id, snapshot_id, paths, notified, chat_notified, vmware_host_id, source_target_id, source_repo_url, excludes, image_disk, image_partitions, restore_target, restore_verify, status, job_name, recover_of, target_disk, keep_offline, new_hardware, driver_path, target_identity, vm_restore, system_restore, part, batch, source_kind, source_ref`
const insertSelect = `$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32`

func insertArgs(spec Spec) []any {
	paths := spec.Paths
	if paths == nil {
		paths = []string{}
	}
	excludes := spec.Excludes
	if excludes == nil {
		excludes = []string{}
	}
	var imageDisk any
	if spec.ImageDisk != nil {
		imageDisk = *spec.ImageDisk
	}
	status := spec.Status
	if status == "" {
		status = runstate.StatusQueued
	}
	return []any{
		spec.AgentID, nullableInt64(spec.JobID), spec.Kind, spec.Trigger, spec.RepoURL,
		nullableInt64(spec.TargetID), spec.SnapshotID, paths, spec.Notified, spec.ChatNotify,
		nullableInt64(spec.VMwareHost), nullableInt64(spec.SourceTarget), spec.SourceRepoURL,
		excludes, imageDisk, spec.ImagePartitions, spec.RestoreTarget, spec.RestoreVerify,
		status, spec.JobName, nullableInt64(spec.RecoverOf), spec.TargetDisk, spec.KeepOffline, spec.NewHardware,
		spec.DriverPath, spec.TargetIdentity, spec.VMRestore, spec.SystemRestore, spec.Part, nullableInt64(spec.Batch),
		spec.SourceKind, spec.SourceRef,
	}
}

func buildInsert(spec Spec) (string, []any) {
	return `INSERT INTO runs(` + insertColumns + `) SELECT ` + insertSelect + ` RETURNING id`, insertArgs(spec)
}

func buildOnceInsert(spec Spec, conflict Conflict) (string, []any) {
	args := insertArgs(spec)
	where := []string{}
	add := func(expr string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if len(conflict.Statuses) > 0 {
		add("status=ANY($%d)", conflict.Statuses)
	} else {
		where = append(where, "status IN ('queued','running')")
	}
	if conflict.AgentID != nil {
		add("agent_id=$%d", *conflict.AgentID)
	}
	if conflict.JobID != nil {
		add("job_id=$%d", *conflict.JobID)
	}
	if len(conflict.Kinds) > 0 {
		add("kind=ANY($%d)", conflict.Kinds)
	}
	if conflict.TargetID != nil {
		add("target_id=$%d", *conflict.TargetID)
	}
	if conflict.RepoURL != nil {
		add("repo_url=$%d", *conflict.RepoURL)
	}
	if conflict.RecoverOf != nil {
		add("recover_of=$%d", *conflict.RecoverOf)
	}
	if conflict.MatchVMwareHost {
		if conflict.VMwareHost == nil {
			where = append(where, "vmware_host_id IS NULL")
		} else {
			add("vmware_host_id=$%d", *conflict.VMwareHost)
		}
	}
	also := ""
	if conflict.InstantRun != nil {
		add("vm_restore->>'instant_run'=$%d", strconv.FormatInt(*conflict.InstantRun, 10))
		args = append(args, *conflict.InstantRun)
		also = fmt.Sprintf(" AND EXISTS (SELECT 1 FROM runs WHERE id=$%d AND details->>'state'='running')", len(args))
	}
	query := `INSERT INTO runs(` + insertColumns + `)
		SELECT ` + insertSelect + `
		WHERE NOT EXISTS (SELECT 1 FROM runs WHERE ` + strings.Join(where, " AND ") + `)` + also + `
		RETURNING id`
	return query, args
}

// Insert writes one run without an active-run check.
func Insert(ctx context.Context, q QueryRower, spec Spec) (int64, error) {
	query, args := buildInsert(spec)
	var id int64
	err := q.QueryRow(ctx, query, args...).Scan(&id)
	return id, err
}

// InsertOnceInTx writes one run unless conflict already has an active row.
// The caller holds the transaction and any lock that makes the check
// atomic for its rule.
func InsertOnceInTx(ctx context.Context, tx pgx.Tx, spec Spec, conflict Conflict) (int64, error) {
	query, args := buildOnceInsert(spec, conflict)
	var id int64
	err := tx.QueryRow(ctx, query, args...).Scan(&id)
	return id, err
}

// InsertOnce creates one run unless conflict already has an active row. It
// holds the advisory lock for key until commit, so two simultaneous starts
// cannot both pass the check.
func InsertOnce(ctx context.Context, db Beginner, key string, spec Spec, conflict Conflict) (int64, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, onceLock, key); err != nil {
		return 0, err
	}
	id, err := InsertOnceInTx(ctx, tx, spec, conflict)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

// InsertRecovered records the restore point recovered from an interrupted
// backup as a synthetic successful run of that backup, unless a run of the
// same snapshot already exists.
func InsertRecovered(ctx context.Context, tx pgx.Tx, of int64, snapshotID string, stats, errs any, message string) error {
	_, err := tx.Exec(ctx, `INSERT INTO runs(agent_id, job_id, kind, status, trigger, repo_url, target_id, paths, snapshot_id,
			queued_at, started_at, finished_at, stats, errors, message, recover_of, notified, chat_notified, source_kind, source_ref)
		SELECT f.agent_id, f.job_id, 'backup', 'warning', 'recovered', f.repo_url, f.target_id, f.paths, $2,
			f.queued_at - interval '1 millisecond', f.started_at, f.finished_at, $3, $4, $5, f.id, true, true, f.source_kind, f.source_ref
		FROM runs f WHERE f.id=$1
		AND NOT EXISTS (SELECT 1 FROM runs o WHERE o.snapshot_id=$2 AND o.repo_url=f.repo_url AND o.target_id IS NOT DISTINCT FROM f.target_id)`,
		of, snapshotID, stats, errs, message)
	return err
}

// Imported is a restore point found on storage that is recorded as a
// finished run with trigger "imported".
type Imported struct {
	AgentID, TargetID              int64
	JobName, Kind, Status, RepoURL string
	Paths                          []string
	SnapshotID                     string
	At, FinishedAt                 time.Time
	Stats, Details                 any
	Errors                         []string
	Message                        string
	SourceKind, SourceRef          string
	JobRef                         int64
}

// InsertImported stores r. It does not rewrite or validate the snapshot.
func InsertImported(ctx context.Context, tx pgx.Tx, r Imported) error {
	_, err := tx.Exec(ctx, `INSERT INTO runs(agent_id, job_name, kind, status, trigger, repo_url, target_id, paths, snapshot_id,
			queued_at, started_at, finished_at, stats, errors, message, details, source_kind, source_ref, job_ref, notified, chat_notified)
		VALUES($1,$2,$3,$4,'imported',$5,$6,$7,$8,$9,$9,$10,$11,$12,$13,$14,$15,$16,$17,true,true)`,
		r.AgentID, r.JobName, r.Kind, r.Status, r.RepoURL, r.TargetID, r.Paths, r.SnapshotID, r.At, r.FinishedAt,
		r.Stats, r.Errors, r.Message, r.Details, r.SourceKind, r.SourceRef, r.JobRef)
	return err
}
