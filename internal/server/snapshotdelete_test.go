package server_test

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/agent"
	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/server"
)

// Restore points on a disk of the agent's computer, which the console
// cannot reach, are deleted by the agent: from the backups page and from
// the run page of a backup. The agent frees their space, and its result
// marks them expired.
func TestDeleteRestorePointsOnLocalDiskByAgent(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	token, _, _ := e.store.CreateEnrollmentToken(ctx, time.Hour)
	cfg, err := agent.Enroll(ctx, e.ts.URL, token, e.fp, "0.71.3")
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "0.71.3")
	ag.VSS = false
	if _, err := ag.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	agents, _ := e.store.ListAgents(ctx)
	disk := filepath.Join(t.TempDir(), "disk")
	targetID, err := e.store.CreateTarget(ctx, server.Target{Name: "disk", Kind: "local", URL: disk})
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	jobID, err := e.store.CreateJob(ctx, server.Job{AgentID: agents[0].ID, TargetID: targetID, Name: "docs", Kind: server.JobFiles, Paths: []string{src}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	poll := func() {
		t.Helper()
		if _, err := ag.PollOnce(ctx); err != nil {
			t.Fatal(err)
		}
		ag.Wait()
	}
	var runs []int64
	for i := 0; i < 3; i++ {
		// Each backup has its own data, so deleting it frees space.
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("f%d.bin", i)), []byte(strings.Repeat(fmt.Sprintf("data %d ", i), 50000)), 0o600); err != nil {
			t.Fatal(err)
		}
		id, err := e.store.QueueBackup(ctx, jobID, "manual")
		if err != nil {
			t.Fatal(err)
		}
		poll()
		run, _ := e.store.GetRun(ctx, id)
		if run.Status != api.StatusSuccess || run.SnapshotID == "" {
			t.Fatalf("backup %d: %s %s", i, run.Status, run.Message)
		}
		runs = append(runs, id)
	}
	repoURL := func() string { r, _ := e.store.GetRun(ctx, runs[0]); return r.RepoURL }()
	snapshots := func() int {
		t.Helper()
		be, err := backend.Open(ctx, repoURL, backend.Options{})
		if err != nil {
			t.Fatal(err)
		}
		tg, _ := e.store.GetTarget(ctx, targetID)
		r, err := repo.Open(ctx, be, repo.Password(tg.RecoveryKey))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		sns, _ := r.ListSnapshots(ctx)
		return len(sns)
	}

	// The backups page offers every restore point and says who deletes them.
	_, _, b := admin.do("GET", fmt.Sprintf("/targets/%d/backups", targetID), nil)
	for _, id := range runs {
		if !strings.Contains(b, fmt.Sprintf(`name="run" value="%d"`, id)) {
			t.Errorf("no checkbox for run %d", id)
		}
	}
	if !strings.Contains(b, "the agent that backs up to it deletes the restore points") {
		t.Error("the page does not say that the agent deletes")
	}
	// The storage list has the menu entries.
	if _, _, b := admin.do("GET", "/targets", nil); !strings.Contains(b, fmt.Sprintf(`href="/targets/%d/backups" title=`, targetID)) || !strings.Contains(b, "Delete VM backups") {
		t.Error("the storage menu has no entries to delete backups")
	}

	// From the backups page.
	_, loc, _ := admin.do("POST", fmt.Sprintf("/targets/%d/backups/delete", targetID),
		url.Values{"run": {fmt.Sprint(runs[0])}, "reauth_password": {"admin-pass-123"}})
	if !strings.Contains(loc, "msg=") || !strings.Contains(loc, "agent") {
		t.Fatalf("delete from the backups page: %s", loc)
	}
	poll()
	del := lastRunOfKind(t, e, api.KindSnapshotDelete)
	if del.Status != api.StatusSuccess || !strings.Contains(del.Message, "deleted 1 restore point, freed") || del.RepoURL != repoURL {
		t.Fatalf("deletion run: %s %q %s", del.Status, del.Message, del.RepoURL)
	}
	if r, _ := e.store.GetRun(ctx, runs[0]); !r.Expired {
		t.Error("the deleted restore point is not marked expired")
	}
	if n := snapshots(); n != 2 {
		t.Fatalf("%d restore points on the disk, want 2", n)
	}

	// From the run page of a backup.
	if _, _, b := admin.do("GET", fmt.Sprintf("/runs/%d", runs[1]), nil); !strings.Contains(b, fmt.Sprintf(`action="/runs/%d/delete-point"`, runs[1])) {
		t.Fatal("the run page offers no deletion")
	}
	if _, loc, _ := admin.do("POST", fmt.Sprintf("/runs/%d/delete-point", runs[1]), url.Values{"reauth_password": {"wrong"}}); !strings.Contains(loc, "err=") {
		t.Errorf("deleting with a wrong password: %s", loc)
	}
	_, loc, _ = admin.do("POST", fmt.Sprintf("/runs/%d/delete-point", runs[1]), url.Values{"reauth_password": {"admin-pass-123"}})
	if !strings.Contains(loc, fmt.Sprintf("/runs/%d?msg=", runs[1])) {
		t.Fatalf("delete from the run page: %s", loc)
	}
	poll()
	if r, _ := e.store.GetRun(ctx, runs[1]); !r.Expired {
		t.Error("the restore point deleted from the run page is not marked expired")
	}
	if n := snapshots(); n != 1 {
		t.Fatalf("%d restore points on the disk, want 1", n)
	}
	if r, _ := e.store.GetRun(ctx, runs[2]); r.Expired {
		t.Error("the newest restore point went too")
	}
	if _, _, b := admin.do("GET", fmt.Sprintf("/runs/%d", runs[1]), nil); strings.Contains(b, "/delete-point") {
		t.Error("a deleted restore point still offers its deletion")
	}
	if _, loc, _ := admin.do("POST", fmt.Sprintf("/runs/%d/delete-point", runs[1]), url.Values{"reauth_password": {"admin-pass-123"}}); !strings.Contains(loc, "err=") {
		t.Errorf("deleting a deleted restore point again: %s", loc)
	}

	// An agent too old for it: the console says so instead of queueing.
	if _, err := e.pool.Exec(ctx, `UPDATE agents SET version='0.71.2' WHERE id=$1`, agents[0].ID); err != nil {
		t.Fatal(err)
	}
	_, loc, _ = admin.do("POST", fmt.Sprintf("/runs/%d/delete-point", runs[2]), url.Values{"reauth_password": {"admin-pass-123"}})
	if u, _ := url.Parse(loc); !strings.Contains(u.Query().Get("err"), "cannot delete restore points yet") {
		t.Errorf("old agent: %s", loc)
	}
}

