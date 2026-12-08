package restorer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/max-zit/backupzit/internal/restorer"
)

// A system restore leaves out the files below the mount points of file
// systems it does not recreate (a data disk not restored): the folder
// itself comes back as an empty mount point, everything else as usual.
func TestRestoreExcludeBelow(t *testing.T) {
	r, sn := agentConfigSnapshot(t)
	dst := t.TempDir()
	if _, err := restorer.Run(context.Background(), r, sn, restorer.Options{Target: dst,
		ExcludeBelow: [][]string{{"etc", "backupzit"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "etc/hosts")); err != nil {
		t.Errorf("etc/hosts not restored: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dst, "etc/backupzit"))
	if err != nil {
		t.Fatalf("the excluded folder itself should be restored: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("etc/backupzit has %d entries, want none", len(entries))
	}
}
