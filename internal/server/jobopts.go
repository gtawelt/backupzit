package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/jobopts"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/server/retention"
)

type JobOptions = jobopts.Options

const maxImageExclude = jobopts.MaxImageExclude

// UpdateJob changes the editable settings of a job: name, what it backs
// up (not the disk of image jobs), schedule, retention and options. Agent,
// storage and kind stay.
func (s *Store) UpdateJob(ctx context.Context, j Job) error {
	old, err := s.GetJob(ctx, j.ID)
	if err != nil {
		return err
	}
	j.Kind, j.AgentID, j.TargetID, j.SourceJobID, j.VMwareHostID = old.Kind, old.AgentID, old.TargetID, old.SourceJobID, old.VMwareHostID
	// The disk of an image job changes only by the disk choice of the edit
	// page, which sets a new key (#113).
	diskChanged := j.Kind == JobImage && j.Options.ImageDiskKey != nil && j.ImageDisk != nil && !sameDiskChoice(diskChoiceOf(old), diskChoiceOf(j))
	if !diskChanged {
		j.ImageDisk, j.ImagePartitions = old.ImageDisk, old.ImagePartitions
	}
	switch j.Kind {
	case JobImage, JobCopy:
		j.Paths, j.Excludes = old.Paths, old.Excludes
	}
	if j.Kind == JobCopy {
		j.Options.PreCommand, j.Options.PostCommand = "", ""
		// On network storage the copies stay in the same repository (one
		// per source), so another agent can take over; on a disk of the
		// agent's computer it cannot (#82).
		if j.Options.CopyAgentID != old.Options.CopyAgentID {
			if why := s.copyAgentFixed(ctx, old); why != "" {
				return errors.New(why)
			}
		}
	}
	if err := s.checkJob(ctx, &j); err != nil {
		return err
	}
	// A copy job's agent follows its options (#82); other jobs keep theirs.
	// A job that backs up more from now on is marked (#111).
	_, err = s.db.Exec(ctx, `UPDATE jobs SET name=$2, paths=$3, excludes=$4, schedule=$5, retention=$6, options=$7,
		agent_id=CASE WHEN kind='copy' THEN $8 ELSE agent_id END,
		scope_grew_at=CASE WHEN $9 THEN now() ELSE scope_grew_at END,
		last_scheduled_at=CASE WHEN schedule IS DISTINCT FROM $5 THEN now() ELSE last_scheduled_at END WHERE id=$1`,
		j.ID, j.Name, j.Paths, j.Excludes, j.Schedule, j.Retention, j.Options, j.AgentID, scopeGrew(old, j))
	if err == nil && diskChanged {
		err = s.SetJobImageDisk(ctx, j.ID, *j.ImageDisk, j.ImagePartitions, j.Options.ImageDiskKey)
	}
	return err
}

// scopeGrew tells whether an edit makes a job back up more: a source added
// (a folder, VM, database, user; a selection replaced by "all"), an
// exclusion or a left-out disk taken back.
func scopeGrew(old, cur Job) bool {
	switch {
	case cur.Kind == JobImage && cur.Options.ImageDiskKey != nil && !sameDiskChoice(diskChoiceOf(old), diskChoiceOf(cur)):
		return true // another disk (#113)
	case allSources(cur.Kind, cur.Paths) && !allSources(old.Kind, old.Paths):
		return true
	case !allSources(cur.Kind, cur.Paths) && len(missing(cur.Paths, old.Paths)) > 0:
		return true
	case len(missing(old.Excludes, cur.Excludes)) > 0, len(missing(old.Options.ExcludeDisks, cur.Options.ExcludeDisks)) > 0:
		return true
	}
	for _, k := range old.Options.ImageExclude {
		if !slices.Contains(cur.Options.ImageExclude, k) {
			return true
		}
	}
	return false
}

