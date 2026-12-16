package retention

import (
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

func form(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestRetentionFromForm(t *testing.T) {
	for _, c := range []struct {
		values map[string]string
		want   repo.RetentionPolicy
	}{
		{map[string]string{}, repo.RetentionPolicy{}},
		{map[string]string{"keep_last": "3", "keep_daily": "7", "keep_weekly": "4", "keep_monthly": "12", "keep_yearly": "2"},
			repo.RetentionPolicy{KeepLast: 3, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12, KeepYearly: 2}},
		// Anything that is not a non-negative number is 0 (atoiDefault).
		{map[string]string{"keep_last": "-1", "keep_daily": "x", "keep_weekly": "", "keep_monthly": " 5"},
			repo.RetentionPolicy{}},
		{map[string]string{"keep_daily": "0"}, repo.RetentionPolicy{}},
	} {
		if got := RetentionFromForm(form(c.values)); got != c.want {
			t.Errorf("%v: got %+v, want %+v", c.values, got, c.want)
		}
	}
}

// TestShorterRetention carries the cases of the former server-internal test
// (i18n_internal_test.go) unchanged.
func TestShorterRetention(t *testing.T) {
	all := repo.RetentionPolicy{}
	p := repo.RetentionPolicy{KeepDaily: 7, KeepWeekly: 4}
	for _, c := range []struct {
		old, cur repo.RetentionPolicy
		want     bool
	}{
		{all, p, true},
		{p, all, false},
		{p, repo.RetentionPolicy{KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12}, false},
		{p, repo.RetentionPolicy{KeepDaily: 3, KeepWeekly: 4}, true},
		{p, repo.RetentionPolicy{KeepDaily: 14, KeepWeekly: 8}, false},
	} {
		if got := ShorterRetention(c.old, c.cur); got != c.want {
			t.Errorf("%v → %v: %v", c.old, c.cur, got)
		}
	}
}
