package uicheck

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestAccess(t *testing.T) {
	for _, c := range []struct {
		name, body string
		want       string // part of the only problem, none when empty
	}{
		{"field without label", `<input name="a">`, `field "a" has no label`},
		{"placeholder is no label", `<input name="a" placeholder="Name">`, `field "a" has no label`},
		{"empty label", `<label><select name="a"><option>x</option></select></label>`, `field "a" has no label`},
		{"label around", `<label>Name <input name="a"></label>`, ""},
		{"label for", `<label for="i">Name</label><textarea id="i" name="a"></textarea>`, ""},
		{"label for another field", `<label for="j">Name</label><input id="i" name="a">`, `field "a" has no label`},
		{"aria-label", `<input name="a" aria-label="Name">`, ""},
		{"aria-labelledby", `<b id="n">Name</b><input name="a" aria-labelledby="n">`, ""},
		{"aria-labelledby nothing", `<input name="a" aria-labelledby="n">`, `field "a" has no label`},
		{"hidden and submit", `<input type="hidden" name="a"><input type="submit" value="Go">`, ""},
		{"icon button", `<button><svg></svg></button>`, "a button has no name"},
		{"icon hidden from readers", `<button><span aria-hidden="true">x</span></button>`, "a button has no name"},
		{"named icon button", `<button aria-label="Close"><svg></svg></button>`, ""},
		{"icon link", `<a href="/x"><svg></svg></a>`, "a link has no name"},
		{"picture link", `<a href="/x"><img src="/p" alt="Home"></a>`, ""},
		{"table without header", `<table><tr><td>1</td></tr></table>`, "a table has no header cells"},
		{"table", `<table><tr><th>N</th></tr><tr><td>1</td></tr></table>`, ""},
		{"layout table", `<table role="presentation"><tr><td>1</td></tr></table>`, ""},
		{"level left out", `<h1>A</h1><h3>B</h3>`, `heading "B" is an h3 after level 1`},
		{"starts at h2", `<h2>A</h2>`, `heading "A" is an h2 after level 0`},
		{"levels", `<h1>A</h1><h2>B</h2><h3>C</h3><h2>D</h2>`, ""},
	} {
		doc, err := html.Parse(strings.NewReader(`<!DOCTYPE html><html><body>` + c.body + `</body></html>`))
		if err != nil {
			t.Fatal(err)
		}
		var r Result
		checkAccess(&r, "/p", doc)
		if c.want == "" && len(r.Problems) > 0 || c.want != "" && (len(r.Problems) != 1 || !strings.Contains(r.Problems[0], c.want)) {
			t.Errorf("%s: problems %q, want %q", c.name, r.Problems, c.want)
		}
	}
}
