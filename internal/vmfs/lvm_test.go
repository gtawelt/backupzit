package vmfs

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"
)

// The disks in testdata were made by testdata/mklvm.sh with the LVM tools
// (vgcfgrestore writes the metadata, lvs reads it back as intended).

func gzImage(t testing.TB, name string) []byte {
	t.Helper()
	gz, err := os.ReadFile("testdata/" + name + ".img.gz")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	img, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// checkBig opens volume id and compares /dir/big.bin with the checksum
// file the script wrote.
func checkBig(t *testing.T, vols []Volume, id, sumFile string) {
	t.Helper()
	v, err := FindVolume(vols, id)
	if err != nil {
		t.Fatalf("%s: %v (volumes %v)", id, err, names(vols))
	}
	if !v.Browsable() {
		t.Fatalf("%s is not browsable: %q fs %q", id, v.Name, v.FS)
	}
	f, err := Open(v)
	if err != nil {
		t.Fatalf("open %s: %v", id, err)
	}
	r, _, err := f.ReadFile("/dir/big.bin")
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	want, err := os.ReadFile("testdata/" + sumFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != strings.TrimSpace(string(want)) {
		t.Fatalf("%s: big.bin has checksum %s, want %s", id, got, want)
	}
}

func names(vols []Volume) []string {
	var out []string
	for _, v := range vols {
		out = append(out, v.ID+" "+v.Name)
	}
	return out
}

// A volume group over two partitions: an LV with a segment on each, a
// striped LV, a RAID 1 LV and a thin LV, which is listed with the reason.
func TestLVMSeveralPVs(t *testing.T) {
	img := gzImage(t, "lvm-a")
	vols, err := Volumes(bytes.NewReader(img), int64(len(img)))
	if err != nil {
		t.Fatal(err)
	}
	checkBig(t, vols, "lvm/vg0/span", "lvm-a-span.sha256")
	checkBig(t, vols, "lvm/vg0/stripe", "lvm-a-stripe.sha256")
	checkBig(t, vols, "lvm/vg0/mirror", "lvm-a-mirror.sha256")
	thin, err := FindVolume(vols, "lvm/vg0/thin")
	if err != nil {
		t.Fatal(err)
	}
	if thin.Browsable() || !strings.Contains(thin.Name, "thin provisioned") || thin.Size != 4<<20 {
		t.Fatalf("thin LV: %+v", thin)
	}
	if _, err := Open(thin); err == nil {
		t.Fatal("a thin LV was opened")
	}
	for _, v := range vols {
		if strings.Contains(v.ID, "_rimage_") || strings.Contains(v.ID, "_tmeta") {
			t.Fatalf("hidden LV listed: %s", v.ID)
		}
	}
}

// A volume group over two disks of one machine (a disk added to grow it).
func TestLVMSeveralDisks(t *testing.T) {
	b1, b2 := gzImage(t, "lvm-b1"), gzImage(t, "lvm-b2")
	// Alone, the first disk lists the LV with the reason.
	vols, err := Volumes(bytes.NewReader(b1), int64(len(b1)))
	if err != nil {
		t.Fatal(err)
	}
	v, err := FindVolume(vols, "lvm/data-vg/data")
	if err != nil {
		t.Fatalf("%v (volumes %v)", err, names(vols))
	}
	if v.Browsable() || !strings.Contains(v.Name, "is not in this backup") {
		t.Fatalf("LV without its second disk: %+v", v)
	}
	calls := 0
	more := func() ([]Disk, error) {
		calls++
		return []Disk{{R: bytes.NewReader(b1), Size: int64(len(b1))}, {R: bytes.NewReader(b2), Size: int64(len(b2))}}, nil
	}
	vols, err = VolumesAcross(bytes.NewReader(b1), int64(len(b1)), more)
	if err != nil {
		t.Fatal(err)
	}
	checkBig(t, vols, "lvm/data-vg/data", "lvm-b-data.sha256")
	if calls != 1 {
		t.Fatalf("other disks read %d times", calls)
	}
	// The second disk (a PV without partition table) finds the first.
	vols, err = VolumesAcross(bytes.NewReader(b2), int64(len(b2)), more)
	if err != nil {
		t.Fatal(err)
	}
	checkBig(t, vols, "lvm/data-vg/data", "lvm-b-data.sha256")
	// A complete volume group does not read the other disks.
	calls = 0
	a := gzImage(t, "lvm-a")
	if _, err := VolumesAcross(bytes.NewReader(a), int64(len(a)), more); err != nil || calls != 0 {
		t.Fatalf("complete VG: %v, other disks read %d times", err, calls)
	}
}

// GPT on a disk with 4 KiB sectors (VHDX with LogicalSectorSize 4096).
func TestGPT4KSectors(t *testing.T) {
	img := gzImage(t, "gpt4k")
	vols, err := Volumes(bytes.NewReader(img), int64(len(img)))
	if err != nil {
		t.Fatal(err)
	}
	checkBig(t, vols, "p1", "gpt4k.sha256")
}

func TestLVMCraftedMetadata(t *testing.T) {
	pv := &lvmPV{uuid: "x", vgName: "vg", vg: map[string]any{"id": "v", "extent_size": int64(8),
		"physical_volumes": map[string]any{"pv0": map[string]any{"id": "x", "pe_start": int64(0)}},
		"logical_volumes": map[string]any{
			// A leg that is the volume itself must not recurse forever.
			"loop": map[string]any{"status": []any{"VISIBLE"}, "segment_count": int64(1),
				"segment1": map[string]any{"start_extent": int64(0), "extent_count": int64(1), "type": "mirror", "mirrors": []any{"loop", int64(0)}}},
			"zero_stripes": map[string]any{"status": []any{"VISIBLE"}, "segment_count": int64(1),
				"segment1": map[string]any{"start_extent": int64(0), "extent_count": int64(1), "type": "striped", "stripe_count": int64(0), "stripes": []any{}}},
			"huge": map[string]any{"status": []any{"VISIBLE"}, "segment_count": int64(1 << 40)},
		}}}
	pv.r = bytes.NewReader(make([]byte, 4096))
	vols := lvmVolumes([]*lvmPV{pv}, []*lvmPV{pv})
	if len(vols) != 3 {
		t.Fatalf("volumes %v", names(vols))
	}
	for _, v := range vols {
		if v.r != nil {
			t.Fatalf("crafted LV %s got a reader", v.Name)
		}
	}
}
