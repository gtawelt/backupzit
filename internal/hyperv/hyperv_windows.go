// Package hyperv backs up and restores Hyper-V virtual machines from the
// BackupZit agent on the Hyper-V host, without agents in the guests: a
// production checkpoint (VSS inside Windows guests, file system freeze in
// Linux guests with the Hyper-V daemons) makes the disks consistent, the
// disks are read through the Virtual Disk API, and restores create the VM
// again with the Hyper-V PowerShell module.
package hyperv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/max-zit/backupzit/internal/hypinv"
	"golang.org/x/sys/windows/svc/mgr"
)

// snapPrefix names the temporary checkpoints taken for a backup.
const snapPrefix = "backupzit_"

var guidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Available reports whether this machine is a Hyper-V host.
func Available() bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()
	s, err := m.OpenService("vmms")
	if err != nil {
		return false
	}
	_ = s.Close()
	return true
}

// VMIDFor derives the stable number BackupZit uses to select a Hyper-V VM
// (Hyper-V itself identifies VMs by GUID).
func VMIDFor(guid string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(guid)))
	return 1_000_000_000 + int(h.Sum32()%1_000_000_000)
}

// vmInfo is what PowerShell reports about a VM.
type vmInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	State      string `json:"state"`
	Generation int    `json:"generation"`
	Version    string `json:"version"`
	CPU        int    `json:"cpu"`
	Memory     uint64 `json:"memory"`
	Dynamic    bool   `json:"dynamic"`
	MemMin     uint64 `json:"memmin"`
	MemMax     uint64 `json:"memmax"`
	SecureBoot string `json:"secureboot"`
	Template   string `json:"template"`
	TPM        bool   `json:"tpm"`
	// GuestState (blob ID) and KeyProtector (base64) hold the vTPM: the VM's
	// guest state file and the key protector that unlocks it on hosts with
	// the same guardian. Set by backups of Generation 2 VMs with a TPM.
	GuestState   string `json:"gueststate,omitempty"`
	KeyProtector string `json:"keyprotector,omitempty"`
	// VMConfig (blob ID) holds the VM's configuration file (VMCX), read
	// before the backup's checkpoint is created: bringing a deleted VM back
	// by Import-VM is the only way Hyper-V keeps its vTPM (#100). Empty in
	// backups of older agents; such a restore creates the VM anew.
	VMConfig string `json:"vmconfig,omitempty"`
	// RuntimeState (blob ID) holds the runtime state file (VMRS) of the
	// backup's checkpoint: the configuration names a runtime state file, and
	// Import-VM refuses one that is missing or empty. The checkpoint's own
	// is small; a VM comes back turned off, so what is in it does not
	// matter. Empty when there was no checkpoint (or its state is too big to
	// save): such a restore creates the VM anew.
	RuntimeState string   `json:"runtimestate,omitempty"`
	Notes        string   `json:"notes"`
	NICs         []vmNIC  `json:"nics"`
	Disks        []vmDisk `json:"disks"`
	DiskSize     uint64   `json:"disksize"`
	Checkpoint   string   `json:"checkpointtype"`
	Clustered    bool     `json:"clustered"`
	// Replication is the VM's Hyper-V Replica mode (None, Primary, Replica,
	// ExtendedReplica, TestReplica).
	Replication string `json:"replication,omitempty"`
	// Path is the VM's folder, where Hyper-V keeps its configuration
	// (recorded since 0.64): a restore puts each disk into the same folder
	// below it as before (#97). Empty for a VM in the host's default folder
	// (Get-VMHost VirtualMachinePath), which is no folder of its own: below
	// it the disks of every VM share "Virtual Hard Disks", and a restore
	// gave such a disk that structure twice (lab test of 0.64).
	Path string `json:"path,omitempty"`
	// SnapshotPath and PagingPath are the VM's folders for checkpoints and
	// its smart paging file (recorded since 0.65, like Path only when they
	// are not the host's default folder): a VM recreated after it was
	// deleted gets them there again (#97).
	SnapshotPath string `json:"snapshotpath,omitempty"`
	PagingPath   string `json:"smartpagingpath,omitempty"`
}