// A restore point locked after its deletion was ordered stays: the order may
// wait for days until its agent is back. And the agent's answer hides only
// what the console asked it to delete.
func TestDeletionByAgentHonoursLocks(t *testing.T) {
	e, a, _, target := localStartEnv(t)
	j := e.job(t, server.Job{AgentID: a, TargetID: target, Name: "docs", Schedule: `{"kind":"manual"}`, Retention: repo.RetentionPolicy{KeepLast: 9}})
	var runs []int64
	var snaps []string
	for range 3 {
		run, err := e.store.QueueBackup(e.ctx, j, "manual")
		if err != nil {
			t.Fatal(err)
		}
		snaps = append(snaps, fmt.Sprintf("%064x", run))
		e.end(t, a, run, api.RunResult{Status: api.StatusSuccess, SnapshotID: snaps[len(snaps)-1], RepoURL: "D:\\backups\\docs"})
		runs = append(runs, run)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE agents SET version='0.84.0' WHERE id=$1`, a); err != nil {
		t.Fatal(err)
	}
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	order := func(run int64) int64 {
		t.Helper()
		_, loc, _ := admin.do("POST", fmt.Sprintf("/runs/%d/delete-point", run), url.Values{"reauth_password": {"admin-pass-123"}})
		if !strings.Contains(loc, "msg=") {
			t.Fatalf("order the deletion of run %d: %s", run, loc)
		}
		return lastRunOfKind(t, e, api.KindSnapshotDelete).ID
	}

	del := order(runs[0])
	if ar, err := e.srv.APIRun(e.ctx, del); err != nil || !slices.Equal(ar.RemoveSnapshots, snaps[:1]) {
		t.Fatalf("deletion without a lock: %v %+v", err, ar)
	}
	if _, loc, _ := admin.do("POST", fmt.Sprintf("/runs/%d/lock", runs[0]), url.Values{"reason": {"legal case"}}); !strings.Contains(loc, "msg=") {
		t.Fatalf("lock: %s", loc)
	}
	if _, err := e.srv.APIRun(e.ctx, del); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Errorf("the deletion of a locked restore point went to the agent: %v", err)
	}
	e.end(t, a, del, api.RunResult{Status: api.StatusFailed})

	del = order(runs[1])
	if ar, err := e.srv.APIRun(e.ctx, del); err != nil || !slices.Contains(ar.LockedSnapshots, snaps[0]) || !slices.Contains(ar.KeepSnapshots, snaps[0]) {
		t.Errorf("the agent does not learn of the lock: %v %+v", err, ar)
	}
	e.end(t, a, del, api.RunResult{Status: api.StatusSuccess, Forgotten: snaps})
	for i, want := range []bool{false, true, false} {
		if r, err := e.store.GetRun(e.ctx, runs[i]); err != nil || r.Expired != want {
			t.Errorf("backup %d: marked deleted %v, want %v (%v)", i, r.Expired, want, err)
		}
	}
}

func lastRunOfKind(t *testing.T, e *env, kind string) server.Run {
	t.Helper()
	runs, err := e.store.ListRuns(e.ctx, server.RunFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Kind == kind {
			return r
		}
	}
	t.Fatalf("no %s run", kind)
	return server.Run{}
}
