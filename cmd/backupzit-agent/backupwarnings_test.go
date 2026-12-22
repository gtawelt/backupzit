package main

import (
	"bytes"
	"strings"
	"testing"
)

// A backup that left something out (here a VM that does not exist any more)
// is saved, but its command does not exit 0: every backup command uses
// backupWarnings for that.
func TestBackupWarnings(t *testing.T) {
	var b bytes.Buffer
	if err := backupWarnings(&b, "Hyper-V backup", nil); err != nil || b.Len() != 0 {
		t.Errorf("clean backup: %v, printed %q", err, b.String())
	}
	err := backupWarnings(&b, "Hyper-V backup", []string{"VM 7: does not exist on this host (any more)", "web01: checkpoint: production checkpoint failed"})
	if err == nil {
		t.Fatal("a backup with warnings would exit 0")
	}
	if err.Error() != "Hyper-V backup finished with 2 warnings" {
		t.Errorf("error %q", err)
	}
	if out := b.String(); !strings.Contains(out, "  warning: VM 7: does not exist on this host (any more)\n") || strings.Count(out, "  warning: ") != 2 {
		t.Errorf("printed:\n%s", out)
	}
}
