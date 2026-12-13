package server

import (
	"context"
	"testing"

	"github.com/max-zit/backupzit/internal/api"
)

func TestFileMatcher(t *testing.T) {
	for _, c := range []struct {
		q, name string
		want    bool
	}{
		{"report", "Quarterly-Report.txt", true},
		{"REPORT", "quarterly-report.txt", true},
		{"*.docx", "Plan.DOCX", true},
		{"*.docx", "plan.docx.bak", false},
		{"report-??.xlsx", "report-07.xlsx", true},
		{"report-??.xlsx", "report-7.xlsx", false},
		{"ä", "Bär.txt", false}, // one character is refused below
	} {
		m, err := newFileMatcher(c.q)
		if c.q == "ä" {
			if err == nil {
				t.Error("one character accepted")
			}
			continue
		}
		if err != nil || m.match(c.name) != c.want {
			t.Errorf("%q on %q: %v %v", c.q, c.name, m.match(c.name), err)
		}
	}
	if _, err := newFileMatcher("a*[b-"); err == nil {
		t.Error("broken pattern accepted")
	}
}

func TestSearchCandidates(t *testing.T) {
	id := func(n int64) *int64 { return &n }
	mk := func(run, job, agent int64, status string) Run {
		return Run{ID: run, JobID: id(job), AgentID: agent, Kind: api.KindBackup, Status: status, SnapshotID: "s"}
	}
	runs := []Run{ // newest first
		mk(5, 1, 1, api.StatusFailed), mk(4, 1, 1, api.StatusSuccess), mk(3, 2, 2, api.StatusWarning), mk(2, 1, 1, api.StatusSuccess),
		{ID: 1, Kind: api.KindBackup, Status: api.StatusSuccess, SnapshotID: "s"}, // no job
	}
	ids := func(rs []Run) (out []int64) {
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return
	}
	s := &Server{}
	if got := ids(s.searchCandidates(context.Background(), runs, false, 0)); len(got) != 2 || got[0] != 4 || got[1] != 3 {
		t.Errorf("latest: %v", got)
	}
	if got := ids(s.searchCandidates(context.Background(), runs, true, 0)); len(got) != 3 || got[2] != 2 {
		t.Errorf("all: %v", got)
	}
	if got := ids(s.searchCandidates(context.Background(), runs, true, 2)); len(got) != 1 || got[0] != 3 {
		t.Errorf("one agent: %v", got)
	}
}
