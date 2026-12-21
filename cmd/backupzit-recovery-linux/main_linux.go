//go:build linux

// Command backupzit-recovery-linux restores a Linux system from a BackupZit
// repository on the recovery medium, without a console, server or database.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/max-zit/backupzit/internal/accesspkg"
	"github.com/max-zit/backupzit/internal/linuxrecovery"
	"github.com/max-zit/backupzit/internal/recovery"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/restorer"
	"github.com/max-zit/backupzit/internal/sysbackup"
	"github.com/max-zit/backupzit/internal/units"
)

var version = "dev"

type multiFlag map[string]string

func (m multiFlag) String() string {
	var parts []string
	for name, target := range m {
		parts = append(parts, name+"="+target)
	}
	return strings.Join(parts, ",")
}

func (m multiFlag) Set(v string) error {
	name, target, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(target) == "" {
		return errors.New("use NAME=DEVICE, e.g. sdc=/dev/sdc")
	}
	m[name] = target
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "backupzit-recovery-linux:", err)
		os.Exit(1)
	}
}

func run() error {
	fs := flag.NewFlagSet("backupzit-recovery-linux", flag.ContinueOnError)
	accessPath := fs.String("access", "", "access package (*.bzaccess); without it the recovery medium is searched")
	repoIndex := fs.Int("repository", 0, "1-based repository number in the access package")
	snapshot := fs.String("snapshot", "latest", "system snapshot ID or latest")
	target := fs.String("target", "", "empty disk, logical volume or image file to restore onto")
	disk := fs.String("disk", "", "source disk in the backup (default: the disk that holds /)")
	var more multiFlag = map[string]string{}
	fs.Var(more, "disk-target", "restore another disk of the backup as NAME=DEVICE (repeatable)")
	newHW := fs.Bool("new-hardware", false, "adapt the restored system to different hardware")
	rebuild := fs.Bool("rebuild-initramfs", false, "rebuild the initramfs with all drivers")
	confirm := fs.Bool("yes-erase-target", false, "confirm that the target is erased without a typed confirmation")
	journal := fs.String("journal", "", "append a hash-chained recovery record to this file")
	list := fs.Bool("list", false, "list system snapshots and disks, then exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Offline Linux system recovery. It reads the repository directly and needs no BackupZit console.")
		fmt.Fprintln(fs.Output(), "Usage: backupzit-recovery-linux [--access FILE] [--repository N] [--snapshot ID|latest] --target DEVICE")
		fs.PrintDefaults()
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	ctx := context.Background()
	in := bufio.NewReader(os.Stdin)
	path, err := choosePackage(*accessPath, in)
	if err != nil {
		return err
	}
	pass, err := readPassphrase()
	if err != nil {
		return err
	}
	blob, err := accesspkg.ReadAccessPackageFile(path)
	if err != nil {
		return err
	}
	pkg, err := accesspkg.OpenAccessPackage(blob, pass)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if len(pkg.Repositories) == 0 {
		return fmt.Errorf("%s contains no repository", path)
	}
	i, err := chooseRepository(pkg.Repositories, *repoIndex, in)
	if err != nil {
		return err
	}
	entry := pkg.Repositories[i]
	src, cleanup, err := recovery.SourceFromAccess(entry, os.TempDir())
	if err != nil {
		return err
	}
	defer cleanup()
	fmt.Printf("Opening %s ...\n", src.Location)
	session, err := recovery.Open(ctx, src)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()

	snaps, err := linuxrecovery.SystemSnapshots(ctx, session.Repo)
	if err != nil {
		return err
	}
	if len(snaps) == 0 {
		return fmt.Errorf("%w in %s", linuxrecovery.ErrNoSystemSnapshots, src.Location)
	}
	if *list {
		printSnapshots(snaps)
		disks, err := sysbackup.ListDisks(ctx)
		if err != nil {
			return err
		}
		printTargets(linuxrecovery.UsableTargets(disks))
		return nil
	}
	ref := strings.TrimSpace(*snapshot)
	var sn = snaps[0]
	if ref != "" && !strings.EqualFold(ref, "latest") {
		sn, err = linuxrecovery.FindSystemSnapshot(ctx, session.Repo, ref)
		if err != nil {
			printSnapshots(snaps)
			return err
		}
	}
	printSnapshot(sn)

	dst := strings.TrimSpace(*target)
	if dst == "" {
		disks, err := sysbackup.ListDisks(ctx)
		if err != nil {
			return err
		}
		usable := linuxrecovery.UsableTargets(disks)
		if len(usable) == 0 {
			return errors.New("no empty, writable whole disk was found")
		}
		printTargets(usable)
		line, err := prompt(in, fmt.Sprintf("Target disk [1-%d] (or path): ", len(usable)))
		if err != nil {
			return err
		}
		if n, convErr := strconv.Atoi(line); convErr == nil && n >= 1 && n <= len(usable) {
			dst = usable[n-1].Path
		} else {
			dst = line
		}
	}
	if dst == "" {
		return errors.New("no target disk was chosen")
	}
	if !*confirm {
		fmt.Printf("This erases %s completely. Type ERASE to continue: ", dst)
		line, err := readLine(in)
		if err != nil {
			return err
		}
		if line != "ERASE" {
			return errors.New("not confirmed; nothing was written")
		}
	}
	last := time.Time{}
	res, err := linuxrecovery.Restore(ctx, session.Repo, sn, linuxrecovery.RestoreRequest{
		Target: dst, Disk: strings.TrimSpace(*disk), Disks: map[string]string(more),
		NewHardware: *newHW, RebuildInitramfs: *rebuild,
		Log: func(s string) { fmt.Println(" ", s) },
		Progress: func(_ string, st *restorer.Stats) {
			if time.Since(last) < 5*time.Second {
				return
			}
			last = time.Now()
			fmt.Printf("  %d files, %s\n", st.Files, units.Bytes(st.Bytes, false))
		},
	})
	if *journal != "" {
		outcome, message := "success", ""
		if err != nil {
			outcome, message = "failed", err.Error()
		} else if len(res.Errors) > 0 {
			outcome, message = "warning", strings.Join(res.Errors, "; ")
		}
		entry := recovery.JournalEntry{Operation: "system-restore",
			RepositoryID: session.Repo.Config().ID, SnapshotID: sn.ID.String(), Target: dst,
			Outcome: outcome, Message: message}
		var jerr error
		if key := recovery.JournalKey(src.Password); len(key) > 0 {
			jerr = recovery.AppendJournalKeyed(*journal, entry, time.Time{}, key)
		} else {
			jerr = recovery.AppendJournal(*journal, entry, time.Time{})
		}
		if jerr != nil {
			fmt.Fprintln(os.Stderr, "journal:", jerr)
			if err == nil {
				return fmt.Errorf("restore finished, but the journal could not be written: %w", jerr)
			}
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("Restored %s onto %s: %d files, %s; boot: %s\n", sn.System.OS, dst, res.Files, units.Bytes(res.Bytes, false), res.Boot)
	for _, note := range append(res.Notes, res.Errors...) {
		fmt.Println("  note:", note)
	}
	return nil
}

func choosePackage(path string, in *bufio.Reader) (string, error) {
	if strings.TrimSpace(path) != "" {
		return path, nil
	}
	infos := accesspkg.FindAccessPackages(packageRoots())
	switch len(infos) {
	case 0:
		return "", errors.New("no access package (*.bzaccess in backupzit/) found; pass --access FILE")
	case 1:
		return infos[0].Path, nil
	}
	fmt.Println("Access packages:")
	for i, info := range infos {
		fmt.Printf("  %d) %s  (%s)\n", i+1, info.Path, info.Created.Local().Format("2006-01-02 15:04"))
	}
	line, err := prompt(in, fmt.Sprintf("Package [1-%d]: ", len(infos)))
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(infos) {
		return "", errors.New("invalid package number")
	}
	return infos[n-1].Path, nil
}

func packageRoots() []string {
	roots := []string{"/", "/run/live/medium", "/run/backupzit-recovery"}
	for _, pattern := range []string{"/media/*", "/media/*/*", "/mnt/*", "/mnt/*/*"} {
		m, _ := filepath.Glob(pattern)
		roots = append(roots, m...)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		root = filepath.Clean(root)
		if seen[root] {
			continue
		}
		if fi, err := os.Stat(root); err == nil && fi.IsDir() {
			seen[root] = true
			out = append(out, root)
		}
	}
	return out
}

func readPassphrase() (string, error) {
	if p := os.Getenv("BACKUPZIT_ACCESS_PASSPHRASE"); p != "" {
		return p, nil
	}
	fd := int(os.Stdin.Fd()) // #nosec G115 -- file descriptor
	if !term.IsTerminal(fd) {
		return "", errors.New("no passphrase: set BACKUPZIT_ACCESS_PASSPHRASE or run in a terminal")
	}
	fmt.Fprint(os.Stderr, "Access package passphrase: ")
	p, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return string(p), nil
}

func chooseRepository(repos []accesspkg.AccessRepo, index int, in *bufio.Reader) (int, error) {
	n := len(repos)
	if n == 1 && index == 0 {
		return 0, nil
	}
	if index < 1 || index > n {
		if index != 0 {
			return 0, fmt.Errorf("--repository %d does not exist in this package (1-%d)", index, n)
		}
		fmt.Println("Repositories in this access package:")
		for i, r := range repos {
			fmt.Printf("  %d) %s  %s\n", i+1, r.Name, r.Location)
		}
		line, err := prompt(in, fmt.Sprintf("Repository [1-%d]: ", n))
		if err != nil {
			return 0, err
		}
		chosen, err := strconv.Atoi(line)
		if err != nil || chosen < 1 || chosen > n {
			return 0, errors.New("invalid repository number")
		}
		return chosen - 1, nil
	}
	return index - 1, nil
}

func prompt(in *bufio.Reader, q string) (string, error) {
	fmt.Print(q)
	return readLine(in)
}

func readLine(in *bufio.Reader) (string, error) {
	s, err := in.ReadString('\n')
	if err != nil && s == "" {
		return "", errors.New("no input")
	}
	return strings.TrimSpace(s), nil
}

func printSnapshot(sn *repo.Snapshot) {
	fmt.Printf("System backup %s from %s: %s (%s)\n", sn.ID.Short(), sn.Time.Local().Format("2006-01-02 15:04"), sn.System.OS, sn.System.Hostname)
	for _, d := range sn.System.Disks {
		fmt.Printf("  backup disk %s: %s, %s\n", d.Name, d.Model, units.Bytes(d.Size, false))
	}
}

func printSnapshots(snaps []*repo.Snapshot) {
	for _, sn := range snaps {
		fmt.Printf("  %s  %s  %s  %s\n", sn.ID.Short(), sn.Time.Local().Format("2006-01-02 15:04"), sn.System.Hostname, sn.System.OS)
	}
}

func printTargets(disks []sysbackup.BlockDisk) {
	for i, d := range disks {
		fmt.Printf("  %d) %s  %s  %s\n", i+1, d.Path, units.Bytes(d.Size, false), strings.TrimSpace(d.Model))
	}
}
