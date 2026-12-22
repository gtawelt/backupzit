//go:build !windows

package uilang

import "testing"

// Outside Windows the recovery programs follow the POSIX locale when
// neither --lang nor BACKUPZIT_LANG says otherwise.
func TestSystemLocale(t *testing.T) {
	for _, c := range []struct{ all, msgs, lang, want string }{
		{"", "", "de_DE.UTF-8", "de"},
		{"", "fr_FR.UTF-8", "de_DE.UTF-8", "fr"},
		{"pt_PT.UTF-8", "fr_FR.UTF-8", "de_DE.UTF-8", "pt-PT"},
		{"", "", "pt_BR.UTF-8", "pt"},
		{"", "", "sr_RS@latin", "sr"},
		{"", "", "C.UTF-8", "en"},
		{"", "", "POSIX", "en"},
		{"", "", "", "en"},
	} {
		t.Setenv("LC_ALL", c.all)
		t.Setenv("LC_MESSAGES", c.msgs)
		t.Setenv("LANG", c.lang)
		if got := Detect(nil, "", System); got != c.want {
			t.Errorf("LC_ALL=%q LC_MESSAGES=%q LANG=%q: %q, want %q", c.all, c.msgs, c.lang, got, c.want)
		}
	}
}
