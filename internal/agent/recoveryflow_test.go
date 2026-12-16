package agent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// enrollOK is a Config a fake Enroll returns.
func fakeCfg() *Config { return &Config{} }

// The recovery enroll retries transient failures (5s apart, announced via
// Failed) and succeeds when the server accepts.
func TestRecoveryFlowRetriesThenSucceeds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the agent run returns at once on a cancelled context
	calls := 0
	var sleeps []time.Duration
	var failed []error
	opts := RecoveryFlowOptions{
		Server: "https://srv", Token: "tok", Fingerprint: "fp", Version: "test",
		Enroll: func(context.Context, string, string, string, string) (*Config, error) {
			calls++
			if calls < 3 {
				return nil, errors.New("dial refused")
			}
			return fakeCfg(), nil
		},
		Sleep:  func(d time.Duration) { sleeps = append(sleeps, d) },
		Failed: func(err error) { failed = append(failed, err) },
		LogOut: io.Discard,
	}
	if err := RecoveryFlow(ctx, opts); err != nil {
		t.Fatalf("recovery flow: %v", err)
	}
	if calls != 3 {
		t.Fatalf("enroll calls = %d, want 3", calls)
	}
	if len(sleeps) != 2 || sleeps[0] != 5*time.Second || sleeps[1] != 5*time.Second {
		t.Fatalf("sleeps = %v, want two of 5s", sleeps)
	}
	if len(failed) != 2 {
		t.Fatalf("announced failures = %v, want 2", failed)
	}
}

// A token or fingerprint refusal stops the retry at once (the old texts
// the command matched on), without sleeping.
func TestRecoveryFlowStopsOnTokenRefusal(t *testing.T) {
	for _, msg := range []string{"the token is not valid", "fingerprint mismatch"} {
		calls := 0
		opts := RecoveryFlowOptions{
			Server: "https://srv", Token: "tok", Fingerprint: "fp", Version: "test",
			Enroll: func(context.Context, string, string, string, string) (*Config, error) {
				calls++
				return nil, errors.New(msg)
			},
			Sleep:  func(time.Duration) { t.Error("must not sleep after a token/fingerprint refusal") },
			LogOut: io.Discard,
		}
		err := RecoveryFlow(context.Background(), opts)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatalf("%q: err = %v", msg, err)
		}
		if calls != 1 {
			t.Fatalf("%q: enroll calls = %d, want 1", msg, calls)
		}
	}
}
