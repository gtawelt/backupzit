package runs

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// FailStale marks running runs as failed when their agent stopped polling for
// longer than after. Silence counts from consoleStart at the earliest: no
// agent could poll while the console was down. The runs keep stale_failed so
// a later agent result is still accepted by Finish.
func FailStale(ctx context.Context, q Queryer, after time.Duration, consoleStart time.Time) ([]int64, error) {
	rows, err := q.Query(ctx, `UPDATE runs r SET status='failed', finished_at=now(), stale_failed=true,
		message='agent stopped responding while the run was in progress'
		FROM agents a WHERE a.id=r.agent_id AND r.status='running'
		AND GREATEST(coalesce(a.last_seen_at, $2::timestamptz), $2::timestamptz) < now() - make_interval(secs => $1)
		RETURNING r.id`, after.Seconds(), consoleStart)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// FailStaleParts fails queued parts of a split VMware start whose proxy has
// not polled for longer than after; they would otherwise hold up every later
// start of the job.
func FailStaleParts(ctx context.Context, q Queryer, after time.Duration) ([]int64, error) {
	rows, err := q.Query(ctx, `UPDATE runs r SET status='failed', finished_at=now(),
		message='the proxy agent did not pick up its part (it has not contacted the console since)'
		FROM agents a WHERE a.id=r.agent_id AND r.status='queued' AND r.batch IS NOT NULL
		AND r.queued_at < now() - make_interval(secs => $1)
		AND coalesce(a.last_seen_at, 'epoch'::timestamptz) < now() - make_interval(secs => $1)
		RETURNING r.id`, after.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
