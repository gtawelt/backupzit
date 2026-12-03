package sysbackup

import (
	"strings"
	"testing"
)

// util-linux 2.37 (Rocky/Alma/RHEL 9, Ubuntu 22.04) writes fsused as a
// string, newer versions as a number (issue #35).
const lsblk237 = `{
   "blockdevices": [
      {"name":"sda", "path":"/dev/sda", "type":"disk", "size":107374182400, "fstype":null, "fsver":null, "uuid":null, "partuuid":null, "label":null, "partlabel":null, "parttype":null, "partflags":null, "pttype":"gpt", "ptuuid":"0f6c", "mountpoints":[null], "log-sec":512, "model":"Virtual Disk", "fsused":null,
         "children": [
            {"name":"sda1", "path":"/dev/sda1", "type":"part", "size":629145600, "fstype":"vfat", "fsver":"FAT32", "uuid":"7B77-95E7", "partuuid":"aa", "label":null, "partlabel":"EFI System Partition", "parttype":"c12a7328-f81f-11d2-ba4b-00a0c93ec93b", "partflags":null, "pttype":"gpt", "ptuuid":"0f6c", "mountpoints":["/boot/efi"], "log-sec":512, "model":null, "fsused":"7364608"},
            {"name":"sda3", "path":"/dev/sda3", "type":"part", "size":"105670066176", "fstype":"xfs", "fsver":null, "uuid":"9a1c", "partuuid":"cc", "label":null, "partlabel":null, "parttype":"0fc63daf-8483-4772-8e79-3d69d8477de4", "partflags":null, "pttype":"gpt", "ptuuid":"0f6c", "mountpoints":["/"], "log-sec":"512", "model":null, "fsused":"4789460992"}
         ]
      }
   ]
}`

const lsblk241 = `{"blockdevices":[{"name":"vda","path":"/dev/vda","type":"disk","size":34359738368,"log-sec":512,"fsused":null,"mountpoints":[null],
  "children":[{"name":"vda1","path":"/dev/vda1","type":"part","size":34358689792,"fstype":"ext4","log-sec":512,"fsused":3263021056,"mountpoints":["/"]}]}]}`

