package sysbackup

import (
	"context"
	"os/exec"
	"testing"
)

// TestListDisksHere runs the real lsblk of the test machine.
func TestListDisksHere(t *testing.T) {
	if _, err := exec.LookPath("lsblk"); err != nil {
		t.Skip("no lsblk")
	}
	disks, err := ListDisks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range disks {
		if d.Name == "" || d.Path == "" || d.Size == 0 {
			t.Errorf("incomplete disk %+v", d)
		}
		t.Logf("%+v", d)
	}
}
