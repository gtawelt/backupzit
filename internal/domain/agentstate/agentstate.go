// Package agentstate contains the presence rules for agents. The rules are
// shared by the console and its REST view; the agent itself does not use
// them.
package agentstate

import "time"

// DefaultMissingAfter is how long an always-on agent may be silent before
// it counts as missing.
const DefaultMissingAfter = 15 * time.Minute

// Online reports whether an agent polled within the last three minutes.
func Online(lastSeen *time.Time, now time.Time) bool {
	return lastSeen != nil && now.Sub(*lastSeen) < 3*time.Minute
}

// MissingThreshold returns how long an agent may be silent before it counts
// as missing; zero means never. missingAfter is the stored value in minutes:
// negative means never, zero means the default. Recovery agents never count.
func MissingThreshold(missingAfter int, recovery bool) time.Duration {
	switch {
	case missingAfter < 0 || recovery:
		return 0
	case missingAfter == 0:
		return DefaultMissingAfter
	}
	return time.Duration(missingAfter) * time.Minute
}

// AlwaysOn reports whether the agent uses the default threshold.
func AlwaysOn(missingAfter int, recovery bool) bool {
	return missingAfter == 0 && !recovery
}

// Missing reports whether an agent is missing at now.
func Missing(lastSeen *time.Time, missingAfter int, recovery bool, now time.Time) bool {
	d := MissingThreshold(missingAfter, recovery)
	if d == 0 {
		return false
	}
	return lastSeen == nil || now.Sub(*lastSeen) > d
}
