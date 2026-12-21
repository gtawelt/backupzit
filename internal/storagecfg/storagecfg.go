// Package storagecfg maps stored storage credentials to the options the
// backend uses. Transport and file formats keep their own DTOs; this is the
// one place that lists which credential fields a backend receives.
package storagecfg

import "github.com/max-zit/backupzit/internal/backend"

// Credentials are the stored credentials of a storage location. Options
// deliberately does not turn SFTPKey into an option: callers that have a key
// write it to a temporary file and set backend.Options.SFTPKeyFile themselves.
type Credentials struct {
	SFTPPassword        string
	SFTPKey             string
	SFTPHostKey         string
	S3AccessKey         string
	S3SecretKey         string
	S3Region            string
	S3LockDays          int
	SMBPassword         string
	SMBDomain           string
	AzureKey            string
	AzureSAS            string
	HardenedKey         string
	HardenedFingerprint string
	Uploads             int
}

// Options maps every stored credential field to backend.Options. Operation
// specific fields such as AsOf stay with the caller.
func (c Credentials) Options() backend.Options {
	return backend.Options{
		SFTPPassword: c.SFTPPassword, SFTPHostKey: c.SFTPHostKey,
		S3AccessKey: c.S3AccessKey, S3SecretKey: c.S3SecretKey, S3Region: c.S3Region, S3LockDays: c.S3LockDays,
		SMBPassword: c.SMBPassword, SMBDomain: c.SMBDomain,
		AzureKey: c.AzureKey, AzureSAS: c.AzureSAS,
		HardenedKey: c.HardenedKey, HardenedFingerprint: c.HardenedFingerprint,
		Uploads: c.Uploads,
	}
}
