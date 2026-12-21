// Package rpo evaluates whether a backup job has met its recovery point
// objective. The console and its REST view use the same calculation.
package rpo

import "time"

// State is a job's standing against its RPO.
type State struct {
	Hours    int
	LastGood *time.Time
	// Missed is true when the newest good backup is older than the RPO, or
	// when there is no good backup yet and the job itself is older than it.
	Missed bool
	// Age is how old the newest good backup is; zero without one.
	Age time.Duration
}

// Evaluate computes a job's RPO standing. hours <= 0 means no RPO is set,
// and a disabled job never misses it.
func Evaluate(hours int, enabled bool, createdAt time.Time, lastGood *time.Time, now time.Time) State {
	st := State{Hours: hours, LastGood: lastGood}
	if st.LastGood != nil {
		st.Age = now.Sub(*st.LastGood)
	}
	if st.Hours <= 0 || !enabled {
		return st
	}
	limit := time.Duration(st.Hours) * time.Hour
	if st.LastGood == nil {
		st.Missed = now.Sub(createdAt) > limit
	} else {
		st.Missed = st.Age > limit
	}
	return st
}
