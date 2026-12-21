package server

import (
	"net/url"
	"strconv"
	"strings"
)

const jobsPageSize = 100

// jobsQuery is the URL state of the job list. The form still needs the
// complete job and agent lists (for its selectors), so this filter styles the
// table while leaving the form data untouched.
// shortcut: filtering and paging happen after ListJobs; move predicates into
// SQL when a large collection makes the complete job read noticeable.
type jobsQuery struct {
	Q, Kind, Status   string
	AgentID, TargetID int64
	Page              int
}

func parseJobsQuery(v url.Values) jobsQuery {
	var q jobsQuery
	q.Q = strings.TrimSpace(v.Get("q"))
	if k := v.Get("kind"); k != "" {
		for _, known := range []string{JobFiles, JobNAS, JobM365, JobImage, JobVM, JobSQL, JobSystem, JobCopy} {
			if k == known {
				q.Kind = k
				break
			}
		}
	}
	if s := v.Get("status"); s == "failed" || s == "disabled" {
		q.Status = s
	}
	if id, err := strconv.ParseInt(v.Get("agent"), 10, 64); err == nil && id > 0 {
		q.AgentID = id
	}
	if id, err := strconv.ParseInt(v.Get("target"), 10, 64); err == nil && id > 0 {
		q.TargetID = id
	}
	q.Page = 1
	if p, err := strconv.Atoi(v.Get("page")); err == nil && p > 1 {
		q.Page = p
	}
	return q
}

func (q jobsQuery) Filtered() bool {
	return q.Q != "" || q.Kind != "" || q.Status != "" || q.AgentID != 0 || q.TargetID != 0
}

func (q jobsQuery) URL(page int) string {
	v := url.Values{}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	if q.Kind != "" {
		v.Set("kind", q.Kind)
	}
	if q.Status != "" {
		v.Set("status", q.Status)
	}
	if q.AgentID != 0 {
		v.Set("agent", strconv.FormatInt(q.AgentID, 10))
	}
	if q.TargetID != 0 {
		v.Set("target", strconv.FormatInt(q.TargetID, 10))
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if len(v) == 0 {
		return "/jobs"
	}
	return "/jobs?" + v.Encode()
}

func filterJobs(jobs []Job, q jobsQuery) []Job {
	needle := strings.ToLower(q.Q)
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if q.Kind != "" && j.Kind != q.Kind {
			continue
		}
		if q.Status == "failed" && (j.LastStatus == nil || *j.LastStatus != "failed") {
			continue
		}
		if q.Status == "disabled" && j.Enabled {
			continue
		}
		if q.AgentID != 0 && j.AgentID != q.AgentID {
			continue
		}
		if q.TargetID != 0 && j.TargetID != q.TargetID {
			continue
		}
		if needle != "" {
			fields := append([]string{j.Name, j.Hostname, j.TargetName, j.Kind, j.Schedule}, j.Paths...)
			if !strings.Contains(strings.ToLower(strings.Join(fields, "\n")), needle) {
				continue
			}
		}
		out = append(out, j)
	}
	return out
}
