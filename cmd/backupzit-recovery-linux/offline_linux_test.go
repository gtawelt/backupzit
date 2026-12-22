//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/accesspkg"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/recovery"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/testutil/roottest"
	"github.com/max-zit/backupzit/internal/uilang"
)

// The offline Linux recovery as the administrator runs it from the
// recovery medium, without a console: the access package is opened with
// its passphrase, the encrypted repository with the password inside it,
// the newest system backup is restored onto the target and the outcome
// is recorded in the keyed recovery journal. These tests run the
// program's own run() with its command line; they need root and loop
// devices (the CI job "Root tests" runs them).

const (
	offlineRepoPass = "repo-password-offline"
	offlineUUID     = "44444444-4444-4444-4444-444444444444"
	offlineDiskSize = 512 << 20
)

type offlineSetup struct {
	repoDir, pkg, target, journal string
	passphrase                    string // of the access package, generated as the console does
	repoID                        string
	big                           []byte
	bigPacks                      []string // packs that hold only /srv/big.bin
}

// newOfflineSetup saves a one-disk Linux system (ext4 on a disk without a
// partition table) in an encrypted local repository and seals an access
// package for it. /srv/big.bin is flushed into packs of its own first, so
// a test can lose exactly that file.
func newOfflineSetup(t *testing.T) *offlineSetup {
	t.Helper()
	roottest.NeedRoot(t)
	roottest.NeedTools(t, "mkfs.ext4", "losetup", "wipefs", "blockdev", "mount", "lsblk", "unshare", "blkid")
	roottest.NeedLoopDevices(t)
	ctx := context.Background()
	dir := t.TempDir()
	s := &offlineSetup{
		repoDir: filepath.Join(dir, "repo"),
		pkg:     filepath.Join(dir, "backupzit", "server.bzaccess"),
		target:  filepath.Join(dir, "target.img"),
		journal: filepath.Join(dir, "recovery-journal.jsonl"),
		big:     make([]byte, 6<<20),
	}
	_, _ = rand.Read(s.big)
	var err error
	if s.passphrase, err = accesspkg.GeneratePassphrase(); err != nil {
		t.Fatal(err)
	}
	be, err := backend.OpenLocal(s.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password(offlineRepoPass))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	s.repoID = r.Config().ID
	file := func(name string, data []byte) repo.Node {
		n := repo.Node{Name: name, Type: repo.NodeFile, Mode: 0o644, Size: uint64(len(data))}
		for off := 0; off < len(data); off += 1 << 20 {
			id, _, err := r.SaveBlob(ctx, repo.DataBlob, data[off:min(off+1<<20, len(data))])
			if err != nil {
				t.Fatal(err)
			}
			n.Content = append(n.Content, id)
		}
		return n
	}
	bigNode := file("big.bin", s.big)
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	s.bigPacks, _ = filepath.Glob(filepath.Join(s.repoDir, "data", "*", "*"))
	if len(s.bigPacks) == 0 {
		t.Fatal("no pack written for big.bin")
	}
	dirNode := func(name string, nodes ...repo.Node) repo.Node {
		tr := &repo.Tree{Nodes: nodes}
		tr.Sort()
		id, err := r.SaveTree(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		return repo.Node{Name: name, Type: repo.NodeDir, Mode: 0o755 | uint32(os.ModeDir), Subtree: &id}
	}
	fstab := "UUID=" + offlineUUID + " / ext4 errors=remount-ro 0 1\n"
	tr := &repo.Tree{Nodes: []repo.Node{
		dirNode("etc", file("fstab", []byte(fstab)), file("hostname", []byte("bzt-offline\n"))),
		dirNode("srv", bigNode, file("note.txt", []byte("restored without a console\n"))),
	}}
	tr.Sort()
	root, err := r.SaveTree(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	lay := &repo.SystemLayout{OS: "Debian GNU/Linux 13", Hostname: "bzt-offline", Arch: "amd64",
		Disks: []repo.SystemDisk{{Name: "sda", Size: offlineDiskSize, SectorSize: 512, Table: "none",
			Partitions: []repo.SystemPartition{{Number: 0, Size: offlineDiskSize, Content: "fs"}}}},
		FileSystems: []repo.SystemFS{{Device: "sda", Type: "ext4", UUID: offlineUUID, MountPoint: "/", Size: offlineDiskSize, Used: 32 << 20}},
	}
	if _, err := r.SaveSnapshot(ctx, &repo.Snapshot{Time: time.Now().UTC(), Hostname: "bzt-offline", Tree: root, System: lay}); err != nil {
		t.Fatal(err)
	}
	sealed, err := accesspkg.SealAccessPackage(&accesspkg.AccessPackage{Created: time.Now().UTC(), CreatedBy: "test",
		Repositories: []accesspkg.AccessRepo{{Name: "local", Location: s.repoDir, Password: offlineRepoPass, RepoID: s.repoID}}}, s.passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(s.pkg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.pkg, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(s.target)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(offlineDiskSize); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return s
}

// runProgram runs the recovery program's run() with args and the access
// package passphrase in the environment, as on the recovery medium.
func runProgram(t *testing.T, passphrase string, args ...string) error {
	t.Helper()
	old := os.Args
	t.Cleanup(func() { os.Args = old })
	os.Args = append([]string{"backupzit-recovery-linux"}, args...)
	t.Setenv("BACKUPZIT_ACCESS_PASSPHRASE", passphrase)
	t.Setenv(uilang.Env, "en") // the messages checked below are the English ones
	return run()
}

func (s *offlineSetup) args() []string {
	return []string{"--access", s.pkg, "--target", s.target, "--yes-erase-target", "--journal", s.journal}
}

func mountTarget(t *testing.T, img string) string {
	t.Helper()
	mp := t.TempDir()
	if out, err := exec.Command("mount", "-o", "loop,ro", img, mp).CombinedOutput(); err != nil { // #nosec G204 -- test image
		t.Fatalf("mount %s: %v %s", img, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("umount", mp).Run() }) // #nosec G204 -- test mount point
	return mp
}

// journal reads the keyed journal: the chain must be authenticated with
// the key of the repository password, as the program writes it.
func (s *offlineSetup) journalEntries(t *testing.T) []recovery.JournalEntry {
	t.Helper()
	es, err := recovery.ReadJournalKeyed(s.journal, recovery.JournalKey(offlineRepoPass))
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	return es
}

func TestOfflineRecoveryFromAccessPackage(t *testing.T) {
	s := newOfflineSetup(t)
	if err := runProgram(t, s.passphrase, s.args()...); err != nil {
		t.Fatalf("recovery: %v (exit status %d)", err, exitCode(err))
	}
	out, _ := exec.Command("blkid", "-p", "-o", "value", "-s", "UUID", s.target).Output() // #nosec G204 -- test image
	if got := strings.TrimSpace(string(out)); got != offlineUUID {
		t.Errorf("UUID of / = %q, want %s", got, offlineUUID)
	}
	mp := mountTarget(t, s.target)
	for name, want := range map[string][]byte{
		"etc/hostname": []byte("bzt-offline\n"),
		"srv/note.txt": []byte("restored without a console\n"),
		"srv/big.bin":  s.big,
	} {
		got, err := os.ReadFile(filepath.Join(mp, name)) // #nosec G304 -- restored test file
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, %v; want %d bytes as backed up", name, len(got), err, len(want))
		}
	}
	es := s.journalEntries(t)
	if len(es) != 1 {
		t.Fatalf("journal has %d entries, want 1", len(es))
	}
	if e := es[0]; e.Operation != "system-restore" || e.Outcome != "success" || e.RepositoryID != s.repoID || e.Target != s.target || e.Auth != "hmac-sha256" {
		t.Errorf("journal entry %+v", e)
	}
}

// Without an access package the recovery sheet is enough: the location
// and the recovery key (here the repository password) restore the same
// system, and the journal is keyed with it as with a package.
func TestOfflineRecoveryWithRecoverySheet(t *testing.T) {
	s := newOfflineSetup(t)
	t.Setenv("BACKUPZIT_PASSWORD", offlineRepoPass)
	if err := runProgram(t, "", "--repo", s.repoDir, "--target", s.target, "--yes-erase-target", "--journal", s.journal); err != nil {
		t.Fatalf("recovery: %v (exit status %d)", err, exitCode(err))
	}
	mp := mountTarget(t, s.target)
	if b, err := os.ReadFile(filepath.Join(mp, "srv/big.bin")); err != nil || !bytes.Equal(b, s.big) { // #nosec G304 -- restored test file
		t.Errorf("srv/big.bin: %d bytes, %v", len(b), err)
	}
	if es := s.journalEntries(t); len(es) != 1 || es[0].Outcome != "success" || es[0].RepositoryID != s.repoID {
		t.Errorf("journal %+v", es)
	}
}

// A wrong recovery key says so and writes nothing.
func TestOfflineRecoveryWithWrongRecoveryKey(t *testing.T) {
	s := newOfflineSetup(t)
	t.Setenv("BACKUPZIT_PASSWORD", "not the key")
	err := runProgram(t, "", "--repo", s.repoDir, "--target", s.target, "--yes-erase-target", "--journal", s.journal)
	if err == nil || !strings.Contains(err.Error(), "The password or recovery key is wrong") || exitCode(err) != 1 {
		t.Fatalf("got %v (exit status %d)", err, exitCode(err))
	}
	head := make([]byte, 1<<20)
	f, ferr := os.Open(s.target)
	if ferr != nil {
		t.Fatal(ferr)
	}
	_, _ = f.Read(head)
	_ = f.Close()
	if !bytes.Equal(head, make([]byte, len(head))) {
		t.Error("the target was written")
	}
	if _, serr := os.Stat(s.journal); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("journal written without a restore: %v", serr)
	}
}

// A wrong passphrase opens nothing and writes nothing: not the target,
// not the journal.
func TestOfflineRecoveryWrongPassphrase(t *testing.T) {
	s := newOfflineSetup(t)
	err := runProgram(t, "wrong passphrase", s.args()...)
	if err == nil {
		t.Fatal("a wrong passphrase opened the access package")
	}
	if exitCode(err) != 1 {
		t.Errorf("exit status %d, want 1", exitCode(err))
	}
	head := make([]byte, 1<<20)
	f, ferr := os.Open(s.target)
	if ferr != nil {
		t.Fatal(ferr)
	}
	_, _ = f.Read(head)
	_ = f.Close()
	if !bytes.Equal(head, make([]byte, len(head))) {
		t.Error("the target was written")
	}
	if _, serr := os.Stat(s.journal); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("journal written without a restore: %v", serr)
	}
}

// A pack lost on the storage: the system is restored, but without the
// file whose data is gone. The program must not report success: exit
// status 3 (incomplete), and the journal says "warning" and names the file.
func TestOfflineRecoveryLostPackIsIncomplete(t *testing.T) {
	s := newOfflineSetup(t)
	for _, p := range s.bigPacks {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	err := runProgram(t, s.passphrase, s.args()...)
	if err == nil {
		t.Fatal("a restore without the data of srv/big.bin reported success")
	}
	if got := exitCode(err); got != recovery.ExitIncomplete {
		t.Fatalf("exit status %d (%v), want %d", got, err, recovery.ExitIncomplete)
	}
	mp := mountTarget(t, s.target)
	if b, err := os.ReadFile(filepath.Join(mp, "etc/hostname")); err != nil || string(b) != "bzt-offline\n" { // #nosec G304 -- restored test file
		t.Errorf("hostname %q %v: the rest of the system must be restored", b, err)
	}
	es := s.journalEntries(t)
	// The file as the restored system has it, not below the temporary
	// mount point of the restore.
	if len(es) != 1 || es[0].Outcome != "warning" || !strings.HasPrefix(es[0].Message, "/srv/big.bin: ") {
		t.Errorf("journal %+v: want one warning that names /srv/big.bin", es)
	}
}