// jobForm fills the retention, schedule and options fields of the job forms
// (templates/_jobform.html).
type jobForm struct {
	J           Job
	S           Schedule
	Edit        bool
	CanCommands bool
	// StepUpRetention: an edit that shortens the retention asks for the
	// password or two-factor code (four-eyes approval is off, 0.78 S3).
	StepUpRetention bool
	Times           [3]string
	Days            map[int]bool
	Window          bool
	From, To        int
	MonthTime       string
	LimitFrom       int
	LimitTo         int
	// ReplicaAgents are the Proxmox nodes replicas can go to.
	ReplicaAgents []pveAgent
	// ChainJobs are the jobs this one can run after.
	ChainJobs []Job
	// HyperV: an edited VM job of a Hyper-V host or cluster (the options
	// for checkpoints and excluded disks apply to Hyper-V only).
	HyperV bool
	// VMware: an edited VM job of a VMware host (quiescing option).
	VMware bool
	// VMDiskChoices are the disks of an edited VMware VM job's VMs, to
	// leave out (#152); ExcludeDiskLines are the job's "Exclude disks"
	// entries that do not name one of them exactly (shown as text).
	VMDiskChoices    []vmDiskChoice
	ExcludeDiskLines []string
	// Proxmox: an edited VM job of a Proxmox node (boot test checks).
	Proxmox bool
	// Windows: an edited files job of a Windows agent, or a files job for
	// several agents that may include Windows ones (the VSS choice, #90).
	Windows bool
	// CopyAgents are the agents that can run a copy job (#82);
	// CopyAgentFixed says why an edited copy job keeps its agent.
	CopyAgents     []Agent
	CopyAgentFixed string
}

// newJobForm prepares the form for job j (a new job: defaults).
func newJobForm(j Job, edit, canCommands bool) jobForm {
	f := jobForm{J: j, Edit: edit, CanCommands: canCommands, Days: map[int]bool{}, From: 8, To: 18, MonthTime: "22:00", LimitFrom: 8, LimitTo: 18,
		ExcludeDiskLines: j.Options.ExcludeDisks}
	if !edit {
		f.J.Retention = repo.RetentionPolicy{KeepLast: 3, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 6}
		f.S = Schedule{Kind: SchedDaily, Times: []string{"22:00"}, EveryMinutes: 240, DayOfMonth: 1}
	} else if sc, err := ParseSchedule(j.Schedule); err == nil {
		f.S = sc
	} else {
		f.S = Schedule{Kind: SchedManual}
	}
	if f.S.Kind == "cron" {
		f.S = Schedule{Kind: SchedDaily, Times: []string{"22:00"}} // shown as a new choice
	}
	if f.S.EveryMinutes == 0 {
		f.S.EveryMinutes = 240
	}
	if f.S.DayOfMonth == 0 {
		f.S.DayOfMonth = 1
	}
	if f.S.Kind == SchedMonthly && len(f.S.Times) > 0 {
		f.MonthTime = f.S.Times[0]
	} else {
		copy(f.Times[:], f.S.Times)
	}
	if f.Times[0] == "" {
		f.Times[0] = "22:00"
	}
	for _, d := range f.S.Days {
		f.Days[d] = true
	}
	if len(f.S.Days) == 0 {
		for d := 0; d < 7; d++ {
			f.Days[d] = true
		}
	}
	if f.S.FromHour != f.S.ToHour {
		f.Window, f.From, f.To = true, f.S.FromHour, f.S.ToHour
	}
	if o := j.Options; o.LimitFrom != o.LimitTo {
		f.LimitFrom, f.LimitTo = o.LimitFrom, o.LimitTo
		if f.LimitTo == 0 {
			f.LimitTo = 24
		}
	}
	return f
}

