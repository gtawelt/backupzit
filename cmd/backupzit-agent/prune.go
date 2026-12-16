package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/agent"
	"github.com/max-zit/backupzit/internal/repo"
)

// Removing snapshots and pruning a repository from the command line (#98),
// for repositories no console manages: a snapshot that needs lost data
// after a repair, or packs no backup uses after a backup failed on a full
// storage, stayed for good there. The console does both for the
// repositories it manages, and its restore points would point at
// snapshots removed here. The flows live in internal/agent (PruneFlow,
// SnapshotRemoveFlow); this file parses and prints.

// consoleNote is said by both commands: the console's records must not
// point at snapshots that are gone.
const consoleNote = "For a repository the BackupZit console manages, remove backups in the console: its restore points would otherwise point at removed snapshots. The console's retention also prunes its repositories after each backup."

// cliLockWait is how long the commands wait for a lock held by another
// backup, prune or check before they refuse (repair waits as long).
var cliLockWait = time.Minute

// removalTarget builds the agent's removal target from the repo flags.
func removalTarget(rf *repoFlags) agent.RemovalTarget {
	return agent.RemovalTarget{
		Location:   rf.location,
		S3LockDays: rf.opts.S3LockDays,
		ReadOnly:   rf.asOf != "",
		Open:       rf.open,
		LockWait:   cliLockWait,
	}
}

// pruneSummary describes what a prune did or, in a dry run, would do.
func pruneSummary(st *repo.PruneStats, dry bool) string {
	if dry {
		if st.PacksDeleted == 0 && st.PacksRepacked == 0 {
			return "would free nothing: every pack holds data the backups use"
		}
		return fmt.Sprintf("would free about %s (%d packs to delete, %d to repack)", humanBytes(st.BytesFreed), st.PacksDeleted, st.PacksRepacked)
	}
	s := fmt.Sprintf("freed %s (%d packs deleted, %d repacked)", humanBytes(st.BytesFreed), st.PacksDeleted, st.PacksRepacked)
	if st.PacksSkipped > 0 {
		s += fmt.Sprintf("; %d packs could not be read and stay as they are, run prune again later (%s)", st.PacksSkipped, st.SkipReason)
	}
	return s
}

// printPruneNotes says what else a prune found.
func printPruneNotes(st *repo.PruneStats, dry bool) {
	verb := "are"
	if dry {
		verb = "would be"
	}
	if st.PacksRestored > 0 {
		fmt.Printf("%d packs were not in the index but hold data the backups use: they %s indexed again\n", st.PacksRestored, verb)
	}
	if st.PacksUnchecked > 0 {
		fmt.Printf("%d packs are not in the index, may hold data the backups use and could not be verified now: they stay\n", st.PacksUnchecked)
	}
	if st.PacksGone > 0 {
		fmt.Printf("%d packs in the index are no longer on the storage and hold no data the backups use: they %s taken out of the index\n", st.PacksGone, verb)
	}
}

func cmdSnapshot(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "remove" {
		return errors.New("usage: backupzit-agent snapshot remove --repo <repo> [--yes] <snapshot-id>...")
	}
	return cmdSnapshotRemove(ctx, args[1:])
}

// cmdSnapshotRemove removes snapshots and frees the space only they used.
// Without --yes it only tells what would go.
func cmdSnapshotRemove(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("snapshot remove", flag.ExitOnError)
	rf := addRepoFlags(fs)
	yes := fs.Bool("yes", false, "remove the snapshots and free the space only they used (without it, only shows what would go)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: backupzit-agent snapshot remove [options] [--yes] <snapshot-id>...")
		fmt.Fprintln(os.Stderr, "Removes snapshots of a repository no console manages and frees the space only they used.")
		fmt.Fprintln(os.Stderr, "Without --yes it only shows what would be removed and how much space it would free.")
		fmt.Fprintln(os.Stderr, consoleNote)
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)
	if fs.NArg() == 0 {
		fs.Usage()
		return errors.New("no snapshot given")
	}
	for _, ref := range fs.Args() {
		if strings.HasPrefix(ref, "-") {
			return fmt.Errorf("%s: give the options before the snapshot IDs; nothing was removed", ref)
		}
		if ref == "latest" || len(ref) < 8 {
			return fmt.Errorf("snapshot %q: give the snapshot's ID (at least its first 8 characters, as in the snapshots list)", ref)
		}
	}
	dry := !*yes
	verb := "removing"
	if dry {
		verb = "would remove"
	}
	res, err := agent.SnapshotRemoveFlow(ctx, removalTarget(rf), fs.Args(), dry,
		func(m string) { fmt.Println("  " + m) },
		func(info agent.RemovedSnapshot) {
			job := ""
			if info.Job != "" {
				job = " (made by console job " + info.Job + ")"
			}
			fmt.Printf("%s snapshot %s of %s from %s%s\n", verb, info.ShortID, info.Hostname, info.Time.Local().Format("2006-01-02 15:04"), job)
		},
		func(console bool) {
			if console {
				fmt.Println("warning:", consoleNote)
			}
		})
	if err != nil {
		return err
	}
	if dry {
		fmt.Printf("removing %d snapshots %s\n", len(res.Snapshots), pruneSummary(res.Stats, true))
		printPruneNotes(res.Stats, true)
		fmt.Println("run again with --yes to remove them and free the space")
		return nil
	}
	fmt.Printf("removed %d snapshots, %s\n", len(res.Snapshots), pruneSummary(res.Stats, false))
	printPruneNotes(res.Stats, false)
	return nil
}

// cmdPrune deletes the data no snapshot uses. Without --yes (or with
// --dry-run) it only tells how much it would free.
func cmdPrune(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("prune", flag.ExitOnError)
	rf := addRepoFlags(fs)
	yes := fs.Bool("yes", false, "delete the data no snapshot uses")
	dryRun := fs.Bool("dry-run", false, "only show what would be deleted and how much space it would free (the default without --yes)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: backupzit-agent prune [options] [--dry-run | --yes]")
		fmt.Fprintln(os.Stderr, "Deletes the data no snapshot uses (packs left by a failed backup, data of removed snapshots).")
		fmt.Fprintln(os.Stderr, "Without --yes it only shows what would be deleted and how much space it would free.")
		fmt.Fprintln(os.Stderr, consoleNote)
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		fs.Usage()
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if *yes && *dryRun {
		return errors.New("give either --dry-run or --yes")
	}
	dry := !*yes
	st, err := agent.PruneFlow(ctx, removalTarget(rf), dry, func(m string) { fmt.Println("  " + m) })
	if err != nil {
		return err
	}
	fmt.Printf("%d snapshots, %d packs: %s\n", st.Snapshots, st.PacksTotal, pruneSummary(st, dry))
	printPruneNotes(st, dry)
	if dry && (st.PacksDeleted > 0 || st.PacksRepacked > 0 || st.PacksGone > 0 || st.PacksRestored > 0) {
		fmt.Println("run again with --yes to free it")
	}
	return nil
}
