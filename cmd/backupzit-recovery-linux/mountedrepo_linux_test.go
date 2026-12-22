//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// On the recovery medium a USB disk with a local repository is mounted
// below /mnt, not where the backed-up system had it: the program finds the
// repository there by the ID of the access package. URLs and paths that
// exist are used as they are.
func TestMountedRepo(t *testing.T) {
	mnt := t.TempDir()
	repoDir := filepath.Join(mnt, "sdb1", "bzrepo")
	if err := os.MkdirAll(filepath.Join(repoDir, "snapshots"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "config"), []byte(`{"id":"0123abcd"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	roots := []string{filepath.Join(mnt, "sdb1")}
	gone := "/media/backup/bzrepo-of-the-old-system"
	if dir, ok := mountedRepo(gone, "0123abcd", roots); !ok || dir != repoDir {
		t.Errorf("moved repository: %q %v", dir, ok)
	}
	if dir, ok := mountedRepo(gone, "ffff0000", roots); ok || dir != "" {
		t.Errorf("another repository's ID: %q %v", dir, ok)
	}
	// A package from the console has no ID: the path's end decides.
	if dir, ok := mountedRepo(gone, "", roots); ok || dir != "" {
		t.Errorf("no ID, another name: %q %v", dir, ok)
	}
	if dir, ok := mountedRepo("/media/usb/bzrepo", "", roots); !ok || dir != repoDir {
		t.Errorf("no ID, same name: %q %v", dir, ok)
	}
	for _, loc := range []string{"sftp://backup@nas/bz", repoDir} {
		if dir, ok := mountedRepo(loc, "0123abcd", roots); ok || dir != loc {
			t.Errorf("%s: %q %v, want it unchanged", loc, dir, ok)
		}
	}
}
