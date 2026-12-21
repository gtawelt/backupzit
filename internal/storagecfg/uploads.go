package storagecfg

import (
	"errors"
	"strconv"
	"strings"

	"github.com/max-zit/backupzit/internal/backend"
)

// DefaultUploads is what an object store target uses when it sets nothing.
const DefaultUploads = 4

// ErrUploadsRange is returned for an upload count outside 2..backend.MaxUploads.
var ErrUploadsRange = errors.New("uploads at once must be 2 to 16")

// ErrUploadsKind is returned when an upload count is set on storage other
// than S3 or Azure.
var ErrUploadsKind = errors.New("the upload count is set on S3 and Azure storage only")

// ObjectStore reports whether kind takes several uploads at once whose count
// the user may set.
func ObjectStore(kind string) bool { return kind == "s3" || kind == "azure" }

// CheckUploads validates the upload count of a target of that kind. Zero or
// the default count mean "default"; other storage ignores the value.
func CheckUploads(kind string, n int) (int, error) {
	if !ObjectStore(kind) {
		return 0, nil
	}
	if n == 1 || n < 0 || n > backend.MaxUploads {
		return 0, ErrUploadsRange
	}
	if n == DefaultUploads {
		return 0, nil
	}
	return n, nil
}

// UploadCount returns the upload count the target uses: its own on S3 and
// Azure, 4 on a hardened repository and 2 on the other storage types.
func UploadCount(kind string, uploads int) int {
	switch {
	case ObjectStore(kind) && uploads > 0:
		return uploads
	case ObjectStore(kind) || kind == "hardened":
		return DefaultUploads
	}
	return 2
}

// ParseUploads reads an upload count field; empty means the default.
func ParseUploads(v string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 2 {
		return 0, ErrUploadsRange
	}
	return n, nil
}
