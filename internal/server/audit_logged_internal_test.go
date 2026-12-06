package server

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// M-45: an audit entry that cannot be written is logged; the entry written
// before an irreversible action stops the action instead.
func TestAuditFailuresAreNotSilent(t *testing.T) {
	// A pool for a port nothing listens on: every write fails.
	pool, err := pgxpool.New(context.Background(), "postgres://x:y@127.0.0.1:1/z?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var out bytes.Buffer
	s := &Server{store: &Store{db: pool}, log: slog.New(slog.NewTextHandler(&out, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	s.auditLogged(ctx, "", "console.backup", "backup x", "")
	if !strings.Contains(out.String(), "audit log not written") || !strings.Contains(out.String(), "console.backup") {
		t.Errorf("a lost entry left no trace in the log: %q", out.String())
	}

	out.Reset()
	err = s.auditBefore(ctx, "admin", "storage.vm_delete", "vm on t: 1 restore points", "")
	if err == nil {
		t.Fatal("the action may start although its audit entry was not written")
	}
	if strings.Contains(strings.ToLower(err.Error()), "connect") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("the refusal shows the database error: %v", err)
	}
	if !strings.Contains(out.String(), "the action was not started") {
		t.Errorf("refusal not logged: %q", out.String())
	}
}
