package server

import "testing"

func TestAttentionGroupsPreserveUrgencyAndItems(t *testing.T) {
	items := []Attention{
		{Severity: "failed", Title: "NAS full", Link: "/targets#usage"},
		{Severity: "failed", Title: "docs", Link: "/jobs/1"},
		{Severity: "warning", Title: "pc1", Link: "/agents/2#missing"},
		{Severity: "warning", Title: "docs", Link: "/jobs/2"},
		{Severity: "warning", Title: "Approvals", Link: "/approvals"},
		{Severity: "warning", Title: "admin", Link: "/account"},
	}
	groups := groupAttention(items)
	wantTitles := []string{"Storage", "Backup jobs", "Agents", "Security", "Administration"}
	if len(groups) != len(wantTitles) {
		t.Fatalf("groups = %+v, want %d", groups, len(wantTitles))
	}
	for i, want := range wantTitles {
		if groups[i].Title != want {
			t.Errorf("group %d = %q, want %q", i, groups[i].Title, want)
		}
	}
	if len(groups[1].Items) != 2 || groups[1].Items[0].Severity != "failed" || groups[1].Items[1].Severity != "warning" {
		t.Errorf("jobs group lost order: %+v", groups[1].Items)
	}
	total := 0
	for _, g := range groups {
		total += len(g.Items)
	}
	if total != len(items) {
		t.Fatalf("grouped %d items, want all %d", total, len(items))
	}
}
