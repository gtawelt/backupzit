//go:build !windows

package uilang

import (
	"os"
	"strings"
)

// System is the language of the POSIX locale, as programs pick it:
// LC_ALL, then LC_MESSAGES, then LANG ("de_DE.UTF-8", "sr_RS@latin"). The
// encoding and modifier are cut off; "C" and "POSIX" name no language, so
// Detect falls back to English for them.
func System() string {
	for _, v := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if s := os.Getenv(v); s != "" {
			s, _, _ = strings.Cut(s, ".")
			s, _, _ = strings.Cut(s, "@")
			return s
		}
	}
	return ""
}
