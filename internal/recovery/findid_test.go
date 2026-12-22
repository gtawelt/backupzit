package recovery

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeRepo makes a folder that FindLocalRepos takes for a repository with
// the given ID.
func fakeRepo(t *testing.T, dir, id string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "snapshots"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(`{"id":"`+id+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Two USB disks with repositories: the one with the access package's ID is
// found wherever it is mounted; another ID, no ID or too deep finds none.
func TestFindLocalRepoID(t *testing.T) {
	usb1, usb2 := t.TempDir(), t.TempDir()
	fakeRepo(t, filepath.Join(usb1, "backups", "server"), "aaaa1111")
	fakeRepo(t, filepath.Join(usb2, "bz"), "bbbb2222")
	fakeRepo(t, filepath.Join(usb2, "a", "b", "c", "d", "deep"), "cccc3333")
	roots := []string{usb1, usb2}
	if got := FindLocalRepoID(roots, 4, "bbbb2222"); got != filepath.Join(usb2, "bz") {
		t.Errorf("bbbb2222: %q", got)
	}
	if got := FindLocalRepoID(roots, 4, "aaaa1111"); got != filepath.Join(usb1, "backups", "server") {
		t.Errorf("aaaa1111: %q", got)
	}
	for _, id := range []string{"dddd4444", "", "cccc3333"} {
		if got := FindLocalRepoID(roots, 4, id); got != "" {
			t.Errorf("%q: found %q", id, got)
		}
	}
}

// A package without an ID (from the console): the repository whose path
// ends like the recorded one, below the old mount point, when only one
// does; two that end alike are not guessed between.
func TestFindMovedLocalRepo(t *testing.T) {
	usb1, usb2 := t.TempDir(), t.TempDir()
	fakeRepo(t, filepath.Join(usb1, "backups", "server"), "a")
	fakeRepo(t, filepath.Join(usb2, "backups", "laptop"), "b")
	fakeRepo(t, filepath.Join(usb2, "old", "server"), "c")
	roots := []string{usb1, usb2}
	if got := FindMovedLocalRepo(roots, 4, "/media/usb/backups/server"); got != filepath.Join(usb1, "backups", "server") {
		t.Errorf("backups/server: %q", got)
	}
	if got := FindMovedLocalRepo(roots, 4, "/media/usb/backups/laptop"); got != filepath.Join(usb2, "backups", "laptop") {
		t.Errorf("backups/laptop: %q", got)
	}
	// The Linux medium searches /mnt/* and /mnt/*/*: overlapping roots find
	// the same repository twice, which is still one repository.
	if got := FindMovedLocalRepo([]string{usb1, filepath.Join(usb1, "backups"), filepath.Join(usb1, "backups", "server")}, 4, "/media/usb/backups/server"); got != filepath.Join(usb1, "backups", "server") {
		t.Errorf("overlapping roots: %q", got)
	}
	// "server" alone ends two repositories: not guessed.
	if got := FindMovedLocalRepo(roots, 4, "/srv/server"); got != "" {
		t.Errorf("/srv/server: %q, want none (two end in server)", got)
	}
	for _, loc := range []string{"/media/usb/nothing", "/", ""} {
		if got := FindMovedLocalRepo(roots, 4, loc); got != "" {
			t.Errorf("%q: %q", loc, got)
		}
	}
}
