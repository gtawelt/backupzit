package runs

import (
	"context"
)

// Finish is the agent's terminal report for a run it had claimed.
type FinishReport struct {
	AgentID, RunID      int64
	Status              string
	Stats, Details      any
	Commands            any
	Errors              []string
	Message, SnapshotID string
}

// FinishResult carries the previous notification state the console needs
// after the terminal transition.
type FinishResult struct {
	FailChained  bool
	Notified     bool
	ChatNotified bool
}

// Finish stores the terminal report. Only a run of agentID in state running
// or in the late-result state stale_failed can be finished. A user-cancelled
// run ends as cancelled when the agent reports failed.
func Finish(ctx context.Context, q QueryRower, f FinishReport) (FinishResult, error) {
	var out FinishResult
	err := q.QueryRow(ctx, `WITH old AS (SELECT id AS old_id, stale_failed AS was_stale, chained AS was_chained,
			notified AS was_notified, chat_notified AS was_chat FROM runs
			WHERE id=$2 AND agent_id=$1 AND (status='running' OR (status='failed' AND stale_failed)) FOR UPDATE)
		UPDATE runs SET status=CASE WHEN cancel_reason IS NOT NULL AND $3='failed' AND cancel_by<>'' THEN 'cancelled' ELSE $3 END,
		finished_at=now(), stats=$4, errors=$5,
		message=CASE WHEN cancel_reason IS NOT NULL AND $3='failed' THEN cancel_reason ELSE $6 END,
		notified=CASE WHEN $3<>'failed' THEN true WHEN cancel_reason IS NOT NULL THEN cancel_by<>'' ELSE notified AND NOT stale_failed END,
		snapshot_id=CASE WHEN kind IN ('backup','image-backup','vm-backup','system-backup','copy','sql-backup','sql-log') THEN $7 ELSE snapshot_id END, details=$8, commands=$9,
		chat_notified=CASE WHEN $3<>'failed' THEN true ELSE chat_notified AND NOT stale_failed END, stale_failed=false
		FROM old WHERE id=old.old_id AND agent_id=$1 AND (status='running' OR (status='failed' AND stale_failed))
		RETURNING old.was_stale AND old.was_chained,
			CASE WHEN cancel_reason IS NOT NULL AND $3='failed' THEN cancel_by<>'' ELSE old.was_notified AND NOT old.was_stale END,
			old.was_chat AND NOT old.was_stale`,
		f.AgentID, f.RunID, f.Status, f.Stats, f.Errors, f.Message, f.SnapshotID, f.Details, f.Commands).
		Scan(&out.FailChained, &out.Notified, &out.ChatNotified)
	return out, err
}
