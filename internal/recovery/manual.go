package recovery

import (
	"errors"
	"net/url"
	"strings"

	"github.com/max-zit/backupzit/internal/backend"
)

// Manual is what an administrator enters for a repository without an
// access package, from the recovery sheet: the storage's own account and
// the keys the console pinned. The recovery tools ask for it each in their
// own way; ManualSource turns it into a Source the same way for both.
// Fields that do not belong to the location's kind of storage are ignored.
type Manual struct {
	// User is the storage account (SMB, SFTP) or the S3 access key. For
	// SMB and SFTP it goes into the location unless that names a user.
	User string
	// Password is the storage account's password, the S3 secret key, the
	// Azure account key or SAS token, or the hardened repository's access
	// key.
	Password    string
	SMBDomain   string
	S3Region    string
	SFTPKeyFile string
	// SFTPHostKey and HardenedFingerprint are the pinned server keys
	// (SHA256:...), as the recovery sheet lists them. Empty: the server's
	// key is shown for comparison before it is trusted (UnpinnedKey).
	SFTPHostKey         string
	HardenedFingerprint string
}

// ManualSource is the Source for the repository at loc, opened with its
// password or recovery key and the storage account m.
func ManualSource(loc, password string, m Manual) Source {
	loc = strings.TrimSpace(loc)
	// A password typed into the location (smb://user:secret@host/...) is
	// the storage password: it is taken out of the location, which is shown
	// and written back to the form, and used unless one was given.
	if u, err := url.Parse(loc); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok {
			if m.Password == "" {
				m.Password = pw
			}
			u.User = url.User(u.User.Username())
			loc = u.String()
		}
	}
	src := Source{Location: loc, Password: password}
	o := &src.Options
	switch {
	case strings.HasPrefix(loc, "smb://"):
		src.Location = withUser(loc, "smb://", m.User)
		o.SMBPassword = m.Password
		o.SMBDomain = strings.TrimSpace(m.SMBDomain)
	case strings.HasPrefix(loc, "sftp://"):
		src.Location = withUser(loc, "sftp://", m.User)
		o.SFTPPassword = m.Password
		o.SFTPKeyFile = strings.TrimSpace(m.SFTPKeyFile)
		o.SFTPHostKey = strings.TrimSpace(m.SFTPHostKey)
	case strings.HasPrefix(loc, "s3://"):
		o.S3AccessKey, o.S3SecretKey = strings.TrimSpace(m.User), m.Password
		o.S3Region = strings.TrimSpace(m.S3Region)
	case strings.HasPrefix(loc, "azure://"):
		// A SAS token carries its signature as sig=...; an account key is
		// plain base64 and never does.
		if strings.Contains(strings.ToLower(m.Password), "sig=") {
			o.AzureSAS = strings.TrimSpace(m.Password)
		} else {
			o.AzureKey = strings.TrimSpace(m.Password)
		}
	case strings.HasPrefix(loc, "hardened://"):
		o.HardenedKey = strings.TrimSpace(m.Password)
		o.HardenedFingerprint = strings.TrimSpace(m.HardenedFingerprint)
	}
	return src
}

// withUser puts user into loc (scheme://host/...) unless loc names one;
// characters such as "@" in it are escaped.
func withUser(loc, scheme, user string) string {
	user = strings.TrimSpace(user)
	rest := strings.TrimPrefix(loc, scheme)
	host, _, _ := strings.Cut(rest, "/")
	if user == "" || strings.Contains(host, "@") {
		return loc
	}
	return scheme + url.User(user).String() + "@" + rest
}

// Unpinned is a server key that no one pinned: the host key of an SFTP
// server or the certificate of a hardened repository. A recovery tool
// shows it and pins it only on the administrator's word, after comparing
// it with the recovery sheet or the server itself, as ssh asks on first
// contact. An access package brings the keys along and never gets here.
type Unpinned struct {
	// Kind is "sftp" or "hardened".
	Kind string
	// Host is the server (host:port as in the location).
	Host        string
	Fingerprint string
	// KeyType is the SSH key type ("ssh-ed25519"; empty for a certificate).
	KeyType string
}

// UnpinnedKey returns the unpinned server key behind err, an error of
// Open(src).
func UnpinnedKey(src Source, err error) (Unpinned, bool) {
	host := src.Location
	if u, perr := url.Parse(src.Location); perr == nil && u.Host != "" {
		host = u.Host
	}
	var hostKey *backend.ErrHostKeyUnknown
	if errors.As(err, &hostKey) && src.Options.SFTPHostKey == "" {
		return Unpinned{Kind: "sftp", Host: host, Fingerprint: hostKey.Fingerprint, KeyType: hostKey.KeyType}, true
	}
	var cert *backend.ErrCertUnknown
	if errors.As(err, &cert) && src.Options.HardenedFingerprint == "" {
		return Unpinned{Kind: "hardened", Host: host, Fingerprint: cert.Fingerprint}, true
	}
	return Unpinned{}, false
}

// Pin returns src with the key pinned.
func (u Unpinned) Pin(src Source) Source {
	switch u.Kind {
	case "sftp":
		src.Options.SFTPHostKey = u.Fingerprint
	case "hardened":
		src.Options.HardenedFingerprint = u.Fingerprint
	}
	return src
}
