package agentstate

import (
	"testing"
	"time"
)

func TestOnline(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-3*time.Minute + time.Second)
	old := now.Add(-3 * time.Minute)
	if Online(nil, now) || !Online(&recent, now) || Online(&old, now) {
		t.Fatal("online threshold differs from the three-minute rule")
	}
}

func TestMissing(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	seen := func(d time.Duration) *time.Time {
		v := now.Add(-d)
		return &v
	}
	if !Missing(nil, 0, false, now) {
		t.Fatal("an agent that never polled should be missing")
	}
	if Missing(seen(14*time.Minute), 0, false, now) {
		t.Fatal("14 minutes should be within the default threshold")
	}
	if !Missing(seen(16*time.Minute), 0, false, now) {
		t.Fatal("16 minutes should exceed the default threshold")
	}
	if Missing(seen(24*time.Hour), 0, true, now) || Missing(seen(24*time.Hour), -1, false, now) {
		t.Fatal("recovery agents and never-missing agents should not be missing")
	}
	if !Missing(seen(2*time.Hour), 60, false, now) {
		t.Fatal("a one-hour threshold should be exceeded")
	}
	if Missing(seen(30*time.Minute), 60, false, now) {
		t.Fatal("thirty minutes should be within a one-hour threshold")
	}
	if !AlwaysOn(0, false) || AlwaysOn(60, false) || AlwaysOn(0, true) {
		t.Fatal("AlwaysOn does not match the default-threshold definition")
	}
}
