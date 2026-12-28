package restapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/agentcap"
	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/server/core"
)

// More REST API endpoints: one agent, its log, enabling and disabling jobs,
// storage usage, metrics and the restore start. Split out of register.go
// only to keep the handler list readable; same package, same wiring.

func registerMore(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/agents/{id}", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		a, err := d.Store.GetAgent(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return toAgentJSON(a), nil
	}))
	mux.HandleFunc("POST /api/v1/agents/{id}/log", d.Gate(core.PermAgents, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		a, err := d.Store.GetAgent(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if agentcap.Older(a.Version, agentcap.AgentLog) {
			return nil, apiErr(http.StatusConflict, "the agent (%s) cannot send its log yet; update it to %s or newer", a.Version, agentcap.AgentLog)
		}
		rid, err := d.Store.QueueAgentLog(r.Context(), a.ID)
		if err != nil {
			return nil, refused(http.StatusConflict, err)
		}
		d.Audit(r, "agent.log", "requested the log of %s", a.Hostname)
		return map[string]int64{"run_id": rid}, nil
	}))
	mux.HandleFunc("GET /api/v1/runs/{id}/log", d.Gate(core.PermAgents, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		run, err := d.Store.GetRun(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if run.Kind != api.KindAgentLog {
			return nil, apiErr(http.StatusNotFound, "run %d is not an agent log", id)
		}
		text, err := d.Store.AgentLog(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return nil, apiErr(http.StatusNotFound, "the agent has not sent its log yet (status %s)", run.Status)
		}
		return map[string]any{"run_id": id, "agent": run.Hostname, "log": text}, nil
	}))
	for _, x := range []struct {
		path    string
		enabled bool
	}{{"enable", true}, {"disable", false}} {
		mux.HandleFunc("POST /api/v1/jobs/{id}/"+x.path, d.Gate(core.PermJobs, func(w http.ResponseWriter, r *http.Request) (any, error) {
			id, err := pathInt(r, "id")
			if err != nil {
				return nil, err
			}
			j, err := d.Store.GetJob(r.Context(), id)
			if err != nil {
				return nil, err
			}
			// With four-eyes approval a disabled job needs a second user,
			// which only the console can ask for.
			if !x.enabled && d.FourEyes(r.Context()) {
				return nil, apiErr(http.StatusConflict, "four-eyes approval is on: disable the job in the console, where a second user approves it")
			}
			if err := d.Store.SetJobEnabled(r.Context(), id, x.enabled); err != nil {
				return nil, err
			}
			d.Audit(r, "api.job_"+x.path, "job %d %s", id, j.Name)
			return map[string]any{"id": id, "enabled": x.enabled}, nil
		}))
	}
	mux.HandleFunc("GET /api/v1/storage", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		targets, err := d.Store.ListTargets(r.Context())
		if err != nil {
			return nil, err
		}
		usage, err := d.StorageUsage(r.Context(), time.Now())
		if err != nil {
			return nil, err
		}
		out := []map[string]any{}
		for _, t := range targets {
			x := map[string]any{"target_id": t.ID, "name": t.Name, "kind": t.Kind}
			if t.WarnBytes > 0 {
				u := usage[t.ID]
				x["warn_bytes"], x["over_warn_size"] = t.WarnBytes, u != nil && u.Used > uint64(t.WarnBytes) // #nosec G115 -- checked to be positive
			}
			if u := usage[t.ID]; u != nil {
				x["used_bytes"], x["repositories"] = u.Used, u.Repos
				if u.Total > 0 {
					x["total_bytes"], x["free_bytes"], x["used_percent"] = u.Total, u.Free, u.UsedPercent()
				}
				if u.Trend {
					x["growth_bytes_per_day"] = int64(u.GrowthPerDay)
				}
				if u.FullInDays >= 0 {
					x["full_in_days"] = u.FullInDays
				}
			}
			out = append(out, x)
		}
		return out, nil
	}))
	mux.HandleFunc("GET /api/v1/metrics", d.metrics)
	registerRestore(mux, d)
	mux.HandleFunc("GET /api/v1/openapi.json", d.OpenAPI)
}

