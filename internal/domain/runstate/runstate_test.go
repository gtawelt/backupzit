package runstate

import (
	"testing"
	"time"
)

func TestStatusTerminal(t *testing.T) {
	for _, s := range []Status{StatusSuccess, StatusWarning, StatusFailed, StatusCancelled} {
		if !s.Terminal() {
			t.Errorf("%q should be terminal", s)
		}
	}
	for _, s := range []Status{StatusQueued, StatusRunning, "", "new-status"} {
		if s.Terminal() {
			t.Errorf("%q should not be terminal", s)
		}
	}
}

func TestValidStatus(t *testing.T) {
	for _, s := range []string{StatusQueued, StatusRunning, StatusSuccess, StatusWarning, StatusFailed, StatusCancelled} {
		if !ValidStatus(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []string{"", "done", "SUCCESS"} {
		if ValidStatus(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}

func TestDuration(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	start := now.Add(-90 * time.Second)
	if got := Duration(nil, nil, now); got != 0 {
		t.Fatalf("not started: got %v", got)
	}
	if got := Duration(&start, nil, now); got != 90*time.Second {
		t.Fatalf("running: got %v", got)
	}
	finished := start.Add(42*time.Second + 600*time.Millisecond)
	if got := Duration(&start, &finished, now); got != 43*time.Second {
		t.Fatalf("finished with rounding: got %v", got)
	}
}
