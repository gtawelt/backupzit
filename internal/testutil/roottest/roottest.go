// Package roottest is for tests that need root or a kernel feature a
// developer machine may lack (loop devices, the immutable attribute). They
// skip there, but the CI job that runs them as root sets
// BACKUPZIT_ROOT_TESTS=1, and then a missing precondition fails the test:
// that job cannot pass without having run them.
//
// It imports nothing of the module, so every package's tests can use it
// (internal/testutil imports internal/hardened, whose tests need this too).
package roottest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Required reports whether the tests run in the CI job that requires them
// (BACKUPZIT_ROOT_TESTS=1).
func Required() bool { return os.Getenv("BACKUPZIT_ROOT_TESTS") == "1" }

// SkipOrFail skips the test, or fails it when Required.
func SkipOrFail(t testing.TB, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf(format, args...)
	if Required() {
		t.Fatalf("%s (BACKUPZIT_ROOT_TESTS=1: this test must run here)", msg)
	}
	t.Skip(msg)
}

// NeedRoot skips (or fails, see SkipOrFail) unless the test runs as root.
func NeedRoot(t testing.TB) {
	t.Helper()
	if os.Geteuid() != 0 {
		SkipOrFail(t, "needs root")
	}
}

// NeedTools skips (or fails, see SkipOrFail) unless every program is found.
func NeedTools(t testing.TB, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			SkipOrFail(t, "%s missing", name)
		}
	}
}

// NeedLoopDevices skips (or fails) unless a loop device can be attached:
// root alone is not enough in some containers.
func NeedLoopDevices(t testing.TB) {
	t.Helper()
	img := filepath.Join(t.TempDir(), "probe.img")
	if err := os.WriteFile(img, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("losetup", "--find", "--show", img).Output() // #nosec G204 -- a file in the test's own temporary folder
	if err != nil {
		SkipOrFail(t, "no loop devices: %v", err)
	}
	_ = exec.Command("losetup", "-d", strings.TrimSpace(string(out))).Run() // #nosec G204 -- the device losetup just printed
}
