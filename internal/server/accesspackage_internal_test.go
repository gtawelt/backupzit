package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/accesspkg"
)

func TestCredentialsFingerprint(t *testing.T) {
	a := Target{ID: 1, Name: "NAS", URL: "smb://bz@nas/backups", SMBPassword: "one", RecoveryKey: "key"}
	b := a
	if credentialsFingerprint(a) != credentialsFingerprint(b) {
		t.Fatal("fingerprint not stable")
	}
	b.SMBPassword = "two"
	if credentialsFingerprint(a) == credentialsFingerprint(b) {
		t.Error("changed password not noticed")
	}
	b = a
	b.Name = "renamed"
	if credentialsFingerprint(a) != credentialsFingerprint(b) {
		t.Error("renaming changes the fingerprint")
	}
}

func TestStaleAccessPackages(t *testing.T) {
	nas := Target{ID: 1, Name: "NAS", URL: "smb://bz@nas/backups", SMBPassword: "one"}
	s3 := Target{ID: 2, Name: "S3", URL: "s3://s3.example/b", S3SecretKey: "x"}
	rec := accessRecord{Created: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), User: "admin",
		Targets: map[int64]string{1: credentialsFingerprint(nas), 2: credentialsFingerprint(s3)}}
	if got := staleAccessPackages(languages[0], []accessRecord{rec}, []Target{nas, s3}); len(got) != 0 {
		t.Errorf("fresh package reported stale: %v", got)
	}
	nas.SMBPassword = "two"
	got := staleAccessPackages(languages[0], []accessRecord{rec}, []Target{nas})
	if len(got) != 1 || !strings.Contains(got[0], "NAS") || !strings.Contains(got[0], "removed") {
		t.Errorf("stale: %v", got)
	}
}

// Every reason internal/recovery gives for refusing a passphrase or a
// package has its own console text, and every language translates it.
func TestAccessMessages(t *testing.T) {
	for _, err := range []error{accesspkg.ErrPassphraseShort, accesspkg.ErrPassphraseControl, accesspkg.ErrPassphraseSpace,
		accesspkg.ErrPassphraseCommon, accesspkg.ErrPassphraseKinds, accesspkg.ErrPassphrasePredictable, accesspkg.ErrAccessPackageTooLarge} {
		wrapped := fmt.Errorf("x: %w", err)
		if msg := accessMessage(wrapped); msg == err.Error() || msg == wrapped.Error() {
			t.Errorf("%v has no console text", err)
		}
	}
	keys := []string{msgConsolePassword}
	for _, m := range accessMessages {
		keys = append(keys, m.msg)
	}
	for _, l := range languages {
		if l.Code == "en" {
			continue
		}
		for _, k := range keys {
			if l.msgs[k] == "" {
				t.Errorf("%s: %q not translated", l.Code, k)
			}
		}
	}
	if got := accessMessage(errors.New("something else")); got != "something else" {
		t.Errorf("unknown error: %q", got)
	}
}

func TestAccessRepoFromTarget(t *testing.T) {
	tg := Target{ID: 1, Name: "NAS", URL: "smb://bz@nas/backups", SMBPassword: "pw", SMBDomain: "CORP", Encrypted: true, RecoveryKey: "rk"}
	a := accessRepo(tg, "pc1 – NAS", "smb://bz@nas/backups/pc1", "")
	if a.Location != "smb://bz@nas/backups/pc1" || a.Password != "rk" || a.SMBPassword != "pw" || a.SMBDomain != "CORP" {
		t.Errorf("access repo %+v", a)
	}
	b, err := accesspkg.SealAccessPackage(&accesspkg.AccessPackage{Repositories: []accesspkg.AccessRepo{a}}, "a long enough passphrase")
	if err != nil {
		t.Fatal(err)
	}
	p, err := accesspkg.OpenAccessPackage(b, "a long enough passphrase")
	if err != nil || p.Repositories[0].SMBPassword != "pw" {
		t.Errorf("round trip: %+v, %v", p, err)
	}
	// The repository ID goes in when it looks like one, never anything else
	// an agent reported.
	const id = "0123456789abcdef0123456789abcdef"
	if got := accessRepo(tg, "pc1", "smb://bz@nas/backups/pc1", id).RepoID; got != id {
		t.Errorf("repository ID %q", got)
	}
	if got := accessRepo(tg, "pc1", "smb://bz@nas/backups/pc1", "../../etc").RepoID; got != "" {
		t.Errorf("invalid repository ID taken: %q", got)
	}
}

func TestValidRepoID(t *testing.T) {
	for id, want := range map[string]bool{
		"0123456789abcdef0123456789abcdef":                                  true,
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef":  true,
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0": false,
		"":                                 false,
		"0123456789ABCDEF0123456789ABCDEF": false,
		"0123 56789abcdef0123456789abcdef": false,
		"../../etc":                        false,
	} {
		if got := validRepoID(id); got != want {
			t.Errorf("validRepoID(%q) = %v", id, got)
		}
	}
}
