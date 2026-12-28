package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/max-zit/backupzit/internal/update"
)

// Console self-update: the console checks a release source for signed
// releases, downloads the server package and asks the root helper
// (backupzit-update.path/.service) to install it.

const settingUpdates = "updates"

// settingUpdateCheck keeps the time and error of the last release check, so
// the Updates page still shows it after the console restarted (for example
// after installing an update).
const settingUpdateCheck = "update_check"

type updateCheck struct {
	Time time.Time `json:"time"`
	Err  string    `json:"err,omitempty"`
	// Manifest and Sig are the newer release the check found (manifest.json
	// and its signature): a restart within updateCheckEvery reads no source,
	// so the console offers that release from here, checked again.
	Manifest []byte `json:"manifest,omitempty"`
	Sig      string `json:"sig,omitempty"`
}

// settingUpdateAnnounced keeps the newest version the administrators were
// emailed about, so a restart of the console does not send the same
// "new version available" email again.
const settingUpdateAnnounced = "update_announced"

// The console reads its release source every updateCheckEvery, counted from
// the last check (automatic or manual, also one before a restart), so
// restarting the console does not read it more often. updateStartDelay lets
// the console start first. Variables so that tests can shorten them.
var (
	updateCheckEvery = 6 * time.Hour
	updateStartDelay = time.Minute
)

// osStatusEvery is how often the root helper refreshes the operating system
// status (it runs apt-get update or dnf check-update): once a day.
const osStatusEvery = 24 * time.Hour

// DefaultUpdateSource is where releases of this fork are published: the
// assets of the newest GitHub release (manifest.json, its signature, the
// packages).
const DefaultUpdateSource = "https://github.com/gtawelt/backupzit/releases/latest/download"

// UpdateSettings are configured under Settings → Updates.
type UpdateSettings struct {
	// Source is an HTTPS address or a local folder with manifest.json,
	// manifest.json.sig and the packages.
	Source string `json:"source"`
	// AutoAgents updates outdated agents after the console was updated.
	AutoAgents bool `json:"auto_agents"`
	// Notify emails the administrators when a new version is available.
	Notify bool `json:"notify"`
	// KeepAgentVersions: how many agent versions dist/ keeps (#112); nil: 2,
	// 0: all.
	KeepAgentVersions *int `json:"keep_agent_versions,omitempty"`
	// KeepPreUpgrade: how many copies made before updates are kept
	// (containers); nil: 3.
	KeepPreUpgrade *int `json:"keep_pre_upgrade,omitempty"`
	// AutoInstall installs new versions of the console by itself, in the hour
	// that begins at AutoHour (server time), AutoAfterDays days after their
	// release (nil: 3; autoupdate.go).
	AutoInstall   bool `json:"auto_install,omitempty"`
	AutoHour      int  `json:"auto_hour,omitempty"`
	AutoAfterDays *int `json:"auto_after_days,omitempty"`
}

type updater struct {
	dir    string // data directory/update
	helper bool   // the root helper is installed

	reporting sync.Mutex // one reportUpdateResult at a time
	mu        sync.Mutex
	checked   time.Time
	checkErr  string
	available *update.Manifest
	raw       []byte
	sig       string
	notified  string // newest version announced by email (settingUpdateAnnounced)
}

// StartUpdates prepares self-update and checks for releases every
// updateCheckEvery.
func (s *Server) StartUpdates(ctx context.Context, dataDir string) {
	s.upd = &updater{dir: filepath.Join(dataDir, "update"), helper: updateHelperInstalled() && !InContainer()}
	_ = os.MkdirAll(s.upd.dir, 0o750)
	if s.UpdatedFrom != "" {
		s.containerUpdated(ctx, s.UpdatedFrom)
	}
	// The agent packages of old versions go when a version starts (#112).
	s.cleanupAfterUpdate(ctx)
	var last updateCheck
	if s.store.GetSetting(ctx, settingUpdateCheck, &last) == nil {
		s.upd.checked, s.upd.checkErr = last.Time, last.Err
		// The release found before the restart, if it is still signed and
		// newer than this console (not after installing it).
		if len(last.Manifest) > 0 {
			if m, err := update.Verify(last.Manifest, last.Sig, nil); err == nil && update.Newer(m.Version, s.Version) {
				s.upd.available, s.upd.raw, s.upd.sig = m, last.Manifest, last.Sig
			}
		}
	}
	_ = s.store.GetSetting(ctx, settingUpdateAnnounced, &s.upd.notified)
	s.reportUpdateResult(ctx)
	// The helper writes its result after the new version has started (or
	// after the rollback), so look for it again for a while.
	go func() {
		for i := 0; i < 20; i++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			s.reportUpdateResult(ctx)
		}
	}()
	// The timings are read here, once, so that the loops never touch the
	// variables a test changes.
	start, every := updateStartDelay, updateCheckEvery
	go s.releaseCheckLoop(ctx, s.upd, start, every)
	if s.upd.helper {
		go s.runAutoUpdates(ctx)
	}
	if s.upd.helper { // refresh the operating system status daily
		go func() {
			wait := start
			for sleepCtx(ctx, wait) {
				_ = s.requestOS(ctx, update.ActionOSStatus, false, "")
				wait = osStatusEvery
			}
		}()
	}
}

