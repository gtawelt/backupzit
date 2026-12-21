package storagecfg

import (
	"errors"
	"fmt"
	"strings"
)

// LocalKind reports whether kind is a local or removable-disk target. Such
// targets are reached by their agent only and never by the console.
func LocalKind(kind string) bool { return kind == "local" || kind == "usb" }

// CheckTarget validates the kind-specific location and required credentials
// of a storage target. Name and database fields are the caller's concern.
func CheckTarget(kind, url string, c Credentials) error {
	switch kind {
	case "sftp":
		if !strings.HasPrefix(url, "sftp://") {
			return errors.New("SFTP location must look like sftp://user@host:22/path")
		}
		if c.SFTPHostKey == "" {
			return errors.New("SFTP host key fingerprint is required (SHA256:...)")
		}
		if c.SFTPPassword == "" && c.SFTPKey == "" {
			return errors.New("SFTP password or private key is required")
		}
	case "s3":
		if !strings.HasPrefix(url, "s3://") {
			return errors.New("S3 location must look like s3://endpoint/bucket/prefix")
		}
		if c.S3AccessKey == "" || c.S3SecretKey == "" {
			return errors.New("S3 access key and secret key are required")
		}
	case "smb":
		if !strings.HasPrefix(url, "smb://") {
			return errors.New("SMB location must look like smb://user@host/share/path")
		}
		if c.SMBPassword == "" {
			return errors.New("SMB password is required")
		}
	case "usb":
		if !strings.HasPrefix(url, "usb://") {
			return errors.New("removable disk location must look like usb://LABEL/folder")
		}
	case "azure":
		if !strings.HasPrefix(url, "azure://") {
			return errors.New("Azure location must look like azure://account/container/folder")
		}
		if c.AzureKey == "" && c.AzureSAS == "" {
			return errors.New("the storage account key or a SAS token is required")
		}
	case "hardened":
		if !strings.HasPrefix(url, "hardened://") {
			return errors.New("hardened repository location must look like hardened://host:8500/path")
		}
		if c.HardenedKey == "" || !strings.HasPrefix(c.HardenedFingerprint, "SHA256:") {
			return errors.New("access key and certificate fingerprint (SHA256:...) of the hardened repository are required")
		}
	case "local":
	default:
		return fmt.Errorf("unknown target type %q", kind)
	}
	return nil
}
