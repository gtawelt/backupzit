package recovery

import (
	"context"
	"testing"

	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/repo"
)

func planImage() *repo.DiskImage {
	const mib = uint64(1) << 20
	const gib = uint64(1) << 30
	return &repo.DiskImage{Style: imaging.StyleGPT, SectorSize: 512, Size: 8 * gib, Partitions: []repo.PartitionImage{
		{Number: 1, Offset: 1 * mib, Length: 100 * mib, GPTType: imaging.GPTTypeEFI, Included: true, FileSystem: "FAT32"},
		{Number: 2, Offset: 101 * mib, Length: 8*gib - 102*mib, GPTType: imaging.GPTTypeBasicData, Included: true, FileSystem: "NTFS"},
	}}
}

func TestPreferredLayoutModeKeepsSourceWhenItFits(t *testing.T) {
	img := planImage()
	if got := PreferredLayoutMode(context.Background(), nil, img, img.Size, nil, imaging.LayoutOptions{}, 0); got != imaging.LayoutAsSource {
		t.Fatalf("fits as source: got mode %d", got)
	}
}

func TestSuggestImageLayoutUsesHint(t *testing.T) {
	img := planImage()
	opts := imaging.LayoutOptions{Mode: imaging.LayoutAsSource, WindowsPartition: 0}
	l, err := SuggestImageLayout(context.Background(), nil, img, img.Size, nil, opts, 2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := imaging.SuggestLayout(img, img.Size, nil, imaging.LayoutOptions{Mode: imaging.LayoutAsSource, WindowsPartition: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Partitions) != len(got.Partitions) {
		t.Fatalf("hint changed the layout: %+v vs %+v", l.Partitions, got.Partitions)
	}
}

func TestLayoutNeeded(t *testing.T) {
	img := planImage()
	if LayoutNeeded(img, nil) {
		t.Fatal("no layout means the image is restored as it is")
	}
	same, err := imaging.SuggestLayout(img, img.Size, nil, imaging.LayoutOptions{Mode: imaging.LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if LayoutNeeded(img, same) {
		t.Fatal("an as-source layout needs no layout override")
	}
	same.Partitions[1].Restore = false
	if !LayoutNeeded(img, same) {
		t.Fatal("leaving a partition empty needs the layout")
	}
}