// releaseCheckLoop reads the release source whenever the last check is
// every old. After a start that is at once (after the start delay) only when
// the last check before the restart is that old already; otherwise it waits
// for the rest of the time, so restarts add no checks. A manual check moves
// the next automatic one as well.
func (s *Server) releaseCheckLoop(ctx context.Context, u *updater, start, every time.Duration) {
	if !sleepCtx(ctx, start) {
		return
	}
	for {
		u.mu.Lock()
		last := u.checked
		u.mu.Unlock()
		wait := updateCheckWait(last, time.Now(), every)
		if wait <= 0 {
			_ = s.checkUpdates(ctx)
			wait = every
		}
		if !sleepCtx(ctx, wait) {
			return
		}
	}
}

// updateCheckWait is how long after now the next automatic release check is
// due (zero or less: due now). A last check in the future (the clock was set
// back since) counts as one made now, so the wait is never longer than
// every.
func updateCheckWait(last, now time.Time, every time.Duration) time.Duration {
	if last.After(now) {
		last = now
	}
	return last.Add(every).Sub(now)
}

// sleepCtx waits for d; false when ctx ended first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func updateHelperInstalled() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	for _, p := range []string{"/usr/lib/systemd/system/backupzit-update.path", "/lib/systemd/system/backupzit-update.path"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// packageFormat is the package type of this machine.
func packageFormat() string {
	if _, err := exec.LookPath("dpkg"); err == nil {
		return "deb"
	}
	return "rpm"
}

func (s *Server) updateSettings(ctx context.Context) UpdateSettings {
	u := UpdateSettings{Notify: true, AutoAgents: true}
	_ = s.store.GetSetting(ctx, settingUpdates, &u)
	if u.Source == "" {
		u.Source = DefaultUpdateSource
	}
	return u
}

