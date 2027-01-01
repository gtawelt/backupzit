package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/max-zit/backupzit/internal/units"
	"github.com/max-zit/backupzit/internal/update"
)

// Console self-update handlers, moved from internal/server/web_update.go
// (plan 05-08). The updater state and its loops stay in the server
// package; the handlers reach them through Deps. UpdateSettings is the
// stored form (identical JSON tags, the setting is read back by both
// packages during the transition).

// DefaultUpdateSource is where releases of this fork are published.
const DefaultUpdateSource = "https://github.com/gtawelt/backupzit/releases/latest/download"

// UpdateSettings are configured under Settings → Updates.
type UpdateSettings struct {
	Source            string `json:"source"`
	AutoAgents        bool   `json:"auto_agents"`
	Notify            bool   `json:"notify"`
	KeepAgentVersions *int   `json:"keep_agent_versions,omitempty"`
	KeepPreUpgrade    *int   `json:"keep_pre_upgrade,omitempty"`
	// New versions of the console installed by themselves (0.84).
	AutoInstall   bool `json:"auto_install,omitempty"`
	AutoHour      int  `json:"auto_hour,omitempty"`
	AutoAfterDays *int `json:"auto_after_days,omitempty"`
}

// AutoDays mirrors the server default (3).
func (u UpdateSettings) AutoDays() int {
	if u.AutoAfterDays == nil {
		return 3
	}
	return *u.AutoAfterDays
}

// AgentVersionsKept mirrors the server default (2).
func (u UpdateSettings) AgentVersionsKept() int {
	if u.KeepAgentVersions == nil {
		return 2
	}
	return *u.KeepAgentVersions
}

// PreUpgradeKept mirrors the server default (3).
func (u UpdateSettings) PreUpgradeKept() int {
	if u.KeepPreUpgrade == nil {
		return 3
	}
	return *u.KeepPreUpgrade
}

func humanBytes(b uint64) string { return units.Bytes(b, false) }

// sourceOf is the update source, also when it is left empty.
func sourceOf(c UpdateSettings) string {
	if c.Source == "" {
		return DefaultUpdateSource
	}
	return c.Source
}

// UpdateSettingsPost serves POST /settings/updates.
func (d Deps) UpdateSettingsPost(w http.ResponseWriter, r *http.Request, _ string) {
	const back = "/settings/updates"
	src := strings.TrimSpace(r.FormValue("source"))
	if src != "" && !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "file://") && !filepath.IsAbs(src) {
		d.RedirectErr(w, r, back, errors.New("the update source is an https:// address or a folder on the server (/path or file:///path)"))
		return
	}
	cfg := UpdateSettings{Source: src, AutoAgents: r.FormValue("auto_agents") == "on", Notify: r.FormValue("notify") == "on"}
	// Old agent versions and copies before updates (#112); a form without
	// the fields keeps the saved values.
	old := d.UpdateSettings(r.Context())
	cfg.KeepAgentVersions, cfg.KeepPreUpgrade = old.KeepAgentVersions, old.KeepPreUpgrade
	cfg.AutoInstall, cfg.AutoHour, cfg.AutoAfterDays = old.AutoInstall, old.AutoHour, old.AutoAfterDays
	if r.FormValue("auto_form") != "" { // only where the console can install them
		hour, err1 := strconv.Atoi(r.FormValue("auto_hour"))
		days, err2 := strconv.Atoi(r.FormValue("auto_after_days"))
		if err1 != nil || err2 != nil || hour < 0 || hour > 23 || days < 0 || days > d.MaxAutoDays {
			d.RedirectErr(w, r, back, d.ErrAutoDays)
			return
		}
		cfg.AutoInstall, cfg.AutoHour, cfg.AutoAfterDays = r.FormValue("auto_install") == "on", hour, &days
	}
	maxKeep := d.MaxKeep
	if maxKeep == 0 {
		maxKeep = 100
	}
	for _, f := range []struct {
		name     string
		min      int
		dst      **int
		errorMsg string
	}{
		{"keep_agent_versions", 0, &cfg.KeepAgentVersions, "keep 0 (all) to 100 agent versions"},
		{"keep_pre_upgrade", 1, &cfg.KeepPreUpgrade, "keep 1 to 100 copies of the console made before updates"},
	} {
		v := strings.TrimSpace(r.FormValue(f.name))
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < f.min || n > maxKeep {
			d.RedirectErr(w, r, back, errors.New(f.errorMsg))
			return
		}
		*f.dst = &n
	}
	// Without updates known holes stay open, and another source decides which
	// (signed) release is offered: a stolen session must not be enough.
	if sourceOf(cfg) != sourceOf(old) || old.AutoInstall && !cfg.AutoInstall || old.Notify && !cfg.Notify {
		if err := d.ConfirmAdmin(r); err != nil {
			d.RedirectErr(w, r, back, err)
			return
		}
	}
	if err := d.SaveUpdateSettings(r.Context(), cfg); err != nil {
		d.ServerError(w, err)
		return
	}
	d.Audit(r, "settings.updates", "source %q, agents automatically %v, agent versions kept %d, copies before updates kept %d, new versions installed automatically %v (from %d:00, %d days after the release)",
		cfg.Source, cfg.AutoAgents, cfg.AgentVersionsKept(), cfg.PreUpgradeKept(), cfg.AutoInstall, cfg.AutoHour, cfg.AutoDays())
	if cfg.Source != "" && d.HasUpdater != nil && d.HasUpdater() {
		if err := d.CheckUpdates(r.Context()); err != nil {
			d.RedirectErr(w, r, back, fmt.Errorf("saved, but the source cannot be read: %v", err))
			return
		}
	}
	d.RedirectMsg(w, r, back, "Update settings saved.")
}