// optionsFromForm reads the speed limit and commands of a job form. Users
// who may not change commands keep the job's current ones.
func optionsFromForm(r *http.Request, old JobOptions, canCommands bool) JobOptions {
	o := JobOptions{LimitMBps: atoiDefault(r.FormValue("limit_mbps")), MaxHours: atoiDefault(r.FormValue("max_hours")), RPOHours: atoiDefault(r.FormValue("rpo_hours")),
		Window: r.FormValue("window") == "on", WindowFrom: atoiDefault(r.FormValue("window_from")), WindowTo: atoiDefault(r.FormValue("window_to"))}
	if o.LimitMBps > 0 && r.FormValue("limit_window") == "on" {
		o.LimitFrom, o.LimitTo = atoiDefault(r.FormValue("limit_from")), atoiDefault(r.FormValue("limit_to"))
		if o.LimitTo == 24 {
			o.LimitTo = 0
		}
	}
	if canCommands {
		o.PreCommand = strings.TrimSpace(strings.ReplaceAll(r.FormValue("pre_command"), "\r\n", "\n"))
		o.PostCommand = strings.TrimSpace(strings.ReplaceAll(r.FormValue("post_command"), "\r\n", "\n"))
		if o.HasCommands() {
			o.CommandMinutes = atoiDefault(r.FormValue("command_minutes"))
			if o.CommandMinutes == 30 {
				o.CommandMinutes = 0
			}
		}
	} else {
		o.PreCommand, o.PostCommand, o.CommandMinutes = old.PreCommand, old.PostCommand, old.CommandMinutes
	}
	// Checks inside boot-tested VMs run as root/SYSTEM in the copy: like the
	// commands, only users who may change commands set them.
	if canCommands {
		o.BootChecks = lines(r.FormValue("boot_checks"))
	} else {
		o.BootChecks = old.BootChecks
	}
	o.BootOldest = r.FormValue("boot_oldest") == "on"
	o.CatchUp = r.FormValue("catch_up") == "on"
	o.AttachReport = r.FormValue("attach_report") == "on"
	o.SQLEngine = r.FormValue("sql_engine")
	o.SQLInstance = strings.TrimSpace(r.FormValue("sql_instance"))
	o.SQLSystem = r.FormValue("sql_system") == "on"
	o.SQLLogMinutes = atoiDefault(r.FormValue("sql_log_minutes"))
	o.AppConsistent = r.FormValue("app_consistent") == "on"
	o.ExcludeDisks = lines(r.FormValue("exclude_disks"))
	if r.FormValue("vmw_disk_form") != "" {
		// The disks ticked on the edit page of a VMware VM job (#152).
		o.ExcludeDisks = mergeDiskPicks(o.ExcludeDisks, r.Form["vmw_exclude_disk"])
	}
	// Disks left out of All disks (#83): the ticked ones of a form that
	// offers the choice; other forms keep the job's.
	o.ImageDiskKey = old.ImageDiskKey // changed only by the disk choice of the edit page (#113)
	o.ImageExclude = old.ImageExclude
	if r.FormValue("image_exclude_form") != "" {
		o.ImageExclude = diskKeysFromForm(r.Form["image_exclude"])
	}
	o.CrashConsistentOK = lines(r.FormValue("crash_consistent_ok"))
	o.PVETempStorage = strings.TrimSpace(r.FormValue("pve_temp_storage"))
	o.VMwareNoQuiesce = r.FormValue("vmware_no_quiesce") == "on"
	// Only files jobs of Windows agents show the choice; other forms keep
	// Automatic.
	o.VSSMode = r.FormValue("vss_mode")
	o.FileReaders = old.FileReaders
	if v, ok := r.Form["file_readers"]; ok && len(v) > 0 {
		o.FileReaders = atoiDefault(strings.TrimSpace(v[0]))
	}
	// The agent that copies (copy jobs); a form without the field keeps it.
	// Another agent that copies receives the source storage's credentials and
	// recovery key for every run, which operators are not meant to see: it is
	// chosen by users who may manage storage (N-1); for others the job keeps
	// its agent.
	o.CopyAgentID = old.CopyAgentID
	if _, ok := r.Form["copy_agent"]; ok && currentUser(r).Can(string(PermStorage)) {
		o.CopyAgentID = formID(r, "copy_agent")
	}
	if r.FormValue("replicate") == "on" {
		o.ReplicaAgentID, o.ReplicaStorage = formID(r, "replica_agent"), r.FormValue("replica_storage")
	}
	o.Compression = r.FormValue("compression")
	// Preserve the setting for clients that omit the new field. Malformed
	// values must not silently become the default through atoiDefault.
	o.VMBlockSizeKiB = old.VMBlockSizeKiB
	if values, ok := r.Form["vm_block_size_kib"]; ok && len(values) > 0 {
		var err error
		o.VMBlockSizeKiB, err = strconv.Atoi(values[0])
		if err != nil {
			o.VMBlockSizeKiB = -1 // rejected by Validate
		}
	}
	o.VMBlocksCustom = old.VMBlocksCustom || (o.VMBlockSizeKiB > 0 && o.VMBlockSizeKiB != 1024)
	// A form without the field keeps the setting; an empty field is automatic.
	o.DiskReaders = old.DiskReaders
	if v, ok := r.Form["disk_readers"]; ok && len(v) > 0 {
		o.DiskReaders = 0
		if s := strings.TrimSpace(v[0]); s != "" {
			var err error
			if o.DiskReaders, err = strconv.Atoi(s); err != nil {
				o.DiskReaders = -1 // rejected by Validate
			}
		}
	}
	o.NASURL = strings.TrimSpace(r.FormValue("nas_url"))
	o.NASUser = strings.TrimSpace(r.FormValue("nas_user"))
	o.NASDomain = strings.TrimSpace(r.FormValue("nas_domain"))
	o.NASPassword = r.FormValue("nas_password")
	// An empty password keeps the stored one while the server and the user
	// stay the same (another share or folder on it may be chosen); it is
	// never sent to another server.
	if o.NASPassword == "" && o.NASUser != "" && o.NASUser == old.NASUser && sameNASServer(o.NASURL, old.NASURL) {
		o.NASPassword = old.NASPassword // kept (encrypted)
	}
	if r.FormValue("m365_form") != "" {
		o.M365Tenant = strings.TrimSpace(r.FormValue("m365_tenant"))
		o.M365Client = strings.TrimSpace(r.FormValue("m365_client"))
		o.M365Secret = strings.TrimSpace(r.FormValue("m365_secret"))
		o.M365NoMail = r.FormValue("m365_mail") != "on"
		o.M365NoOneDrive = r.FormValue("m365_onedrive") != "on"
		o.M365Calendar = r.FormValue("m365_calendar") == "on"
		o.M365SharePoint = r.FormValue("m365_sharepoint") == "on"
		// "all" backs up every site, also later ones, except the excluded;
		// "list" only the ticked ones. Forms without the choice: an empty
		// list means all.
		if r.FormValue("m365_sites_mode") == "all" {
			o.M365ExcludeSites = lines(r.FormValue("m365_sites_exclude"))
		} else {
			o.M365Sites = lines(r.FormValue("m365_sites"))
			o.M365PickNoneSites = r.FormValue("m365_sites_mode") == "list" && len(o.M365Sites) == 0
		}
		if r.FormValue("m365_users_mode") == "all" {
			o.M365ExcludeUsers = lines(r.FormValue("m365_users_exclude"))
			o.M365ExcludeOneDrive = lines(r.FormValue("m365_onedrive_exclude"))
		} else {
			o.M365PickNoneUsers = r.FormValue("m365_users_mode") == "list" && len(lines(r.FormValue("m365_users"))) == 0
		}
		// An empty secret keeps the stored one for the same app.
		if o.M365Secret == "" && strings.EqualFold(o.M365Tenant, old.M365Tenant) && strings.EqualFold(o.M365Client, old.M365Client) {
			o.M365Secret = old.M365Secret
		}
	} else {
		o.M365Tenant, o.M365Client, o.M365Secret, o.M365NoMail, o.M365NoOneDrive = old.M365Tenant, old.M365Client, old.M365Secret, old.M365NoMail, old.M365NoOneDrive
		o.M365Calendar, o.M365SharePoint, o.M365Sites = old.M365Calendar, old.M365SharePoint, old.M365Sites
		o.M365ExcludeUsers, o.M365ExcludeSites, o.M365ExcludeOneDrive = old.M365ExcludeUsers, old.M365ExcludeSites, old.M365ExcludeOneDrive
	}
	o.HVCluster = old.HVCluster
	return o
}