type vmNIC struct {
	Switch     string `json:"switch"`
	MAC        string `json:"mac"`
	DynamicMAC bool   `json:"dynamicmac"`
	VLAN       int    `json:"vlan"`
}

type vmDisk struct {
	Type     string `json:"type"` // IDE | SCSI
	Number   int    `json:"num"`
	Location int    `json:"loc"`
	Path     string `json:"path"`
	Size     uint64 `json:"size"`
}

func (d vmDisk) key() string {
	return fmt.Sprintf("%s%d:%d", strings.ToLower(d.Type), d.Number, d.Location)
}

// psVMInfo is the PowerShell that describes VM $vm. Each answer is asked once:
// the host's default folder (it was read three times), the firmware and the
// size of each disk (read twice) cost about 0.1 s each, per VM and per call.
const psVMInfo = `$fw = if ($vm.Generation -eq 2) { Get-VMFirmware -VM $vm }
$vmFolder = try { "$((Get-VMHost -ComputerName $vm.ComputerName).VirtualMachinePath)".TrimEnd([char]92) } catch { $null }
$vmDisks = @(Get-VMHardDiskDrive -VM $vm | ForEach-Object { [pscustomobject]@{ type="$($_.ControllerType)"; num=$_.ControllerNumber; loc=$_.ControllerLocation; path=$_.Path; size=$(try { (Get-VHD -Path $_.Path).Size } catch { 0 }) } })
[pscustomobject]@{
 id=$vm.Id.Guid; name=$vm.Name; state="$($vm.State)"; generation=$vm.Generation; version="$($vm.Version)";
 cpu=$vm.ProcessorCount; memory=$vm.MemoryStartup; dynamic=$vm.DynamicMemoryEnabled; memmin=$vm.MemoryMinimum; memmax=$vm.MemoryMaximum;
 secureboot=$(if ($fw) { "$($fw.SecureBoot)" } else { "" });
 template=$(if ($fw) { "$($fw.SecureBootTemplate)" } else { "" });
 tpm=$(try { [bool](Get-VMSecurity -VM $vm).TpmEnabled } catch { $false });
 notes="$($vm.Notes)"; checkpointtype="$($vm.CheckpointType)"; clustered=[bool]$vm.IsClustered; replication="$($vm.ReplicationMode)"; path=$(if ($null -ne $vmFolder -and "$($vm.Path)".TrimEnd([char]92) -ieq $vmFolder) { "" } else { "$($vm.Path)" }); snapshotpath=$(if ($null -ne $vmFolder -and "$($vm.SnapshotFileLocation)".TrimEnd([char]92) -ieq $vmFolder) { "" } else { "$($vm.SnapshotFileLocation)" }); smartpagingpath=$(if ($null -ne $vmFolder -and "$($vm.SmartPagingFilePath)".TrimEnd([char]92) -ieq $vmFolder) { "" } else { "$($vm.SmartPagingFilePath)" });
 nics=@(Get-VMNetworkAdapter -VM $vm | ForEach-Object { [pscustomobject]@{ switch="$($_.SwitchName)"; mac=$_.MacAddress; dynamicmac=$_.DynamicMacAddressEnabled; vlan=[int](Get-VMNetworkAdapterVlan -VMNetworkAdapter $_).AccessVlanId } });
 disks=$vmDisks;
 disksize=[uint64](($vmDisks | Measure-Object -Property size -Sum).Sum)
}`

func listVMs(ctx context.Context) ([]vmInfo, error) {
	out, err := ps(ctx, `@(Get-VM | ForEach-Object { $vm = $_; `+psVMInfo+` }) | ConvertTo-Json -Depth 5 -Compress`)
	if err != nil {
		return nil, err
	}
	return decodeVMs(out)
}

