// Package retention holds the pure retention-policy logic extracted from
// internal/server: turning job-form values into a repo.RetentionPolicy and
// comparing two policies. It has no store and no HTTP dependency (the
// caller passes a form-value lookup) — the plan itself stays where it
// already exists exactly once: repo.RetentionPlan (internal/repo) and the
// agent's retention application (internal/agent). Attaching a policy to a
// run (holds, yearly-rule agent gate, instant-recovery snapshots) stays in
// internal/server, which keeps thin wrappers with the old names so
// existing callers keep working.
package retention

import (
	"strconv"

	"github.com/max-zit/backupzit/internal/repo"
)

// RetentionFromForm builds the policy from the job form's keep_* fields.
// form is the lookup for a field name (http.Request.FormValue in the
// server); anything that is not a non-negative number counts as 0.
func RetentionFromForm(form func(string) string) repo.RetentionPolicy {
	return repo.RetentionPolicy{
		KeepLast:    atoiDefault(form("keep_last")),
		KeepDaily:   atoiDefault(form("keep_daily")),
		KeepWeekly:  atoiDefault(form("keep_weekly")),
		KeepMonthly: atoiDefault(form("keep_monthly")),
		KeepYearly:  atoiDefault(form("keep_yearly")),
	}
}

// ShorterRetention reports whether policy cur may delete backups that old
// keeps.
func ShorterRetention(old, cur repo.RetentionPolicy) bool {
	switch {
	case cur.Empty():
		return false
	case old.Empty():
		return true
	}
	return cur.KeepLast < old.KeepLast || cur.KeepDaily < old.KeepDaily || cur.KeepWeekly < old.KeepWeekly || cur.KeepMonthly < old.KeepMonthly || cur.KeepYearly < old.KeepYearly
}

// atoiDefault parses a non-negative form number; anything else is 0
// (the same rule as the server's atoiDefault, kept so both agree).
func atoiDefault(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