func TestParseLsblk(t *testing.T) {
	for name, tc := range map[string]struct {
		in         string
		size, used uint64
	}{
		"util-linux 2.37 strings": {lsblk237, 105670066176, 4789460992},
		"util-linux 2.41 numbers": {lsblk241, 34358689792, 3263021056},
	} {
		t.Run(name, func(t *testing.T) {
			devs, err := parseLsblk([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if len(devs) != 1 || len(devs[0].Children) == 0 {
				t.Fatalf("tree %+v", devs)
			}
			last := devs[0].Children[len(devs[0].Children)-1]
			if last.Size != tc.size || last.FSUsed != tc.used || last.LogSec != 512 {
				t.Errorf("size %d used %d log-sec %d", last.Size, last.FSUsed, last.LogSec)
			}
			if devs[0].FSUsed != 0 || devs[0].Type != "disk" || len(last.mounts()) != 1 {
				t.Errorf("disk %+v", devs[0])
			}
		})
	}
}

// A value that is not a whole number is an error, never a silent 0: the
// sizes of a restore depend on it.
func TestParseLsblkRejects(t *testing.T) {
	for _, v := range []string{`"4.5G"`, `"-1"`, `true`, `"12 34"`, `1.5`, `"99999999999999999999999"`} {
		in := `{"blockdevices":[{"name":"sda","size":` + v + `}]}`
		if _, err := parseLsblk([]byte(in)); err == nil {
			t.Errorf("size %s accepted", v)
		}
	}
	if _, err := parseLsblk([]byte(`{"blockdevices":[{"name":"sda","size":"","fsused":null,"log-sec":"4096"}]}`)); err != nil {
		t.Errorf("empty and null values: %v", err)
	}
	if _, err := parseLsblk([]byte(`{"blockdevices":[{"name":"sda","log-sec":4294967296}]}`)); err == nil || !strings.Contains(err.Error(), "sector size") {
		t.Errorf("huge sector size: %v", err)
	}
}

func FuzzLsblkNum(f *testing.F) {
	for _, s := range []string{`1`, `"1"`, `null`, `""`, `"x"`, `-1`, `"18446744073709551615"`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var n lsblkNum
		_ = n.UnmarshalJSON([]byte(s)) // must not panic
	})
}

// util-linux 2.34 (Ubuntu 20.04): no FSVER and no MOUNTPOINTS, one MOUNTPOINT
// (#123). The answer of that lsblk is read, and the columns asked for are
// the ones its --help lists.
const lsblkHelp234 = `Usage:
 lsblk [options] [<device> ...]

List information about block devices.

Options:
 -J, --json           use JSON output format

Available output columns:
        NAME  device name
       KNAME  internal kernel device name
        PATH  path to the device node
     MAJ:MIN  major:minor device number
      FSTYPE  filesystem type
      FSUSED  filesystem size used
        UUID  filesystem UUID
       LABEL  filesystem LABEL
    PARTTYPE  partition type UUID
   PARTLABEL  partition LABEL
    PARTUUID  partition UUID
   PARTFLAGS  partition flags
       MODEL  device identifier
      PTUUID  partition table identifier (usually UUID)
      PTTYPE  partition table type
     LOG-SEC  logical sector size
  MOUNTPOINT  where the device is mounted
        SIZE  size of the device
        TYPE  device type

For more details see lsblk(8).
`

func TestLsblkColumnsOldUtilLinux(t *testing.T) {
	cols, hasUsed := lsblkColumns(lsblkHelp234)
	if !hasUsed {
		t.Error("FSUSED is listed")
	}
	for _, bad := range []string{"FSVER", "MOUNTPOINTS"} {
		if strings.Contains(","+cols+",", ","+bad+",") {
			t.Errorf("asks for %s, which 2.34 does not know: %s", bad, cols)
		}
	}
	for _, want := range []string{"NAME", "PATH", "TYPE", "SIZE", "FSTYPE", "UUID", "MOUNTPOINT", "LOG-SEC", "MODEL", "FSUSED"} {
		if !strings.Contains(","+cols+",", ","+want+",") {
			t.Errorf("%s is missing from %s", want, cols)
		}
	}
	// A help that cannot be read: all columns, as before.
	if c, _ := lsblkColumns(""); c != strings.Join(lsblkWanted, ",") {
		t.Errorf("without help: %s", c)
	}
	// A new lsblk lists everything wanted.
	all := "Available output columns:\n"
	for _, c := range lsblkWanted {
		all += "  " + c + "  x\n"
	}
	if c, used := lsblkColumns(all); c != strings.Join(lsblkWanted, ",") || !used {
		t.Errorf("new lsblk: %s %v", c, used)
	}
}

const lsblk234 = `{"blockdevices":[{"name":"sda","path":"/dev/sda","type":"disk","size":53687091200,"fstype":null,"pttype":"dos","ptuuid":"0a1b2c3d","mountpoint":null,"log-sec":512,"model":"VMware Disk","fsused":null,
  "children":[{"name":"sda1","path":"/dev/sda1","type":"part","size":53686042624,"fstype":"ext4","uuid":"1111-2222","mountpoint":"/","log-sec":512,"fsused":"9873408000"}]}]}`

func TestParseLsblkOldUtilLinux(t *testing.T) {
	devs, err := parseLsblk([]byte(lsblk234))
	if err != nil || len(devs) != 1 || len(devs[0].Children) != 1 {
		t.Fatalf("%v %+v", err, devs)
	}
	p := devs[0].Children[0]
	if m := p.mounts(); len(m) != 1 || m[0] != "/" {
		t.Errorf("mount points %v", m)
	}
	if p.FSUsed != 9873408000 || devs[0].mounts() != nil && len(devs[0].mounts()) != 0 {
		t.Errorf("used %d, disk mounts %v", p.FSUsed, devs[0].mounts())
	}
}

// util-linux 2.41: --help does not list the columns, --list-columns does.
func TestLsblkColumnsNewUtilLinux(t *testing.T) {
	list := strings.Join([]string{
		"   ALIGNMENT <integer>       alignment offset",
		"        NAME <string>        device name",
		"        TYPE <string>        device type",
		"        SIZE <string>        size of the device",
		"       FSVER <string>        filesystem version",
		" MOUNTPOINTS <string>        all locations where device is mounted",
	}, "\n")
	help := "Usage:\n -H, --list-columns   list the available columns\n"
	cols, _ := lsblkColumns(help, list)
	if cols != "NAME,TYPE,SIZE,FSVER,MOUNTPOINTS" {
		t.Errorf("columns %s", cols)
	}
}
