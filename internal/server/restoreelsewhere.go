package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/max-zit/backupzit/internal/api"
)

// A restore writes as root / SYSTEM on the agent it runs on, and that agent
// receives the storage credentials and the recovery key of the backup. The
// restore permission therefore covers the computer a backup is from only;
// any other one needs PermRestoreOther (audit 12/2026, N-3). Computers
// started from the recovery medium are always allowed: they replace a lost
// computer, and only an administrator creates the code they enroll with.

// settingRestoreElsewhere holds the lowest role that may restore onto
// another computer: "admin" (also when unset), "operator" or "restore".
const settingRestoreElsewhere = "restore_elsewhere_role"

// restoreElsewhereRoles are the choices of the setting, narrowest first.
var restoreElsewhereRoles = []string{"admin", "operator", "restore"}

var (
	errRestoreElsewhere = errors.New("this restore goes onto another computer than the one the backup is from, and your role may not do that: ask an administrator, or restore onto a computer started from the recovery medium")
	errElsewhereRole    = errors.New("choose who may restore onto another computer")
)

// restoreElsewhereRole is the lowest role that may restore onto another
// computer. A setting that cannot be read counts as the default.
func (s *Store) restoreElsewhereRole(ctx context.Context) string {
	var role string
	if err := s.GetSetting(ctx, settingRestoreElsewhere, &role); err != nil || !slices.Contains(restoreElsewhereRoles, role) {
		return "admin"
	}
	return role
}

// setRestoreElsewhereRole stores the setting.
func (s *Store) setRestoreElsewhereRole(ctx context.Context, role string) error {
	if !slices.Contains(restoreElsewhereRoles, role) {
		return errElsewhereRole
	}
	return s.SetSetting(ctx, settingRestoreElsewhere, role)
}

// rolesNow is the role matrix with the setting applied, for the pages that
// show it.
func (s *Store) rolesNow(ctx context.Context) []Role {
	low := s.restoreElsewhereRole(ctx)
	out := slices.Clone(Roles)
	for i, r := range out {
		if r.Has(PermRestore) && !r.Has(PermRestoreOther) && roleRank[r.Key] >= roleRank[low] {
			out[i].Perms = append(slices.Clone(r.Perms), PermRestoreOther)
		}
	}
	return out
}

// mayRestoreElsewhere tells whether the user of the request (for the API:
// the role of the token) may restore onto another computer.
func (s *Server) mayRestoreElsewhere(r *http.Request) bool {
	u := currentUser(r)
	if u.Can(string(PermRestoreOther)) {
		return true
	}
	return u.Can(string(PermRestore)) && roleRank[u.Role] >= roleRank[s.store.restoreElsewhereRole(r.Context())]
}

// restoreScope is where the user of a request may restore one backup to.
type restoreScope struct {
	any    bool
	owner  int64          // the agent the backup is from; 0: nobody knows
	hosts  map[int64]bool // agents of the same cluster, for whole VMs
	vmware int64          // the VMware connection of the backup
}

// restoreScope works out where the user may restore run to.
func (s *Server) restoreScope(r *http.Request, run Run) (restoreScope, error) {
	if s.mayRestoreElsewhere(r) {
		return restoreScope{any: true}, nil
	}
	ctx := r.Context()
	sc := restoreScope{owner: s.store.fileOwner(ctx, run)}
	if vmDetails(run) == nil {
		return sc, nil
	}
	if run.Kind == api.KindCopy {
		if j, ok := s.store.copySourceJob(ctx, run); ok && j.VMwareHostID != nil {
			sc.vmware = *j.VMwareHostID
		}
	} else if h, err := s.store.vmwareHostOfRun(ctx, run.ID); err == nil && h != nil {
		sc.vmware = h.ID
	}
	var err error
	sc.hosts, err = s.clusterOf(ctx, sc.owner)
	return sc, err
}

