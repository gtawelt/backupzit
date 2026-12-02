package server_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/server"
)

// AGPLv3 section 13: a console offered over the network must offer the source
// of the build that is running. That is this fork, not the upstream
// repository, and a release names its tag.
func TestTheConsoleNamesTheSourceOfThisBuild(t *testing.T) {
	if got := server.SourceURLFor("0.67.0"); got != "https://github.com/gtawelt/backupzit/tree/v0.67.0" {
		t.Fatalf("release: %s", got)
	}
	if got := server.SourceURLFor("dev"); got != "https://github.com/gtawelt/backupzit" {
		t.Fatalf("development build: %s", got)
	}

	e := setup(t)
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	if _, _, dash := admin.do("GET", "/", nil); !strings.Contains(dash, `href="https://github.com/gtawelt/backupzit`) {
		t.Fatal("the footer does not link the fork's source")
	}

	tok := apiToken(t, admin, "viewer")
	code, body := apiCall(t, e, tok, "GET", "/api/v1/status")
	var st map[string]any
	if code != 200 || json.Unmarshal([]byte(body), &st) != nil {
		t.Fatalf("status: %d %s", code, body)
	}
	if src, _ := st["source_url"].(string); !strings.HasPrefix(src, "https://github.com/gtawelt/backupzit") {
		t.Fatalf("source_url = %v", st["source_url"])
	}
}
