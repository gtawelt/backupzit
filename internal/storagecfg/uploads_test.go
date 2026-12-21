package storagecfg

import (
	"errors"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
)

func TestCheckUploads(t *testing.T) {
	for _, tc := range []struct {
		kind string
		in   int
		want int
	}{
		{"local", 99, 0}, {"hardened", 99, 0}, {"s3", 0, 0}, {"azure", 4, 0},
		{"s3", 2, 2}, {"azure", backend.MaxUploads, backend.MaxUploads},
	} {
		got, err := CheckUploads(tc.kind, tc.in)
		if err != nil || got != tc.want {
			t.Errorf("CheckUploads(%q,%d) = %d,%v; want %d,nil", tc.kind, tc.in, got, err, tc.want)
		}
	}
	for _, n := range []int{-1, 1, backend.MaxUploads + 1} {
		if _, err := CheckUploads("s3", n); !errors.Is(err, ErrUploadsRange) {
			t.Errorf("CheckUploads(s3,%d) = %v; want range error", n, err)
		}
	}
}

func TestUploadCount(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		uploads int
		want    int
	}{
		{"s3", 8, 8}, {"azure", 2, 2}, {"s3", 0, 4}, {"hardened", 0, 4},
		{"local", 8, 2}, {"sftp", 0, 2}, {"smb", 16, 2},
	} {
		if got := UploadCount(tc.kind, tc.uploads); got != tc.want {
			t.Errorf("UploadCount(%q,%d) = %d; want %d", tc.kind, tc.uploads, got, tc.want)
		}
	}
}

func TestParseUploads(t *testing.T) {
	if got, err := ParseUploads("  "); got != 0 || err != nil {
		t.Fatalf("empty = %d,%v", got, err)
	}
	if got, err := ParseUploads(" 8 "); got != 8 || err != nil {
		t.Fatalf("8 = %d,%v", got, err)
	}
	for _, v := range []string{"1", "x"} {
		if _, err := ParseUploads(v); !errors.Is(err, ErrUploadsRange) {
			t.Errorf("ParseUploads(%q) = %v; want range error", v, err)
		}
	}
}
