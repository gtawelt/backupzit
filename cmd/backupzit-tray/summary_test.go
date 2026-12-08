package main

import (
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/localipc"
)

// A running service that is not enrolled is not reported as "not running".
func TestSummaryNotEnrolled(t *testing.T) {
	s := summarize(&localipc.Status{ServerURL: "https://backup:443", LastError: "certificate mismatch"}, nil, time.Now())
	if s.Headline != "This computer is not enrolled yet" || !strings.Contains(s.Detail, "certificate mismatch") {
		t.Fatalf("%+v", s)
	}
	if s := summarize(nil, nil, time.Now()); s.Headline != "Agent service is not running" {
		t.Fatalf("no service: %q", s.Headline)
	}
}

// The console's web address wins over the agent address; consoles before
// 0.61 send none, and only web addresses are opened (#62).
func TestConsoleAddress(t *testing.T) {
	for _, c := range []struct {
		st   *localipc.Status
		want string
	}{
		{nil, ""},
		{&localipc.Status{ServerURL: "https://bz:8443"}, "https://bz:8443"},
		{&localipc.Status{ServerURL: "https://bz:8443", ConsoleURL: "https://backup.example.com"}, "https://backup.example.com"},
		{&localipc.Status{ServerURL: "https://bz:8443", ConsoleURL: "file:///etc/passwd"}, "https://bz:8443"},
		{&localipc.Status{ServerURL: "javascript:alert(1)"}, ""},
	} {
		if got := consoleAddress(c.st); got != c.want {
			t.Errorf("%+v: %q, want %q", c.st, got, c.want)
		}
	}
}

// After the backup the tray shows freeing space with its count and the time
// left, not a backup at 100 % (Hyper-V run 28: hours of repacking).
func TestSummaryPrune(t *testing.T) {
	now := time.Date(2026, 12, 8, 14, 48, 0, 0, time.UTC)
	since := now.Add(-45 * time.Minute)
	cur := &localipc.Run{Kind: "vm-backup", Job: "Hyper-V", Started: now.Add(-2 * time.Hour), Done: 100, Total: 100,
		Stage: "prune-repack", StageDone: 1996, StageTotal: 9985, StageSince: &since}
	s := summarize(&localipc.Status{Enrolled: true, Connected: true, Current: cur}, nil, now)
	if s.State != "running" || s.Percent != 19 {
		t.Fatalf("%+v", s)
	}
	if want := "Freeing space: rewriting data packs 1996 of 9985 · about 3 h 0 min left"; s.Detail != want {
		t.Fatalf("detail %q, want %q", s.Detail, want)
	}
	cur.Stage, cur.StageDone, cur.StageTotal = "prune-read", 0, 0
	if s := summarize(&localipc.Status{Enrolled: true, Connected: true, Current: cur}, nil, now); s.Detail != "Freeing space: reading the backups" || s.Percent != -1 {
		t.Fatalf("%+v", s)
	}
}
