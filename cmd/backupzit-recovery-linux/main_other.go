//go:build !linux

// Command backupzit-recovery-linux is the offline system recovery frontend
// for the Linux recovery medium.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "backupzit-recovery-linux runs on Linux; use backupzit-recovery on Windows")
	os.Exit(1)
}
