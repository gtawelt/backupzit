package recovery

import (
	"os"

	"github.com/max-zit/backupzit/internal/accesspkg"
)

// SourceFromAccess turns an access-package entry into a recovery Source. A
// local path whose drive letter changed is found on the other drives, by the
// repository ID when the package has one. An SFTP key is written to a file in
// tempDir (the backend reads keys from files); cleanup removes it.
func SourceFromAccess(a accesspkg.AccessRepo, tempDir string) (src Source, cleanup func(), err error) {
	return sourceFromAccess(a, tempDir, accesspkg.DriveRoots())
}

// sourceFromAccess is SourceFromAccess with the drive roots to search. Tests
// use folders as roots.
func sourceFromAccess(a accesspkg.AccessRepo, tempDir string, roots []string) (src Source, cleanup func(), err error) {
	cleanup = func() {}
	loc := LocateLocalRepo(a.Location, roots)
	if a.RepoID != "" {
		if loc, err = LocateLocalRepoID(a.Location, a.RepoID, roots); err != nil {
			return src, cleanup, err
		}
	}
	src = Source{Location: loc, RepoID: a.RepoID, Password: a.Password, Options: a.StorageCredentials().Options()}
	if a.SFTPKey != "" {
		f, err := os.CreateTemp(tempDir, "bz-sftp-key-*")
		if err != nil {
			return src, cleanup, err
		}
		name := f.Name()
		cleanup = func() { _ = os.Remove(name) }
		_, err = f.WriteString(a.SFTPKey)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			cleanup()
			return src, func() {}, err
		}
		src.Options.SFTPKeyFile = name
	}
	return src, cleanup, nil
}