// checkUpdates reads the release source and remembers a newer release.
func (s *Server) checkUpdates(ctx context.Context) error {
	cfg := s.updateSettings(ctx)
	u := s.upd
	if cfg.Source == "" {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	m, raw, sig, err := update.Source{Base: cfg.Source}.Latest(cctx)
	if err != nil && strings.Contains(err.Error(), "404") {
		if strings.TrimRight(cfg.Source, "/") == DefaultUpdateSource {
			err = fmt.Errorf("no BackupZit release is available from GitHub yet (%s has no public release); try again later or install an update from files", strings.TrimPrefix(SourceRepo, "https://github.com/"))
		} else {
			err = fmt.Errorf("the update source has no manifest.json (%s): check the address", strings.TrimRight(cfg.Source, "/")+"/manifest.json")
		}
	}
	last := updateCheck{Time: time.Now()}
	u.mu.Lock()
	u.checked = last.Time
	if err != nil {
		// A failed check keeps the release found before.
		last.Err = err.Error()
		u.checkErr = last.Err
	} else {
		u.checkErr = ""
		if update.Newer(m.Version, s.Version) {
			u.available, u.raw, u.sig = m, raw, sig
		} else {
			u.available, u.raw, u.sig = nil, nil, ""
		}
	}
	if u.available != nil {
		last.Manifest, last.Sig = u.raw, u.sig
	}
	// Each version is announced once, also across restarts of the console;
	// only a still newer one is announced again.
	announce := err == nil && u.available != nil && cfg.Notify && update.Newer(m.Version, u.notified)
	if announce {
		u.notified = m.Version
	}
	u.mu.Unlock()
	if serr := s.store.SetSetting(ctx, settingUpdateCheck, last); serr != nil {
		s.log.Error("save update check", "err", serr)
	}
	if err != nil {
		return err
	}
	if announce {
		if serr := s.store.SetSetting(ctx, settingUpdateAnnounced, m.Version); serr != nil {
			s.log.Error("save announced version", "err", serr)
		}
		s.mailAdmins(ctx, func(l *language) (string, string) {
			return "[BackupZit] " + l.T("Version %s is available", m.Version),
				l.T("BackupZit %s is available (installed: %s).", m.Version, s.Version) + "\n\n" + m.Notes +
					"\n\n" + l.T("Install it under Settings → Updates.") + "\n"
		})
	}
	return nil
}

// reportUpdateResult records the outcome of the last update once, and
// updates the agents after a successful console update.
func (s *Server) reportUpdateResult(ctx context.Context) {
	s.upd.reporting.Lock()
	defer s.upd.reporting.Unlock()
	var res update.Result
	if update.ReadJSON(filepath.Join(s.upd.dir, "result.json"), &res) != nil {
		return
	}
	var seen time.Time
	_ = s.store.GetSetting(ctx, "update_result_seen", &seen)
	if !res.Finished.After(seen) {
		return
	}
	// The failed version is noted before anything ends the wait for the result.
	if res.Status != "installed" && update.Newer(res.Version, s.Version) {
		if err := s.store.SetSetting(ctx, settingUpdateFailed, res.Version); err != nil {
			s.log.Error("note the failed update", "err", err)
			return // looked at again
		}
	}
	_ = s.store.SetSetting(ctx, "update_result_seen", res.Finished)
	s.endAutoTry(ctx)
	detail := fmt.Sprintf("%s → %s: %s", res.From, res.Version, res.Status)
	if _, err := s.store.AppendAudit(ctx, "", "update.result", detail+": "+res.Message, ""); err != nil {
		s.log.Error("audit log", "err", err)
	}
	if res.Status != "installed" {
		s.store.releaseStarts() // jobs go on; this version is not tried again by itself
		s.mailAdmins(ctx, func(l *language) (string, string) {
			return "[BackupZit] " + l.T("Console update to %s: %s", res.Version, res.Status), res.Message + "\n"
		})
		return
	}
	if s.updateSettings(ctx).AutoAgents {
		s.updateAgentsAfterConsole(ctx, res.Version)
	}
}

// updateAgentsAfterConsole queues the agent packages of the new console for
// every agent that is older.
func (s *Server) updateAgentsAfterConsole(ctx context.Context, version string) {
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return
	}
	n := 0
	for id, u := range s.availableUpdates(agents) {
		if _, err := s.store.QueueAgentUpdate(ctx, id, u); err == nil {
			n++
		}
	}
	s.log.Info("console updated; agent updates queued", "version", version, "agents", n)
}

// updatePage is what the Updates tab shows.
type updatePage struct {
	Settings      UpdateSettings
	DefaultSource string
	Version       string
	Helper        bool
	Container     bool // updated by pulling a new image
	Checked       time.Time
	CheckErr      string
	Available     *update.Manifest
	Pending       bool
	Last          *update.Result
	// Dist and PreUpgrade: the space old versions and copies use (#112).
	Dist        distUsage
	PreUpgrade  uint64
	PreUpgradeN int
	Auto        autoStatus
}

func (s *Server) updatePageData(ctx context.Context) updatePage {
	p := updatePage{Version: s.Version, DefaultSource: DefaultUpdateSource, Settings: s.updateSettings(ctx), Container: InContainer()}
	p.Dist = s.distUsageNow(ctx)
	if s.DistDir != "" {
		data := filepath.Dir(s.DistDir)
		p.PreUpgrade, p.PreUpgradeN = uint64(max(dirSize(filepath.Join(data, PreUpgradeDir)), 0)), len(PreUpgradeCopies(data)) // #nosec G115 -- not negative
	}
	if s.upd == nil {
		return p
	}
	u := s.upd
	u.mu.Lock()
	p.Helper, p.Checked, p.CheckErr, p.Available = u.helper, u.checked, u.checkErr, u.available
	u.mu.Unlock()
	if _, err := os.Stat(filepath.Join(u.dir, "request.json")); err == nil {
		p.Pending = true
	}
	p.Auto = s.autoStatusNow(ctx, p.Settings, p.Available)
	var res update.Result
	if update.ReadJSON(filepath.Join(u.dir, "result.json"), &res) == nil {
		p.Last = &res
	}
	return p
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().UpdateSettingsPost(w, r, user)
}

