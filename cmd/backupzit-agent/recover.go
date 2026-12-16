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

// cmdRecover finds the finished folders of an interrupted file backup that
// wrote no snapshot (#151) and shows them (default), restores their
// complete files into a folder (--restore, writes nothing to the
// repository) or adds them as one snapshot (--save). The flow lives in
// internal/agent (RecoverFlow); this file parses, prints and locks.
func cmdRecover(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("recover", flag.ExitOnError)
	rf := addRepoFlags(fs)
	restoreTo := fs.String("restore", "", "restore the complete files of the recovered folders into this directory (nothing is written to the repository)")
	save := fs.Bool("save", false, "add the recovered folders to the repository as one snapshot tagged recovered, incomplete")
	host := fs.String("host", "", "host name of the saved snapshot (default: this computer's)")
	var paths, roots multiFlag
	fs.Var(&paths, "path", "source path recorded in the saved snapshot (repeatable)")
	fs.Var(&roots, "root", "only this recovered folder (recovered-<id> or the start of its id; repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: backupzit-agent recover [options] [--restore <dir> | --save]")
		fmt.Fprintln(os.Stderr, "Finds the folders an interrupted file backup finished although it saved no snapshot.")
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fs.Usage()
		return errors.New("unexpected arguments")
	}
	if *restoreTo != "" && *save {
		return errors.New("use either --restore or --save")
	}
	if *save && rf.asOf != "" {
		return errors.New("--save writes to the repository; it cannot be combined with --as-of")
	}
	r, err := rf.open(ctx)
	if err != nil {
		return err
	}
	defer r.Close()
	unlock, err := lockShared(ctx, rf, r, !*save)
	if err != nil {
		return err
	}
	defer unlock()
	if *save && *host == "" {
		*host, _ = os.Hostname()
	}
	out, err := agent.RecoverFlow(ctx, r, agent.RecoverFlowOptions{
		Verify: *save, Roots: roots, RestoreTo: *restoreTo, Save: *save,
		Hostname: *host, Paths: paths, Version: version,
	})
	if out != nil && out.Result != nil {
		printRecovered(out.Result)
	}
	if out != nil && out.Restored != nil {
		st := out.Restored
		fmt.Printf("restored %d files, %d dirs, %s into %s in %s\n", st.Files, st.Dirs, humanBytes(st.Bytes), *restoreTo, st.Duration.Round(time.Millisecond))
		for _, e := range st.Errors {
			fmt.Println("  ", e)
		}
	}
	if err != nil {
		return err
	}
	if out.Saved != nil {
		sn := out.Saved
		fmt.Printf("saved snapshot %s (tags %s): %d files, %s\n", sn.ID.Short(), strings.Join(sn.Tags, ", "), sn.Stats.Files, humanBytes(sn.Stats.Bytes))
		return nil
	}
	fmt.Println("nothing was written; restore the files with --restore <dir> or keep them as a snapshot with --save")
	fmt.Println("the data stays on the storage only until the next prune of this repository; a prune keeps the folders a backup of agent 0.73 or newer noted for 7 days")
	return nil
}

func printRecovered(res *repo.RecoverResult) {
	if res.OtherLock != "" {
		fmt.Fprintf(cliWarn, "warning: another client uses the repository (%s): the data of a backup that is still running looks interrupted too\n", res.OtherLock)
	}
	how := "from their headers"
	if res.Verified {
		how = "verified"
	}
	fmt.Printf("%d packs no index names (%s), %d folder listings read", res.UnindexedPacks, how, res.Trees)
	if res.UnreadableTrees > 0 {
		fmt.Printf(", %d unreadable", res.UnreadableTrees)
	}
	fmt.Println()
	for _, d := range res.DamagedPacks {
		fmt.Println("damaged, skipped:", d)
	}
	if res.MapBlobs > 0 {
		fmt.Printf("%d block maps of disk image or VM backups are among them: those cannot be recovered without their snapshot\n", res.MapBlobs)
	}
	fmt.Printf("%d finished folders of interrupted backups\n", len(res.Roots))
	for _, root := range res.Roots {
		name := root.Name
		if root.Path != "" {
			name = root.Path + " (" + root.Name + ")"
		}
		fmt.Printf("  %s  %d folders, %d files, %s", name, root.Folders, root.Files, humanBytes(root.Bytes))
		if root.IncompleteFiles > 0 {
			fmt.Printf("; %d incomplete files left out", root.IncompleteFiles)
		}
		if root.UnreadableFolders > 0 {
			fmt.Printf("; %d unreadable folders left out", root.UnreadableFolders)
		}
		fmt.Println()
		if len(root.FirstNames) > 0 {
			fmt.Printf("      contains: %s\n", strings.Join(root.FirstNames, ", "))
		}
		for _, p := range root.Incomplete {
			fmt.Printf("      incomplete: %s\n", p)
		}
		if root.IncompleteFiles > uint64(len(root.Incomplete)) {
			fmt.Printf("      and %d more incomplete files\n", root.IncompleteFiles-uint64(len(root.Incomplete)))
		}
	}
}
