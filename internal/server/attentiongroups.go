package server

import "strings"

// AttentionGroup keeps the dashboard's attention list readable without
// hiding anything. The input is already severity-sorted, so the first group
// encountered is the one with the most urgent entry.
type AttentionGroup struct {
	Title string
	Items []Attention
}

func attentionArea(a Attention) string {
	switch {
	case strings.HasPrefix(a.Link, "/targets"):
		return "Storage"
	case strings.HasPrefix(a.Link, "/agents"), strings.HasPrefix(a.Link, "/job-groups"):
		return "Agents"
	case a.Link == "/approvals", a.Link == "/audit":
		return "Security"
	case a.Link == "/account":
		return "Administration"
	default:
		return "Backup jobs"
	}
}

func groupAttention(items []Attention) []AttentionGroup {
	byTitle := map[string]int{}
	var groups []AttentionGroup
	for _, a := range items {
		title := attentionArea(a)
		i, ok := byTitle[title]
		if !ok {
			i = len(groups)
			byTitle[title] = i
			groups = append(groups, AttentionGroup{Title: title})
		}
		groups[i].Items = append(groups[i].Items, a)
	}
	return groups
}
