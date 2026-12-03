package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/agent"
)

// #121: the "enrolled before" hint appears only for a computer that has an
// older, offline entry; an ordinary agent gets none (it used to show a
// removal link to /agents/remove/0 on every row).
func TestEnrolledBeforeHint(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	enroll := func() {
		token, _, _ := e.store.CreateEnrollmentToken(ctx, time.Hour)
		if _, err := agent.Enroll(ctx, e.ts.URL, token, e.fp, "test"); err != nil {
			t.Fatal(err)
		}
	}
	enroll()
	_, _, body := admin.do("GET", "/agents", nil)
	if strings.Contains(body, "/agents/remove/0") || strings.Contains(body, "Remove the old entry") {
		t.Fatal("a single agent shows the older-entry hint")
	}
	// The same computer enrolled again while the first agent is offline.
	enroll()
	agents, _ := e.store.ListAgents(ctx)
	if len(agents) != 2 {
		t.Fatalf("%d agents", len(agents))
	}
	oldest := agents[0]
	for _, a := range agents {
		if a.EnrolledAt.Before(oldest.EnrolledAt) {
			oldest = a
		}
	}
	if _, err := e.pool.Exec(ctx, `UPDATE agents SET last_seen_at=now()-interval '3 days' WHERE id=$1`, oldest.ID); err != nil {
		t.Fatal(err)
	}
	_, _, body = admin.do("GET", "/agents", nil)
	if !strings.Contains(body, "Remove the old entry") {
		t.Fatal("no hint for a computer with an older, offline entry")
	}
	if strings.Contains(body, "/agents/remove/0") {
		t.Fatal("hint links to agent 0")
	}
}
