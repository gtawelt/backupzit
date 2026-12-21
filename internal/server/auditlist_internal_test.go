package server

import (
	"net/url"
	"testing"
	"time"
)

func TestAuditQueryKeepsFiltersAcrossPages(t *testing.T) {
	v := url.Values{"user": {"admin"}, "action": {"job.edit"}, "from": {"2026-12-01"}, "to": {"2026-12-21"}, "page": {"99999"}}
	q, f := parseAuditQuery(v, time.UTC)
	if q.Page != auditMaxPages {
		t.Errorf("page = %d, want clamped to %d", q.Page, auditMaxPages)
	}
	if !q.Filtered() || f.User != "admin" || f.Action != "job.edit" || f.Limit != auditPageSize+1 {
		t.Errorf("filter not carried: q=%+v f=%+v", q, f)
	}
	if got, want := f.Until, time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("Until = %v, want the whole To day through %v", got, want)
	}
	u, err := url.Parse(q.URL(2))
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/audit" || u.Query().Get("user") != "admin" || u.Query().Get("action") != "job.edit" ||
		u.Query().Get("from") != "2026-12-01" || u.Query().Get("to") != "2026-12-21" || u.Query().Get("page") != "2" {
		t.Errorf("page URL lost a filter: %s", q.URL(2))
	}
	if got := q.URL(1); got != "/audit?action=job.edit&from=2026-12-01&to=2026-12-21&user=admin" {
		t.Errorf("first-page URL = %q", got)
	}
}

func TestEmptyAuditQueryHasNoRestrictions(t *testing.T) {
	q, f := parseAuditQuery(url.Values{}, time.UTC)
	if q.Filtered() || f.Since != (time.Time{}) || f.Until != (time.Time{}) || f.Offset != 0 {
		t.Errorf("empty query narrowed the log: q=%+v f=%+v", q, f)
	}
	if got := q.URL(1); got != "/audit" {
		t.Errorf("unfiltered URL = %q, want /audit", got)
	}
}
