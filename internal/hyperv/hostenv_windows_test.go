package hyperv

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The inventory's host queries are answered by one PowerShell call with
// sections; every section reads as before, and a failed call answers
// nothing at all (as the separate calls did on error).
func TestHostEnvSections(t *testing.T) {
	orig := ps
	t.Cleanup(func() { ps = orig })
	ps = func(_ context.Context, script string) ([]byte, error) {
		if !strings.Contains(script, "###version") || !strings.Contains(script, "Get-ClusterSharedVolume") {
			t.Fatalf("unexpected script: %q", script)
		}
		out := "###version\r\nHyper-V on Windows Server 2022\r\n\r\n" +
			"###cluster\r\nHVC\r\n###hostpath\r\nC:\\Hyper-V\r\n" +
			"###csv\r\nC:\\ClusterStorage\\CSV1\r\n\r\n###end\r\n"
		return []byte(out), nil
	}
	version, cluster, folders := hostEnv(context.Background())
	if version != "Hyper-V on Windows Server 2022" {
		t.Errorf("version: %q", version)
	}
	if cluster != "HVC" {
		t.Errorf("cluster: %q", cluster)
	}
	if len(folders) != 2 || folders[0] != `C:\Hyper-V` || folders[1] != `C:\ClusterStorage\CSV1` {
		t.Errorf("folders: %q", folders)
	}
	ps = func(_ context.Context, script string) ([]byte, error) { return nil, errors.New("boom") }
	version, cluster, folders = hostEnv(context.Background())
	if version != "" || cluster != "" || folders != nil {
		t.Errorf("a failed call answered: %q %q %q", version, cluster, folders)
	}
}
