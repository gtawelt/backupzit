package sysbackup

import (
	"errors"
	"strings"
	"testing"
)

// A system restore that could not write every file is not a success: Err
// turns the file errors into an error, so the agent's system-restore and
// the recovery medium exit non-zero instead of reporting the system as
// restored.
func TestRestoreResultErr(t *testing.T) {
	var none *RestoreResult
	if err := none.Err(); err != nil {
		t.Errorf("nil result: %v", err)
	}
	if err := (&RestoreResult{Files: 120, Notes: []string{"disk sdc not restored"}}).Err(); err != nil {
		t.Errorf("complete restore with notes: %v", err)
	}
	res := &RestoreResult{Files: 118, Errors: []string{"/etc/shadow: read blob: ciphertext verification failed", "/var/lib/x: short read"}}
	err := res.Err()
	if err == nil {
		t.Fatal("a restore with file errors reported no error")
	}
	if msg := err.Error(); !strings.Contains(msg, "2 errors") || !strings.Contains(msg, "incomplete") {
		t.Errorf("message %q should name the count and that the system may be incomplete", msg)
	}
	if !errors.Is(err, ErrIncomplete) {
		t.Errorf("%v does not wrap ErrIncomplete: the commands would exit 1 instead of recovery.ExitIncomplete", err)
	}
}

// The administrator is told /srv/big.bin, the path in the restored
// system, not the temporary mount point of the restore.
func TestSystemPaths(t *testing.T) {
	got := systemPaths("/tmp/backupzit-restore-1/", []string{
		"/tmp/backupzit-restore-1/srv/big.bin: blob 21d50bab: object not found",
		"/tmp/backupzit-restore-12/etc/x: other mount, left as is",
		"space: the target is too small",
	})
	want := []string{
		"/srv/big.bin: blob 21d50bab: object not found",
		"/tmp/backupzit-restore-12/etc/x: other mount, left as is",
		"space: the target is too small",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q", got)
	}
	if e := []string{"a"}; &systemPaths("", e)[0] != &e[0] {
		t.Error("without a mount point the errors are returned as they are")
	}
}
