//go:build linux

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/recovery"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/sysbackup"
)

// A backed-up disk without a model (virtual disks often have none) is
// shown with its size only, not as "sda: , 512.0 MiB".
func TestPrintSnapshotDisks(t *testing.T) {
	sn := &repo.Snapshot{Time: time.Now(), System: &repo.SystemLayout{OS: "Debian GNU/Linux 13", Hostname: "srv",
		Disks: []repo.SystemDisk{{Name: "sda", Size: 512 << 20}, {Name: "sdb", Model: "Samsung SSD 870", Size: 1 << 30}}}}
	var b bytes.Buffer
	printSnapshot(&b, sn)
	for _, want := range []string{"  backup disk sda: 512.0 MiB\n", "  backup disk sdb: Samsung SSD 870, 1.0 GiB\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q lacks %q", b.String(), want)
		}
	}
}

// The recovery medium reports a restore with file errors as incomplete and
// lists the errors as errors; a complete restore starts with "Restored".
func TestPrintRestoreSummary(t *testing.T) {
	var b bytes.Buffer
	printRestoreSummary(&b, "Debian GNU/Linux 13", "/dev/sdb", &sysbackup.RestoreResult{
		Files: 10, Boot: "UEFI: boot loader at the default path", Notes: []string{"disk sdc not restored"}})
	out := b.String()
	if !strings.HasPrefix(out, "Restored Debian GNU/Linux 13 onto /dev/sdb: 10 files") || strings.Contains(out, "error:") {
		t.Errorf("complete restore:\n%s", out)
	}
	if !strings.Contains(out, "  note: disk sdc not restored") {
		t.Errorf("note missing:\n%s", out)
	}

	b.Reset()
	res := &sysbackup.RestoreResult{Files: 9, Boot: "BIOS: boot code restored",
		Notes: []string{"partition 2 grown"}, Errors: []string{"/etc/hostname: read blob: unexpected EOF"}}
	printRestoreSummary(&b, "Debian GNU/Linux 13", "/dev/sdb", res)
	out = b.String()
	if strings.HasPrefix(out, "Restored") || !strings.HasPrefix(out, "Restore INCOMPLETE: Debian GNU/Linux 13 onto /dev/sdb") {
		t.Errorf("incomplete restore must not read as restored:\n%s", out)
	}
	if !strings.Contains(out, "  error: /etc/hostname: read blob: unexpected EOF") || strings.Contains(out, "note: /etc/hostname") {
		t.Errorf("the file error must be listed as an error, not a note:\n%s", out)
	}
	if res.Err() == nil {
		t.Error("the medium would exit 0 for an incomplete restore")
	}
	if got := exitCode(res.Err()); got != recovery.ExitIncomplete {
		t.Errorf("exit code %d for an incomplete restore, want %d", got, recovery.ExitIncomplete)
	}
	if got := exitCode(errors.New("open repository: wrong password")); got != 1 {
		t.Errorf("exit code %d for a failed restore, want 1", got)
	}
}

// A journal that cannot be written (full RAM disk, read-only stick) is
// reported, but an incomplete restore still exits with 3, and a complete
// one does not pass as success.
func TestRestoreOutcome(t *testing.T) {
	jerr := errors.New("write /run/backupzit-recovery/recovery-journal.jsonl: no space left on device")
	complete := &sysbackup.RestoreResult{Files: 10}
	incomplete := &sysbackup.RestoreResult{Files: 9, Errors: []string{"/etc/shadow: read error"}}
	if err := restoreOutcome(complete, nil); err != nil {
		t.Errorf("complete restore: %v", err)
	}
	err := restoreOutcome(complete, jerr)
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "journal could not be written") {
		t.Errorf("journal failure after a complete restore: %v (exit %d)", err, exitCode(err))
	}
	err = restoreOutcome(incomplete, jerr)
	if exitCode(err) != recovery.ExitIncomplete {
		t.Errorf("incomplete restore with journal failure exits %d, want %d", exitCode(err), recovery.ExitIncomplete)
	}
	if !strings.Contains(err.Error(), "1 errors") || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("message %q", err)
	}
	if exitCode(restoreOutcome(incomplete, nil)) != recovery.ExitIncomplete {
		t.Error("incomplete restore does not exit with 3")
	}
}
