package server

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// renamedMigrations maps migration names that older fork releases recorded to
// the file that now contains the same step. Keep the entries when a migration
// has to be renamed: refusing the old name prevents upgrades from releases
// that already applied it.
var renamedMigrations = map[string]string{
	"058_run_indexes.sql": "063_run_indexes.sql",
}

func canonicalMigrationName(name string) string {
	if renamed, ok := renamedMigrations[name]; ok {
		return renamed
	}
	return name
}

func canonicalMigrationNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	canonical := make([]string, 0, len(names))
	for _, name := range names {
		name = canonicalMigrationName(name)
		if !seen[name] {
			seen[name] = true
			canonical = append(canonical, name)
		}
	}
	return canonical
}

// OpenDB connects to PostgreSQL and applies pending migrations.
func OpenDB(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	if err := refuseNewerSchema(ctx, pool, names); err != nil {
		return err
	}
	if err := migrateNames(ctx, pool, names); err != nil {
		return err
	}
	return reconcileFactors(ctx, pool)
}

// refuseNewerSchema stops an older console from running on a database that a
// newer version has already migrated: it would work with a schema it does not
// know and could damage data. Going back to an older version means restoring
// the copy made before the update (see "Updating BackupZit" in the guide).
func refuseNewerSchema(ctx context.Context, pool *pgxpool.Pool, names []string) error {
	var has bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&has); err != nil || !has {
		return err
	}
	known := make(map[string]bool, len(names))
	for _, n := range names {
		known[n] = true
	}
	rows, err := pool.Query(ctx, `SELECT name FROM schema_migrations ORDER BY name`)
	if err != nil {
		return err
	}
	applied, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, n := range applied {
		if !known[canonicalMigrationName(n)] {
			return fmt.Errorf("the database was changed by a newer BackupZit (database step %s is unknown to this version): "+
				"start the newer version again, or restore the copy made before the update instead of running an older version on it", n)
		}
	}
	return nil
}

// migrateNames applies the given migrations that are not applied yet, in
// name order.
func migrateNames(ctx context.Context, pool *pgxpool.Pool, names []string) error {
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("migrations table: %w", err)
	}
	names = append([]string(nil), names...)
	names = canonicalMigrationNames(names)
	sort.Strings(names)
	for _, name := range names {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name=$1)`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sql, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(name) VALUES($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}
