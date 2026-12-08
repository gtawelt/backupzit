package sysbackup

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// wholeDiskBackup saves a system on two disks without partition tables:
// / on sda and /data on sdc (as bzt-linux has it), with dataSize bytes in
// /data/big.bin.
func wholeDiskBackup(t *testing.T, dataSize int) (*repo.Repository, *repo.Snapshot, []byte) {
	t.Helper()
	ctx := context.Background()
	be, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be)
	if err != nil {
		t.Fatal(err)
	}
	file := func(name string, data []byte) repo.Node {
		n := repo.Node{Name: name, Type: repo.NodeFile, Mode: 0o644, Size: uint64(len(data))}
		for off := 0; off < len(data); off += 1 << 20 {
			id, _, err := r.SaveBlob(ctx, repo.DataBlob, data[off:min(off+1<<20, len(data))])
			if err != nil {
				t.Fatal(err)
			}
			n.Content = append(n.Content, id)
		}
		return n
	}
	dir := func(name string, nodes ...repo.Node) repo.Node {
		tr := &repo.Tree{Nodes: nodes}
		tr.Sort()
		id, err := r.SaveTree(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		return repo.Node{Name: name, Type: repo.NodeDir, Mode: 0o755 | uint32(os.ModeDir), Subtree: &id}
	}
	big := make([]byte, dataSize)
	_, _ = rand.Read(big)
	fstab := "UUID=11111111-1111-1111-1111-111111111111 / ext4 errors=remount-ro 0 1\n" +
		"UUID=33333333-3333-3333-3333-333333333333 /data ext4 defaults 0 2\n"
	tr := &repo.Tree{Nodes: []repo.Node{
		dir("etc", file("fstab", []byte(fstab)), file("hostname", []byte("bzt-linux\n"))),
		dir("data", file("big.bin", big), dir("sub", file("note.txt", []byte("on the data disk")))),
	}}
	tr.Sort()
	root, err := r.SaveTree(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	const size = 1 << 30
	lay := &repo.SystemLayout{OS: "Debian GNU/Linux 13", Hostname: "bzt-linux", Arch: "amd64",
		Disks: []repo.SystemDisk{
			{Name: "sda", Size: size, SectorSize: 512, Table: "none", Partitions: []repo.SystemPartition{{Number: 0, Size: size, Content: "fs"}}},
			{Name: "sdc", Size: size, SectorSize: 512, Table: "none", Partitions: []repo.SystemPartition{{Number: 0, Size: size, Content: "fs"}}},
		},
		FileSystems: []repo.SystemFS{
			{Device: "sda", Type: "ext4", UUID: "11111111-1111-1111-1111-111111111111", MountPoint: "/", Size: size, Used: 50 << 20},
			{Device: "sdc", Type: "ext4", UUID: "33333333-3333-3333-3333-333333333333", Label: "data", MountPoint: "/data", Size: size, Used: uint64(dataSize)},
		},
	}
	return r, &repo.Snapshot{Tree: root, System: lay}, big
}

func needRestoreTools(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("a system restore needs root")
	}
	for _, tool := range []string{"mkfs.ext4", "losetup", "wipefs", "blockdev", "mount", "lsblk", "unshare", "blkid"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s missing", tool)
		}
	}
	img := filepath.Join(t.TempDir(), "probe.img")
	_ = os.WriteFile(img, make([]byte, 1<<20), 0o600)
	out, err := exec.Command("losetup", "--find", "--show", img).Output()
	if err != nil {
		t.Skipf("no loop devices: %v", err)
	}
	_ = exec.Command("losetup", "-d", strings.TrimSpace(string(out))).Run()
}

func sparseImage(t *testing.T, size int64) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return p
}

// mountImage mounts a disk image read-only and returns the folder.
func mountImage(t *testing.T, img string) string {
	t.Helper()
	mp := t.TempDir()
	if out, err := exec.Command("mount", "-o", "loop,ro", img, mp).CombinedOutput(); err != nil {
		t.Fatalf("mount %s: %v %s", img, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("umount", mp).Run() })
	return mp
}