// sameNASServer reports whether two share addresses point to the same
// server with the same protocol.
func sameNASServer(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Scheme == ub.Scheme && ua.Host != "" && strings.EqualFold(ua.Host, ub.Host)
}

// retentionFromForm delegates to retention.RetentionFromForm (the pure
// policy logic lives there since the extraction in 05-05).
func retentionFromForm(r *http.Request) repo.RetentionPolicy {
	return retention.RetentionFromForm(r.FormValue)
}

func canCommands(r *http.Request) bool { return currentUser(r).Can(string(PermSettings)) }

// commandsChanged reports whether a job form adds or changes what runs as
// root / SYSTEM: the commands before and after the backup or the checks of
// the boot test. Removing them, or saving them unchanged, is not a change.
func commandsChanged(old, cur JobOptions) bool {
	return (cur.PreCommand != "" && cur.PreCommand != old.PreCommand) ||
		(cur.PostCommand != "" && cur.PostCommand != old.PostCommand) ||
		(len(cur.BootChecks) > 0 && !slices.Equal(cur.BootChecks, old.BootChecks))
}

// confirmCommands asks for the password or two-factor code (like the other
// step-up actions) when a job form adds or changes commands: otherwise a
// stolen admin session runs anything as root / SYSTEM on the agents (X3).
// A normal save with the commands unchanged asks nothing.
func (s *Server) confirmCommands(r *http.Request, old, cur JobOptions) error {
	if !commandsChanged(old, cur) {
		return nil
	}
	return s.confirmAdmin(r)
}

