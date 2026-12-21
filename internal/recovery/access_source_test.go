package recovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/accesspkg"
)

const sourceTestPassphrase = "correct horse battery"
const sourceTestSFTPKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nxyz\n-----END OPENSSH PRIVATE KEY-----\n"

// A fully populated AccessRepo maps every backend credential field into
// backend.Options unchanged: nothing is dropped when the package is turned
// into a live Source.
func TestAccessRepoSourceMapsAllBackendOptions(t *testing.T) {
	a := accesspkg.AccessRepo{
		Name: "full", Location: "s3://endpoint.example/bucket/repo", Password: "repo-secret-map", RepoID: "id-map",
		SFTPPassword: "sftp-pw-map", SFTPHostKey: "SHA256:sftp-host-map",
		S3AccessKey: "s3-ak-map", S3SecretKey: "s3-sk-map", S3Region: "eu-test-1",
		SMBPassword: "smb-pw-map", SMBDomain: "DOMAINMAP",
		AzureKey: "azure-key-map", AzureSAS: "azure-sas-map",
		HardenedKey: "hardened-key-map", HardenedFingerprint: "SHA256:hardened-fp-map", Uploads: 7,
	}
	src, cleanup, err := sourceFromAccess(a, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	o := src.Options
	cases := map[string][2]string{
		"SFTPPassword":        {o.SFTPPassword, a.SFTPPassword},
		"SFTPHostKey":         {o.SFTPHostKey, a.SFTPHostKey},
		"S3AccessKey":         {o.S3AccessKey, a.S3AccessKey},
		"S3SecretKey":         {o.S3SecretKey, a.S3SecretKey},
		"S3Region":            {o.S3Region, a.S3Region},
		"SMBPassword":         {o.SMBPassword, a.SMBPassword},
		"SMBDomain":           {o.SMBDomain, a.SMBDomain},
		"AzureKey":            {o.AzureKey, a.AzureKey},
		"AzureSAS":            {o.AzureSAS, a.AzureSAS},
		"HardenedKey":         {o.HardenedKey, a.HardenedKey},
		"HardenedFingerprint": {o.HardenedFingerprint, a.HardenedFingerprint},
	}
	for name, gotWant := range cases {
		if gotWant[0] != gotWant[1] {
			t.Errorf("Options.%s = %q, want %q", name, gotWant[0], gotWant[1])
		}
	}
	if o.Uploads != a.Uploads {
		t.Errorf("Options.Uploads = %d, want %d", o.Uploads, a.Uploads)
	}
	if src.Password != a.Password || src.RepoID != a.RepoID || src.Location != a.Location {
		t.Errorf("Source = %+v, want Location %q Password %q RepoID %q", src, a.Location, a.Password, a.RepoID)
	}
	if o.SFTPKeyFile != "" {
		t.Errorf("SFTPKeyFile = %q without an SFTP key, want empty", o.SFTPKeyFile)
	}
}

// The SFTP key from a package is written to a temp file for the backend;
// cleanup() must remove it again so no clear-text key copy remains.
func TestAccessRepoSourceSFTPKeyCleanup(t *testing.T) {
	tempDir := t.TempDir()
	a := accesspkg.AccessRepo{Name: "sftp", Location: "sftp://bz@host.example/repo", Password: "repo-pw", SFTPKey: sourceTestSFTPKey}
	src, cleanup, err := sourceFromAccess(a, tempDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := src.Options.SFTPKeyFile
	if keyFile == "" {
		t.Fatal("SFTPKeyFile empty with an SFTP key")
	}
	if filepath.Dir(keyFile) != tempDir {
		t.Errorf("key file %q not under tempDir %q", keyFile, tempDir)
	}
	b, err := os.ReadFile(keyFile)
	if err != nil || string(b) != sourceTestSFTPKey {
		t.Fatalf("key file contents %q, %v", b, err)
	}
	cleanup()
	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Errorf("key file still exists after cleanup(): stat err = %v", err)
	}
	cleanup()
}

func TestAccessRepoSourceOpensRepository(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo")
	newImageRepo(t, dir, "repo-pw")
	a := accesspkg.AccessRepo{Name: "pc", Location: dir, Password: "repo-pw", SFTPKey: "KEY"}
	src, cleanup, err := sourceFromAccess(a, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(src.Options.SFTPKeyFile); err != nil || string(b) != "KEY" {
		t.Errorf("key file: %q, %v", b, err)
	}
	s, err := Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	cleanup()
	if _, err := os.Stat(src.Options.SFTPKeyFile); !os.IsNotExist(err) {
		t.Error("key file not removed")
	}
}

func TestAccessRepoIDTellsRepositoriesApart(t *testing.T) {
	if filepath.Separator != '\\' {
		t.Skip("drive letters are Windows only")
	}
	ctx := context.Background()
	r1, r2 := t.TempDir(), t.TempDir()
	older, wanted := filepath.Join(r1, "backups", "pc"), filepath.Join(r2, "backups", "pc")
	newImageRepo(t, older, "repo-pw")
	newImageRepo(t, wanted, "repo-pw")
	id := repoIDAt(wanted)
	if id == "" || id == repoIDAt(older) {
		t.Fatalf("repository IDs %q and %q", id, repoIDAt(older))
	}
	roots := []string{r1, r2}

	a := accesspkg.AccessRepo{Name: "pc", Location: `Q:\backups\pc`, Password: "repo-pw", RepoID: id}
	src, _, err := sourceFromAccess(a, t.TempDir(), roots)
	if err != nil || src.Location != wanted || src.RepoID != id {
		t.Fatalf("with ID: %q, %v; want %q", src.Location, err, wanted)
	}
	s, err := Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if s.Repo.Config().ID != id {
		t.Errorf("opened %s", s.Repo.Config().ID)
	}
	_ = s.Close()

	a.RepoID = ""
	if src, _, err := sourceFromAccess(a, t.TempDir(), roots); err != nil || src.Location != older {
		t.Errorf("without ID: %q, %v; want %q", src.Location, err, older)
	}

	a.RepoID = strings.Repeat("ab", 32)
	_, _, err = sourceFromAccess(a, t.TempDir(), roots)
	if !errors.Is(err, ErrOtherRepository) || !strings.Contains(err.Error(), older) || !strings.Contains(err.Error(), wanted) {
		t.Errorf("unknown ID: %v", err)
	}
	a.Location = `Q:\backups\missing`
	if src, _, err := sourceFromAccess(a, t.TempDir(), roots); err != nil || src.Location != a.Location {
		t.Errorf("missing: %q, %v", src.Location, err)
	}
}

// Open checks the ID again once the password has opened the repository.
func TestOpenChecksRepoID(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo")
	newImageRepo(t, dir, "repo-pw")
	id := repoIDAt(dir)
	for _, want := range []string{"", id} {
		s, err := Open(ctx, Source{Location: dir, Password: "repo-pw", RepoID: want})
		if err != nil {
			t.Fatalf("ID %q: %v", want, err)
		}
		_ = s.Close()
	}
	if _, err := Open(ctx, Source{Location: dir, Password: "repo-pw", RepoID: strings.Repeat("0", 64)}); !errors.Is(err, ErrOtherRepository) {
		t.Errorf("other ID opened: %v", err)
	}
	b, err := accesspkg.SealAccessPackage(&accesspkg.AccessPackage{Repositories: []accesspkg.AccessRepo{{Name: "pc", Location: dir, RepoID: id}}}, sourceTestPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := accesspkg.OpenAccessPackage(b, sourceTestPassphrase); err != nil || p.Repositories[0].RepoID != id {
		t.Errorf("round trip: %+v, %v", p, err)
	}
}
