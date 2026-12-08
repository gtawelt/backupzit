package server

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/max-zit/backupzit/internal/api"
)

// The run page of a backup offers to delete its restore point, so deleting
// a single backup does not need the storage pages. The same rules apply
// as there (they are checked by the same code): password or two-factor
// code, four-eyes approval, no deletion while retention is paused or a VM
// runs from a backup in the repository, a VM backup of several VMs goes
// with all of them, and database backups of an existing job stay for its
// retention. On storage the console cannot reach, the agent deletes it.

// deletablePoint tells whether the run page offers to delete the run's
// restore point.
func deletablePoint(run Run) bool {
	if run.TargetID == nil || run.SnapshotID == "" || run.Expired {
		return false
	}
	if run.Status != api.StatusSuccess && run.Status != api.StatusWarning {
		return false
	}
	switch run.Kind {
	case api.KindBackup, api.KindImageBackup, api.KindSystemBackup, api.KindVMBackup, api.KindCopy, api.KindSQLBackup, api.KindSQLLog:
		return true
	}
	return false
}

func (s *Server) handleRunDeletePoint(w http.ResponseWriter, r *http.Request, user string) {
	ctx := r.Context()
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	back := fmt.Sprintf("/runs/%d", id)
	l := requestLanguage(r)
	run, err := s.store.GetRun(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !deletablePoint(run) {
		redirectErr(w, r, back, errors.New(l.T(errPointGone.Error())))
		return
	}
	t, err := s.store.GetTarget(ctx, *run.TargetID)
	if err != nil {
		redirectErr(w, r, back, errors.New(l.T(errPointGone.Error())))
		return
	}
	_ = r.ParseForm()
	runs := []int64{id}
	// A VM backup (or a copy of one) follows the rules of the VM backups
	// page, every other backup those of the backups page.
	_, names, err := s.store.vmDeletePoints(ctx, t.ID, vmDelete{Runs: runs})
	if err == nil {
		d := vmDelete{Runs: runs, VM: names}
		if err := s.confirmIdentity(r); err != nil {
			redirectErr(w, r, back, errors.New(l.T(err.Error())))
			return
		}
		if s.needsApproval(w, r, back, "storage.vm_delete", t.ID, fmt.Sprintf("%s: %s (%d)", t.Name, d.VM, len(d.Runs)), d) {
			return
		}
		msg, err := s.startVMDelete(ctx, t, d, user, s.guard.ClientIP(r))
		if err != nil {
			redirectErr(w, r, back, errors.New(errorIn(l, err)))
			return
		}
		redirectMsg(w, r, back, l.T(msg))
		return
	}
	if !errors.Is(err, errPointGone) {
		redirectErr(w, r, back, errors.New(errorIn(l, err)))
		return
	}
	_, names, err = s.store.backupDeletePoints(ctx, t.ID, backupDelete{Runs: runs})
	if err != nil {
		redirectErr(w, r, back, errors.New(errorIn(l, err)))
		return
	}
	d := backupDelete{Runs: runs, Job: names}
	if err := s.confirmIdentity(r); err != nil {
		redirectErr(w, r, back, errors.New(l.T(err.Error())))
		return
	}
	if s.needsApproval(w, r, back, "storage.backup_delete", t.ID, fmt.Sprintf("%s: %s (%d)", t.Name, d.Job, len(d.Runs)), d) {
		return
	}
	msg, err := s.startBackupDelete(ctx, t, d, user, s.guard.ClientIP(r))
	if err != nil {
		redirectErr(w, r, back, errors.New(errorIn(l, err)))
		return
	}
	redirectMsg(w, r, back, l.T(msg))
}
