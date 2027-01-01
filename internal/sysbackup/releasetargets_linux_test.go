package sysbackup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Several target disks: an old volume group that lies on two of them is
// switched off once; one that also uses a disk of this machine refuses the
// restore before any group is switched off.
func TestReleaseSeveralTargets(t *testing.T) {
	dir := t.TempDir()
	j := &restoreJob{ctx: t.Context()}
	for _, n := range []string{"sdb", "sdc"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		j.disks = append(j.disks, &targetDisk{j: j, dev: p, target: p})
	}
	b, c := j.disks[0].dev, j.disks[1].dev
	old := command
	t.Cleanup(func() { command = old })
	var off []string
	pvs := ""
	command = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "pvs" {
			return []byte(pvs), nil
		}
		off = append(off, name+" "+strings.Join(args, " "))
		return nil, nil
	}
	pvs = "  " + b + "3|u1|data\n  " + c + "1|u1|data\n  /dev/sda3|u2|data\n"
	if err := j.releaseTarget(); err != nil {
		t.Fatal(err)
	}
	if len(off) != 1 || !strings.HasSuffix(off[0], " -an data") || !strings.Contains(off[0], "sdb3") || !strings.Contains(off[0], "sdc1") || strings.Contains(off[0], "sda3") {
		t.Errorf("commands %q", off)
	}
	// Maps have no order: often enough to meet both.
	pvs = "  " + b + "3|u1|free\n  " + c + "1|u2|shared\n  /dev/sda3|u2|shared\n"
	for range 20 {
		off = nil
		if err := j.releaseTarget(); err == nil || !strings.Contains(err.Error(), "(shared) on "+c) || len(off) != 0 {
			t.Fatalf("%v, commands %q", err, off)
		}
	}
}
