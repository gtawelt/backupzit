package server

import "strings"

// runDiagnosis returns a translated explanation for a few unambiguous error
// patterns. It is deliberately conservative: unknown errors keep only their
// original message on the run page. The original errors are never replaced.
func runDiagnosis(run Run) string {
	if len(run.Errors) == 0 {
		return ""
	}
	text := strings.ToLower(strings.Join(run.Errors, "\n"))
	has := func(parts ...string) bool {
		for _, p := range parts {
			if strings.Contains(text, p) {
				return true
			}
		}
		return false
	}
	switch {
	case has("no space left", "not enough space", "disk is full", "quota exceeded", "insufficient space", "0x80070070"):
		return "The backup storage or the source probably ran out of space. Free space there, then run the backup again; existing restore points are not changed."
	case has("permission denied", "access is denied", "access denied", "unauthorized", "unauthorised", "authentication failed", "invalid credentials"):
		return "Access was refused. Check the stored credentials and permissions for the source and storage, then run again."
	case has("connection refused", "connection reset", "i/o timeout", "context deadline exceeded", "no such host", "network is unreachable", "network path was not found", "connection timed out", "dial tcp", "tls handshake timeout", "connection closed"):
		return "The source or the storage could not be reached. Check that the agent and the storage are reachable and that the connection is stable, then run again."
	case has("no such file or directory", "cannot find the path specified", "cannot find the file specified"):
		return "A source path was not found. Check that it exists and is still included by the job, then run again."
	default:
		return ""
	}
}