// metrics serves GET /api/v1/metrics in the Prometheus text format (with
// an API token like the other endpoints).
func (d Deps) metrics(w http.ResponseWriter, r *http.Request) {
	var text string
	h := d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		t, err := d.MetricsText(r.Context(), time.Now())
		text = t
		return nil, err
	})
	rec := &metricsWriter{ResponseWriter: w}
	h(rec, r)
	if rec.status != 0 && rec.status >= 300 {
		return // the error was written as JSON
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))
}

// metricsWriter holds back the JSON body of a successful gate call, so
// metrics can write text instead; errors pass through.
type metricsWriter struct {
	http.ResponseWriter
	status int
}

func (m *metricsWriter) WriteHeader(code int) {
	m.status = code
	if code >= 300 {
		m.ResponseWriter.WriteHeader(code)
	}
}

func (m *metricsWriter) Write(b []byte) (int, error) {
	if m.status >= 300 {
		return m.ResponseWriter.Write(b)
	}
	return len(b), nil
}

// expiredBackupReason says why a restore point can no longer be restored
// (the same text as the server's unexported const).
const expiredBackupReason = "no longer exists: it was removed by the retention policy, deleted, or its storage target was removed"

// apiRestoreRequest is the body of POST /api/v1/runs/{id}/restore: files
// of a backup restored by an agent, like the Restore button of a run.
type apiRestoreRequest struct {
	// AgentID is the agent that writes the files (0 = the backed-up one).
	AgentID int64 `json:"agent_id"`
	// Target is a folder on that agent; empty with Original restores the
	// files to where they were backed up from.
	Target   string   `json:"target"`
	Original bool     `json:"original"`
	Paths    []string `json:"paths"` // files and folders to restore; none = all
	Verify   bool     `json:"verify"`
}

func registerRestore(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /api/v1/runs/{id}/restore", d.Gate(core.PermRestore, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		var req apiRestoreRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return nil, apiErr(http.StatusBadRequest, "invalid JSON body: %v", err)
		}
		req.Target = strings.TrimSpace(req.Target)
		switch {
		case req.Original && req.Target != "":
			return nil, apiErr(http.StatusBadRequest, "give either target or original, not both")
		case !req.Original && req.Target == "":
			return nil, apiErr(http.StatusBadRequest, "give a target folder, or original: true to restore to the original location")
		}
		b, err := d.Store.GetRun(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if b.Expired {
			return nil, apiErr(http.StatusConflict, "backup run %d %s", id, expiredBackupReason)
		}
		if req.Original {
			signIn, err := d.SignInRestore(r.Context(), id)
			if err != nil {
				return nil, err
			}
			if signIn {
				return nil, apiErr(http.StatusConflict, "a restore into Microsoft 365 needs somebody to sign in at Microsoft, so it is started in the console only (Browse files of the backup); this call restores Microsoft 365 backups into a folder: give target")
			}
		}
		if req.AgentID == 0 {
			// The agent the restore form preselects: for a copy made by
			// another agent (#82), the computer the data came from.
			req.AgentID = d.RestoreAgent(r.Context(), id)
		}
		var paths []string
		for _, p := range req.Paths {
			if p = strings.TrimSpace(p); p != "" {
				paths = append(paths, p)
			}
		}
		if err := d.CheckDestination(r, id, req.AgentID); err != nil {
			return nil, refused(http.StatusForbidden, err)
		}
		if err := d.CheckConsole(r, id, paths); err != nil {
			return nil, refused(http.StatusForbidden, err)
		}
		rid, err := d.Store.QueueRestore(r.Context(), id, req.AgentID, req.Target, paths, req.Verify)
		if err != nil {
			if errors.Is(err, core.ErrNotFound) {
				return nil, err
			}
			return nil, refused(http.StatusConflict, err)
		}
		where := req.Target
		if req.Original {
			where = "the original location"
		}
		d.Audit(r, "api.restore", "run #%d from backup #%d to %q on agent %d", rid, id, where, req.AgentID)
		return map[string]int64{"run_id": rid}, nil
	}))
}
