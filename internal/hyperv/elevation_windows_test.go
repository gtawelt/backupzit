package hyperv

import (
	"testing"

	"golang.org/x/sys/windows"
)

// requireElevated skips a test that works on the restore's own folders: they
// are private to the account that made them, so opening them again (and the
// ACL checks that go with it) needs the rights of an administrator.
func requireElevated(t *testing.T) {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the restore's own folders need an elevated test: run as administrator")
	}
}