// listVMsLight lists the VM IDs of the host and whether each is clustered:
// all a backup needs to choose its VMs. The full description of every VM
// (listVMs) costs about 0.7 s per VM on a host with a few VMs.
func listVMsLight(ctx context.Context) ([]hostVMID, error) {
	out, err := ps(ctx, `@(Get-VM | ForEach-Object { [pscustomobject]@{ id=$_.Id.Guid; clustered=[bool]$_.IsClustered } }) | ConvertTo-Json -Compress`)
	if err != nil {
		return nil, err
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return nil, nil
	}
	if strings.HasPrefix(s, "{") {
		s = "[" + s + "]"
	}
	var vms []hostVMID
	if err := json.Unmarshal([]byte(s), &vms); err != nil {
		return nil, fmt.Errorf("parse VM list: %w", err)
	}
	return vms, nil
}

type hostVMID struct {
	ID        string `json:"id"`
	Clustered bool   `json:"clustered"`
}

// getVMs describes the given VMs in one PowerShell call. A VM that is gone
// meanwhile fails the call; the caller then lists everything.
func getVMs(ctx context.Context, ids []string) ([]vmInfo, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(ids))
	for i, id := range ids {
		if !guidRe.MatchString(id) {
			return nil, fmt.Errorf("invalid VM id %q", id)
		}
		quoted[i] = psq(id)
	}
	out, err := ps(ctx, `@(@(`+strings.Join(quoted, ",")+`) | ForEach-Object { $vm = Get-VM -Id $_; `+psVMInfo+` }) | ConvertTo-Json -Depth 5 -Compress`)
	if err != nil {
		return nil, err
	}
	return decodeVMs(out)
}

func getVM(ctx context.Context, id string) (*vmInfo, error) {
	if !guidRe.MatchString(id) {
		return nil, fmt.Errorf("invalid VM id %q", id)
	}
	out, err := ps(ctx, `$vm = Get-VM -Id `+psq(id)+`; @(`+psVMInfo+`) | ConvertTo-Json -Depth 5 -Compress`)
	if err != nil {
		return nil, err
	}
	vms, err := decodeVMs(out)
	if err != nil || len(vms) != 1 {
		return nil, fmt.Errorf("VM %s not found", id)
	}
	return &vms[0], nil
}

// decodeVMs accepts a JSON array or a single object (PowerShell 5 unwraps
// one-element arrays).
func decodeVMs(out []byte) ([]vmInfo, error) {
	s := strings.TrimSpace(string(out))
	if s == "" {
		return nil, nil
	}
	if strings.HasPrefix(s, "{") {
		s = "[" + s + "]"
	}
	var vms []vmInfo
	if err := json.Unmarshal([]byte(s), &vms); err != nil {
		return nil, fmt.Errorf("parse VM list: %w", err)
	}
	return vms, nil
}

// GetInventory lists the VMs of this host in the shape the console uses
// for hypervisors.
// hostEnvScript answers the independent host queries of the inventory in
// ONE PowerShell call: each would cost its own process start of half a
// second to two seconds otherwise, and the inventory runs after every poll
// that asks for it. Every section catches its own error, so one broken
// query does not take the others with it; a section that answers nothing
// reads as empty, exactly as the separate calls did on error.
// ONE PowerShell call: each would cost its own process start of half a
// second to two seconds otherwise, and the inventory runs after every poll
// that asks for it. Every section catches its own error, so one broken
// query does not take the others with it; a section that answers nothing
// reads as empty, exactly as the separate calls did on error.
const hostEnvScript = `
Write-Output '###version'
try { "Hyper-V on $((Get-CimInstance Win32_OperatingSystem).Caption)" } catch { }
Write-Output '###cluster'
try { if (Get-Command Get-Cluster -ErrorAction SilentlyContinue) { (Get-Cluster -ErrorAction Stop).Name } } catch { }
Write-Output '###hostpath'
try { (Get-VMHost).VirtualHardDiskPath } catch { }
Write-Output '###csv'
try { if (Get-Command Get-ClusterSharedVolume -ErrorAction SilentlyContinue) { Get-ClusterSharedVolume -ErrorAction Stop | ForEach-Object { $_.SharedVolumeInfo.FriendlyVolumeName } } } catch { }
Write-Output '###end'
`

