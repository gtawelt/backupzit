package server

import (
	"net/url"
	"testing"
)

func TestAgentSearchKeepsTagAndPaging(t *testing.T) {
	agents := []Agent{
		{ID: 1, Hostname: "pc1", DisplayName: "Office PC", OS: "windows", Version: "0.78.0", Tags: []string{"north"}, LocalIPs: []string{"10.0.0.21"}},
		{ID: 2, Hostname: "hv1", DisplayName: "Cluster host", OS: "linux", Version: "0.78.0", Tags: []string{"north", "hyperv"}},
	}
	q := parseAgentListQuery(url.Values{"q": {"10.0.0.21"}, "tag": {"north"}, "page": {"3"}})
	if got := filterAgents(agents, q); len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("IP/tag filter = %+v, want agent 1", got)
	}
	q.Q = ""
	if got := filterAgents(agents, q); len(got) != 2 {
		t.Fatalf("tag-only filter = %d agents, want 2", len(got))
	}
	u, err := url.Parse(q.URL(4))
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/agents" || u.Query().Get("tag") != "north" || u.Query().Get("page") != "4" {
		t.Errorf("paged URL lost the tag: %s", q.URL(4))
	}
	if !q.Filtered() || q.URL(1) != "/agents?tag=north" {
		t.Errorf("filter URL = %q", q.URL(1))
	}
}
