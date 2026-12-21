package server

import (
	"net/url"
	"strconv"
	"strings"
)

const agentsPageSize = 100

// agentListQuery is the URL state of the agent table. Forms that select an
// agent keep using the unfiltered AllAgents list.
type agentListQuery struct {
	Q, Tag string
	Page   int
}

func parseAgentListQuery(v url.Values) agentListQuery {
	q := agentListQuery{Q: strings.TrimSpace(v.Get("q")), Tag: strings.TrimSpace(v.Get("tag")), Page: 1}
	if p, err := strconv.Atoi(v.Get("page")); err == nil && p > 1 {
		q.Page = p
	}
	return q
}

func (q agentListQuery) Filtered() bool { return q.Q != "" || q.Tag != "" }

func (q agentListQuery) URL(page int) string {
	v := url.Values{}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	if q.Tag != "" {
		v.Set("tag", q.Tag)
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if len(v) == 0 {
		return "/agents"
	}
	return "/agents?" + v.Encode()
}

func filterAgents(agents []Agent, q agentListQuery) []Agent {
	needle := strings.ToLower(q.Q)
	out := make([]Agent, 0, len(agents))
	for _, a := range agents {
		if q.Tag != "" && !a.HasTag(q.Tag) {
			continue
		}
		if needle != "" {
			fields := append([]string{a.Name(), a.Hostname, a.OSName(), a.Version, strings.Join(a.LocalIPs, " "), strings.Join(a.Tags, " ")}, a.RemoteAddr)
			if !strings.Contains(strings.ToLower(strings.Join(fields, "\n")), needle) {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}
