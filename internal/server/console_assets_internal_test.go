package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A generated JavaScript text must have its translated data attribute in the
// page layout. Without this check a typo only shows up as an empty label.
func TestJavaScriptTextsHaveTranslationKeys(t *testing.T) {
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	layout, err := os.ReadFile("templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`msg\("([a-z0-9-]+)"\)`)
	for _, m := range re.FindAllStringSubmatch(string(js), -1) {
		if !strings.Contains(string(layout), `data-msg-`+m[1]+`="`) {
			t.Errorf("app.js uses msg(%q) without data-msg-%s in layout.html", m[1], m[1])
		}
	}
	for _, key := range []string{"part-efi", "part-msr", "part-basic", "part-recovery"} {
		if !strings.Contains(string(layout), `data-msg-`+key+`="`) {
			t.Errorf("layout.html lacks the partition label %q", key)
		}
	}
}

func TestConsoleHasKeyboardEntryAndMotionPreference(t *testing.T) {
	layout, err := os.ReadFile("templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="skip-link" href="#main"`,
		`<main id="main" tabindex="-1">`,
		`data-toggle="#side" aria-controls="side" aria-expanded="false"`,
		`aria-current="page"`,
	} {
		if !strings.Contains(string(layout), want) {
			t.Errorf("layout.html lacks %q", want)
		}
	}
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), `setAttribute("aria-expanded"`) {
		t.Error("app.js does not maintain the mobile menu's expanded state")
	}
	css, err := os.ReadFile("static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), "prefers-reduced-motion: reduce") {
		t.Error("style.css has no reduced-motion rule")
	}
	if !strings.Contains(string(css), "button, .btn, summary, .calday .ev { min-height: var(--bz-target); }") {
		t.Error("style.css has no smallest height of what can be clicked (WCAG 2.2, 2.5.8)")
	}
}

// No page reloads itself (W3C failure F41): what runs is marked inside a
// region that app.js brings up to date, with a link for browsers without
// scripts.
func TestRunningPagesUpdateInPlace(t *testing.T) {
	files, err := filepath.Glob("templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	marked := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		page := string(b)
		if strings.Contains(page, "http-equiv") {
			t.Errorf("%s reloads or forwards by itself", f)
		}
		if !strings.Contains(page, "data-autorefresh") {
			continue
		}
		marked++
		if !strings.Contains(page, "data-live=") || !strings.Contains(page, `{{template "livelink"}}`) {
			t.Errorf("%s marks something as running without a live region or without the link to refresh", f)
		}
	}
	if marked < 6 {
		t.Errorf("only %d templates mark what is running", marked)
	}
}
