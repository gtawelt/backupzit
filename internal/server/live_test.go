package server_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/server"
)

// Every page that shows a run marks it while it is going on and names its
// end state once it is over (app.js reads both).
func TestPagesMarkRunningRuns(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	target, err := e.store.CreateTarget(ctx, server.Target{Name: "local", Kind: "local", URL: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	a := enrollAs(t, e, "web1", "Debian GNU/Linux 12")
	job, err := e.store.CreateJob(ctx, server.Job{Kind: server.JobFiles, AgentID: a.ID, TargetID: target, Name: "docs", Paths: []string{"/srv"}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.store.QueueBackup(ctx, job, "manual")
	if err != nil {
		t.Fatal(err)
	}
	admin := newClient(t, e)
	if !admin.login("admin", "admin-pass-123") {
		t.Fatal("login")
	}
	pages := []string{"/", "/runs", fmt.Sprintf("/runs/%d", run), fmt.Sprintf("/jobs/%d", job)}
	check := func(state, want, not string) {
		t.Helper()
		for _, p := range pages {
			code, _, body := admin.do("GET", p, nil)
			if code != http.StatusOK || !strings.Contains(body, want) || strings.Contains(body, not) {
				t.Errorf("%s with a run %s: %d, want %q and not %q", p, state, code, want, not)
			}
			i, live := strings.Index(body, fmt.Sprintf(`data-key="run-%d"`, run)), strings.Index(body, "data-live=")
			if live < 0 || i < live {
				t.Errorf("%s: the run is not inside a live region", p)
			}
		}
	}
	for _, st := range []string{"queued", "running"} {
		if _, err := e.pool.Exec(ctx, `UPDATE runs SET status=$2, started_at=now() WHERE id=$1`, run, st); err != nil {
			t.Fatal(err)
		}
		check(st, fmt.Sprintf(`data-key="run-%d" data-autorefresh>`, run), "data-live-say")
	}
	if _, err := e.pool.Exec(ctx, `UPDATE runs SET status='success', finished_at=now() WHERE id=$1`, run); err != nil {
		t.Fatal(err)
	}
	check("over", fmt.Sprintf(`data-key="run-%d" data-live-say="Backup #%d: success"`, run, run), "data-autorefresh")
}
