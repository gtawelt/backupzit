package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A console updated from any earlier release ends with exactly the schema of
// a new installation. Every database state a release could have left (the
// first n migration steps applied) is migrated to the newest one and its
// schema compared with a fresh database; migrating again changes nothing.
func TestUpgradeFromEveryMigrationStep(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint32(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().Port(port).
		RuntimePath(filepath.Join(t.TempDir(), "pg")).Logger(io.Discard))
	if err := pg.Start(); err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { pg.Stop() })
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, fmt.Sprintf("postgres://postgres:postgres@localhost:%d/postgres?sslmode=disable", port))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	open := func(db string) *pgxpool.Pool {
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+db); err != nil {
			t.Fatal(err)
		}
		p, err := pgxpool.New(ctx, fmt.Sprintf("postgres://postgres:postgres@localhost:%d/%s?sslmode=disable", port, db))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	schema := func(p *pgxpool.Pool) string {
		rows, err := p.Query(ctx, `SELECT 'col '||table_name||'.'||column_name||' '||data_type||' '||is_nullable||' '||coalesce(column_default,'')
			FROM information_schema.columns WHERE table_schema='public' AND table_name<>'schema_migrations'
			UNION ALL SELECT 'idx '||indexdef FROM pg_indexes WHERE schemaname='public'
			UNION ALL SELECT 'con '||conrelid::regclass||' '||pg_get_constraintdef(oid) FROM pg_constraint WHERE connamespace='public'::regnamespace
			ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(lines, "\n")
	}

	fresh := open("fresh")
	if err := migrate(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	want := schema(fresh)

	for n := 1; n < len(names); n++ {
		p := open(fmt.Sprintf("from_%03d", n))
		if err := migrateNames(ctx, p, names[:n]); err != nil {
			t.Fatalf("first %d steps: %v", n, err)
		}
		if err := migrate(ctx, p); err != nil {
			t.Fatalf("update from the state after %s: %v", names[n-1], err)
		}
		if got := schema(p); got != want {
			t.Fatalf("update from the state after %s gives another schema than a new installation", names[n-1])
		}
		if err := migrate(ctx, p); err != nil {
			t.Fatalf("migrating again after %s: %v", names[n-1], err)
		}
	}
}
