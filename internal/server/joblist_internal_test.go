package server

import (
	"net/url"
	"testing"
)

func TestJobListFilterAndPageURL(t *testing.T) {
	failed := "failed"
	jobs := []Job{
		{ID: 1, Name: "Docs nightly", Hostname: "pc1", Kind: JobFiles, Enabled: true, TargetID: 7, LastStatus: &failed, Paths: []string{"/srv/data"}},
		{ID: 2, Name: "VMs", Hostname: "hv1", Kind: JobVM, Enabled: false, TargetID: 8, Paths: []string{"*"}},
	}
	v := url.Values{"q": {"PC1"}, "kind": {"files"}, "status": {"failed"}, "agent": {"3"}, "target": {"7"}, "page": {"2"}}
	// Only the text/kind/status/target match; the sample job has another agent.
	jobs[0].AgentID = 2
	q := parseJobsQuery(v)
	if len(filterJobs(jobs, q)) != 0 {
		t.Error("agent filter did not exclude the job")
	}
	q.AgentID = 0
	if got := filterJobs(jobs, q); len(got) != 1 || got[0].ID != 1 {
		t.Errorf("text/kind/status/target filter = %+v, want job 1", got)
	}
	if got := filterJobs(jobs, parseJobsQuery(url.Values{"status": {"disabled"}})); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("disabled filter = %+v, want job 2", got)
	}
	if got := filterJobs(jobs, parseJobsQuery(url.Values{"q": {"SRV/DATA"}})); len(got) != 1 || got[0].ID != 1 {
		t.Errorf("path search = %+v, want job 1", got)
	}
	if !q.Filtered() || q.Page != 2 {
		t.Errorf("query state lost: %+v", q)
	}
	u, err := url.Parse(q.URL(3))
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/jobs" || u.Query().Get("q") != "PC1" || u.Query().Get("kind") != "files" ||
		u.Query().Get("status") != "failed" || u.Query().Get("target") != "7" || u.Query().Get("page") != "3" {
		t.Errorf("paged URL lost filters: %s", q.URL(3))
	}
}

func TestUnknownJobFilterValuesAreIgnored(t *testing.T) {
	q := parseJobsQuery(url.Values{"kind": {"no-such-kind"}, "status": {"open"}, "agent": {"-1"}})
	if q.Filtered() || q.URL(1) != "/jobs" {
		t.Errorf("invalid values narrowed the list: %+v", q)
	}
}
