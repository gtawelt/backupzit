package server_test

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/agent"
	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/archiver"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/server"
	"github.com/max-zit/backupzit/internal/testutil"
)

// TestFileSearch: files are found by a part of the name or a pattern in the
// latest backup of a job; a file deleted since is found only with "all kept
// backups".
func TestFileSearch(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	s3, err := testutil.StartS3Server("backups")
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	targetID, err := e.store.CreateTarget(ctx, server.Target{Name: "s3", Kind: "s3", URL: "s3://" + s3.Host + "/backups/search?tls=false", S3AccessKey: "AK", S3SecretKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.store.CreateEnrollmentToken(ctx, time.Hour)
	if _, err := agent.Enroll(ctx, e.ts.URL, token, e.fp, "test"); err != nil {
		t.Fatal(err)
	}
	agents, _ := e.store.ListAgents(ctx)
	a := agents[0]

	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "docs", "deep"), 0o755)
	os.WriteFile(filepath.Join(src, "docs", "Quarterly-Report.txt"), []byte("q"), 0o644)
	os.WriteFile(filepath.Join(src, "docs", "deep", "old-invoice.pdf"), []byte("inv"), 0o644)
	jobID, err := e.store.CreateJob(ctx, server.Job{AgentID: a.ID, TargetID: targetID, Name: "Docs", Paths: []string{src}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var r *repo.Repository
	backup := func() {
		runID, _ := e.store.QueueBackup(ctx, jobID, "manual")
		run, err := e.store.ClaimRun(ctx, a.ID)
		if err != nil || run == nil || run.ID != runID {
			t.Fatalf("claim: %+v %v", run, err)
		}
		be, err := backend.Open(ctx, run.RepoURL, backend.Options{S3AccessKey: "AK", S3SecretKey: "SK"})
		if err != nil {
			t.Fatal(err)
		}
		if r == nil {
			if r, err = repo.Init(ctx, be, repo.Password("")); err != nil {
				t.Fatal(err)
			}
		}
		sn, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{src}})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.FinishRun(ctx, a.ID, runID, api.RunResult{Status: api.StatusSuccess, SnapshotID: sn.ID.String()}); err != nil {
			t.Fatal(err)
		}
	}
	backup()
	os.Remove(filepath.Join(src, "docs", "deep", "old-invoice.pdf"))
	os.WriteFile(filepath.Join(src, "docs", "new.txt"), []byte("n"), 0o644)
	backup()
	r.Close()

	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	find := func(q, scope string) string {
		_, _, page := admin.do("GET", "/find?q="+url.QueryEscape(q)+"&scope="+scope, nil)
		return page
	}
	if _, _, page := admin.do("GET", "/", nil); !strings.Contains(page, `href="/find"`) {
		t.Error("the sidebar lacks the Find files link")
	}
	if page := find("quarterly", "latest"); !strings.Contains(page, "Quarterly-Report.txt") || !strings.Contains(page, "1 hit") {
		t.Errorf("part of the name, any case: %s", page)
	}
	if page := find("*-REPORT.t?t", "latest"); !strings.Contains(page, "Quarterly-Report.txt") {
		t.Error("pattern not found")
	}
	if page := find("new.txt", "latest"); !strings.Contains(page, "new.txt") {
		t.Error("new file not found in the latest backup")
	}
	if page := find("invoice", "latest"); strings.Contains(page, "old-invoice.pdf") || !strings.Contains(page, "0 hits") {
		t.Errorf("deleted file found in the latest backup: %s", page)
	}
	if page := find("invoice", "all"); !strings.Contains(page, "old-invoice.pdf") || !strings.Contains(page, fmt.Sprintf("/runs/%d/files?path=", 1)) {
		t.Error("deleted file not found in older backups")
	}
	if page := find("x", "latest"); !strings.Contains(page, "at least two characters") {
		t.Error("one character accepted")
	}
	if page := find("[", "latest"); !strings.Contains(page, "at least two characters") && !strings.Contains(page, "0 hits") {
		t.Error("odd query not handled")
	}
}
