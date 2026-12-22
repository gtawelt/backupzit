package recovery

import (
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
)

func TestManualSource(t *testing.T) {
	m := Manual{User: "backup", Password: "pw", SMBDomain: " OFFICE ", S3Region: "eu-central-1",
		SFTPKeyFile: "/keys/id", SFTPHostKey: " SHA256:host ", HardenedFingerprint: "SHA256:cert"}
	cases := []struct {
		loc  string
		m    Manual
		want Source
	}{
		{"/mnt/sdb1/pc1", m, Source{Location: "/mnt/sdb1/pc1", Password: "rk"}},
		{`E:\backups\pc1`, m, Source{Location: `E:\backups\pc1`, Password: "rk"}},
		{" smb://nas/share/pc1 ", m, Source{Location: "smb://backup@nas/share/pc1", Password: "rk",
			Options: backend.Options{SMBPassword: "pw", SMBDomain: "OFFICE"}}},
		// A user in the location wins; an "@" in the path is no user.
		{"smb://admin@nas/share", m, Source{Location: "smb://admin@nas/share", Password: "rk",
			Options: backend.Options{SMBPassword: "pw", SMBDomain: "OFFICE"}}},
		{"smb://nas/share/a@b", m, Source{Location: "smb://backup@nas/share/a@b", Password: "rk",
			Options: backend.Options{SMBPassword: "pw", SMBDomain: "OFFICE"}}},
		{"smb://nas/share", Manual{User: "max@corp.example", Password: "pw"}, Source{Location: "smb://max%40corp.example@nas/share", Password: "rk",
			Options: backend.Options{SMBPassword: "pw"}}},
		// A password in the location is the storage password and leaves it.
		{"smb://backup:pw1@nas/share/pc1", Manual{}, Source{Location: "smb://backup@nas/share/pc1", Password: "rk",
			Options: backend.Options{SMBPassword: "pw1"}}},
		{"smb://backup:pw1@nas/share/pc1", Manual{Password: "pw2"}, Source{Location: "smb://backup@nas/share/pc1", Password: "rk",
			Options: backend.Options{SMBPassword: "pw2"}}},
		{"sftp://nas:22/backups", m, Source{Location: "sftp://backup@nas:22/backups", Password: "rk",
			Options: backend.Options{SFTPPassword: "pw", SFTPKeyFile: "/keys/id", SFTPHostKey: "SHA256:host"}}},
		{"s3://s3.example.com/bucket/pc1", m, Source{Location: "s3://s3.example.com/bucket/pc1", Password: "rk",
			Options: backend.Options{S3AccessKey: "backup", S3SecretKey: "pw", S3Region: "eu-central-1"}}},
		{"azure://acct/container", Manual{Password: "a2V5a2V5a2V5=="}, Source{Location: "azure://acct/container", Password: "rk",
			Options: backend.Options{AzureKey: "a2V5a2V5a2V5=="}}},
		{"azure://acct/container", Manual{Password: "sv=2024-01-01&ss=b&sig=abc%3D"}, Source{Location: "azure://acct/container", Password: "rk",
			Options: backend.Options{AzureSAS: "sv=2024-01-01&ss=b&sig=abc%3D"}}},
		{"hardened://repo:8500/pc1", m, Source{Location: "hardened://repo:8500/pc1", Password: "rk",
			Options: backend.Options{HardenedKey: "pw", HardenedFingerprint: "SHA256:cert"}}},
	}
	for _, c := range cases {
		if got := ManualSource(c.loc, "rk", c.m); got != c.want {
			t.Errorf("ManualSource(%q):\n got %+v\nwant %+v", c.loc, got, c.want)
		}
	}
	// The escaped user reads back as typed.
	u, err := url.Parse(ManualSource("smb://nas/share", "", Manual{User: `max@corp.example`}).Location)
	if err != nil || u.User.Username() != "max@corp.example" {
		t.Errorf("user read back as %v (%v)", u, err)
	}
}

func TestUnpinnedKey(t *testing.T) {
	sftp := Source{Location: "sftp://backup@nas:2222/backups"}
	hostKey := fmt.Errorf("open %s: %w", sftp.Location, &backend.ErrHostKeyUnknown{Fingerprint: "SHA256:host", KeyType: "ssh-ed25519"})
	u, ok := UnpinnedKey(sftp, hostKey)
	if !ok || u != (Unpinned{Kind: "sftp", Host: "nas:2222", Fingerprint: "SHA256:host", KeyType: "ssh-ed25519"}) {
		t.Fatalf("sftp: %+v %v", u, ok)
	}
	if got := u.Pin(sftp).Options.SFTPHostKey; got != "SHA256:host" {
		t.Errorf("pinned %q", got)
	}

	hard := Source{Location: "hardened://repo:8500/pc1"}
	cert := fmt.Errorf("open %s: %w", hard.Location, &backend.ErrCertUnknown{Fingerprint: "SHA256:cert"})
	u, ok = UnpinnedKey(hard, cert)
	if !ok || u != (Unpinned{Kind: "hardened", Host: "repo:8500", Fingerprint: "SHA256:cert"}) {
		t.Fatalf("hardened: %+v %v", u, ok)
	}
	if got := u.Pin(hard).Options; got.HardenedFingerprint != "SHA256:cert" || got.SFTPHostKey != "" {
		t.Errorf("pinned %+v", got)
	}

	// A key already pinned is never offered again (the server changed its
	// key: that is a mismatch to refuse, not a question), nor is any other
	// error.
	pinned := sftp
	pinned.Options.SFTPHostKey = "SHA256:old"
	for _, c := range []struct {
		src Source
		err error
	}{
		{pinned, hostKey},
		{Source{Location: hard.Location, Options: backend.Options{HardenedFingerprint: "SHA256:old"}}, cert},
		{sftp, errors.New("connection refused")},
		{sftp, nil},
	} {
		if u, ok := UnpinnedKey(c.src, c.err); ok {
			t.Errorf("UnpinnedKey(%+v, %v) = %+v", c.src.Options, c.err, u)
		}
	}
}
