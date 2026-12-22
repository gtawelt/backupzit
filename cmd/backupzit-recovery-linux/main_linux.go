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
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/accesspkg"
	"github.com/max-zit/backupzit/internal/linuxrecovery"
	"github.com/max-zit/backupzit/internal/recovery"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/restorer"
	"github.com/max-zit/backupzit/internal/sysbackup"
	"github.com/max-zit/backupzit/internal/uilang"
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
		return errors.New(t("NAME=GERÄT angeben, z. B. sdc=/dev/sdc", "use NAME=DEVICE, e.g. sdc=/dev/sdc"))
	}
	m[name] = target
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "backupzit-recovery-linux:", err)
		os.Exit(exitCode(err))
	}
}

// exitCode is recovery.ExitIncomplete for a restore that recreated the
// disks but not every file (as the agent's image and system restores do),
// so a script can tell it from success and from failure; else 1.
func exitCode(err error) int {
	if errors.Is(err, sysbackup.ErrIncomplete) {
		return recovery.ExitIncomplete
	}
	return 1
}

func run() error {
	// The language first, so even a wrong command line is answered in it;
	// --lang=xx is read here, --lang xx after the flags are parsed.
	lang = uilang.Detect(os.Args[1:], os.Getenv(uilang.Env), uilang.System)
	// "say NAME ARG..." prints a text of the medium's start script (see
	// sayTexts); it is not offered in the help, only the script uses it.
	if len(os.Args) > 1 && os.Args[1] == "say" {
		if len(os.Args) < 3 {
			return errors.New("say: no text name")
		}
		return say(os.Stdout, os.Args[2], os.Args[3:])
	}
	// "network" sets a fixed address (the start script's 'network').
	if len(os.Args) > 1 && os.Args[1] == "network" {
		return networkCommand(os.Stdout)
	}
	fs := flag.NewFlagSet("backupzit-recovery-linux", flag.ContinueOnError)
	langFlag := fs.String("lang", "", "language of the texts: "+strings.Join(uilang.Languages, ", ")+" (default: BACKUPZIT_LANG, then the locale)")
	accessPath := fs.String("access", "", "access package (*.bzaccess); without it the recovery medium is searched")
	repoLoc := fs.String("repo", "", "repository location, opened with the recovery sheet instead of an access package (BACKUPZIT_PASSWORD and the storage variables the sheet names, or asked)")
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
		fmt.Fprintln(fs.Output(), t("Offline-Wiederherstellung eines Linux-Systems. Sie liest das Repository direkt und braucht keine BackupZit-Konsole.",
			"Offline Linux system recovery. It reads the repository directly and needs no BackupZit console."))
		fmt.Fprintln(fs.Output(), "Usage: backupzit-recovery-linux [--access FILE [--repository N] | --repo LOCATION] [--snapshot ID|latest] --target DEVICE")
		fs.PrintDefaults()
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		return err
	}
	if *langFlag != "" {
		lang = uilang.Detect([]string{"--lang=" + *langFlag}, os.Getenv(uilang.Env), uilang.System)
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	ctx := context.Background()
	ask := newAsker()
	in := ask.in
	src, cleanup, err := chooseSource(ask, *accessPath, *repoLoc, *repoIndex)
	if err != nil {
		return err
	}
	defer cleanup()
	if src.Location == "" {
		return nil // stopped: the start script offers the console next
	}
	fmt.Print(tf("%s wird geöffnet ...\n", "Opening %s ...\n", src.Location))
	session, err := openSource(ctx, ask, src)
	if err != nil {
		return err
	}
	src = session.Source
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
	printSnapshot(os.Stdout, sn)

	dst := strings.TrimSpace(*target)
	if dst == "" {
		disks, err := sysbackup.ListDisks(ctx)
		if err != nil {
			return err
		}
		usable := linuxrecovery.UsableTargets(disks)
		if len(usable) == 0 {
			return errors.New(t("keine leere, beschreibbare ganze Platte gefunden", "no empty, writable whole disk was found"))
		}
		printTargets(usable)
		line, err := prompt(in, tf("Zielplatte [1-%d] (oder Pfad): ", "Target disk [1-%d] (or path): ", len(usable)))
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
		return errors.New(t("keine Zielplatte gewählt", "no target disk was chosen"))
	}
	if !*confirm {
		fmt.Print(tf("Damit wird %s vollständig gelöscht. Zum Fortfahren ERASE eingeben: ", "This erases %s completely. Type ERASE to continue: ", dst))
		line, err := readLine(in)
		if err != nil {
			return err
		}
		if line != "ERASE" {
			return errors.New(t("nicht bestätigt; es wurde nichts geschrieben", "not confirmed; nothing was written"))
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
			fmt.Print(tf("  %d Dateien, %s\n", "  %d files, %s\n", st.Files, units.Bytes(st.Bytes, false)))
		},
	})
	var jerr error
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
		if key := recovery.JournalKey(src.Password); len(key) > 0 {
			jerr = recovery.AppendJournalKeyed(*journal, entry, time.Time{}, key)
		} else {
			jerr = recovery.AppendJournal(*journal, entry, time.Time{})
		}
		if jerr != nil {
			fmt.Fprintln(os.Stderr, "journal:", jerr)
		}
	}
	if err != nil {
		return err
	}
	printRestoreSummary(os.Stdout, sn.System.OS, dst, res)
	return restoreOutcome(res, jerr)
}

