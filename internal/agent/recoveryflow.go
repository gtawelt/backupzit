package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/sysbackup"
)

// RecoveryFlowOptions describes the temporary agent of the recovery
// environment: where to enroll and run. The command line discovers the
// settings, prompts and prints; the flow enrolls (with retries) and runs
// the agent. Enroll and Sleep are seams for tests.
type RecoveryFlowOptions struct {
	Server      string
	Token       string
	Fingerprint string
	Version     string

	Enroll func(ctx context.Context, serverURL, token, fingerprint, version string) (*Config, error)
	// Sleep waits between enroll attempts (default time.Sleep).
	Sleep func(time.Duration)
	// Failed, when set, hears each failed enroll attempt before the
	// retry; the command prints its (localized) line from it.
	Failed func(error)
	// Connected, when set, hears the successful enroll with the server
	// and this machine's host name; the command prints its line and the
	// local disks from it.
	Connected func(server, host string)
	// LogOut is where the agent log goes (default os.Stdout).
	LogOut io.Writer
	// OnDisksChanged hears the Linux disk inventory changes of the
	// running agent (the command prints them).
	OnDisksChanged func([]sysbackup.BlockDisk)
}

// RecoveryFlow enrolls the temporary recovery agent at opts.Server with
// the recovery token (retrying transient failures for up to 30 attempts,
// 5 seconds apart; a token or fingerprint refusal stops at once) and runs
// it until ctx ends. It returns the enroll error when the retries run
// out or the server refuses the token/fingerprint.
func RecoveryFlow(ctx context.Context, opts RecoveryFlowOptions) error {
	enroll := opts.Enroll
	if enroll == nil {
		enroll = EnrollRecovery
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	var cfg *Config
	var err error
	for attempt := 1; ; attempt++ {
		cfg, err = enroll(ctx, opts.Server, opts.Token, opts.Fingerprint, opts.Version)
		if err == nil {
			break
		}
		if opts.Failed != nil {
			opts.Failed(err)
		}
		if attempt >= 30 || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "fingerprint") {
			return err
		}
		sleep(5 * time.Second) // network may still be starting
	}
	if opts.Connected != nil {
		host, _ := os.Hostname()
		opts.Connected(opts.Server, host)
	}
	out := opts.LogOut
	if out == nil {
		out = os.Stdout
	}
	a := New(cfg, slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo})), opts.Version)
	a.OnDisksChanged = opts.OnDisksChanged
	a.VSS = false
	a.Recovery = true // the jobs' commands of the original machine do not run here
	a.InventoryInterval = time.Minute
	a.Run(ctx)
	return nil
}
