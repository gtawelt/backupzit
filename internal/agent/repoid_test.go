package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/api"
)

// A backup reports the ID of the repository it wrote to (the console puts
// it into access packages); a run that could not open its repository
// reports none.
func TestRunReportsRepoID(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(t.TempDir(), "repo")
	run := func(id int64, password string) string {
		t.Helper()
		a, _, sent := logAgent(t)
		a.VSS = false
		a.execute(context.Background(), api.Run{ID: id, Kind: api.KindBackup, Paths: []string{src},
			Repository: api.Repository{URL: repoDir, Password: password}})
		return sent.String()
	}
	out := run(31, "repoid-test")
	if !strings.Contains(out, `"status":"success"`) {
		t.Fatalf("backup: %s", out)
	}
	cfg, err := os.ReadFile(filepath.Join(repoDir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(cfg, &c); err != nil || c.ID == "" {
		t.Fatalf("config %s: %v", cfg, err)
	}
	if !strings.Contains(out, `"repo_id":"`+c.ID+`"`) {
		t.Errorf("result lacks repo_id %s: %s", c.ID, out)
	}
	if out := run(32, "the wrong password"); !strings.Contains(out, `"status":"failed"`) || strings.Contains(out, `"repo_id"`) {
		t.Errorf("run with the wrong password: %s", out)
	}
}

// Only the run's own repository counts: a copy also opens its source.
func TestNoteRepoIDOnlyForTheRunsRepository(t *testing.T) {
	ctx, slot := withRepoIDSlot(context.Background(), "sftp://nas/dst")
	noteRepoID(ctx, "sftp://nas/src", "aaaa")
	if got := slot.get(); got != "" {
		t.Errorf("source recorded: %q", got)
	}
	noteRepoID(ctx, "sftp://nas/dst", "bbbb")
	if got := slot.get(); got != "bbbb" {
		t.Errorf("destination: %q", got)
	}
	noteRepoID(context.Background(), "sftp://nas/dst", "cccc") // no slot: nothing happens
	ctx, slot = withRepoIDSlot(context.Background(), "")
	noteRepoID(ctx, "", "dddd")
	if got := slot.get(); got != "" {
		t.Errorf("run without a repository: %q", got)
	}
}
