package main

import (
	"context"
	"crypto/rand"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/archiver"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/checker"
	"github.com/max-zit/backupzit/internal/repo"
)

// repair --from-copy stores the data of a damaged pack again from a copy
// that has its own key, and a data check finds nothing wrong afterwards.
func TestRepairCommandFromCopy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	repoDir, copyDir := filepath.Join(dir, "repo"), filepath.Join(dir, "copy")
	open := func(d, pw string) *repo.Repository {
		be, err := backend.OpenLocal(d)
		if err != nil {
			t.Fatal(err)
		}
		r, err := repo.Init(ctx, be, repo.Password(pw))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r, c := open(repoDir, "pw"), open(copyDir, "copy-pw")
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 3<<20)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(src, "a.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{src}, Version: "test", NoParent: true}); err != nil {
		t.Fatal(err)
	}
	sns, err := r.ListSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.Copy(ctx, r, c, sns, []string{"job:1"}, nil); err != nil {
		t.Fatal(err)
	}
	r.Close()
	c.Close()
	filepath.WalkDir(filepath.Join(repoDir, "data"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 0xff
			_ = os.Chmod(p, 0o600)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})

	run := func(args ...string) (string, error) {
		old := os.Stdout
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = pw
		runErr := cmdRepair(ctx, args)
		os.Stdout = old
		_ = pw.Close()
		out, _ := io.ReadAll(pr)
		return string(out), runErr
	}
	if _, err := run("--repo", repoDir, "--password", "pw", "--from-copy"); err == nil || !strings.Contains(err.Error(), "--copy-repo") {
		t.Fatalf("without a copy given: %v", err)
	}
	out, err := run("--repo", repoDir, "--password", "pw", "--from-copy", "--copy-repo", copyDir, "--copy-password", "copy-pw")
	if err != nil {
		t.Fatalf("repair: %v\n%s", err, out)
	}
	if !strings.Contains(out, "complete again") {
		t.Errorf("output:\n%s", out)
	}
	be, _ := backend.OpenLocal(repoDir)
	r2, err := repo.Open(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	res, err := checker.Run(ctx, r2, checker.Options{ReadData: true})
	if err != nil || len(res.Errors) > 0 || len(res.Damaged) > 0 {
		t.Fatalf("check after repair: %v errors %v damaged %v", err, res.Errors, res.Damaged)
	}
}