// restoreOutcome is the error of a system restore that ran to its end.
// Files that could not be restored leave the system incomplete, so the
// medium must not report success (exit status 0) for it; a journal that
// could not be written is an error too, but never hides an incomplete
// restore (exit status 3 wins). The summary is printed before, in both
// cases: the administrator needs the list of failed files either way.
func restoreOutcome(res *sysbackup.RestoreResult, journalErr error) error {
	if journalErr != nil {
		journalErr = fmt.Errorf("%s: %w", t("Wiederherstellung beendet, aber das Journal konnte nicht geschrieben werden",
			"restore finished, but the journal could not be written"), journalErr)
	}
	return errors.Join(res.Err(), journalErr)
}

// printRestoreSummary prints the outcome of a system restore. Errors are
// listed as errors, not as notes, and an incomplete restore does not start
// with "Restored".
func printRestoreSummary(w io.Writer, osName, dst string, res *sysbackup.RestoreResult) {
	format := t("%s auf %s wiederhergestellt: %d Dateien, %s; Start: %s\n", "Restored %s onto %s: %d files, %s; boot: %s\n")
	if len(res.Errors) > 0 {
		format = t("Wiederherstellung UNVOLLSTÄNDIG: %s auf %s: %d Dateien, %s; Start: %s\n", "Restore INCOMPLETE: %s onto %s: %d files, %s; boot: %s\n")
	}
	fmt.Fprintf(w, format, osName, dst, res.Files, units.Bytes(res.Bytes, false), res.Boot)
	for _, note := range res.Notes {
		fmt.Fprint(w, tf("  Hinweis: %s\n", "  note: %s\n", note))
	}
	for _, e := range res.Errors {
		fmt.Fprint(w, tf("  Fehler: %s\n", "  error: %s\n", e))
	}
}

// chooseSource finds the repository to restore from: the access package
// given or found on the medium, or without one the location given with
// --repo or chosen here, opened with the recovery sheet of the storage
// (the recovery key and the storage account). An empty Location means the
// administrator chose to stop.
func chooseSource(ask asker, accessPath, repoLoc string, repoIndex int) (recovery.Source, func(), error) {
	none := func() {}
	if strings.TrimSpace(repoLoc) != "" {
		if strings.TrimSpace(accessPath) != "" {
			return recovery.Source{}, none, errors.New(t("--access oder --repo angeben, nicht beides", "use --access or --repo, not both"))
		}
		src, err := ask.manualSource(repoLoc)
		return src, none, err
	}
	path, err := choosePackage(accessPath, ask.in)
	if err != nil {
		return recovery.Source{}, none, err
	}
	if path != "" {
		return packageSource(ask, path, repoIndex)
	}
	fmt.Fprintln(ask.out, t("Kein Zugangspaket gefunden (*.bzaccess in einem Ordner backupzit): Das Wiederherstellungsblatt des Speichers genügt.",
		"No access package found (*.bzaccess in a backupzit folder): the recovery sheet of the storage is enough."))
	loc, err := ask.chooseLocation(recovery.FindLocalRepos(repoRoots(), 4))
	if err != nil || loc == "" {
		return recovery.Source{}, none, err
	}
	src, err := ask.manualSource(loc)
	return src, none, err
}

// packageSource opens the access package at path and returns the
// repository chosen in it. A local repository that is not at its path is
// looked for on the mounted disks.
func packageSource(ask asker, path string, repoIndex int) (recovery.Source, func(), error) {
	none := func() {}
	pass, err := ask.hidden(t("Passphrase des Zugangspakets: ", "Access package passphrase: "), "BACKUPZIT_ACCESS_PASSPHRASE")
	if err != nil {
		return recovery.Source{}, none, err
	}
	blob, err := accesspkg.ReadAccessPackageFile(path)
	if err != nil {
		return recovery.Source{}, none, err
	}
	pkg, err := accesspkg.OpenAccessPackage(blob, pass)
	if err != nil {
		return recovery.Source{}, none, fmt.Errorf("%s: %w", path, err)
	}
	if len(pkg.Repositories) == 0 {
		return recovery.Source{}, none, errors.New(tf("%s enthält kein Repository", "%s contains no repository", path))
	}
	i, err := chooseRepository(pkg.Repositories, repoIndex, ask.in)
	if err != nil {
		return recovery.Source{}, none, err
	}
	entry := pkg.Repositories[i]
	src, cleanup, err := recovery.SourceFromAccess(entry, os.TempDir())
	if err != nil {
		return recovery.Source{}, none, err
	}
	if dir, ok := mountedRepo(src.Location, entry.RepoID, repoRoots()); ok {
		fmt.Fprint(ask.out, tf("Repository auf einem eingehängten Datenträger gefunden: %s\n", "Repository found on a mounted disk: %s\n", dir))
		src.Location = dir
	} else if dir == "" && filepath.IsAbs(src.Location) {
		fmt.Fprint(ask.out, tf("Das Repository liegt weder unter %s noch auf einem eingehängten Datenträger.\n",
			"The repository is neither at %s nor on a mounted disk.\n", src.Location))
	}
	return src, cleanup, nil
}