// UpdateCleanup serves POST /settings/updates/cleanup: removes the
// agent packages of old versions and the oldest copies made before updates
// now, as the settings say (#112).
func (d Deps) UpdateCleanup(w http.ResponseWriter, r *http.Request, _ string) {
	const back = "/settings/updates"
	cfg := d.UpdateSettings(r.Context())
	if cfg.AgentVersionsKept() == 0 {
		d.RedirectErr(w, r, back, errors.New("all agent versions are kept (setting 0); set how many to keep first"))
		return
	}
	removed, freed, err := d.CleanupDist(r.Context())
	freed += d.PrunePreUpgrade(cfg.PreUpgradeKept())
	d.Audit(r, "update.cleanup", "agent packages of %s removed, %s freed", strings.Join(append([]string{}, removed...), ", "), humanBytes(uint64(max(freed, 0)))) // #nosec G115 -- a size, not negative
	if err != nil {
		d.RedirectErr(w, r, back, fmt.Errorf("some old agent packages could not be removed: %v", err))
		return
	}
	d.RedirectMsg(w, r, back, fmt.Sprintf("Old versions removed: %s freed.", humanBytes(uint64(max(freed, 0))))) // #nosec G115 -- not negative
}

func (d Deps) UpdateCheck(w http.ResponseWriter, r *http.Request, _ string) {
	const back = "/settings/updates"
	if d.HasUpdater == nil || !d.HasUpdater() || d.UpdateSettings(r.Context()).Source == "" {
		d.RedirectErr(w, r, back, errors.New("set an update source first"))
		return
	}
	if err := d.CheckUpdates(r.Context()); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	if version, ok := d.AvailableUpdate(); !ok {
		d.RedirectMsg(w, r, back, "BackupZit "+d.Version+" is up to date.")
		return
	} else {
		d.RedirectMsg(w, r, back, "Version "+version+" is available.")
	}
}

