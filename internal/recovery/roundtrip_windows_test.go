package recovery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/repo"
)

// The whole Windows disaster recovery on real (virtual) disks, the way the
// recovery medium does it and without a console: an image backup of a GPT
// disk with two NTFS volumes, the disk is lost (detached), the repository
// is opened offline as by the recovery program, the image is verified and
// restored onto an empty disk, and the restored volumes must hold every
// file with its content, on partitions with the original IDs and places.
//
// It attaches VHDX files of its own, so it runs only when asked
// (BACKUPZIT_VHD_TESTS=1, the Windows CI job) and as administrator; it
// writes only to a disk it attached itself and checked to be that file.
const vhdSize = 512 << 20

func TestImageRecoveryRoundTripOnVHDX(t *testing.T) {
	if os.Getenv("BACKUPZIT_VHD_TESTS") != "1" {
		t.Skip("attaches virtual disks: set BACKUPZIT_VHD_TESTS=1 (as administrator)")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("BACKUPZIT_VHD_TESTS=1 needs an elevated process (disks are attached and written)")
	}
	ctx := context.Background()
	dir := t.TempDir()

	// The source: GPT, two NTFS volumes with files.
	srcFile := filepath.Join(dir, "source.vhdx")
	src := attachNewVHDX(t, srcFile)
	ps(t, fmt.Sprintf(`Initialize-Disk -Number %d -PartitionStyle GPT
foreach ($l in @(@{s=280MB; n='BZTDATA'}, @{s=0; n='BZTMORE'})) {
  if ($l.s) { $p = New-Partition -DiskNumber %d -Size $l.s } else { $p = New-Partition -DiskNumber %d -UseMaximumSize }
  $p | Format-Volume -FileSystem NTFS -NewFileSystemLabel $l.n -Confirm:$false | Out-Null
}`, src, src, src))
	srcDisk := waitDisk(t, src, srcFile, func(d *imaging.Disk) bool { return ntfsVolumes(d) == 2 })
	want := map[string]map[string][32]byte{} // partition GPT ID -> file -> hash
	for i, p := range srcDisk.Partitions {
		if p.FileSystem != "NTFS" {
			continue
		}
		if p.VolumeGUIDPath == "" {
			t.Fatalf("source partition %d has no volume", p.Number)
		}
		want[p.GPTID] = writeTree(t, p.VolumeGUIDPath, uint64(i+1))
	}
	if len(want) != 2 {
		t.Fatalf("source disk: want 2 NTFS volumes, got %d: %+v", len(want), srcDisk.Partitions)
	}

	// The image backup, as the agent makes it (VSS).
	repoDir := filepath.Join(dir, "repo")
	be, err := backend.OpenLocal(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password("vhd-secret"))
	if err != nil {
		t.Fatal(err)
	}
	sn, err := imaging.Backup(ctx, r, imaging.BackupOptions{Disk: src, VSS: true, Hostname: "vhdtest", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sn.Stats.Errors) > 0 {
		t.Fatalf("image backup errors: %v", sn.Stats.Errors)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// The disk is lost.
	detachVHDX(t, srcFile)

	// The recovery: an empty disk of the same size, the repository opened
	// as the recovery program opens it.
	tgtFile := filepath.Join(dir, "target.vhdx")
	tgt := attachNewVHDX(t, tgtFile)
	tgtDisk := ownVirtualDisk(t, tgt, tgtFile)
	s, err := Open(ctx, Source{Location: repoDir, Password: "vhd-secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sns, err := s.ImageSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sns) != 1 || len(sns[0].Snapshot.Images) != 1 {
		t.Fatalf("want one image snapshot with one disk, got %d", len(sns))
	}
	id := tgtDisk.Identity()
	var logBuf bytes.Buffer
	res, err := Run(ctx, s, Job{
		Snapshot: sns[0].Snapshot, TargetDisk: tgt, TargetID: &id,
		Protect: []string{repoDir}, Verify: true,
	}, nil, NewLogger(&logBuf, nil))
	t.Logf("recovery log:\n%s", logBuf.String())
	if err != nil {
		t.Fatal(err)
	}
	if res.Incomplete {
		t.Errorf("restore incomplete: %v", res.Warnings)
	}
	img := sns[0].Snapshot.Images[0]
	if res.Restore == nil || res.Restore.Partitions != len(img.Partitions) {
		t.Errorf("restored partitions: %+v, image has %d", res.Restore, len(img.Partitions))
	}

	// The restored disk: same table and partitions, every file back.
	ps(t, fmt.Sprintf(`Update-HostStorageCache; if ((Get-Disk -Number %d).IsOffline) { Set-Disk -Number %d -IsOffline $false }`, tgt, tgt))
	got := waitDisk(t, tgt, tgtFile, func(d *imaging.Disk) bool { return volumesUp(d, want) })
	if got.Style != imaging.StyleGPT || !strings.EqualFold(got.GPTDiskID, srcDisk.GPTDiskID) {
		t.Errorf("disk: %s %s, want gpt %s", got.Style, got.GPTDiskID, srcDisk.GPTDiskID)
	}
	for _, sp := range srcDisk.Partitions {
		var rp *imaging.Partition
		for i := range got.Partitions {
			if strings.EqualFold(got.Partitions[i].GPTID, sp.GPTID) {
				rp = &got.Partitions[i]
			}
		}
		if rp == nil {
			t.Errorf("partition %d (%s) missing on the restored disk", sp.Number, sp.GPTID)
			continue
		}
		if rp.Offset != sp.Offset || rp.Length != sp.Length || !strings.EqualFold(rp.GPTType, sp.GPTType) {
			t.Errorf("partition %d: at %d, %d bytes, type %s; want %d, %d, %s", sp.Number, rp.Offset, rp.Length, rp.GPTType, sp.Offset, sp.Length, sp.GPTType)
		}
		files, ok := want[sp.GPTID]
		if !ok {
			continue
		}
		if rp.VolumeGUIDPath == "" || rp.FileSystem != "NTFS" || rp.Label != sp.Label {
			t.Errorf("partition %d: volume %q, %s %q; want NTFS %q", sp.Number, rp.VolumeGUIDPath, rp.FileSystem, rp.Label, sp.Label)
			continue
		}
		checkTree(t, rp.VolumeGUIDPath, files)
	}
}

// ps runs PowerShell and returns its trimmed output.
func ps(t *testing.T, script string) string {
	t.Helper()
	out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'\n"+script).CombinedOutput() // #nosec G204 -- test script
	if err != nil {
		t.Fatalf("powershell: %v\n%s\n%s", err, script, out)
	}
	return strings.TrimSpace(string(out))
}

// attachNewVHDX creates an empty dynamic VHDX of vhdSize, attaches it
// without drive letters and returns its disk number; the cleanup detaches
// it (before the temporary folder with the file is removed).
func attachNewVHDX(t *testing.T, file string) int {
	t.Helper()
	script := filepath.Join(filepath.Dir(file), filepath.Base(file)+".diskpart")
	cmd := fmt.Sprintf("create vdisk file=\"%s\" maximum=%d type=expandable\r\n", file, vhdSize>>20)
	if err := os.WriteFile(script, []byte(cmd), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("diskpart.exe", "/s", script).CombinedOutput(); err != nil { // #nosec G204 -- test file
		t.Fatalf("diskpart: %v\n%s", err, out)
	}
	t.Cleanup(func() { detachVHDX(t, file) })
	out := ps(t, fmt.Sprintf(`(Mount-DiskImage -ImagePath '%s' -StorageType VHDX -NoDriveLetter -PassThru | Get-Disk).Number`, file))
	n, err := strconv.Atoi(out)
	if err != nil {
		t.Fatalf("disk number of %s: %q", file, out)
	}
	return n
}

func detachVHDX(t *testing.T, file string) {
	t.Helper()
	_ = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", // #nosec G204 -- test file
		fmt.Sprintf(`if ((Get-DiskImage -ImagePath '%s' -ErrorAction SilentlyContinue).Attached) { Dismount-DiskImage -ImagePath '%s' | Out-Null }`, file, file)).Run()
}

// ownVirtualDisk lists disk n and makes sure it is the VHDX file attached
// by this test (a mounted virtual file of its size, not the system disk)
// before anything reads or writes it.
func ownVirtualDisk(t *testing.T, n int, file string) *imaging.Disk {
	t.Helper()
	// The same file, not the same spelling: %TEMP% may be a short name
	// (C:\Users\RUNNER~1\...) where Windows reports the long one.
	loc := ps(t, fmt.Sprintf(`(Get-Disk -Number %d).Location`, n))
	li, err1 := os.Stat(loc)
	fi, err2 := os.Stat(file)
	if err1 != nil || err2 != nil || !os.SameFile(li, fi) {
		t.Fatalf("disk %d is %q, not the test's %s", n, loc, file)
	}
	disks, err := imaging.ListDisks()
	if err != nil {
		t.Fatal(err)
	}
	for i := range disks {
		d := &disks[i]
		if d.Number != n {
			continue
		}
		if d.Bus != "virtual-file" || d.Size != vhdSize || d.System {
			t.Fatalf("disk %d is not the test's virtual disk: bus %q, %d bytes, system %v", n, d.Bus, d.Size, d.System)
		}
		return d
	}
	t.Fatalf("disk %d not listed", n)
	return nil
}

// waitDisk lists the test's disk n until ready says its volumes are there
// (Windows mounts new volumes a moment after they are written).
func waitDisk(t *testing.T, n int, file string, ready func(*imaging.Disk) bool) *imaging.Disk {
	t.Helper()
	for try := 0; ; try++ {
		d := ownVirtualDisk(t, n, file)
		if ready(d) || try == 40 {
			return d
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func ntfsVolumes(d *imaging.Disk) int {
	n := 0
	for _, p := range d.Partitions {
		if p.FileSystem == "NTFS" && p.VolumeGUIDPath != "" {
			n++
		}
	}
	return n
}

// volumesUp tells whether every source volume is visible on d again.
func volumesUp(d *imaging.Disk, want map[string]map[string][32]byte) bool {
	up := 0
	for _, p := range d.Partitions {
		if _, ok := want[p.GPTID]; ok && p.VolumeGUIDPath != "" && p.FileSystem == "NTFS" {
			up++
		}
	}
	return up == len(want)
}

// writeTree writes nested folders, an empty file, small files and files of
// several MiB (half compressible) below vol and returns their hashes.
func writeTree(t *testing.T, vol string, seed uint64) map[string][32]byte {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 7))
	out := map[string][32]byte{}
	write := func(name string, n int) {
		b := make([]byte, n)
		for i := range b {
			if i < n/2 {
				b[i] = "backup zit\n"[rng.IntN(11)]
			} else {
				b[i] = byte(rng.Uint32())
			}
		}
		p := vol + name
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		out[name] = sha256.Sum256(b)
	}
	write(`empty.txt`, 0)
	for i := 0; i < 200; i++ {
		write(fmt.Sprintf(`docs\d%02d\file%03d.txt`, i%10, i), 1+rng.IntN(20<<10))
	}
	for i := 0; i < 6; i++ {
		write(fmt.Sprintf(`big\b%d.bin`, i), 3<<20+rng.IntN(1<<20))
	}
	return out
}

func checkTree(t *testing.T, vol string, files map[string][32]byte) {
	t.Helper()
	bad := 0
	for name, sum := range files {
		b, err := os.ReadFile(vol + name) // #nosec G304 -- test volume
		switch {
		case err != nil:
			t.Errorf("%s: %v", name, err)
			bad++
		case sha256.Sum256(b) != sum:
			t.Errorf("%s: content differs after the restore", name)
			bad++
		}
		if bad > 10 {
			t.Fatal("more than 10 files differ")
		}
	}
}
