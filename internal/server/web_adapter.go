package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/max-zit/backupzit/internal/server/core"
	"github.com/max-zit/backupzit/internal/server/web"
	"github.com/max-zit/backupzit/internal/update"
)

// Web wiring (plan 05-08): the network/VMware/update handlers live in
// internal/server/web and work over Deps callbacks; this adapter backs
// them with the existing server machinery (flash redirects with the
// unchanged signing key, audit, root helper, store, updater) — sole
// behaviour source, no change. The old handler methods are thin
// wrappers delegating here.

func serverVMware(h core.VMwareHost) VMwareHost {
	return VMwareHost{
		ID: h.ID, Name: h.Name, Address: h.Address, Username: h.Username,
		Password: h.Password, Thumbprint: h.Thumbprint, SSHHostKey: h.SSHHostKey,
		Method: h.Method, ProxyAgentID: h.ProxyAgentID, HotAdd: h.HotAdd,
		ViaProxy: h.ViaProxy, RepoDir: h.RepoDir, Inventory: h.Inventory,
		Version: h.Version, APIWrites: h.APIWrites, SSHOK: h.SSHOK, LastError: h.LastError,
	}
}

func coreVMware(h VMwareHost) core.VMwareHost {
	return core.VMwareHost{
		ID: h.ID, Name: h.Name, Address: h.Address, Username: h.Username,
		Password: h.Password, Thumbprint: h.Thumbprint, SSHHostKey: h.SSHHostKey,
		Method: h.Method, ProxyAgentID: h.ProxyAgentID, HotAdd: h.HotAdd,
		ViaProxy: h.ViaProxy, RepoDir: h.RepoDir, Inventory: h.Inventory,
		Version: h.Version, APIWrites: h.APIWrites, SSHOK: h.SSHOK, LastError: h.LastError,
	}
}

func webUpdateSettings(u UpdateSettings) web.UpdateSettings {
	return web.UpdateSettings{
		Source: u.Source, AutoAgents: u.AutoAgents, Notify: u.Notify,
		KeepAgentVersions: u.KeepAgentVersions, KeepPreUpgrade: u.KeepPreUpgrade,
		AutoInstall: u.AutoInstall, AutoHour: u.AutoHour, AutoAfterDays: u.AutoAfterDays,
	}
}

func serverUpdateSettings(u web.UpdateSettings) UpdateSettings {
	return UpdateSettings{
		Source: u.Source, AutoAgents: u.AutoAgents, Notify: u.Notify,
		KeepAgentVersions: u.KeepAgentVersions, KeepPreUpgrade: u.KeepPreUpgrade,
		AutoInstall: u.AutoInstall, AutoHour: u.AutoHour, AutoAfterDays: u.AutoAfterDays,
	}
}

