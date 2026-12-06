package server_test

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/agent"
	"github.com/max-zit/backupzit/internal/server"
)

type repairEnv struct {
	e      *env
	admin  *client
	ag     *agent.Agent
	store  string
	copyTo string
	jobID  int64
	copyID int64
}

// repairSetup has a job with one backup; with withCopy a copy job on a
// second storage has copied it. A data pack of the original is then
// damaged.
func repairSetup(t *testing.T, withCopy bool) *repairEnv {
	t.Helper()
	e := setup(t)
	ctx := e.ctx
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	token, _, _ := e.store.CreateEnrollmentToken(ctx, time.Hour)
	cfg, err := agent.Enroll(ctx, e.ts.URL, token, e.fp, "test")
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ag.VSS = false
	agents, _ := e.store.ListAgents(ctx)
	re := &repairEnv{e: e, admin: admin, ag: ag, store: filepath.Join(t.TempDir(), "nas"), copyTo: filepath.Join(t.TempDir(), "offsite")}
	target, _ := e.store.CreateTarget(ctx, server.Target{Name: "nas", Kind: "local", URL: re.store})
	second, _ := e.store.CreateTarget(ctx, server.Target{Name: "offsite", Kind: "local", URL: re.copyTo})
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte(strings.Repeat("backup data ", 5000)), 0o644); err != nil {
		t.Fatal(err)
	}
	re.jobID, _ = e.store.CreateJob(ctx, server.Job{AgentID: agents[0].ID, TargetID: target, Name: "docs", Paths: []string{src}, Enabled: true})
	e.store.QueueBackup(ctx, re.jobID, "manual")
	runAgent(t, ag)
	if withCopy {
		re.copyID, err = e.store.CreateJob(ctx, server.Job{Kind: server.JobCopy, AgentID: agents[0].ID, TargetID: second, Name: "docs offsite", SourceJobID: &re.jobID, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		e.store.QueueBackup(ctx, re.copyID, "manual")
		runAgent(t, ag)
		runs, _ := e.store.ListRuns(ctx, server.RunFilter{JobID: re.copyID, Limit: 1})
		if runs[0].Status != "success" {
			t.Fatalf("copy: %s %q", runs[0].Status, runs[0].Message)
		}
	}
	filepath.WalkDir(re.store, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(filepath.ToSlash(p), "/data/") {
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 0xff
			os.Chmod(p, 0o644)
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	return re
}

func (re *repairEnv) check(t *testing.T) server.Run {
	t.Helper()
	_, loc, _ := re.admin.do("POST", fmt.Sprintf("/jobs/%d/check", re.jobID), nil)
	if !strings.Contains(loc, "/runs/") {
		t.Fatalf("queue check: %s", loc)
	}
	runAgent(t, re.ag)
	runs, _ := re.e.store.ListRuns(re.e.ctx, server.RunFilter{JobID: re.jobID, Limit: 1})
	return runs[0]
}

// Without a copy job the check's page says what repair needs and refuses a
// repair from a copy.
func TestRepairFromCopyWithoutCopyJob(t *testing.T) {
	re := repairSetup(t, false)
	r := re.check(t)
	if r.Status != "failed" {
		t.Fatalf("check: %s %q", r.Status, r.Message)
	}
	_, _, body := re.admin.do("GET", fmt.Sprintf("/runs/%d", r.ID), nil)
	if !strings.Contains(body, "repair needs a copy job with this job as its source") || strings.Contains(body, `name="from_copy"`) {
		t.Error("the page does not explain the missing copy job")
	}
	_, loc, _ := re.admin.do("POST", fmt.Sprintf("/runs/%d/repair", r.ID), url.Values{"from_copy": {"on"}})
	if !strings.Contains(loc, "err=") {
		t.Errorf("repair from a copy that does not exist: %s", loc)
	}
}

// With a copy job the repair restores the lost data from the copy (a second
// storage with its own repository key) and the backups are complete again.
func TestRepairFromCopyThroughTheConsole(t *testing.T) {
	re := repairSetup(t, true)
	r := re.check(t)
	var st struct{ Damaged []json.RawMessage }
	_ = json.Unmarshal(r.Stats, &st)
	if r.Status != "failed" || len(st.Damaged) == 0 {
		t.Fatalf("check: %s %q", r.Status, r.Message)
	}
	_, _, body := re.admin.do("GET", fmt.Sprintf("/runs/%d", r.ID), nil)
	if !strings.Contains(body, `name="from_copy"`) || !strings.Contains(body, "docs offsite") {
		t.Fatal("the page does not offer the repair from the copy")
	}
	_, loc, _ := re.admin.do("POST", fmt.Sprintf("/runs/%d/repair", r.ID), url.Values{"from_copy": {"on"}})
	if !strings.Contains(loc, "msg=") {
		t.Fatalf("queue repair: %s", loc)
	}
	runAgent(t, re.ag)
	runs, _ := re.e.store.ListRuns(re.e.ctx, server.RunFilter{JobID: re.jobID, Limit: 1})
	rep := runs[0]
	if rep.Kind != "repo-repair" || rep.Status != "success" || !strings.Contains(rep.Message, "repository is complete again") {
		t.Fatalf("repair: %s %s %q %v", rep.Kind, rep.Status, rep.Message, rep.Errors)
	}
	if c := re.check(t); c.Status != "success" {
		t.Fatalf("check after repair: %s %q %v", c.Status, c.Message, c.Errors)
	}
}
