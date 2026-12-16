package report

import (
	"testing"
	"time"
)

// now is a Wednesday afternoon in the local zone, as ResolvePeriod
// has always converted its input with now.Local().
var now = time.Date(2026, 12, 16, 15, 4, 5, 0, time.Local)

func at(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// TestResolvePeriod pins every preset and the custom range exactly as
// the former server-internal ResolvePeriod computed them.
func TestResolvePeriod(t *testing.T) {
	for _, c := range []struct {
		key, from, to string
		wantKey       string
		wantFrom      time.Time
		wantTo        time.Time
		wantLabel     string
	}{
		{"today", "", "", "today", at(2026, 12, 16), at(2026, 12, 17), "2026-12-16"},
		{"", "", "", "yesterday", at(2026, 12, 15), at(2026, 12, 16), "2026-12-15"},
		{"yesterday", "", "", "yesterday", at(2026, 12, 15), at(2026, 12, 16), "2026-12-15"},
		{"last7", "", "", "last7", at(2026, 12, 10), at(2026, 12, 17), "2026-12-10 – 2026-12-16"},
		{"last30", "", "", "last30", at(2026, 11, 17), at(2026, 12, 17), "2026-11-17 – 2026-12-16"},
		{"last90", "", "", "last90", at(2026, 9, 18), at(2026, 12, 17), "2026-09-18 – 2026-12-16"},
		{"thisweek", "", "", "thisweek", at(2026, 12, 14), at(2026, 12, 17), "2026-12-14 – 2026-12-16"},
		{"lastweek", "", "", "lastweek", at(2026, 12, 7), at(2026, 12, 14), "2026-12-07 – 2026-12-13"},
		{"thismonth", "", "", "thismonth", at(2026, 12, 1), at(2026, 12, 17), "2026-12-01 – 2026-12-16"},
		{"lastmonth", "", "", "lastmonth", at(2026, 11, 1), at(2026, 12, 1), "2026-11-01 – 2026-11-30"},
		{"custom", "2026-12-10", "2026-12-12", "custom", at(2026, 12, 10), at(2026, 12, 13), "2026-12-10 – 2026-12-12"},
		// Reversed from/to are swapped, as before.
		{"custom", "2026-12-12", "2026-12-10", "custom", at(2026, 12, 10), at(2026, 12, 13), "2026-12-10 – 2026-12-12"},
		{"custom", "2026-12-10", "2026-12-10", "custom", at(2026, 12, 10), at(2026, 12, 11), "2026-12-10"},
	} {
		p, err := ResolvePeriod(c.key, c.from, c.to, now)
		if err != nil {
			t.Errorf("%q: unexpected error %v", c.key, err)
			continue
		}
		if p.Key != c.wantKey || !p.From.Equal(c.wantFrom) || !p.To.Equal(c.wantTo) || p.Label != c.wantLabel {
			t.Errorf("%q: got %+v, want key=%q from=%v to=%v label=%q", c.key, p, c.wantKey, c.wantFrom, c.wantTo, c.wantLabel)
		}
		if p.From.Location() != time.Local {
			t.Errorf("%q: From location %v, want Local", c.key, p.From.Location())
		}
	}
}

// TestResolvePeriodErrors pins the former error strings.
func TestResolvePeriodErrors(t *testing.T) {
	for _, c := range []struct{ key, from, to, wantErr string }{
		{"bogus", "", "", `unknown period "bogus"`},
		{"custom", "", "", "choose a start and end date"},
		{"custom", "2026-13-01", "2026-12-01", "choose a start and end date"},
		{"custom", "2026-12-01", "not-a-date", "choose a start and end date"},
		{"custom", "2020-01-01", "2026-01-01", "a report can cover at most three years"},
	} {
		_, err := ResolvePeriod(c.key, c.from, c.to, now)
		if err == nil || err.Error() != c.wantErr {
			t.Errorf("%q %q/%q: got err %v, want %q", c.key, c.from, c.to, err, c.wantErr)
		}
	}
}

// TestWeekStart pins Monday as the week start for every weekday.
func TestWeekStart(t *testing.T) {
	monday := at(2026, 12, 14)
	for d := 0; d < 7; d++ {
		in := monday.AddDate(0, 0, d).Add(13*time.Hour + 37*time.Minute)
		if got := WeekStart(in); !got.Equal(monday) {
			t.Errorf("WeekStart(+%d days): got %v, want %v", d, got, monday)
		}
	}
	// The Monday itself at midnight stays itself.
	if got := WeekStart(monday); !got.Equal(monday) {
		t.Errorf("WeekStart(monday): got %v, want %v", got, monday)
	}
}

// TestMidnight pins truncation to the start of the same local day.
func TestMidnight(t *testing.T) {
	in := time.Date(2026, 12, 16, 23, 59, 59, 123, time.Local)
	if got, want := Midnight(in), at(2026, 12, 16); !got.Equal(want) || got.Location() != time.Local {
		t.Errorf("Midnight: got %v, want %v (Local)", got, want)
	}
}

// TestPresets pins the preset list (keys and names, in order) exactly
// as the former server-internal periodPresets defined it.
func TestPresets(t *testing.T) {
	want := []Preset{
		{"today", "Today"}, {"yesterday", "Yesterday"}, {"last7", "Last 7 days"}, {"last30", "Last 30 days"},
		{"thisweek", "This week"}, {"lastweek", "Last week"}, {"thismonth", "This month"}, {"lastmonth", "Last month"},
		{"last90", "Last 90 days"}, {"custom", "Custom range"},
	}
	if len(Presets) != len(want) {
		t.Fatalf("Presets has %d entries, want %d: %+v", len(Presets), len(want), Presets)
	}
	for i, w := range want {
		if Presets[i] != w {
			t.Errorf("Presets[%d]: got %+v, want %+v", i, Presets[i], w)
		}
	}
}
