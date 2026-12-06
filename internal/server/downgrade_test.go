package server_test

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"

	"github.com/max-zit/backupzit/internal/server"
)

// An older console must not start on a database that a newer version has
// migrated; the same database opens again once the unknown step is gone.
func TestOpenDBRefusesNewerSchema(t *testing.T) {
	port := freePort(t)
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().Port(port).
		RuntimePath(filepath.Join(t.TempDir(), "pg")).Logger(io.Discard))
	if err := pg.Start(); err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { pg.Stop() })
	ctx := context.Background()
	url := fmt.Sprintf("postgres://postgres:postgres@localhost:%d/postgres?sslmode=disable", port)

	pool, err := server.OpenDB(ctx, url) // new database: all steps applied
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO schema_migrations(name) VALUES('999_from_the_future.sql')`); err != nil {
		t.Fatal(err)
	}
	pool.Close()

	if _, err := server.OpenDB(ctx, url); err == nil || !strings.Contains(err.Error(), "999_from_the_future.sql") {
		t.Fatalf("an older console opened a newer database: %v", err)
	}

	pool, err = server.OpenDB(ctx, url+"&application_name=x") // still refused, whatever the URL
	if err == nil {
		pool.Close()
		t.Fatal("refusal depends on the URL")
	}
}
