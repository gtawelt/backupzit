// Package targets holds the storage target model and its pure rules. Database
// access, credentials sealing and HTTP forms stay in the server package.
package targets

import (
	"math"
	"strconv"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/storagecfg"
)

// Units of the size warning.
const (
	GiB = int64(1) << 30
	TiB = int64(1) << 40
)

type Target struct {
	ID                  int64
	Name                string
	Kind                string
	URL                 string
	SFTPPassword        string
	SFTPKey             string
	SFTPHostKey         string
	S3AccessKey         string
	S3SecretKey         string
	S3Region            string
	S3LockDays          int // Object Lock retention for new objects, 0 = off
	SMBPassword         string
	SMBDomain           string
	HardenedKey         string
	HardenedFingerprint string
	AzureKey            string
	AzureSAS            string
	// Uploads is how many packs go to an object store target at once
	// (S3, Azure; 1 to backend.MaxUploads), 0 = the default of 4.
	Uploads int
	// Encrypted targets protect every repository with RecoveryKey.
	Encrypted   bool
	RecoveryKey string
	// AgentsOnly: network storage only the agents reach, e.g. a NAS on a
	// customer's network while the console runs elsewhere (#63). The console
	// never connects to it: agents test and search it, the console backup
	// does not use it and its backups are not browsed in the console.
	AgentsOnly bool
	// WarnBytes: warn when the backups take more than this (0: no warning).
	WarnBytes int64
	CreatedAt time.Time
}

func (t Target) UploadCount() int { return storagecfg.UploadCount(t.Kind, t.Uploads) }

// Immutable reports whether nothing may be deleted on the target before its
// lock ends (hardened repository, S3 Object Lock).
func (t Target) Immutable() bool { return backend.ImmutableLocation(t.URL, t.S3LockDays) }

// Local reports whether the target is a local or removable-disk target.
func (t Target) Local() bool { return storagecfg.LocalKind(t.Kind) }

// WarnUnit and WarnNumber are the size of the warning as the form shows it.
func (t Target) WarnUnit() string {
	if t.WarnBytes >= TiB {
		return "TiB"
	}
	return "GiB"
}

func (t Target) WarnNumber() string {
	if t.WarnBytes <= 0 {
		return ""
	}
	mul := GiB
	if t.WarnBytes >= TiB {
		mul = TiB
	}
	return strconv.FormatFloat(math.Round(float64(t.WarnBytes)/float64(mul)*1000)/1000, 'f', -1, 64)
}

// WarnText is the size of the warning, e.g. "1.5 TiB" ("" without one).
func (t Target) WarnText() string {
	if t.WarnBytes <= 0 {
		return ""
	}
	return t.WarnNumber() + " " + t.WarnUnit()
}
