package server

import (
	"context"
	"net/http"

	"github.com/max-zit/backupzit/internal/storagecfg"
)

var errUploadsRange = storagecfg.ErrUploadsRange
var errUploadsKind = storagecfg.ErrUploadsKind

func checkUploads(kind string, n int) (int, error) {
	return storagecfg.CheckUploads(kind, n)
}

func parseUploads(v string) (int, error) {
	return storagecfg.ParseUploads(v)
}

// SetTargetUploads changes the upload count of an S3 or Azure target. The
// next backup, copy or restore uses it; running ones keep theirs.
func (s *Store) SetTargetUploads(ctx context.Context, id int64, n int) error {
	t, err := s.GetTarget(ctx, id)
	if err != nil {
		return err
	}
	if !storagecfg.ObjectStore(t.Kind) {
		return errUploadsKind
	}
	if n, err = checkUploads(t.Kind, n); err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE storage_targets SET uploads=$2 WHERE id=$1`, id, n)
	return err
}

func (s *Server) handleTargetUploads(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := pathID(r)
	n, err := parseUploads(r.FormValue("uploads"))
	if err == nil {
		err = s.store.SetTargetUploads(r.Context(), id, n)
	}
	if err != nil {
		redirectErr(w, r, "/targets", err)
		return
	}
	t, err := s.store.GetTarget(r.Context(), id)
	if err != nil {
		redirectErr(w, r, "/targets", err)
		return
	}
	s.audit(r, "storage.uploads", "%s: %d uploads at once", t.Name, t.UploadCount())
	redirectMsg(w, r, "/targets", "Saved. The next backups, copies and restores on this storage use the new upload count.")
}
