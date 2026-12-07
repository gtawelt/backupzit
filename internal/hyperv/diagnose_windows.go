package hyperv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// checkpointDiagnosis says why Hyper-V may have refused a checkpoint: the
// VM's state and checkpoint setting, the checkpoints it already has, and
// the newest messages about it in the Hyper-V-VMMS-Admin event log, where
// Hyper-V explains an error such as 32775 ("invalid state") that its
// PowerShell error leaves out. "" when nothing could be read; it never
// fails the backup.
func checkpointDiagnosis(ctx context.Context, vm vmInfo) string {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	out, err := ps(dctx, `$vm = Get-VM -Id `+psq(vm.ID)+`
$ev = @(Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Hyper-V-VMMS-Admin'; Level = 2,3; StartTime = (Get-Date).AddHours(-1) } -MaxEvents 200 -ErrorAction SilentlyContinue |
  Where-Object { $_.Message -match [regex]::Escape($vm.Id.Guid) -or $_.Message -match [regex]::Escape($vm.Name) } | Select-Object -First 3 | ForEach-Object { "$($_.Id): $(($_.Message -split "`+"`r?`n"+`")[0])" })
[pscustomobject]@{ state = "$($vm.State)"; status = "$($vm.Status)"; type = "$($vm.CheckpointType)"; version = "$($vm.Version)";
 checkpoints = @(Get-VMSnapshot -VM $vm -ErrorAction SilentlyContinue | ForEach-Object { "$($_.Name) ($($_.SnapshotType), $($_.CreationTime.ToString('yyyy-MM-dd HH:mm')))" });
 events = $ev } | ConvertTo-Json -Compress`)
	if err != nil {
		return ""
	}
	var d struct {
		State, Status, Type, Version string
		Checkpoints, Events          []string
	}
	if json.Unmarshal(out, &d) != nil {
		return ""
	}
	parts := []string{fmt.Sprintf("VM state %s", d.State)}
	if d.Status != "" && !strings.EqualFold(d.Status, "Operating normally") && !strings.EqualFold(d.Status, "Normaler Betrieb") {
		parts = append(parts, "status "+d.Status)
	}
	if d.Type != "" {
		parts = append(parts, "checkpoint type "+d.Type)
	}
	if d.Version != "" {
		parts = append(parts, "configuration version "+d.Version)
	}
	if len(d.Checkpoints) > 0 {
		parts = append(parts, "existing checkpoints: "+strings.Join(d.Checkpoints, ", "))
	} else {
		parts = append(parts, "no existing checkpoints")
	}
	if len(d.Events) > 0 {
		parts = append(parts, "Hyper-V event log: "+strings.Join(d.Events, " | "))
	}
	return strings.Join(parts, "; ")
}
