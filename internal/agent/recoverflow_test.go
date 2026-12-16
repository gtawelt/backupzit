package agent

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// repoFilesOf returns the files below dir (locks left out) by slash path.
func repoFilesOf(t *testing.T, dir string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, "locks/") {
			out[rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An interrupted backup (finished folders, last index never written):
// RecoverFlow restores the complete files and leaves the incomplete one
// out, writing nothing to the repository.
func TestRecoverFlowRestoreInterrupted(t *testing.T) {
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
	mt := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	save := func(b []byte) repo.ID {
		id, _, err := r.SaveBlob(ctx, repo.DataBlob, b)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	file := func(name string, content []byte, ids ...repo.ID) repo.Node {
		return repo.Node{Name: name, Type: repo.NodeFile, Mode: 0o644, ModTime: mt, Size: uint64(len(content)), Content: ids}
	}
	tree := func(nodes ...repo.Node) repo.ID {
		tr := &repo.Tree{Nodes: nodes}
		tr.Sort()
		id, err := r.SaveTree(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	aTxt := []byte("alpha file")
	broken := file("broken.bin", []byte("never arrived"), repo.Hash([]byte("never arrived")))
	broken.Size = 13
	t1 := tree(file("a.txt", aTxt, save(aTxt)), broken)
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	indexBefore := repoFilesOf(t, filepath.Join(repoDir, "index"))
	gTxt := []byte("second folder")
	t2 := tree(file("g.txt", gTxt, save(gTxt)))
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	for n := range repoFilesOf(t, filepath.Join(repoDir, "index")) {
		if !indexBefore[n] {
			if err := os.Remove(filepath.Join(repoDir, "index", filepath.FromSlash(n))); err != nil {
				t.Fatal(err)
			}
		}
	}
	be, err = backend.OpenLocal(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err = repo.Open(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	target := filepath.Join(dir, "restored")
	out, err := RecoverFlow(ctx, r, RecoverFlowOptions{RestoreTo: target})
	if err != nil {
		t.Fatal(err)
	}
	if out.Restored == nil || out.Restored.Files != 2 || len(out.Restored.Errors) != 0 {
		t.Fatalf("restored: %+v", out.Restored)
	}
	for rel, want := range map[string]string{
		"recovered-" + t1.Short() + "/a.txt": "alpha file",
		"recovered-" + t2.Short() + "/g.txt": "second folder",
	} {
		b, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(rel)))
		if err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", rel, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "recovered-"+t1.Short(), "broken.bin")); !os.IsNotExist(err) {
		t.Errorf("the incomplete file was restored: %v", err)
	}
	// Without a finished folder RecoverFlow refuses, with the result set.
	out, err = RecoverFlow(ctx, r, RecoverFlowOptions{Roots: []string{"recovered-00000000"}})
	if err == nil || !strings.Contains(err.Error(), "no finished folders") || out == nil || out.Result == nil {
		t.Errorf("filtered recover: %v %+v", err, out)
	}
}