// hostEnv parses hostEnvScript's output into the three answers.
func hostEnv(ctx context.Context) (version, cluster string, folders []string) {
	out, err := ps(ctx, hostEnvScript)
	if err != nil {
		return "", "", nil
	}
	section := ""
	sec := map[string][]string{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		switch strings.TrimSpace(line) {
		case "###version", "###cluster", "###hostpath", "###csv":
			section = strings.TrimPrefix(strings.TrimSpace(line), "###")
			continue
		case "###end":
			section = ""
			continue
		}
		if section == "" {
			continue
		}
		if line == "" && (section == "hostpath" || section == "csv") {
			continue // a section's empty lines are not paths
		}
		sec[section] = append(sec[section], line)
	}
	version = strings.TrimSpace(strings.Join(sec["version"], "\n"))
	cluster = strings.TrimSpace(strings.Join(sec["cluster"], "\n"))
	folders = append(folders, sec["hostpath"]...)
	folders = append(folders, sec["csv"]...)
	return version, cluster, folders
}

func GetInventory(ctx context.Context) (*hypinv.Inventory, error) {
	vms, err := listVMs(ctx)
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	inv := &hypinv.Inventory{Platform: "hyperv", Node: host, Guests: []hypinv.Guest{}}
	version, _, folders := hostEnv(ctx)
	inv.Version = version
	cluster, err := clusterName(ctx)
	if err != nil {
		return nil, err
	}
	inv.ClusterName = cluster
	if inv.ClusterName != "" {
		inv.ClusterNodes = clusterNodes(ctx)
	}
	for _, vm := range vms {
		status := "stopped"
		switch vm.State {
		case "Running":
			status = "running"
		case "Paused", "Saved":
			status = strings.ToLower(vm.State)
		}
		inv.Guests = append(inv.Guests, hypinv.Guest{VMID: VMIDFor(vm.ID), ID: vm.ID, Name: vm.Name, Type: "vm", Node: host,
			Status: status, MaxDisk: vm.DiskSize, MaxMem: vm.Memory, Clustered: vm.Clustered})
	}
	sort.Slice(inv.Guests, func(i, j int) bool { return strings.ToLower(inv.Guests[i].Name) < strings.ToLower(inv.Guests[j].Name) })
	inv.Storage = storageFolders(vms, folders)
	return inv, nil
}

// storageFolders are the folders offered for restored disks: the host's
// default virtual hard disk folder, the Cluster Shared Volumes and the
// folders of existing VM disks.
func storageFolders(vms []vmInfo, fromHost []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimRight(strings.TrimSpace(p), `\`)
		if p != "" && !seen[strings.ToLower(p)] {
			seen[strings.ToLower(p)] = true
			out = append(out, p)
		}
	}
	for _, p := range fromHost {
		add(p)
	}
	for _, vm := range vms {
		for _, d := range vm.Disks {
			add(filepath.Dir(d.Path))
		}
	}
	return out
}

var errNoDisks = errors.New("the VM has no virtual hard disks")

// clusterName is the failover cluster this host is a node of, or "" when it
// is none. A node is a host whose cluster service is not disabled; on a
// node a failed query (the cluster service not up yet after a reboot, a
// timeout) is an error, not "no cluster": the inventory is then not sent,
// and the console keeps the last one instead of dropping the host from its
// cluster and deleting the cluster job's member (0.70 review L5).
func clusterName(ctx context.Context) (string, error) {
	v, err := ps(ctx, `$s = Get-Service ClusSvc -ErrorAction SilentlyContinue; if (-not $s -or "$($s.StartType)" -eq 'Disabled') { "" } else { (Get-Cluster -ErrorAction Stop).Name }`)
	if err != nil {
		return "", fmt.Errorf("failover cluster: %w", err)
	}
	return strings.TrimSpace(string(v)), nil
}

// clusterNodes lists the node names of the failover cluster (none when the
// query fails: the console then waits for a user's OK for new nodes).
func clusterNodes(ctx context.Context) []string {
	v, err := ps(ctx, `Get-ClusterNode -ErrorAction Stop | ForEach-Object { $_.Name }`)
	if err != nil {
		return nil
	}
	var out []string
	for _, n := range strings.Split(string(v), "\n") {
		if n = strings.TrimSpace(n); n != "" && len(out) < 64 {
			out = append(out, n)
		}
	}
	return out
}
