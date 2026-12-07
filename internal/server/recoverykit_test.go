package server_test

import (
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/server"
)

// The Recovery media page offers the Windows recovery kit: from the update
// source (the release asset under its fixed name) by default, the copy in
// the dist directory when there is one, and nothing from an update source
// that is a local folder.
func TestRecoveryPageOffersWindowsKit(t *testing.T) {
	e := setup(t)
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	page := func() string {
		t.Helper()
		_, _, body := admin.do("GET", "/recovery", nil)
		return html.UnescapeString(body)
	}

	body := page()
	online := strings.TrimRight(server.DefaultUpdateSource, "/") + "/" + server.WindowsRecoveryKit
	if !strings.Contains(body, `href="`+online+`"`) {
		t.Errorf("kit from the update source not offered (want %s)", online)
	}
	if !strings.Contains(body, "Download the Windows recovery kit") || !strings.Contains(body, "Build recovery ISO.cmd") {
		t.Error("kit download or its instructions missing")
	}

	dist := t.TempDir()
	e.srv.DistDir = dist
	kit := "backupzit-recovery-kit-windows-0.72.0-gtawelt.1.zip"
	if err := os.WriteFile(filepath.Join(dist, kit), []byte("PK"), 0o600); err != nil {
		t.Fatal(err)
	}
	body = page()
	if !strings.Contains(body, `href="/downloads/`+kit+`"`) {
		t.Error("kit in the dist directory not offered")
	}
	if strings.Contains(body, online) {
		t.Error("kit offered from the update source although the console has one")
	}
	// It is not taken for a recovery ISO.
	if strings.Contains(body, "bootable media for bare-metal restore of Windows disk images") {
		t.Error("kit listed as a recovery ISO")
	}
}
