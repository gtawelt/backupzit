package runs

import (
	"context"

	"github.com/jackc/pgx/v5/pgconn"
)

// Execer is satisfied by the pool and a transaction.
type Execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// CancelQueued finishes a still queued run at once. It reports whether the
// run was still waiting; a running run is only marked for cancellation by
// RequestCancelRunning. by empty means the job's time limit, which fails
// the run and sends an alert.
func CancelQueued(ctx context.Context, q Execer, id int64, by, reason string) (bool, error) {
	ct, err := q.Exec(ctx, `UPDATE runs SET status=CASE WHEN $3<>'' THEN 'cancelled' ELSE 'failed' END, finished_at=now(), message=$2, cancel_reason=$2, cancel_by=$3, cancel_at=now(), notified=($3<>'')
		WHERE id=$1 AND status='queued'`, id, reason, by)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() == 1, nil
}

// RequestCancelRunning marks a running run for its agent to stop. It
// reports whether this call made the request; an agent update cannot be
// cancelled. The finishing agent result decides between cancelled and
// failed from cancel_by.
func RequestCancelRunning(ctx context.Context, q Execer, id int64, by, reason string) (bool, error) {
	ct, err := q.Exec(ctx, `UPDATE runs SET cancel_reason=$2, cancel_by=$3, cancel_at=now()
		WHERE id=$1 AND status='running' AND kind<>'agent-update' AND cancel_reason IS NULL`, id, reason, by)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() == 1, nil
}