// choosePackage returns the access package given, or the one found on the
// medium (asking which when there are several); "" when there is none.
func choosePackage(path string, in *bufio.Reader) (string, error) {
	if strings.TrimSpace(path) != "" {
		return path, nil
	}
	infos := accesspkg.FindAccessPackages(packageRoots())
	switch len(infos) {
	case 0:
		return "", nil
	case 1:
		return infos[0].Path, nil
	}
	fmt.Println(t("Zugangspakete:", "Access packages:"))
	for i, info := range infos {
		fmt.Printf("  %d) %s  (%s)\n", i+1, info.Path, info.Created.Local().Format("2006-01-02 15:04"))
	}
	line, err := prompt(in, tf("Paket [1-%d]: ", "Package [1-%d]: ", len(infos)))
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(infos) {
		return "", errors.New(t("ungültige Paketnummer", "invalid package number"))
	}
	return infos[n-1].Path, nil
}

// mountedRepo finds a local repository that is not at the path of its
// access package: on the recovery medium the disk with it is mounted read
// only below /mnt or /media (bz-recovery-start keeps such a disk mounted),
// not where the backed-up system had it. The repository must have the ID
// the package recorded; a package without one (from the console) takes
// the only repository whose path ends like loc. It returns loc itself (and
// false) for a URL or a path that exists, and "" when the repository is
// nowhere below roots.
func mountedRepo(loc, id string, roots []string) (string, bool) {
	if !filepath.IsAbs(loc) {
		return loc, false // sftp://, s3://, smb://, ...
	}
	if _, err := os.Stat(loc); err == nil {
		return loc, false
	}
	dir := recovery.FindLocalRepoID(roots, 4, id)
	if id == "" {
		dir = recovery.FindMovedLocalRepo(roots, 4, loc)
	}
	return dir, dir != ""
}

// repoRoots are the places of the recovery medium where a disk with a
// repository can be mounted: those searched for access packages, without
// the live system's own root.
func repoRoots() []string {
	var out []string
	for _, r := range packageRoots() {
		if r != "/" {
			out = append(out, r)
		}
	}
	return out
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

func chooseRepository(repos []accesspkg.AccessRepo, index int, in *bufio.Reader) (int, error) {
	n := len(repos)
	if n == 1 && index == 0 {
		return 0, nil
	}
	if index < 1 || index > n {
		if index != 0 {
			return 0, errors.New(tf("--repository %d gibt es in diesem Paket nicht (1-%d)", "--repository %d does not exist in this package (1-%d)", index, n))
		}
		fmt.Println(t("Repositories in diesem Zugangspaket:", "Repositories in this access package:"))
		for i, r := range repos {
			fmt.Printf("  %d) %s  %s\n", i+1, r.Name, r.Location)
		}
		line, err := prompt(in, tf("Repository [1-%d]: ", "Repository [1-%d]: ", n))
		if err != nil {
			return 0, err
		}
		chosen, err := strconv.Atoi(line)
		if err != nil || chosen < 1 || chosen > n {
			return 0, errors.New(t("ungültige Repository-Nummer", "invalid repository number"))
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
		return "", errors.New(t("keine Eingabe", "no input"))
	}
	return strings.TrimSpace(s), nil
}

// printSnapshot describes the system backup to restore and its disks (the
// model only when the backup recorded one: virtual disks often have none).
func printSnapshot(w io.Writer, sn *repo.Snapshot) {
	fmt.Fprint(w, tf("Systemsicherung %s vom %s: %s (%s)\n", "System backup %s from %s: %s (%s)\n", sn.ID.Short(), sn.Time.Local().Format("2006-01-02 15:04"), sn.System.OS, sn.System.Hostname))
	for _, d := range sn.System.Disks {
		desc := units.Bytes(d.Size, false)
		if m := strings.TrimSpace(d.Model); m != "" {
			desc = m + ", " + desc
		}
		fmt.Fprint(w, tf("  gesicherte Platte %s: %s\n", "  backup disk %s: %s\n", d.Name, desc))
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
