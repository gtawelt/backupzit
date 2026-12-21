// Package targets holds the storage target model and its pure rules. Database
// access, credentials sealing and HTTP forms stay in the server package.
package targets

import (
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/storagecfg"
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
	CreatedAt  time.Time
}

func (t Target) UploadCount() int { return storagecfg.UploadCount(t.Kind, t.Uploads) }

// Immutable reports whether nothing may be deleted on the target before its
// lock ends (hardened repository, S3 Object Lock).
func (t Target) Immutable() bool { return backend.ImmutableLocation(t.URL, t.S3LockDays) }

// Local reports whether the target is a local or removable-disk target.
func (t Target) Local() bool { return storagecfg.LocalKind(t.Kind) }
