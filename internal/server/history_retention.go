package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/max-zit/backupzit/internal/server/auditchain"
)

// History retention for finished runs and audit-log entries (phase 7).
// The period is one setting in days; 0 (the default) means unlimited:
// no entry is ever deleted. When the audit log is trimmed a chain anchor
// stays behind (the last removed entry's ID, hash and time), so the chain
// check starts there and stays green (D-RET-02).

// maxHistoryDays bounds the setting to ten years.
const maxHistoryDays = 3650

// HistoryRetention is the configured period and the audit chain anchor.
type HistoryRetention struct {
	Days   int
	Anchor auditchain.Anchor
}

// HistoryPrune is what one retention pass removed.
type HistoryPrune struct {
	Days   int
	Runs   int64
	Audit  int64
	Anchor auditchain.Anchor
}

// HistoryRetention reads the retention setting and the audit chain anchor.
func (s *Store) HistoryRetention(ctx context.Context) (HistoryRetention, error) {
	var h HistoryRetention
	var at *time.Time
	err := s.db.QueryRow(ctx, `SELECT days, audit_anchor_id, audit_anchor_hash, audit_anchor_at, audit_anchor_sig FROM history_retention WHERE id=1`).
		Scan(&h.Days, &h.Anchor.ID, &h.Anchor.Hash, &at, &h.Anchor.Sig)
	if errors.Is(err, pgx.ErrNoRows) {
		return h, nil // no row yet: the default (unlimited, no anchor)
	}
	if err != nil {
		return h, err
	}
	if at != nil {
		h.Anchor.At = *at
	}
	return h, nil
}

// SetHistoryRetention stores the retention period in days (0 = unlimited).
func (s *Store) SetHistoryRetention(ctx context.Context, days int) error {
	if days < 0 || days > maxHistoryDays {
		return fmt.Errorf("the retention must be a number of days from 0 (unlimited) to %d", maxHistoryDays)
	}
	_, err := s.db.Exec(ctx, `INSERT INTO history_retention(id, days) VALUES(1,$1)
		ON CONFLICT (id) DO UPDATE SET days=EXCLUDED.days`, days)
	return err
}

// oldRuns selects the runs PruneHistory deletes; $1 is the cutoff.
const oldRuns = `SELECT o.id FROM runs o WHERE o.finished_at IS NOT NULL AND o.finished_at < $1
	AND (COALESCE(o.snapshot_id, '')='' OR o.expired)
	AND NOT EXISTS (SELECT 1 FROM snapshot_locks l WHERE l.run_id=o.id)`

// PruneHistory deletes finished runs and audit-log entries older than the
// configured retention period. With days = 0 it is a no-op: it deletes
// nothing and writes no anchor (the default is unlimited, RET-01).
//
// Runs: only finished ones older than the cutoff; queued and running runs
// are never taken, and neither is a run whose restore point still exists or
// is locked: the console restores, unlocks and counts it by its run, and
// retention trusts only backups the console knows a run of. agent_removals points at its run without a foreign key
// and recover_of is a plain reference, so both are cleaned first; run_logs
// follows its run (ON DELETE CASCADE).
//
// Audit log: only a contiguous oldest prefix is removed. Deletion stops
// before the first hashed entry that is not older than the cutoff, so every
// removed entry is older than the cutoff and the retained chain still
// starts at the anchor. The anchor is the last removed hashed entry (ID,
// hash, time) and is written in the same transaction (RET-02, RET-03).
func (s *Store) PruneHistory(ctx context.Context, now time.Time) (HistoryPrune, error) {
	var res HistoryPrune
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	var days int
	var anchorID int64
	var anchorHash string
	var anchorAt *time.Time
	var anchorSig string
	err = tx.QueryRow(ctx, `SELECT days, audit_anchor_id, audit_anchor_hash, audit_anchor_at, audit_anchor_sig
		FROM history_retention WHERE id=1 FOR UPDATE`).Scan(&days, &anchorID, &anchorHash, &anchorAt, &anchorSig)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Days = days
	if days <= 0 {
		return res, nil // unlimited: nothing is deleted
	}
	cutoff := now.AddDate(0, 0, -days)

	if _, err := tx.Exec(ctx, `DELETE FROM agent_removals WHERE run_id IN (`+oldRuns+`)`, cutoff); err != nil {
		return res, fmt.Errorf("delete agent removals of old runs: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET recover_of=NULL WHERE recover_of IN (`+oldRuns+`)`, cutoff); err != nil {
		return res, fmt.Errorf("clear recover references of old runs: %w", err)
	}
	ct, err := tx.Exec(ctx, `DELETE FROM runs WHERE id IN (`+oldRuns+`)`, cutoff)
	if err != nil {
		return res, fmt.Errorf("delete old runs: %w", err)
	}
	res.Runs = ct.RowsAffected()

	// The same advisory lock as AppendAudit: no entry is appended while the
	// boundary and anchor are chosen.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLock); err != nil {
		return res, err
	}
	var boundary int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MIN(id), 0) FROM audit_log WHERE hash <> '' AND at >= $1`, cutoff).Scan(&boundary); err != nil {
		return res, err
	}
	if boundary == 0 {
		// No hashed entry is inside the period: the whole audit log goes.
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM audit_log`).Scan(&boundary); err != nil {
			return res, err
		}
	}
	var anchor auditchain.Anchor
	var at time.Time
	err = tx.QueryRow(ctx, `SELECT id, hash, at FROM audit_log
		WHERE hash <> '' AND id < $1 AND at < $2 ORDER BY id DESC LIMIT 1`, boundary, cutoff).Scan(&anchor.ID, &anchor.Hash, &at)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		anchor = auditchain.Anchor{} // only legacy entries were removed: the anchor stays
	case err != nil:
		return res, err
	default:
		anchor.At = at
		anchor.Sig = auditchain.AnchorSig(s.auditKey, anchor.ID, anchor.Hash, anchor.At)
	}
	ct, err = tx.Exec(ctx, `DELETE FROM audit_log WHERE id < $1 AND at < $2`, boundary, cutoff)
	if err != nil {
		return res, fmt.Errorf("delete old audit entries: %w", err)
	}
	res.Audit = ct.RowsAffected()
	if anchor.ID > 0 {
		res.Anchor = anchor
		if anchor.ID != anchorID || anchor.Hash != anchorHash {
			if _, err := tx.Exec(ctx, `UPDATE history_retention SET audit_anchor_id=$1, audit_anchor_hash=$2, audit_anchor_at=$3, audit_anchor_sig=$4 WHERE id=1`,
				anchor.ID, anchor.Hash, anchor.At, anchor.Sig); err != nil {
				return res, fmt.Errorf("write the audit chain anchor: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	return res, nil
}

// handleSettingsHistory saves the history retention period (Settings →
// History). The cleanup itself runs in the scheduler.
func (s *Server) handleSettingsHistory(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/history"
	days, err := strconv.Atoi(strings.TrimSpace(r.FormValue("days")))
	if err != nil || days < 0 || days > maxHistoryDays {
		redirectErr(w, r, back, fmt.Errorf("the retention must be a number of days from 0 (unlimited) to %d", maxHistoryDays))
		return
	}
	if err := s.store.SetHistoryRetention(r.Context(), days); err != nil {
		s.serverError(w, err)
		return
	}
	s.audit(r, "settings.history_retention", "history retention %d days", days)
	redirectMsg(w, r, back, "History retention saved.")
}
