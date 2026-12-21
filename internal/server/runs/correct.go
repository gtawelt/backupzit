package runs

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// SetMissingGuests records which guests were not in a VM backup. With a
// note it also turns a success into a warning (other states stay as they
// are) and replaces the message. Without a note only missing_guests is set.
func SetMissingGuests(ctx context.Context, q Execer, runID int64, missing any, note string) error {
	var err error
	if note == "" {
		_, err = q.Exec(ctx, `UPDATE runs SET missing_guests=$2 WHERE id=$1`, runID, missing)
	} else {
		_, err = q.Exec(ctx, `UPDATE runs SET missing_guests=$2, status=CASE WHEN status='success' THEN 'warning' ELSE status END, message=$3 WHERE id=$1`,
			runID, missing, note)
	}
	return err
}

// FailAgentUpdate corrects a success that was recorded before the console
// noticed that the agent still runs the old version after the update.
func FailAgentUpdate(ctx context.Context, q Execer, runID int64, message string) error {
	_, err := q.Exec(ctx, `UPDATE runs SET status='failed', message=$2, notified=false, chat_notified=false WHERE id=$1 AND status='success'`, runID, message)
	return err
}

// FailActiveForRemovedAgent ends active runs of an agent that is being
// removed. Queued split parts are ended too so their batch is decided;
// queued single runs are dropped. It returns the affected run IDs.
func FailActiveForRemovedAgent(ctx context.Context, q Queryer, agentID int64) ([]int64, error) {
	rows, err := q.Query(ctx, `UPDATE runs SET status='failed', message='The agent was removed.', finished_at=now()
		WHERE agent_id=$1 AND (status='running' OR (status='queued' AND batch IS NOT NULL)) RETURNING id`, agentID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
