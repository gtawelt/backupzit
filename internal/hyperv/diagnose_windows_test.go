package hyperv

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// When Hyper-V refuses every checkpoint (error 32775, "could not create a
// checkpoint"), the error says what Hyper-V itself reports about the VM:
// its state and checkpoint type, the checkpoints it has and the event log.
func TestCheckpointRefusedDiagnosis(t *testing.T) {
	vm := vmInfo{ID: "5a86f77b-3849-4ca5-b1d6-292ce1c9d647", Name: "TS1", State: "Running"}
	original := ps
	defer func() { ps = original }()
	diag := []byte(`{"state":"Running","status":"Operating normally","type":"Production","version":"9.0","checkpoints":["backupzit_1f2e (Recovery, 2026-12-07 14:44)"],"events":["18012: Checkpoint operation for 'TS1' failed."]}`)
	ps = func(_ context.Context, script string) ([]byte, error) {
		switch {
		case strings.Contains(script, "Get-WinEvent"):
			return diag, nil
		case strings.Contains(script, "Checkpoint-VM"):
			return nil, errors.New(`exit status 1: Checkpoint-VM : Von "TS1" konnte kein Prüfpunkt erstellt werden.`)
		}
		return nil, errors.New("exit status 1: recovery checkpoint: error 32775")
	}
	ctx := context.Background()
	_, _, _, warns, err := createCheckpoint(ctx, ctx, vm, "backupzit_x", nil, false, false)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"konnte kein Prüfpunkt", "checkpoint type Production", "existing checkpoints: backupzit_1f2e (Recovery, 2026-12-07 14:44)", "Hyper-V event log: 18012", "configuration version 9.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "status Operating normally") {
		t.Errorf("a normal status is noise: %v", err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "32775") {
		t.Errorf("warnings %v", warns)
	}

	// Without an answer the error stays as it was.
	diag = []byte("not json")
	if _, _, _, _, err := createCheckpoint(ctx, ctx, vm, "backupzit_x", nil, false, false); err == nil || strings.Contains(err.Error(), "(") && strings.Contains(err.Error(), "VM state") {
		t.Errorf("unreadable diagnosis: %v", err)
	}
}
