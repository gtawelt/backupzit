package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/domain/readiness"
)

// lastGoodBackups and metricsText stay server-side: the metricsText
// assembly reads the store directly and is fed to the REST handlers
// through the adapter (restapi_adapter.go).

// lastGoodBackups is when each job last finished a backup or copy with
// success or warnings.
func (s *Store) lastGoodBackups(ctx context.Context) (map[int64]time.Time, error) {
	rows, err := s.db.Query(ctx, `SELECT job_id, max(finished_at) FROM runs
		WHERE job_id IS NOT NULL AND kind = ANY($1) AND `+goodRun("runs")+` GROUP BY job_id`, append([]string{api.KindSQLLog}, scheduledKinds...))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var id int64
		var at *time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		if at != nil {
			out[id] = *at
		}
	}
	return out, rows.Err()
}

func (s *Server) metricsText(ctx context.Context, now time.Time) (string, error) {
	sum, err := s.store.Summary(ctx)
	if err != nil {
		return "", err
	}
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return "", err
	}
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		return "", err
	}
	good, err := s.store.lastGoodBackups(ctx)
	if err != nil {
		return "", err
	}
	usage, _ := s.store.storageUsage(ctx, now)
	targets, _ := s.store.ListTargets(ctx)

	var b strings.Builder
	metric := func(name, help, typ string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	}
	metric("backupzit_info", "Version of the console.", "gauge")
	fmt.Fprintf(&b, "backupzit_info{version=%q} 1\n", s.Version)
	metric("backupzit_agents", "Agents by state.", "gauge")
	fmt.Fprintf(&b, "backupzit_agents{state=\"online\"} %d\nbackupzit_agents{state=\"offline\"} %d\n", sum.AgentsOnline, sum.Agents-sum.AgentsOnline)
	metric("backupzit_runs_active", "Runs queued or running.", "gauge")
	fmt.Fprintf(&b, "backupzit_runs_active %d\n", sum.Running)
	metric("backupzit_runs_24h", "Runs of the last 24 hours by result.", "gauge")
	fmt.Fprintf(&b, "backupzit_runs_24h{status=\"failed\"} %d\nbackupzit_runs_24h{status=\"warning\"} %d\nbackupzit_runs_24h{status=\"all\"} %d\n", sum.Failed24h, sum.Warning24h, sum.Runs24h)
	metric("backupzit_suspicious_backups", "Suspicious backups (possible ransomware) not reviewed yet.", "gauge")
	fmt.Fprintf(&b, "backupzit_suspicious_backups %d\n", sum.Suspicious)

	sort.Slice(agents, func(i, j int) bool { return agents[i].ID < agents[j].ID })
	// always_on="false": the agent has its own threshold for counting as
	// missing (hours, days or never: laptops, desktops; #84), so alerts can
	// leave it out.
	metric("backupzit_agent_online", "1 if the agent polled the console recently.", "gauge")
	for _, a := range agents {
		fmt.Fprintf(&b, "backupzit_agent_online{agent_id=\"%d\",agent=%q,version=%q,always_on=\"%t\"} %d\n", a.ID, a.Hostname, a.Version, a.AlwaysOn(), boolInt(a.Online()))
	}
	metric("backupzit_agent_last_seen_timestamp_seconds", "When the agent last polled the console.", "gauge")
	for _, a := range agents {
		if a.LastSeen != nil {
			fmt.Fprintf(&b, "backupzit_agent_last_seen_timestamp_seconds{agent_id=\"%d\",agent=%q,always_on=\"%t\"} %d\n", a.ID, a.Hostname, a.AlwaysOn(), a.LastSeen.Unix())
		}
	}

	status := map[string]int{"success": 0, "warning": 1, "failed": 2}
	labels := func(j Job) string {
		return fmt.Sprintf("job_id=\"%d\",job=%q,kind=%q,agent=%q", j.ID, j.Name, j.Kind, j.Hostname)
	}
	metric("backupzit_job_enabled", "1 if the job runs on its schedule.", "gauge")
	for _, j := range jobs {
		fmt.Fprintf(&b, "backupzit_job_enabled{%s} %d\n", labels(j), boolInt(j.Enabled))
	}
	metric("backupzit_job_last_status", "Result of the job's last finished run: 0 success, 1 warning, 2 failed.", "gauge")
	for _, j := range jobs {
		if v, ok := status[deref(j.LastStatus)]; ok {
			fmt.Fprintf(&b, "backupzit_job_last_status{%s} %d\n", labels(j), v)
		}
	}
	metric("backupzit_job_last_success_timestamp_seconds", "When the job last finished a backup with success or warnings.", "gauge")
	for _, j := range jobs {
		if t, ok := good[j.ID]; ok {
			fmt.Fprintf(&b, "backupzit_job_last_success_timestamp_seconds{%s} %d\n", labels(j), t.Unix())
		}
	}
	cov, covErr := s.store.jobCoverage(ctx)
	if covErr != nil {
		s.log.Error("metrics: read the jobs' newest backups", "err", covErr)
	}
	metric("backupzit_job_rpo_met", "1 if the job's newest good backup is within its RPO, 0 if not (jobs with an RPO).", "gauge")
	for _, j := range jobs {
		if st := rpoState(j, cov[j.ID], now); covErr == nil && st.Hours > 0 && j.Enabled {
			fmt.Fprintf(&b, "backupzit_job_rpo_met{%s,rpo_hours=\"%d\"} %d\n", labels(j), st.Hours, boolInt(!st.Missed))
		}
	}
	if list, err := s.recoveryReadiness(ctx, now); err != nil {
		s.log.Error("metrics: recovery readiness", "err", err)
	} else {
		metric("backupzit_recovery_ready", "1 if the computer can be restored with the recovery media without the console, 0 if something is missing or not known.", "gauge")
		count := map[readiness.State]int{}
		for _, m := range list {
			count[m.State]++
			fmt.Fprintf(&b, "backupzit_recovery_ready{agent_id=\"%d\",agent=%q} %d\n", m.AgentID, m.Agent, boolInt(m.State == readiness.Ready))
		}
		metric("backupzit_recovery_computers", "Computers by recovery readiness.", "gauge")
		for _, st := range []readiness.State{readiness.Ready, readiness.Limited, readiness.Unknown, readiness.NotReady} {
			fmt.Fprintf(&b, "backupzit_recovery_computers{state=%q} %d\n", st, count[st])
		}
	}
	metric("backupzit_storage_used_bytes", "Space the repositories take on a storage target.", "gauge")
	for _, t := range targets {
		if u := usage[t.ID]; u != nil {
			fmt.Fprintf(&b, "backupzit_storage_used_bytes{target_id=\"%d\",target=%q} %d\n", t.ID, t.Name, u.Used)
		}
	}
	metric("backupzit_storage_free_bytes", "Free space on a storage target, when it reports it.", "gauge")
	for _, t := range targets {
		if u := usage[t.ID]; u != nil && u.Total > 0 {
			fmt.Fprintf(&b, "backupzit_storage_free_bytes{target_id=\"%d\",target=%q} %d\n", t.ID, t.Name, u.Free)
		}
	}
	metric("backupzit_storage_warn_bytes", "Size warning of a storage target, when one is set.", "gauge")
	for _, t := range targets {
		if t.WarnBytes > 0 {
			fmt.Fprintf(&b, "backupzit_storage_warn_bytes{target_id=\"%d\",target=%q} %d\n", t.ID, t.Name, t.WarnBytes)
		}
	}
	return b.String(), nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
