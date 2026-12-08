package sysbackup

import (
	"reflect"
	"strings"
	"testing"
)

// util-linux 2.39 (Debian 13): flags as booleans, MOUNTPOINTS lists.
const inventoryNew = `{"blockdevices":[
 {"name":"zram0","path":"/dev/zram0","type":"disk","size":1073741824,"model":null,"serial":null,"tran":null,"rm":false,"ro":false,"fstype":"swap","pttype":null,"mountpoints":["[SWAP]"]},
 {"name":"sda","path":"/dev/sda","type":"disk","size":68719476736,"model":"Virtual Disk    ","serial":"6002248000000001","tran":"sas","rm":false,"ro":false,"fstype":null,"pttype":"gpt","mountpoints":[null],
  "children":[
   {"name":"sda1","path":"/dev/sda1","type":"part","size":536870912,"fstype":"vfat","pttype":"gpt","mountpoints":["/boot/efi"]},
   {"name":"sda2","path":"/dev/sda2","type":"part","size":68181540864,"fstype":"LVM2_member","pttype":"gpt","mountpoints":[null],
    "children":[{"name":"vg-root","path":"/dev/mapper/vg-root","type":"lvm","size":60000000000,"fstype":"ext4","mountpoints":["/","/var/snap"]},
                {"name":"vg-swap","path":"/dev/mapper/vg-swap","type":"lvm","size":2000000000,"fstype":"swap","mountpoints":["[SWAP]"]}]}]},
 {"name":"sdb","path":"/dev/sdb","type":"disk","size":34359738368,"model":"Virtual Disk","serial":"6002248000000002","tran":"sas","rm":false,"ro":false,"fstype":null,"pttype":null,"mountpoints":[null]},
 {"name":"sdc","path":"/dev/sdc","type":"disk","size":12884901888,"model":"Virtual Disk","serial":null,"tran":"sas","rm":false,"ro":false,"fstype":"ext4","pttype":null,"mountpoints":[null]},
 {"name":"sdd","path":"/dev/sdd","type":"disk","size":8004304896,"model":"Stick","serial":"0815","tran":"usb","rm":true,"ro":false,"fstype":"iso9660","pttype":"dos","mountpoints":["/run/live/medium"],
  "children":[{"name":"sdd1","path":"/dev/sdd1","type":"part","size":800000000,"fstype":"iso9660","mountpoints":[null]}]},
 {"name":"sr0","path":"/dev/sr0","type":"rom","size":1073741312,"model":"DVD","serial":null,"tran":"ata","rm":true,"ro":false,"fstype":"iso9660","pttype":null,"mountpoints":[null]},
 {"name":"loop0","path":"/dev/loop0","type":"loop","size":700000000,"fstype":"squashfs","mountpoints":["/run/live/rootfs/filesystem.squashfs"]}
]}`

// util-linux 2.34 (Ubuntu 20.04): flags as "0"/"1", one MOUNTPOINT, no PATH.
const inventoryOld = `{"blockdevices":[
 {"name":"vda","type":"disk","size":"21474836480","model":null,"serial":null,"tran":null,"rm":"0","ro":"0","fstype":null,"pttype":"dos","mountpoint":null,
  "children":[{"name":"vda1","type":"part","size":"21473787904","fstype":"ext4","pttype":"dos","mountpoint":"/"}]},
 {"name":"vdb","type":"disk","size":"10737418240","model":null,"serial":null,"tran":null,"rm":"0","ro":"1","fstype":null,"pttype":null,"mountpoint":null}
]}`

func TestParseInventory(t *testing.T) {
	got, err := parseInventory([]byte(inventoryNew))
	if err != nil {
		t.Fatal(err)
	}
	want := []BlockDisk{
		{Name: "sda", Path: "/dev/sda", Size: 68719476736, Model: "Virtual Disk", Serial: "6002248000000001", Bus: "sas", Table: "gpt", Partitions: 2,
			FileSystems: []string{"vfat", "LVM2_member", "ext4", "swap"}, Mounts: []string{"/boot/efi", "/", "/var/snap", "[SWAP]"}},
		{Name: "sdb", Path: "/dev/sdb", Size: 34359738368, Model: "Virtual Disk", Serial: "6002248000000002", Bus: "sas"},
		{Name: "sdc", Path: "/dev/sdc", Size: 12884901888, Model: "Virtual Disk", Bus: "sas", FileSystems: []string{"ext4"}},
		{Name: "sdd", Path: "/dev/sdd", Size: 8004304896, Model: "Stick", Serial: "0815", Bus: "usb", Removable: true, Table: "dos", Partitions: 1,
			FileSystems: []string{"iso9660"}, Mounts: []string{"/run/live/medium"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if !got[0].InUse() || got[1].InUse() || !got[1].Empty() || got[2].Empty() {
		t.Error("InUse/Empty wrong")
	}

	got, err = parseInventory([]byte(inventoryOld))
	if err != nil {
		t.Fatal(err)
	}
	want = []BlockDisk{
		{Name: "vda", Path: "/dev/vda", Size: 21474836480, Table: "dos", Partitions: 1, FileSystems: []string{"ext4"}, Mounts: []string{"/"}},
		{Name: "vdb", Path: "/dev/vdb", Size: 10737418240, ReadOnly: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("old lsblk: got  %+v\nwant %+v", got, want)
	}
}

func TestParseInventoryBad(t *testing.T) {
	for _, in := range []string{`{`, `{"blockdevices":[{"name":"sda","type":"disk","size":"x"}]}`, `{"blockdevices":[{"name":"sda","type":"disk","size":1,"rm":"yes"}]}`} {
		if _, err := parseInventory([]byte(in)); err == nil {
			t.Errorf("%s: no error", in)
		}
	}
	got, err := parseInventory([]byte(`{"blockdevices":[]}`))
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty: %v %v (want an empty, non-nil list so the console learns there are none)", got, err)
	}
}

func TestInventoryColumnsOldLsblk(t *testing.T) {
	help := "Available output columns:\n NAME x\n PATH x\n TYPE x\n SIZE x\n MODEL x\n SERIAL x\n TRAN x\n RM x\n RO x\n FSTYPE x\n PTTYPE x\n MOUNTPOINT x\n\n"
	if got := strings.Join(lsblkPick([]byte(help), lsblkInventory), ","); got != "NAME,PATH,TYPE,SIZE,MODEL,SERIAL,TRAN,RM,RO,FSTYPE,PTTYPE,MOUNTPOINT" {
		t.Error(got)
	}
}
