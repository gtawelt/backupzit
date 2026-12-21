package server

import (
	"fmt"
	"testing"
	"time"
)

func TestRestorePointPagesReachTheOldestPoint(t *testing.T) {
	points := make([]restorePoint, 205)
	for i := range points {
		points[i].Run.ID = int64(205 - i)
		points[i].Target = fmt.Sprintf("target-%d", i%3)
	}
	start, end, current := restorePointPage(len(points), 3)
	if start != 200 || end != 205 || current != 3 {
		t.Fatalf("page 3 = [%d:%d] current %d, want [200:205] current 3", start, end, current)
	}
	if start, end, current = restorePointPage(len(points), 99); start != 200 || end != 205 || current != 3 {
		t.Fatalf("out-of-range page = [%d:%d] current %d, want clamped to 3", start, end, current)
	}
	if start, end, current = restorePointPage(0, 2); start != 0 || end != 0 || current != 1 {
		t.Fatalf("empty page = [%d:%d] current %d, want [0:0] current 1", start, end, current)
	}
}

func TestRestorePointFilterNarrowsWithoutLosingMatches(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC) }
	points := []restorePoint{
		{Run: Run{ID: 1, Hostname: "web", Status: "success", QueuedAt: at(1), SnapshotID: "aaaa"}, Target: "local"},
		{Run: Run{ID: 2, Hostname: "db", Status: "warning", QueuedAt: at(2), SnapshotID: "bbbb"}, Target: "offsite"},
		{Run: Run{ID: 3, Hostname: "web", Status: "success", QueuedAt: at(3), SnapshotID: "cccc"}, Target: "local"},
	}
	if got := filterRestorePoints(points, "OFFSITE", time.Time{}, time.Time{}); len(got) != 1 || got[0].Run.ID != 2 {
		t.Fatalf("target search = %+v, want run 2", got)
	}
	if got := filterRestorePoints(points, "", at(2), at(3)); len(got) != 1 || got[0].Run.ID != 2 {
		t.Fatalf("date range = %+v, want run 2", got)
	}
	if got := filterRestorePoints(points, "", time.Time{}, time.Time{}); len(got) != len(points) {
		t.Fatalf("unfiltered = %d points, want %d", len(got), len(points))
	}
}