// clusterOf lists the agents on the nodes of the cluster agent id is on:
// VMs move between them, so a VM's backup is from all of them.
func (s *Server) clusterOf(ctx context.Context, id int64) (map[int64]bool, error) {
	own, err := s.store.agentAny(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	switch own.Platform() {
	case "hyperv":
		for _, a := range agents {
			// Only nodes somebody vouched for (0.71 X1).
			if own.HVClusterTrusted() && a.HVClusterTrusted() && strings.EqualFold(a.HVCluster(), own.HVCluster()) {
				out[a.ID] = true
			}
		}
	case "proxmox":
		p, err := s.store.pveScopes(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range agents {
			if a.Platform() == "proxmox" && p.scope(a.ID) == p.scope(own.ID) {
				out[a.ID] = true
			}
		}
	}
	return out, nil
}

// allows tells whether files, disks, systems or databases may go to a.
func (sc restoreScope) allows(a Agent) bool {
	return sc.any || a.Recovery || sc.owner != 0 && a.ID == sc.owner
}

// allowsVM tells whether a whole VM may go to the hypervisor of a.
func (sc restoreScope) allowsVM(a Agent) bool { return sc.allows(a) || sc.hosts[a.ID] }

// allowsVMware tells whether a whole VM may go to a VMware connection.
func (sc restoreScope) allowsVMware(hostID int64) bool {
	return sc.any || sc.vmware != 0 && sc.vmware == hostID
}

// offer keeps the agents a restore form may offer.
func offer(agents []Agent, ok func(Agent) bool) []Agent {
	return slices.DeleteFunc(slices.Clone(agents), func(a Agent) bool { return !ok(a) })
}

// checkRestoreElsewhere refuses a restore of backup run runID to an agent
// the user may not restore to. vm: a whole VM, for the agent's hypervisor.
func (s *Server) checkRestoreElsewhere(r *http.Request, runID, agentID int64, vm bool) error {
	if s.mayRestoreElsewhere(r) {
		return nil
	}
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		return err
	}
	a, err := s.store.agentAny(r.Context(), agentID)
	if errors.Is(err, ErrNotFound) {
		return nil // refused where the restore is queued
	} else if err != nil {
		return err
	}
	sc, err := s.restoreScope(r, run)
	if err != nil {
		return err
	}
	if sc.allows(a) || vm && sc.allowsVM(a) {
		return nil
	}
	return errRestoreElsewhere
}

// checkVMwareElsewhere is checkRestoreElsewhere for a VMware connection.
func (s *Server) checkVMwareElsewhere(r *http.Request, runID, hostID int64) error {
	if s.mayRestoreElsewhere(r) {
		return nil
	}
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		return err
	}
	sc, err := s.restoreScope(r, run)
	if err != nil {
		return err
	}
	if !sc.allowsVMware(hostID) {
		return errRestoreElsewhere
	}
	return nil
}

// handleSettingsRestoreElsewhere serves POST /settings/restore-elsewhere.
// More people get rights by it, so it asks who is there and, with four-eyes
// approval on, for a second administrator.
func (s *Server) handleSettingsRestoreElsewhere(w http.ResponseWriter, r *http.Request, _ string) {
	const back = "/settings/security#restore-elsewhere"
	ctx := r.Context()
	role := r.FormValue("role")
	if !slices.Contains(restoreElsewhereRoles, role) {
		redirectErr(w, r, back, errElsewhereRole)
		return
	}
	cur := s.store.restoreElsewhereRole(ctx)
	if roleRank[role] < roleRank[cur] {
		if err := s.confirmAdmin(r); err != nil {
			redirectErr(w, r, back, err)
			return
		}
		name, _ := roleByKey(role)
		if s.needsApproval(w, r, back, "settings.restore_to", 0, name.Name, role) {
			return
		}
	}
	if err := s.store.setRestoreElsewhereRole(ctx, role); err != nil {
		s.serverError(w, err)
		return
	}
	s.audit(r, "settings.restore_to", "lowest role: %s (before: %s)", role, cur)
	redirectMsg(w, r, back, "Settings saved.")
}
