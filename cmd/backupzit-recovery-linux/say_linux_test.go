//go:build linux

package main

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/uilang"
)

// Every text of the start script prints in every language with the
// arguments the script passes, and nothing else is accepted.
func TestSay(t *testing.T) {
	old := lang
	t.Cleanup(func() { lang = old })
	for _, l := range uilang.Languages {
		lang = l
		for name, s := range sayTexts {
			args := make([]string, s.args)
			for i := range args {
				args[i] = "ARG" + string(rune('A'+i))
			}
			var b bytes.Buffer
			if err := say(&b, name, args); err != nil {
				t.Fatalf("%s %s: %v", l, name, err)
			}
			out := b.String()
			if strings.Contains(out, "%!") || !strings.HasSuffix(out, "\n") {
				t.Errorf("%s %s: %q", l, name, out)
			}
			for _, a := range args {
				if !strings.Contains(out, a) {
					t.Errorf("%s %s: %q lacks %s", l, name, out, a)
				}
			}
		}
	}
	lang = "de"
	var b bytes.Buffer
	if err := say(&b, "failed", []string{"2"}); err != nil || b.String() != "Die Offline-Wiederherstellung endete mit einem Fehler (Exit-Status 2), siehe oben.\n" {
		t.Errorf("de failed: %q %v", b.String(), err)
	}
	b.Reset()
	// The names on foreign disks cannot change what the screen says.
	if err := say(&b, "recovery-json", []string{"/dev/\x1b[2Ksda1"}); err != nil || b.String() != "recovery.json auf /dev/?[2Ksda1 gefunden\n" {
		t.Errorf("control characters: %q %v", b.String(), err)
	}
	if err := say(&b, "nonsense", nil); err == nil {
		t.Error("unknown text accepted")
	}
	if err := say(&b, "failed", nil); err == nil {
		t.Error("missing argument accepted")
	}
}

// The words the administrator types at the end of a run are the same in
// every language: the script compares them literally.
func TestSayKeepsTypedWords(t *testing.T) {
	old := lang
	t.Cleanup(func() { lang = old })
	words := map[string][]string{
		"ended":   {"'console'", "'network'", "'shell'", "'reboot'", "'poweroff'"},
		"journal": {"'shell'"},
		"shell":   {"'exit'"},
	}
	for _, l := range uilang.Languages {
		lang = l
		for name, want := range words {
			text := sayTexts[name].text()
			for _, w := range want {
				if !strings.Contains(text, w) {
					t.Errorf("%s %s: %q lacks %s", l, name, text, w)
				}
			}
		}
	}
}

// bz-recovery-start uses only texts that exist, with their number of
// arguments, and every text is used.
func TestSayMatchesStartScript(t *testing.T) {
	script, err := os.ReadFile("../../packaging/linux-recovery/bz-recovery-start")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	call := regexp.MustCompile(`(?m)\bsay ([a-z-]+)((?: "[^"]*")*)\s*(?:;|$)`)
	for _, m := range call.FindAllStringSubmatch(string(script), -1) {
		name, args := m[1], strings.Count(m[2], ` "`)
		s, ok := sayTexts[name]
		if !ok {
			t.Errorf("the script says %q, which has no text", name)
			continue
		}
		if args != s.args {
			t.Errorf("the script says %s with %d arguments, the text takes %d", name, args, s.args)
		}
		used[name] = true
	}
	for name := range sayTexts {
		if !used[name] {
			t.Errorf("text %q is not used by the script", name)
		}
	}
}
