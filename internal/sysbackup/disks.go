package sysbackup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// BlockDisk is a disk of a Linux machine as the agent reports it, for the
// target pickers of a system restore.
type BlockDisk struct {
	Name   string `json:"name"` // sdb, nvme0n1
	Path   string `json:"path"` // /dev/sdb
	Size   uint64 `json:"size"`
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	// Bus is lsblk's transport: sata, nvme, usb, virtio, or "".
	Bus       string `json:"bus,omitempty"`
	Removable bool   `json:"removable,omitempty"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	// Table is the partition table ("gpt", "dos") or "".
	Table      string `json:"table,omitempty"`
	Partitions int    `json:"partitions,omitempty"`
	// FileSystems are the kinds of content found on the disk, its
	// partitions and volumes (ext4, swap, LVM2_member, ...), each once.
	FileSystems []string `json:"file_systems,omitempty"`
	// Mounts are the mount points on the disk (with "[SWAP]" for active
	// swap): a disk with any is in use and cannot be a restore target.
	Mounts []string `json:"mounts,omitempty"`
}

// InUse reports whether something on the disk is mounted.
func (d BlockDisk) InUse() bool { return len(d.Mounts) > 0 }

// Empty reports whether the disk has neither a partition table nor content.
func (d BlockDisk) Empty() bool { return d.Table == "" && d.Partitions == 0 && len(d.FileSystems) == 0 }

// lsblkInventory are the columns ListDisks reads.
var lsblkInventory = []string{"NAME", "PATH", "TYPE", "SIZE", "MODEL", "SERIAL", "TRAN", "RM", "RO", "FSTYPE", "PTTYPE", "MOUNTPOINTS"}

// lsblkBool is a flag column: newer lsblk writes true/false, older "0"/"1".
type lsblkBool bool

func (b *lsblkBool) UnmarshalJSON(v []byte) error {
	switch string(bytes.TrimSpace(v)) {
	case "true", `"1"`, "1":
		*b = true
	case "false", `"0"`, "0", "null", `""`:
		*b = false
	default:
		return fmt.Errorf("not a flag: %.20q", v)
	}
	return nil
}

// parseInventory turns lsblk -J output into the disks of the machine:
// whole disks only (no CD drives, loop devices or RAM disks).
func parseInventory(out []byte) ([]BlockDisk, error) {
	var tree struct {
		BlockDevices []json.RawMessage `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &tree); err != nil {
		return nil, fmt.Errorf("parse lsblk: %w", err)
	}
	disks := []BlockDisk{}
	for _, raw := range tree.BlockDevices {
		var dev lsblkDev
		if err := json.Unmarshal(raw, &dev); err != nil {
			return nil, fmt.Errorf("parse lsblk: %w", err)
		}
		var flags struct {
			Serial string    `json:"serial"`
			Tran   string    `json:"tran"`
			RM     lsblkBool `json:"rm"`
			RO     lsblkBool `json:"ro"`
		}
		if err := json.Unmarshal(raw, &flags); err != nil {
			return nil, fmt.Errorf("parse lsblk: %w", err)
		}
		if dev.Type != "disk" || dev.Size == 0 || strings.HasPrefix(dev.Name, "zram") || strings.HasPrefix(dev.Name, "ram") {
			continue
		}
		d := BlockDisk{Name: dev.Name, Path: dev.Path, Size: dev.Size, Model: strings.TrimSpace(dev.Model),
			Serial: strings.TrimSpace(flags.Serial), Bus: flags.Tran, Removable: bool(flags.RM), ReadOnly: bool(flags.RO), Table: dev.PTType}
		if d.Path == "" {
			d.Path = "/dev/" + d.Name
		}
		var walk func(lsblkDev)
		walk = func(x lsblkDev) {
			if x.FSType != "" && !slices.Contains(d.FileSystems, x.FSType) {
				d.FileSystems = append(d.FileSystems, x.FSType)
			}
			for _, m := range x.mounts() {
				if !slices.Contains(d.Mounts, m) {
					d.Mounts = append(d.Mounts, m)
				}
			}
			for _, c := range x.Children {
				walk(c)
			}
		}
		walk(dev)
		for _, c := range dev.Children {
			if c.Type == "part" {
				d.Partitions++
			}
		}
		disks = append(disks, d)
	}
	return disks, nil
}