func blkid(t *testing.T, img, tag string) string {
	out, _ := exec.Command("blkid", "-p", "-o", "value", "-s", tag, img).Output()
	return strings.TrimSpace(string(out))
}

// The system disk alone: /data gets no files (they would fill /) and its
// fstab entry "nofail", so the system boots without the data disk.
func TestRestoreSystemDiskOnly(t *testing.T) {
	needRestoreTools(t)
	r, sn, _ := wholeDiskBackup(t, 8<<20)
	sda := sparseImage(t, 1<<30)
	res, err := Restore(context.Background(), r, sn, RestoreOptions{Target: sda})
	if err != nil {
		t.Fatalf("restore: %v (result %+v)", err, res)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "disk sdc") {
		t.Errorf("notes %q should name the disk not restored", res.Notes)
	}
	if got := blkid(t, sda, "UUID"); got != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("UUID of / = %q", got)
	}
	mp := mountImage(t, sda)
	if b, _ := os.ReadFile(filepath.Join(mp, "etc/hostname")); string(b) != "bzt-linux\n" {
		t.Errorf("hostname %q", b)
	}
	if entries, err := os.ReadDir(filepath.Join(mp, "data")); err != nil || len(entries) != 0 {
		t.Errorf("/data should be an empty mount point: %v, %d entries", err, len(entries))
	}
	fstab, _ := os.ReadFile(filepath.Join(mp, "etc/fstab"))
	if !strings.Contains(string(fstab), "/data ext4 defaults,nofail 0 2") || strings.Contains(string(fstab), "remount-ro,nofail") {
		t.Errorf("fstab:\n%s", fstab)
	}
}

// Both disks, the data disk given as a further target: each file system
// comes back on its own disk with its UUID and label.
func TestRestoreSystemTwoWholeDisks(t *testing.T) {
	needRestoreTools(t)
	const dataSize = 256 << 20
	r, sn, big := wholeDiskBackup(t, dataSize)
	sda, sdc := sparseImage(t, 1<<30), sparseImage(t, 2<<30)
	start := time.Now()
	res, err := Restore(context.Background(), r, sn, RestoreOptions{Target: sda, Disks: map[string]string{"sdc": sdc}})
	if err != nil {
		t.Fatalf("restore: %v (result %+v)", err, res)
	}
	d := time.Since(start)
	t.Logf("restored %d files, %d MiB in %v (%.0f MiB/s); notes %q", res.Files, res.Bytes>>20, d.Round(time.Millisecond), float64(res.Bytes)/(1<<20)/d.Seconds(), res.Notes)
	if got := blkid(t, sdc, "UUID"); got != "33333333-3333-3333-3333-333333333333" {
		t.Errorf("UUID of /data = %q", got)
	}
	if got := blkid(t, sdc, "LABEL"); got != "data" {
		t.Errorf("label of /data = %q", got)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "disk sdc grown") {
		t.Errorf("notes %q should say the data disk grew", res.Notes)
	}
	root, data := mountImage(t, sda), mountImage(t, sdc)
	if b, _ := os.ReadFile(filepath.Join(data, "big.bin")); !bytes.Equal(b, big) {
		t.Errorf("big.bin on the data disk differs (%d bytes)", len(b))
	}
	if b, _ := os.ReadFile(filepath.Join(data, "sub/note.txt")); string(b) != "on the data disk" {
		t.Errorf("note.txt %q", b)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "data")); len(entries) != 0 {
		t.Errorf("the files of /data landed on the system disk too (%d entries)", len(entries))
	}
	fstab, _ := os.ReadFile(filepath.Join(root, "etc/fstab"))
	if strings.Contains(string(fstab), "nofail") {
		t.Errorf("nothing was left out, fstab should be unchanged:\n%s", fstab)
	}
	// The same target twice is refused before anything is written.
	if _, err := Restore(context.Background(), r, sn, RestoreOptions{Target: sda, Disks: map[string]string{"sdc": sda}}); err == nil {
		t.Error("the same target for both disks was accepted")
	}
}
