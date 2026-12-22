package main

import (
	"fmt"
	"io"
)

// backupWarnings prints the warnings of a saved backup and turns them into
// the command's error. The snapshot is stored, but something was left out
// (a file that could not be read, a VM that was not backed up), so a script
// must not read the run as clean: every backup command exits non-zero then,
// as the file backup does.
func backupWarnings(w io.Writer, what string, warnings []string) error {
	for _, e := range warnings {
		fmt.Fprintln(w, "  warning:", e)
	}
	if len(warnings) > 0 {
		return fmt.Errorf("%s finished with %d warnings", what, len(warnings))
	}
	return nil
}
