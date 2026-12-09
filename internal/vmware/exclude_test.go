package vmware

import (
	"testing"

	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/vim25/types"
)

func TestIndependentDiskModes(t *testing.T) {
	unit0, unit1 := int32(0), int32(1)
	flat := &types.VirtualDisk{VirtualDevice: types.VirtualDevice{Key: 2000, ControllerKey: 1000, UnitNumber: &unit0}}
	flat.Backing = &types.VirtualDiskFlatVer2BackingInfo{
		VirtualDeviceFileBackingInfo: types.VirtualDeviceFileBackingInfo{FileName: "[ds] vm/a.vmdk"},
		DiskMode:                     string(types.VirtualDiskModeIndependent_persistent),
	}
	disks, _ := devices(object.VirtualDeviceList{flat})
	if len(disks) != 1 || !disks[0].Independent() {
		t.Fatalf("independent flat disk: %+v", disks)
	}
	sparse := &types.VirtualDisk{VirtualDevice: types.VirtualDevice{Key: 2001, ControllerKey: 1000, UnitNumber: &unit1}}
	sparse.Backing = &types.VirtualDiskSeSparseBackingInfo{
		VirtualDeviceFileBackingInfo: types.VirtualDeviceFileBackingInfo{FileName: "[ds] vm/b.vmdk"},
		DiskMode:                     string(types.VirtualDiskModePersistent),
	}
	disks, _ = devices(object.VirtualDeviceList{sparse})
	if len(disks) != 1 || disks[0].Independent() {
		t.Fatalf("persistent disk: %+v", disks)
	}
}

func TestDiskExcluded(t *testing.T) {
	d := Disk{File: "[ds] SQL01/SQL01-data.vmdk"}
	for _, p := range []string{"*-data.vmdk", "sql01/sql01-DATA.vmdk", "[ds] SQL01/SQL01-data.vmdk"} {
		if !diskExcluded(d, []string{p}) {
			t.Errorf("pattern %q did not match", p)
		}
	}
	if diskExcluded(d, []string{"other.vmdk", "*-os.vmdk"}) {
		t.Error("an unrelated pattern matched")
	}
}
