package server

import (
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func colorTokens(t *testing.T, css, start string) map[string]string {
	t.Helper()
	i := strings.Index(css, start)
	if i < 0 {
		t.Fatalf("style.css has no %q block", start)
	}
	block := css[i:]
	if j := strings.Index(block, "}"); j >= 0 {
		block = block[:j]
	}
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`--bz-([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})`).FindAllStringSubmatch(block, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func luminance(hex string) float64 {
	linear := func(s string) float64 {
		v, _ := strconv.ParseInt(s, 16, 64)
		c := float64(v) / 255
		if c <= .04045 {
			return c / 12.92
		}
		return math.Pow((c+.055)/1.055, 2.4)
	}
	return .2126*linear(hex[1:3]) + .7152*linear(hex[3:5]) + .0722*linear(hex[5:7])
}

func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + .05) / (lb + .05)
}

// The small muted labels and the status colours must stay readable in both
// themes. A screenshot test would only catch these after a browser run; this
// check protects the actual token pairs on every build.
func TestConsoleTextTokensMeetWCAGAA(t *testing.T) {
	cssBytes, err := os.ReadFile("static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(cssBytes)
	for name, tokens := range map[string]map[string]string{
		"light": colorTokens(t, css, ":root {"),
		"dark":  colorTokens(t, css, `:root[data-theme="dark"] {`),
	} {
		pairs := [][2]string{
			{"text", "bg"}, {"text", "panel"}, {"muted", "bg"}, {"muted", "panel"}, {"muted", "panel-2"},
			{"accent-text", "accent"}, {"side-muted", "side"}, {"side-text", "side"},
			{"ok", "ok-bg"}, {"warn", "warn-bg"}, {"bad", "bad-bg"}, {"info", "info-bg"},
			{"role-admin-fg", "role-admin-bg"},
		}
		for _, pair := range pairs {
			fg, bg := tokens[pair[0]], tokens[pair[1]]
			if fg == "" || bg == "" {
				t.Errorf("%s: missing token pair %s/%s", name, pair[0], pair[1])
				continue
			}
			if got := contrast(fg, bg); got < 4.5 {
				t.Errorf("%s: --bz-%s %s on --bz-%s %s has contrast %.2f, want at least 4.5", name, pair[0], fg, pair[1], bg, got)
			}
		}
		// System dark and the manual dark switch must carry the same values.
		if name == "dark" {
			media := colorTokens(t, css, `:root:not([data-theme="light"]) {`)
			for k, v := range tokens {
				if media[k] != v {
					t.Errorf("dark token --bz-%s differs: media %q, explicit %q", k, media[k], v)
				}
			}
		}
	}
}
