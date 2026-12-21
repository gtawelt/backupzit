package storagecfg

import (
	"strings"
	"testing"
)

func TestCheckTarget(t *testing.T) {
	good := map[string]struct {
		url string
		c   Credentials
	}{
		"sftp":     {"sftp://user@host/repo", Credentials{SFTPHostKey: "SHA256:x", SFTPPassword: "pw"}},
		"s3":       {"s3://endpoint/bucket/repo", Credentials{S3AccessKey: "ak", S3SecretKey: "sk"}},
		"smb":      {"smb://user@host/share/repo", Credentials{SMBPassword: "pw"}},
		"usb":      {"usb://LABEL/repo", Credentials{}},
		"azure":    {"azure://account/container/repo", Credentials{AzureSAS: "sas"}},
		"hardened": {"hardened://host:8500/repo", Credentials{HardenedKey: "key", HardenedFingerprint: "SHA256:x"}},
		"local":    {"/srv/repo", Credentials{}},
	}
	for kind, tc := range good {
		if err := CheckTarget(kind, tc.url, tc.c); err != nil {
			t.Errorf("%s refused: %v", kind, err)
		}
	}
	for _, tc := range []struct {
		kind, url string
		c         Credentials
		want      string
	}{
		{"sftp", "http://host", Credentials{}, "SFTP location"},
		{"sftp", "sftp://host", Credentials{SFTPHostKey: "SHA256:x"}, "password or private key"},
		{"s3", "s3://host", Credentials{S3AccessKey: "ak"}, "secret key"},
		{"smb", "smb://host", Credentials{}, "SMB password"},
		{"azure", "azure://account/c", Credentials{}, "account key or a SAS token"},
		{"hardened", "hardened://h/p", Credentials{HardenedKey: "key"}, "fingerprint"},
		{"weird", "x", Credentials{}, "unknown target type"},
	} {
		err := CheckTarget(tc.kind, tc.url, tc.c)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("CheckTarget(%q,%q) = %v; want error containing %q", tc.kind, tc.url, err, tc.want)
		}
	}
}

func TestLocalKind(t *testing.T) {
	for kind, want := range map[string]bool{"local": true, "usb": true, "s3": false, "sftp": false, "": false} {
		if got := LocalKind(kind); got != want {
			t.Errorf("LocalKind(%q) = %t; want %t", kind, got, want)
		}
	}
}