// confirmJobEdit is confirmCommands for an edit of a job or of a job for
// several agents that also asks for the password or two-factor code when
// the edit shortens the retention while four-eyes approval is off: a
// stolen session would otherwise have the next run delete backups (0.78
// S3). With four-eyes approval such an edit waits for a second user
// instead. One confirmation covers both (a two-factor code is used once).
func (s *Server) confirmJobEdit(r *http.Request, old, cur JobOptions, oldRet, curRet repo.RetentionPolicy) error {
	if commandsChanged(old, cur) || shorterRetention(oldRet, curRet) && !s.store.fourEyes(r.Context()) {
		return s.confirmAdmin(r)
	}
	return nil
}

// handleJobEdit serves POST /jobs/{id}/edit.
func (s *Server) handleJobEdit(w http.ResponseWriter, r *http.Request, _ string) {
	_ = r.ParseForm()
	id, _ := pathID(r)
	back := fmt.Sprintf("/jobs/%d", id)
	old, err := s.store.GetJob(r.Context(), id)
	if err != nil {
		redirectErr(w, r, back, err)
		return
	}
	if s.memberOfGroup(w, r, old) {
		return
	}
	sched, err := scheduleFromForm(r)
	if err != nil {
		redirectErr(w, r, back+"/edit", err)
		return
	}
	j := old
	j.Name, j.Schedule, j.Retention = r.FormValue("name"), sched, retentionFromForm(r)
	j.Options = optionsFromForm(r, old.Options, canCommands(r))
	if err := s.confirmJobEdit(r, old.Options, j.Options, old.Retention, j.Retention); err != nil {
		redirectErr(w, r, back+"/edit", err)
		return
	}
	switch old.Kind {
	case JobFiles:
		j.Paths, j.Excludes = lines(r.FormValue("paths")), lines(r.FormValue("excludes"))
	case JobSystem:
		j.Excludes = lines(r.FormValue("excludes"))
	case JobSQL:
		j.Paths, j.Excludes = lines(r.FormValue("sql_databases")), lines(r.FormValue("sql_nodata"))
	case JobNAS:
		j.Paths, j.Excludes = lines(r.FormValue("paths")), lines(r.FormValue("excludes"))
	case JobM365:
		j.Paths = m365FormUsers(r)
	case JobVM:
		j.Paths, j.Excludes = vmFormSelection(r)
	case JobImage:
		// Another disk for an image job of one disk (#113): chosen from the
		// agent's disk list and named by its key from now on.
		if d, err := strconv.Atoi(r.FormValue("image_disk_choice")); err == nil && old.ImageDisk != nil && *old.ImageDisk != imaging.AllDisks && d >= 0 {
			parts := s.partitionSelectionNamed(r, old.AgentID, d, fmt.Sprintf("image_parts_%d", d))
			k, err := s.store.jobDiskOfAgent(r.Context(), old.AgentID, d, parts)
			if err != nil {
				redirectErr(w, r, back+"/edit", err)
				return
			}
			j.ImageDisk, j.ImagePartitions, j.Options.ImageDiskKey = &d, parts, k
		}
	}
	// With four-eyes approval the settings that weaken the job (a shorter
	// retention, a schedule that runs less, fewer sources, more excludes)
	// wait for a second user; the other changes are saved now (B1).
	var change jobChange
	held, wanted := false, j
	if s.store.fourEyes(r.Context()) {
		change, held = holdWeakenedIdle(old, &j, func(id int64) bool {
			p, err := s.store.GetJob(r.Context(), id)
			return err != nil || !p.Enabled || scheduleRank(p.Schedule) == 0
		})
	}
	// A second weakening edit while one waits would be refused after the
	// rest of it was saved: refuse it as a whole (0.72 review R2-3).
	if held && s.store.approvalPending(r.Context(), "job.update", id) {
		redirectErr(w, r, back+"/edit", errAlreadyRequested)
		return
	}
	// The app to check is the one asked for, also when it waits: a mistake
	// shows now and not at the approval (K2).
	check := j
	if held && slices.Contains(change.Held, "m365_app") {
		check = wanted
	}
	note, err := s.m365Precheck(r.Context(), requestLanguage(r), check)
	if err != nil {
		redirectErr(w, r, back+"/edit", err)
		return
	}
	if held && slices.Contains(change.Held, "m365_app") {
		change.M365Secret = s.store.seal(ctxM365Secret, wanted.Options.M365Secret)
	}
	if err := s.store.UpdateJob(r.Context(), j); err != nil {
		redirectErr(w, r, back+"/edit", err)
		return
	}
	copyNote := ""
	if saved, err := s.store.GetJob(r.Context(), id); err == nil {
		copyNote = s.store.copyAgentAudit(r.Context(), &old, saved)
	}
	s.audit(r, "job.update", "#%d %s%s%s", id, j.Name, commandsAudit(old.Options, j.Options), copyNote)
	if held && s.needsApproval(w, r, back, "job.update", id, j.Name, change) {
		return
	}
	redirectMsg(w, r, back, joinNote(requestLanguage(r), "Job saved.", note))
}

