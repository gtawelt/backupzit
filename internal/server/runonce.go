package server

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/max-zit/backupzit/internal/server/runs"
)

// The run insertion model and SQL live in internal/server/runs. These
// aliases and wrappers keep the console's existing call sites terse while
// the domain owns its persistence.
type runSpec = runs.Spec
type runConflict = runs.Conflict
type importedRunRow = runs.Imported

func insertRun(ctx context.Context, q runs.QueryRower, spec runSpec) (int64, error) {
	return runs.Insert(ctx, q, spec)
}

func insertRunOnceInTx(ctx context.Context, tx pgx.Tx, spec runSpec, conflict runConflict) (int64, error) {
	return runs.InsertOnceInTx(ctx, tx, spec, conflict)
}

func (s *Store) insertRunOnceSpec(ctx context.Context, key string, spec runSpec, conflict runConflict) (int64, error) {
	return runs.InsertOnce(ctx, s.db, key, spec, conflict)
}

func insertRecoveredRun(ctx context.Context, tx pgx.Tx, of int64, snapshotID string, stats, errs any, message string) error {
	return runs.InsertRecovered(ctx, tx, of, snapshotID, stats, errs, message)
}

func insertImportedRun(ctx context.Context, tx pgx.Tx, r importedRunRow) error {
	return runs.InsertImported(ctx, tx, r)
}
