package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const root = "../.."

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// The generated parts match tokens.json.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	files, err := generate(root)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if read(t, name) != string(want) {
			t.Errorf("%s does not match tokens.json: run go run ./tools/tokens", name)
		}
	}
}

// One changed value reaches every interface.
func TestOneChangeReachesEveryInterface(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{tokensFile, cssFile, trayFile} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		s := read(t, name)
		if name == tokensFile {
			n := regexp.MustCompile(`("accent": \{ "\$value": \{ .*?"hex": ")#[0-9a-f]{6}`)
			if len(n.FindAllString(s, -1)) != 2 {
				t.Fatal("tokens.json has no accent in both themes")
			}
			s = n.ReplaceAllString(s, "${1}#123456")
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := generate(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct {
		s string
		n int
	}{
		cssFile:    {"--bz-accent: #123456;", 3},
		trayFile:   {"--bz-accent: #123456;", 2},
		goFile:     {"Color{0x12, 0x34, 0x56}", 2},
		tokensFile: {`"components": [0.0706, 0.2039, 0.3373], "hex": "#123456"`, 2},
	} {
		if n := bytes.Count(files[name], []byte(want.s)); n != want.n {
			t.Errorf("%s has %q %d times, want %d", name, want.s, n, want.n)
		}
	}
}

func TestParseErrors(t *testing.T) {
	const color = `{"$value": {"colorSpace": "srgb", "components": [0, 0, 0], "hex": "#000000"}}`
	for name, tc := range map[string]struct{ src, want string }{
		"missing in dark": {`{"light": {"color": {"$type": "color", "a": ` + color + `, "b": ` + color + `}}, "dark": {"color": {"$type": "color", "a": ` + color + `}}}`, "light has 2 tokens, dark 1"},
		"other name":      {`{"light": {"color": {"$type": "color", "a": ` + color + `}}, "dark": {"color": {"$type": "color", "b": ` + color + `}}}`, `light has "a" where dark has "b"`},
		"no type":         {`{"light": {"color": {"a": ` + color + `}}}`, `unknown type ""`},
		"unknown group":   {`{"lihgt": {}}`, `unknown group "lihgt"`},
		"not px":          {`{"size": {"r": {"$type": "dimension", "a": {"$value": {"value": 1, "unit": "rem"}}}}}`, "no size in px"},
	} {
		if _, err := parse([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	if _, err := fixComponents([]byte(`"components": [0, 0, 0], "hex": "#ABCDEF"`)); err == nil {
		t.Error("an upper-case hex value was accepted")
	}
}

func outsideBlock(t *testing.T, name string) string {
	t.Helper()
	s := read(t, name)
	i, j := strings.Index(s, beginMark), strings.Index(s, endMark)
	if i < 0 || j < i {
		t.Fatalf("%s has no generated block", name)
	}
	return regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(s[:i]+s[j:], "")
}

// New rules use the tokens. What was there before may stay, but there must
// never be more of it: lower the numbers when some goes away.
func TestNoNewValuesOutsideTheTokens(t *testing.T) {
	css := outsideBlock(t, cssFile)
	scale := map[string]bool{}
	for _, m := range regexp.MustCompile(`--bz-fs-[a-z0-9]+: ([0-9.]+px)`).FindAllStringSubmatch(read(t, cssFile), -1) {
		scale[m[1]] = true
	}
	if len(scale) == 0 {
		t.Fatal("no font sizes in the tokens")
	}
	off, sizes := 0, map[string]bool{}
	for _, m := range regexp.MustCompile(`font-size:\s*([0-9.]+px)`).FindAllStringSubmatch(css, -1) {
		if !scale[m[1]] {
			off++
			sizes[m[1]] = true
		}
	}
	hex := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
	for _, c := range []struct {
		what     string
		got, max int
	}{
		{"font sizes outside the scale", off, 31},
		{"different font sizes outside the scale", len(sizes), 13},
		{"hex colors in style.css", len(hex.FindAllString(css, -1)), 17},
		{"hex colors in the styles of ui.html", len(hex.FindAllString(strings.SplitN(outsideBlock(t, trayFile), "</style>", 2)[0], -1)), 0},
		{"color literals in the recovery program", strings.Count(read(t, "cmd/backupzit-recovery/theme_windows.go")+read(t, "cmd/backupzit-recovery/ui_windows.go"), "walk.RGB(0x"), 0},
	} {
		if c.got > c.max {
			t.Errorf("%d %s, at most %d: use a token (docs/DESIGN_SYSTEM.md)", c.got, c.what, c.max)
		}
	}
}