func (s *Server) webDeps() web.Deps {
	return web.Deps{
		Store:         core.NewStore(coreBackend{s: s}),
		Audit:         s.audit,
		RedirectErr:   redirectErr,
		RedirectMsg:   redirectMsg,
		RedirectFlash: redirectFlash,
		ServerError:   s.serverError,
		Translate: func(r *http.Request, format string, args ...any) string {
			return requestLanguage(r).T(format, args...)
		},
		RequestHelper: s.requestHelper,
		ConfirmAdmin:  s.confirmAdmin,

		ValidAddress: validAddress,
		UserModeJobErr: func(a core.Agent) error {
			return userModeJobErr(Agent{UserMode: a.UserMode, Hostname: a.Hostname, DisplayName: a.DisplayName}, JobVM)
		},
		FourEyes: func(ctx context.Context) bool { return s.store.fourEyes(ctx) },

		GetVMwareHost: func(ctx context.Context, id int64) (core.VMwareHost, error) {
			h, err := s.store.GetVMwareHost(ctx, id)
			return coreVMware(h), err
		},
		CreateVMwareHost: func(ctx context.Context, h core.VMwareHost) (int64, error) {
			return s.store.CreateVMwareHost(ctx, serverVMware(h))
		},
		SaveVMwareInventory: func(ctx context.Context, id int64, apiWrites, sshOK bool, lastErr string) error {
			return s.store.saveVMwareInventory(ctx, id, nil, "", apiWrites, sshOK, "", lastErr)
		},
		RefreshVMwareHost: func(ctx context.Context, h core.VMwareHost) error {
			return s.store.RefreshVMwareHost(ctx, serverVMware(h))
		},
		UpdateVMwareMethod: func(ctx context.Context, id int64, method string, apiWrites, sshOK bool) error {
			return s.store.UpdateVMwareMethod(ctx, id, method, apiWrites, sshOK)
		},
		UpdateVMwareThumbprint: func(ctx context.Context, id int64, fp string) error {
			return s.store.UpdateVMwareThumbprint(ctx, id, fp)
		},
		ClearVMwareLastError: func(ctx context.Context, id int64) {
			_, _ = s.store.db.Exec(ctx, `UPDATE vmware_hosts SET last_error='' WHERE id=$1`, id)
		},
		UpdateVMwareProxy: func(ctx context.Context, id, agentID int64) error {
			return s.store.UpdateVMwareProxy(ctx, id, agentID)
		},
		UpdateVMwareHotAdd: func(ctx context.Context, id int64, on bool) error {
			return s.store.UpdateVMwareHotAdd(ctx, id, on)
		},
		DeleteVMwareHost: func(ctx context.Context, id int64) error {
			return s.store.DeleteVMwareHost(ctx, id)
		},
		QueueVMwareProbe: func(ctx context.Context, h core.VMwareHost, trigger string) (int64, error) {
			id, err := s.store.queueVMwareProbe(ctx, serverVMware(h), trigger)
			if errors.Is(err, errProbeQueued) {
				return id, web.ErrProbeQueued
			}
			return id, err
		},
		WaitProbe: func(ctx context.Context, runID int64, d time.Duration) (string, string, bool) {
			run, done := s.store.waitProbe(ctx, runID, d)
			return run.Status, run.Message, done
		},
		ProbeVMware: func(ctx context.Context, h core.VMwareHost) (web.ProbeResult, error) {
			inv, c, sshErr, err := probeVMware(ctx, serverVMware(h))
			if err != nil {
				return web.ProbeResult{}, err
			}
			return web.ProbeResult{
				Inventory: inv, Thumbprint: c.Thumbprint, SSHHostKey: c.SSHHostKey,
				Version: c.Version, Method: c.Method(), APIWrites: c.APIWrites,
				VCenter: c.VCenter, SSHError: sshErr,
			}, nil
		},
		ConfirmVMware: func(w http.ResponseWriter, r *http.Request, user string, h core.VMwareHost, fp, sfp string) {
			sh := serverVMware(h)
			s.confirmVMware(w, r, user, &pendingConnect{By: user, VMware: &sh}, fp, sfp)
		},
		CreateVMwareViaProxy: func(w http.ResponseWriter, r *http.Request, h core.VMwareHost) {
			s.createVMwareViaProxy(w, r, serverVMware(h))
		},
		AddVMwareViaProxy: func(w http.ResponseWriter, r *http.Request, h core.VMwareHost) {
			s.addVMwareViaProxy(w, r, serverVMware(h))
		},
		TakePendingVMware: func(id, user string) (core.VMwareHost, []string, bool, bool) {
			p, err := s.pendings().take(id, user)
			if err != nil || p.VMware == nil || len(p.Prints) == 0 {
				return core.VMwareHost{}, nil, false, false
			}
			prints := make([]string, len(p.Prints))
			for i, pr := range p.Prints {
				prints[i] = pr.Value
			}
			return coreVMware(*p.VMware), prints, p.Via, true
		},
		NeedsApproval: func(w http.ResponseWriter, r *http.Request, back, action string, id int64, name string) bool {
			return s.needsApproval(w, r, back, action, id, name, nil)
		},
		AgentRepoDir: agentRepoDir,

		Version:     s.Version,
		MaxKeep:     maxKeep,
		MaxAutoDays: maxAutoDays,
		ErrAutoDays: errAutoDays,
		UpdateSettings: func(ctx context.Context) web.UpdateSettings {
			return webUpdateSettings(s.updateSettings(ctx))
		},
		SaveUpdateSettings: func(ctx context.Context, u web.UpdateSettings) error {
			return s.store.SetSetting(ctx, settingUpdates, serverUpdateSettings(u))
		},
		CheckUpdates: s.checkUpdates,
		HasUpdater:   func() bool { return s.upd != nil },
		AvailableUpdate: func() (string, bool) {
			if s.upd == nil {
				return "", false
			}
			s.upd.mu.Lock()
			defer s.upd.mu.Unlock()
			if s.upd.available == nil {
				return "", false
			}
			return s.upd.available.Version, true
		},
		AvailableManifest: func() (*update.Manifest, []byte, string) {
			if s.upd == nil {
				return nil, nil, ""
			}
			s.upd.mu.Lock()
			defer s.upd.mu.Unlock()
			return s.upd.available, s.upd.raw, s.upd.sig
		},
		StageUpdate: s.stageUpdate,
		CleanupDist: s.cleanDist,
		PrunePreUpgrade: func(kept int) int64 {
			if s.DistDir == "" {
				return 0
			}
			pre := filepath.Join(filepath.Dir(s.DistDir), PreUpgradeDir)
			before := dirSize(pre)
			pruneDirs(pre, max(kept, 1))
			return before - dirSize(pre)
		},
		RequestOS: s.requestOS,
	}
}
