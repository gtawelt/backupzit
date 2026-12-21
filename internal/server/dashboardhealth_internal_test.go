package server

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboardChecksStayIncomplete(t *testing.T) {
	ctx, checks := withDashboardChecks(t.Context())
	noteDashboardCheck(ctx, checkSnapshots)
	noteDashboardCheck(ctx, checkBackupJobs)
	noteDashboardCheck(ctx, checkBackupJobs)

	got := strings.Join(checks.areas(), "|")
	want := checkBackupJobs + "|" + checkSnapshots
	if got != want {
		t.Fatalf("areas = %q, want %q", got, want)
	}
	// Reading the result for a log line must not make the next reader think
	// that every check had run.
	if got := strings.Join(checks.areas(), "|"); got != want {
		t.Fatalf("second read = %q, want %q", got, want)
	}
}

func TestIncompleteDashboardNeverLooksHealthy(t *testing.T) {
	s, err := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		areas  []string
		health bool
	}{
		{"incomplete", []string{checkBackupJobs, checkAgents}, false},
		{"complete", nil, true},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		s.render(w, r, "dashboard", pageData{
			Title: "Dashboard", Nav: "dashboard", User: "admin",
			Data: map[string]any{"HealthIncomplete": tc.areas},
		})
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatalf("%s: status %d: %s", tc.name, w.Code, body)
		}
		healthy := strings.Contains(body, `class="health ok"`)
		if healthy != tc.health {
			t.Errorf("%s: healthy = %v, want %v", tc.name, healthy, tc.health)
		}
		if !tc.health && strings.Contains(body, "Everything is OK") {
			t.Errorf("%s: dashboard still says everything is OK: %s", tc.name, body)
		}
	}
}
