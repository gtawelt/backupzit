package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/archiver"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// Restore points deleted from the console are noted like those retention
// removes: an agent that stops before the console has the result names them
// with its next backup there, and not in the result of another deletion,
// from which the console takes only what it asked for.
func TestDeletedRestorePointsAreReportedAfterAStop(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	repoDir, src := filepath.Join(dir, "repo"), filepath.Join(dir, "src")
	be, err := backend.OpenLocal(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password("noted"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(src, "f.txt"), []byte(strings.Repeat(string(rune('a'+i)), 5000)), 0o600); err != nil {
			t.Fatal(err)
		}
		sn, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{src}, Version: "test", Tags: []string{jobTag(5)}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sn.ID.String())
	}
	newAgent := func() *Agent {
		return &Agent{log: slog.New(slog.NewTextHandler(io.Discard, nil)), RepoStatePath: filepath.Join(dir, "state", "repo-state.json")}
	}
	storage := api.Repository{URL: repoDir, Password: "noted"}
	del := api.Run{ID: 7, Kind: api.KindSnapshotDelete, RemoveSnapshots: ids[:2], Repository: storage}
	done := newAgent().snapshotDelete(ctx, del)
	if done.Status != api.StatusSuccess || len(done.Forgotten) != 2 {
		t.Fatalf("%+v", done)
	}

	a := newAgent() // started again, the result above never reached the console
	another := api.RunResult{}
	a.addRemoved(api.Run{ID: 8, Kind: api.KindSnapshotDelete, Repository: storage}, &another)
	if len(another.Forgotten) != 0 {
		t.Errorf("named by another deletion: %v", another.Forgotten)
	}
	backup, next := api.Run{ID: 9, Kind: api.KindBackup, Repository: storage}, api.RunResult{}
	a.addRemoved(backup, &next)
	slices.Sort(next.Forgotten)
	if want := slices.Sorted(slices.Values(ids[:2])); !slices.Equal(next.Forgotten, want) {
		t.Errorf("the next backup names %v, want %v", next.Forgotten, want)
	}

	// The deletion whose own result arrived leaves nothing behind.
	a.removedReported(del, done)
	next = api.RunResult{}
	newAgent().addRemoved(backup, &next)
	if len(next.Forgotten) != 0 {
		t.Errorf("reported twice: %v", next.Forgotten)
	}
}