// UpdateInstall serves POST /settings/updates/install.
func (d Deps) UpdateInstall(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/updates"
	if d.HasUpdater == nil || !d.HasUpdater() {
		d.RedirectErr(w, r, back, errors.New("updates are not available in this mode"))
		return
	}
	// Ask the source again first: it may offer another version by now (the
	// testing channel keeps only the newest candidate, so the files of the
	// version seen hours ago are gone and their download fails with 404).
	src := update.Source{Base: d.UpdateSettings(r.Context()).Source}
	if src.Base != "" {
		if err := d.CheckUpdates(r.Context()); err != nil {
			d.RedirectErr(w, r, back, err)
			return
		}
	}
	m, raw, sig := d.AvailableManifest()
	if m == nil {
		d.RedirectErr(w, r, back, errors.New("no newer version is known; check for updates first"))
		return
	}
	// Never install another version than the one whose notes were shown.
	if seen := r.FormValue("version"); seen != "" && seen != m.Version {
		d.RedirectMsg(w, r, back, "The update source now offers "+m.Version+" instead of "+seen+": read its notes below, then install it.")
		return
	}
	fetch := func(f update.File, dst string) error { return src.Download(r.Context(), f, dst) }
	if err := d.StageUpdate(r.Context(), m, raw, sig, fetch, user); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	d.Audit(r, "update.install", "%s \u2192 %s", d.Version, m.Version)
	d.RedirectMsg(w, r, back, "Installing BackupZit "+m.Version+". The console restarts within a few minutes; reload this page then.")
}

// UpdateUpload installs a release uploaded as files (no internet access).
func (d Deps) UpdateUpload(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/updates"
	if d.HasUpdater == nil || !d.HasUpdater() {
		d.RedirectErr(w, r, back, errors.New("updates are not available in this mode"))
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil { // #nosec G120 -- bounded to 64 MiB; admin-only update upload
		d.RedirectErr(w, r, back, errors.New("upload manifest.json, manifest.json.sig and the server package"))
		return
	}
	read := func(name string, max int64) ([]byte, error) {
		f, _, err := r.FormFile(name)
		if err != nil {
			return nil, fmt.Errorf("%s is missing", name)
		}
		defer f.Close()
		return io.ReadAll(io.LimitReader(f, max))
	}
	raw, err1 := read("manifest", 1<<20)
	sigB, err2 := read("signature", 4096)
	if err := errors.Join(err1, err2); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	sig := strings.TrimSpace(string(sigB))
	m, err := update.Verify(raw, sig, nil)
	if err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	fetch := func(f update.File, dst string) error {
		in, _, err := r.FormFile("package")
		if err != nil {
			return errors.New("the server package is missing")
		}
		defer in.Close()
		out, err := os.OpenFile(dst+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640) // #nosec G302 G304 -- package file, readable by the service group
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		_ = out.Close()
		if err := update.CheckFile(dst+".part", f); err != nil {
			_ = os.Remove(dst + ".part")
			return err
		}
		return os.Rename(dst+".part", dst)
	}
	if err := d.StageUpdate(r.Context(), m, raw, sig, fetch, user); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	d.Audit(r, "update.install", "%s \u2192 %s (uploaded)", d.Version, m.Version)
	d.RedirectMsg(w, r, back, "Installing BackupZit "+m.Version+". The console restarts within a few minutes; reload this page then.")
}

// OSAction serves POST /settings/os.
func (d Deps) OSAction(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/updates#os"
	var action, msg string
	enable := false
	switch r.FormValue("action") {
	case "status":
		action, msg = update.ActionOSStatus, "Checking for operating system updates; reload the page in a minute."
	case "auto-on":
		action, enable, msg = update.ActionOSAuto, true, "Switching on automatic security updates."
	case "auto-off":
		if err := d.ConfirmAdmin(r); err != nil {
			d.RedirectErr(w, r, back, err)
			return
		}
		action, msg = update.ActionOSAuto, "Switching off automatic security updates."
	case "upgrade":
		action, msg = update.ActionOSUpgrade, "Installing all operating system updates; this can take a few minutes."
	case "reboot":
		action, msg = update.ActionReboot, "The server restarts now; the console is back in a few minutes."
	default:
		d.RedirectErr(w, r, back, errors.New("unknown action"))
		return
	}
	if err := d.RequestOS(r.Context(), action, enable, user); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	d.Audit(r, "os."+r.FormValue("action"), "")
	d.RedirectMsg(w, r, back, msg)
}
