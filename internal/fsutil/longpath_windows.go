//go:build windows

package fsutil

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// LongPath returns p with 8.3 short names (C:\PROGRA~3) replaced by the
// long names the folder listing shows (C:\ProgramData), so that checks by
// name, such as leaving the agent's configuration out of a backup (X2),
// see the real names. A path that does not exist, or cannot be resolved,
// is returned as it is.
func LongPath(p string) string {
	if !strings.Contains(p, "~") {
		return p // no short name in it
	}
	if q, ok := getLongPathName(p); ok {
		return q
	}
	return p
}

// LongPathAny is LongPath for a path that need not exist (a deleted source,
// a wildcard pattern): its longest existing prefix gets the long name and
// the rest is appended. The retention check compares it with the paths an
// older backup recorded, which carry their long names.
func LongPathAny(p string) string {
	if !strings.Contains(p, "~") {
		return p
	}
	if q, ok := getLongPathName(p); ok {
		return q
	}
	sep := string(filepath.Separator)
	head, tail := p, ""
	for {
		i := strings.LastIndex(head, sep)
		if i < 0 {
			return p
		}
		tail = sep + head[i+1:] + tail
		head = head[:i]
		if len(head) <= 3 { // "C:" or the like: nothing left to resolve
			return p
		}
		if q, ok := getLongPathName(head); ok {
			return q + tail
		}
	}
}

// getLongPathName asks Windows for the long form of one existing path.
func getLongPathName(p string) (string, bool) {
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", false
	}
	buf := make([]uint16, windows.MAX_PATH)
	for range 3 {
		n, err := windows.GetLongPathName(in, &buf[0], uint32(len(buf))) // #nosec G115 -- buf is at most a few times MAX_PATH long
		if err != nil || n == 0 {
			return "", false
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), true
		}
		buf = make([]uint16, n) // n counts the closing NUL here
	}
	return "", false
}