// handleUpdateCleanup serves POST /settings/updates/cleanup: removes the
// agent packages of old versions and the oldest copies made before updates
// now, as the settings say (#112).
func (s *Server) handleUpdateCleanup(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().UpdateCleanup(w, r, user)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().UpdateCheck(w, r, user)
}

// stageUpdate checks a release and hands its server package to the root helper.
func (s *Server) stageUpdate(ctx context.Context, m *update.Manifest, raw []byte, sig string, fetch func(f update.File, dst string) error, user string) error {
	u := s.upd
	if !u.helper {
		return errors.New("updates from the console need the Linux package of the console (the backupzit-update service is not installed); update with the package manager instead")
	}
	if !update.Newer(m.Version, s.Version) {
		return fmt.Errorf("version %s is not newer than the installed %s", m.Version, s.Version)
	}
	f, ok := m.Find("server", packageFormat(), "amd64")
	if !ok {
		return fmt.Errorf("the release has no %s package of the console", packageFormat())
	}
	var running int
	_ = s.store.db.QueryRow(ctx, `SELECT count(*) FROM runs WHERE status='running'`).Scan(&running)
	if running > 0 {
		return fmt.Errorf("%d backups or restores are running; install the update when they have finished", running)
	}
	if _, err := os.Stat(filepath.Join(u.dir, "request.json")); err == nil {
		return errors.New("an update is already being installed")
	}
	s.reportUpdateResult(ctx)
	if s.autoTried(ctx) {
		return errors.New("an update is already being installed")
	}
	if err := fetch(f, filepath.Join(u.dir, f.Name)); err != nil {
		return fmt.Errorf("download %s: %w", f.Name, err)
	}
	if err := s.store.SetSetting(ctx, settingAutoTry, autoTry{Version: m.Version, At: time.Now()}); err != nil {
		return err
	}
	err := update.WriteJSON(filepath.Join(u.dir, "request.json"),
		update.Request{Manifest: raw, Signature: sig, File: f.Name, Requested: time.Now().UTC(), User: user}, 0o640)
	if err != nil {
		s.endAutoTry(ctx)
	}
	return err
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().UpdateInstall(w, r, user)
}

// handleUpdateUpload installs a release uploaded as files (no internet access).
func (s *Server) handleUpdateUpload(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().UpdateUpload(w, r, user)
}

// osPage is the operating system part of the Updates tab.
type osPage struct {
	Status  *update.OSStatus
	Result  *update.OSResult
	Pending bool
}

func (s *Server) osPageData() osPage {
	var p osPage
	if s.upd == nil {
		return p
	}
	var st update.OSStatus
	if update.ReadJSON(filepath.Join(s.upd.dir, "os-status.json"), &st) == nil {
		p.Status = &st
	}
	var res update.OSResult
	if update.ReadJSON(filepath.Join(s.upd.dir, "os-result.json"), &res) == nil {
		p.Result = &res
	}
	if _, err := os.Stat(filepath.Join(s.upd.dir, "request.json")); err == nil {
		p.Pending = true
	}
	return p
}

// requestOS hands an operating system task to the root helper.
func (s *Server) requestOS(ctx context.Context, action string, enable bool, user string) error {
	if s.upd == nil || !s.upd.helper {
		return errors.New("operating system updates need the Linux package of the console")
	}
	if _, err := os.Stat(filepath.Join(s.upd.dir, "request.json")); err == nil {
		return errors.New("another update task is in progress; try again in a minute")
	}
	if action == update.ActionReboot {
		var running int
		_ = s.store.db.QueryRow(ctx, `SELECT count(*) FROM runs WHERE status='running'`).Scan(&running)
		if running > 0 {
			return fmt.Errorf("%d backups or restores are running; restart the server when they have finished", running)
		}
	}
	return update.WriteJSON(filepath.Join(s.upd.dir, "request.json"),
		update.Request{Action: action, Enable: enable, Requested: time.Now().UTC(), User: user}, 0o640)
}

func (s *Server) handleOSAction(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().OSAction(w, r, user)
}

// The POST handlers above live in internal/server/web (plan 05-08);
// the updater state, its loops and staging stay in this package.
