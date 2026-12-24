package uicheck

import (
	"strings"

	"golang.org/x/net/html"
)

// checkAccess checks what a screen reader needs and the tree can tell (WCAG
// 2.2: 1.3.1, 2.4.6, 4.1.2): every field has a label, every button and link
// a name, every table header cells, and no heading level is left out.
func checkAccess(r *Result, p string, doc *html.Node) {
	labels := map[string]bool{} // ids a label with text points to
	byID := map[string]*html.Node{}
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		if id, ok := attr(n, "id"); ok {
			byID[id] = n
		}
		if n.Data == "label" {
			if f, ok := attr(n, "for"); ok && strings.TrimSpace(name(n)) != "" {
				labels[f] = true
			}
		}
	})
	// given is the name an attribute gives n.
	given := func(n *html.Node) bool {
		for _, k := range []string{"aria-label", "title"} {
			if v, _ := attr(n, k); strings.TrimSpace(v) != "" {
				return true
			}
		}
		ref, _ := attr(n, "aria-labelledby")
		for _, id := range strings.Fields(ref) {
			if t := byID[id]; t != nil && strings.TrimSpace(name(t)) != "" {
				return true
			}
		}
		return false
	}
	level := 0
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		switch n.Data {
		case "input", "select", "textarea":
			typ, _ := attr(n, "type")
			switch typ {
			case "hidden", "submit", "button", "reset", "image":
				return
			}
			id, _ := attr(n, "id")
			if !labels[id] && !given(n) && !labelled(n) {
				field, _ := attr(n, "name")
				r.add("%s: field %q has no label", p, field)
			}
		case "button":
			if strings.TrimSpace(name(n)) == "" && !given(n) {
				r.add("%s: a button has no name: %.120s", p, open(n))
			}
		case "a":
			if _, ok := attr(n, "href"); ok && strings.TrimSpace(name(n)) == "" && !given(n) {
				r.add("%s: a link has no name: %.120s", p, open(n))
			}
		case "table":
			if role, _ := attr(n, "role"); role != "presentation" && !contains(n, "th") {
				r.add("%s: a table has no header cells: %.80q", p, strings.Join(strings.Fields(text(n)), " "))
			}
		case "h1", "h2", "h3", "h4", "h5", "h6":
			l := int(n.Data[1] - '0')
			if l > level+1 {
				r.add("%s: heading %q is an %s after level %d: a level is left out", p, strings.TrimSpace(text(n)), n.Data, level)
			}
			level = l
		}
	})
}

// labelled reports whether n is inside a label with text of its own.
func labelled(n *html.Node) bool {
	for q := n.Parent; q != nil; q = q.Parent {
		if q.Type == html.ElementNode && q.Data == "label" {
			return strings.TrimSpace(name(q)) != ""
		}
	}
	return false
}

// name is the text assistive technology reads for n: without the content of
// fields inside it and what is hidden from it, with the alternative texts
// of pictures.
func name(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if n.Type == html.ElementNode {
		if v, _ := attr(n, "aria-hidden"); v == "true" {
			return ""
		}
		switch n.Data {
		case "select", "textarea", "script", "style":
			return ""
		case "img":
			v, _ := attr(n, "alt")
			return v
		}
		if v, _ := attr(n, "aria-label"); v != "" {
			return v
		}
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(name(c) + " ")
	}
	return b.String()
}

func contains(n *html.Node, tag string) bool {
	found := false
	walk(n, func(c *html.Node) { found = found || c.Type == html.ElementNode && c.Data == tag })
	return found
}

// open is the start tag of n, to find it in the template.
func open(n *html.Node) string {
	return html.Token{Type: html.StartTagToken, Data: n.Data, Attr: n.Attr}.String()
}
