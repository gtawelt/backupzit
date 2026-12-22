package hardened

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/testutil/roottest"
)

// The promise of the hardened repository, checked on the disk itself: a
// stored file carries the immutable attribute, so not even root can write,
// truncate, rename or delete it while it is retained (ransomware that gets
// root on the repository host cannot destroy the backups). A delete through
// the store only hides the file, which stays immutable on disk; lock files
// stay free. Runs as root in CI (BACKUPZIT_ROOT_TESTS=1), skips elsewhere.
func TestStoredFilesAreImmutable(t *testing.T) {
	roottest.NeedRoot(t)
	s, err := OpenStore(t.TempDir(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckImmutable(); err != nil {
		roottest.SkipOrFail(t, "%v", err)
	}
	now := time.Now()
	s.now = func() time.Time { return now }
	const name = "pc1/data/ab/abcdef"
	if err := s.Save(name, strings.NewReader("pack content")); err != nil {
		t.Fatal(err)
	}
	p := s.path(name)
	// The test's temporary folder can only be removed without the attribute.
	t.Cleanup(func() { _ = setImmutableAttr(p, false) })

	denied := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s of a retained file succeeded as root", what)
		} else if !errors.Is(err, syscall.EPERM) {
			t.Errorf("%s: %v, want EPERM (operation not permitted)", what, err)
		}
	}
	f, err := os.OpenFile(p, os.O_WRONLY, 0) // #nosec G304 -- file of the test store
	if err == nil {
		_ = f.Close()
	}
	denied("opening for writing", err)
	denied("truncating", os.Truncate(p, 0))
	denied("deleting", os.Remove(p))
	denied("renaming", os.Rename(p, filepath.Join(filepath.Dir(p), "other")))
	denied("changing the retention time", os.Chtimes(p, now, now))
	if b, err := os.ReadFile(p); err != nil || string(b) != "pack content" { // #nosec G304 -- file of the test store
		t.Errorf("content after the attempts: %q %v", b, err)
	}

	// A delete through the store hides the file; on disk it stays and
	// stays immutable, and a point-in-time read still sees it.
	if err := s.Remove(name); err != nil {
		t.Fatal(err)
	}
	denied("deleting a hidden file", os.Remove(p))
	if fh, err := s.Open(name, now.Unix()-1); err != nil {
		t.Errorf("point-in-time read of the hidden file: %v", err)
	} else {
		b, _ := io.ReadAll(fh)
		_ = fh.Close()
		if string(b) != "pack content" {
			t.Errorf("hidden content %q", b)
		}
	}

	// Lock files are replaced and removed freely: they are not retained.
	const lock = "pc1/locks/0123456789abcdef"
	if err := s.Save(lock, strings.NewReader("a")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path(lock), []byte("b"), 0o600); err != nil {
		t.Errorf("a lock file is immutable: %v", err)
	}
	if err := s.Remove(lock); err != nil {
		t.Errorf("removing a lock file: %v", err)
	}
}