// commandsAudit notes changed commands in the audit log.
func commandsAudit(old, cur JobOptions) string {
	out := ""
	if old.PreCommand != cur.PreCommand || old.PostCommand != cur.PostCommand {
		out = "; commands changed: before " + commandMark(cur.PreCommand) + ", after " + commandMark(cur.PostCommand)
	}
	// The checks of a boot test are commands too, inside the VMs.
	if !slices.Equal(old.BootChecks, cur.BootChecks) {
		out += "; boot test checks changed: " + commandMark(strings.Join(cur.BootChecks, "\n"))
	}
	return out
}

// commandMark stands for a command in the audit log: enough to compare it
// with the one on the job's page. The text may hold a password, and more
// people read the log, its CSV, the syslog and the diagnostics (C15).
func commandMark(c string) string {
	if c == "" {
		return "none"
	}
	h := sha256.Sum256([]byte(c))
	return "sha256:" + hex.EncodeToString(h[:4])
}

func everyChoices() []int { return []int{15, 30, 60, 120, 180, 240, 360, 480, 720} }

func minutesText(m int) string { return minutesTextIn(languages[0], m) }

func minutesTextIn(l *language, m int) string {
	if m < 60 {
		return l.T("%d minutes", m)
	}
	if m == 60 {
		return l.T("1 hour")
	}
	return l.T("%d hours", m/60)
}

// jobForm prepares the shared job form fields for request r.
func (s *Server) jobForm(r *http.Request, j Job, edit bool, agents []Agent) jobForm {
	f := newJobForm(j, edit, canCommands(r))
	f.StepUpRetention = edit && !s.store.fourEyes(r.Context())
	if agents == nil {
		agents, _ = s.store.ListAgents(r.Context())
	}
	f.ReplicaAgents = pveAgents(agents)
	f.VMware = edit && j.Kind == JobVM && j.VMwareHostID != nil
	if f.VMware {
		f.VMDiskChoices, f.ExcludeDiskLines = vmDiskChoices(s.jobGuests(r.Context(), j), j)
	}
	if edit && j.Kind == JobVM && j.VMwareHostID == nil {
		f.HyperV = j.Options.HVCluster != ""
		for _, a := range agents {
			if a.ID == j.AgentID && a.Platform() == "hyperv" {
				f.HyperV = true
			}
			if a.ID == j.AgentID && a.Platform() == "proxmox" {
				f.Proxmox = true
			}
		}
	}
	if edit && j.Kind == JobFiles {
		for _, a := range agents {
			if a.ID == j.AgentID && agentPlatform(a) == GroupWindows {
				f.Windows = true
			}
		}
	}
	if !edit || j.Kind == JobCopy {
		for _, a := range agents {
			if !a.Recovery {
				f.CopyAgents = append(f.CopyAgents, a)
			}
		}
		if edit {
			f.CopyAgentFixed = s.store.copyAgentFixed(r.Context(), j)
		}
		if f.CopyAgentFixed == "" && !currentUser(r).Can(string(PermStorage)) {
			f.CopyAgentFixed = "Only users who may manage storage choose another agent: it receives the storage credentials."
		}
	}
	if jobs, err := s.store.ListJobs(r.Context()); err == nil {
		f.ChainJobs = chainTargets(jobs, j.ID)
	}
	return f
}
