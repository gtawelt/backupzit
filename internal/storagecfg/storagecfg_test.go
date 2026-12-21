package storagecfg

import (
	"reflect"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
)

func TestOptionsMapsEveryCredential(t *testing.T) {
	c := Credentials{
		SFTPPassword: "sftp-password", SFTPHostKey: "SHA256:sftp-host",
		S3AccessKey: "s3-access", S3SecretKey: "s3-secret", S3Region: "eu-test-1", S3LockDays: 7,
		SMBPassword: "smb-password", SMBDomain: "EXAMPLE",
		AzureKey: "azure-key", AzureSAS: "azure-sas",
		HardenedKey: "hardened-key", HardenedFingerprint: "SHA256:hardened-host",
		Uploads: 9,
	}
	got := c.Options()
	if got.SFTPPassword != c.SFTPPassword || got.SFTPHostKey != c.SFTPHostKey ||
		got.S3AccessKey != c.S3AccessKey || got.S3SecretKey != c.S3SecretKey || got.S3Region != c.S3Region || got.S3LockDays != c.S3LockDays ||
		got.SMBPassword != c.SMBPassword || got.SMBDomain != c.SMBDomain ||
		got.AzureKey != c.AzureKey || got.AzureSAS != c.AzureSAS ||
		got.HardenedKey != c.HardenedKey || got.HardenedFingerprint != c.HardenedFingerprint ||
		got.Uploads != c.Uploads {
		t.Fatalf("credentials not mapped unchanged: got %+v", got)
	}
	if got.SFTPKeyFile != "" || got.SFTPInsecure || !got.AsOf.IsZero() {
		t.Fatalf("caller-owned fields changed: %+v", got)
	}
}

// A field added to backend.Options must be considered here: either it is a
// stored credential and belongs in Credentials, or it is caller-owned and
// must be added to the explicit allowed list.
func TestBackendOptionsFieldsAreAccountedFor(t *testing.T) {
	allowed := map[string]bool{
		"SFTPPassword": true, "SFTPKeyFile": true, "SFTPHostKey": true, "SFTPInsecure": true,
		"S3AccessKey": true, "S3SecretKey": true, "S3Region": true, "S3LockDays": true,
		"SMBPassword": true, "SMBDomain": true,
		"AzureKey": true, "AzureSAS": true,
		"HardenedKey": true, "HardenedFingerprint": true,
		"Uploads": true, "AsOf": true,
	}
	typ := reflect.TypeFor[backend.Options]()
	for i := 0; i < typ.NumField(); i++ {
		if name := typ.Field(i).Name; !allowed[name] {
			t.Errorf("backend.Options.%s is new: map it in storagecfg.Credentials or record why the caller owns it", name)
		}
	}
}
