package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/archiver"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// pruneFlowRepo is a local repository (password "pw") with one backup of a
// folder, tagged as made by console job 5.
func pruneFlowRepo(t *testing.T) (string, *repo.Snapshot) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	be, err := backend.OpenLocal(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 1)
	for i := range data {
		data[i] = byte(i * 31)
	}
	if err := os.WriteFile(filepath.Join(src, "f.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	sn, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{src}, Version: "test", NoParent: true, Tags: []string{"job:5"}})
	if err != nil {
		t.Fatal(err)
	}
	return repoDir, sn
}

func pruneFlowTarget(repoDir string, opens *int) RemovalTarget {
	return RemovalTarget{
		Location: repoDir,
		Open: func(ctx context.Context) (*repo.Repository, error) {
			if opens != nil {
				*opens++
			}
			be, err := backend.OpenLocal(repoDir)
			if err != nil {
				return nil, err
			}
			return repo.Open(ctx, be, repo.Password("pw"))
		},
	}
}

// The removal guards refuse before opening (immutable, --as-of) and while
// the repository is locked, with the command's error texts.
func TestPruneFlowGuards(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := pruneFlowRepo(t)
	opens := 0

	target := pruneFlowTarget(repoDir, &opens)
	target.S3LockDays = 7
	if _, err := PruneFlow(ctx, target, false, nil); err == nil || !strings.Contains(err.Error(), "immutable storage") {
		t.Errorf("s3 lock days: %v", err)
	}
	target = pruneFlowTarget(repoDir, &opens)
	target.Location = "hardened://192.0.2.1:8500/pc1"
	if _, err := PruneFlow(ctx, target, false, nil); err == nil || !strings.Contains(err.Error(), "immutable storage") {
		t.Errorf("hardened repository: %v", err)
	}
	target = pruneFlowTarget(repoDir, &opens)
	target.ReadOnly = true
	if _, err := PruneFlow(ctx, target, false, nil); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("read-only: %v", err)
	}
	if opens != 0 {
		t.Fatalf("a refused guard opened the repository %d times", opens)
	}

	// Locked by another handle: dry and real prune both refuse.
	be, err := backend.OpenLocal(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Open(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	lock, err := r.Lock(ctx, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	for _, dry := range []bool{true, false} {
		if _, err := PruneFlow(ctx, pruneFlowTarget(repoDir, nil), dry, nil); err == nil || !strings.Contains(err.Error(), "in use by a backup, prune or check") {
			t.Errorf("prune while locked (dry %v): %v", dry, err)
		}
	}
}

// A dry snapshot remove announces the snapshot and changes nothing; the
// real one removes it and frees the space. A dry prune reports the stats.
func TestSnapshotRemoveFlow(t *testing.T) {
	ctx := context.Background()
	repoDir, sn := pruneFlowRepo(t)
	target := pruneFlowTarget(repoDir, nil)

	st, err := PruneFlow(ctx, target, true, nil)
	if err != nil || st.Snapshots != 1 {
		t.Fatalf("dry prune: %v %+v", err, st)
	}

	var announced []RemovedSnapshot
	var consoleAfterAnnounce bool
	res, err := SnapshotRemoveFlow(ctx, target, []string{sn.ID.Short()}, true, nil,
		func(info RemovedSnapshot) { announced = append(announced, info) },
		func(console bool) { consoleAfterAnnounce = console && len(announced) == 1 })
	if err != nil {
		t.Fatal(err)
	}
	if len(announced) != 1 || announced[0].ShortID != sn.ID.Short() || announced[0].Job != "5" || !consoleAfterAnnounce {
		t.Fatalf("announced: %+v console=%v", announced, consoleAfterAnnounce)
	}
	if len(res.Snapshots) != 1 || res.Stats == nil {
		t.Fatalf("result: %+v", res)
	}

	res, err = SnapshotRemoveFlow(ctx, target, []string{sn.ID.Short()}, false, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Snapshots) != 1 {
		t.Fatalf("removed result: %+v", res)
	}
	be, err := backend.OpenLocal(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Open(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	sns, err := r.ListSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sns) != 0 {
		t.Fatalf("%d snapshots left, want 0", len(sns))
	}
	// An unknown snapshot refuses and removes nothing.
	if _, err := SnapshotRemoveFlow(ctx, target, []string{"00000000"}, false, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "nothing was removed") {
		t.Errorf("unknown snapshot: %v", err)
	}
}
