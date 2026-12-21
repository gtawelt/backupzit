package runs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/max-zit/backupzit/internal/domain/runstate"
)

// ClaimProbe takes one queued short probe or connection test of an agent.
// It returns found=false when no such run is waiting. The FOR UPDATE SKIP
// LOCKED subquery is the same atomic claim as for a normal agent run.
func ClaimProbe(ctx context.Context, q QueryRower, agentID int64) (id int64, found bool, err error) {
	err = q.QueryRow(ctx, `UPDATE runs SET status='running', started_at=now()
		WHERE id = (SELECT id FROM runs WHERE agent_id=$1 AND status='queued' AND kind = ANY($2) ORDER BY queued_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING id`, agentID, []string{runstate.KindVMwareProbe, runstate.KindTargetTest}).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// Queryer is satisfied by the pool and a transaction.
type Queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// ExpireUnconfirmed ends running runs whose cancellation was not confirmed
// by the agent within grace. A user cancellation becomes cancelled; a time
// limit becomes failed. It returns the affected run IDs.
func ExpireUnconfirmed(ctx context.Context, q Queryer, grace time.Duration) ([]int64, error) {
	rows, err := q.Query(ctx, `UPDATE runs SET status=CASE WHEN cancel_by<>'' THEN 'cancelled' ELSE 'failed' END, finished_at=now(), notified=(cancel_by<>''),
		message=cancel_reason || ' (the agent did not confirm the stop)'
		WHERE status='running' AND cancel_reason IS NOT NULL AND cancel_at < now() - make_interval(secs => $1) RETURNING id`, grace.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
