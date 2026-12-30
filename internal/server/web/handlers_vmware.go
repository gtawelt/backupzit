package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/server/core"
	"github.com/max-zit/backupzit/internal/vmware"
)

// VMware host handlers, moved from internal/server/web_vmware.go
// (plan 05-08). Form parsing, validation and messages are unchanged;
// store/probe operations come through Deps (see handlers.go).

// VMwareCreate adds an ESXi host: the connection is checked first and
// the host's certificate and SSH key are pinned from then on.
func (d Deps) VMwareCreate(w http.ResponseWriter, r *http.Request, user string) {
	h := core.VMwareHost{
		Name:     strings.TrimSpace(r.FormValue("name")),
		Address:  strings.TrimSpace(r.FormValue("address")),
		Username: strings.TrimSpace(r.FormValue("username")),
		Password: r.FormValue("password"),
		Method:   vmwareMethod(r.FormValue("method")),
	}
	if h.Name == "" {
		h.Name = h.Address
	}
	if !d.ValidAddress(h.Address) || len(h.Name) > 80 || h.Username == "" {
		d.RedirectErr(w, r, "/agents#vmware", errors.New("enter the ESXi host's address, a user and its password"))
		return
	}
	// A host of their own would let a stolen session restore whole VMs to it:
	// confirmed, as adding storage is.
	if err := d.ConfirmAdmin(r); err != nil {
		d.RedirectErr(w, r, "/agents#vmware", err)
		return
	}
	if id := webFormID(r, "proxy_agent_id"); id > 0 {
		a, err := d.Store.GetAgent(r.Context(), id)
		if err != nil {
			d.RedirectErr(w, r, "/agents#vmware", errors.New("unknown proxy agent"))
			return
		}
		// An agent in user mode cannot back up VMs (0.77 F2).
		if err := d.UserModeJobErr(a); err != nil {
			d.RedirectErr(w, r, "/agents#vmware", err)
			return
		}
		h.ProxyAgentID = &id
	}
	if r.FormValue("via_proxy") == "on" {
		d.CreateVMwareViaProxy(w, r, h)
		return
	}
	// The certificate and the SSH host key are shown and confirmed before
	// the password is sent (B3); the connection then accepts only them.
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	fp, sfp, err := vmware.PresentedFingerprints(ctx, h.Address)
	if err != nil {
		d.auditProbe(r, h.Address, "", "", "", err)
		d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("cannot connect to %s: %v", h.Address, err))
		return
	}
	d.auditProbe(r, h.Address, "", fp, sfp, nil)
	d.ConfirmVMware(w, r, user, h, fp, sfp)
}

// auditProbe records that the console, or the proxy agent via, read the
// fingerprints of a host that is being added (no password is sent yet):
// it connects to any address the user enters, so the attempt is logged
// also when the host is not added.
func (d Deps) auditProbe(r *http.Request, address, via, fp, sfp string, err error) {
	who := ""
	if via != "" {
		who = " through " + via
	}
	switch {
	case err != nil:
		d.Audit(r, "vmware.probe", "%s%s: fingerprints not read: %v", address, who, err)
	case sfp == "":
		d.Audit(r, "vmware.probe", "%s%s: certificate %s shown for confirmation", address, who, fp)
	default:
		d.Audit(r, "vmware.probe", "%s%s: certificate %s, SSH host key %s shown for confirmation", address, who, fp, sfp)
	}
}

// VMwareConfirm adds an ESXi host once the user confirmed its
// certificate and SSH host key (B3).
func (d Deps) VMwareConfirm(w http.ResponseWriter, r *http.Request, user string) {
	h, prints, via, ok := d.TakePendingVMware(r.FormValue("pending"), user)
	if !ok || len(prints) == 0 {
		d.RedirectErr(w, r, "/agents#vmware", errors.New("the confirmation expired; enter the details again"))
		return
	}
	h.Thumbprint = prints[0]
	if len(prints) > 1 {
		h.SSHHostKey = prints[1]
	}
	if via {
		d.AddVMwareViaProxy(w, r, h)
		return
	}
	d.createVMwareDirect(w, r, h)
}

// createVMwareDirect connects to a host with its confirmed fingerprints
// and stores it.
func (d Deps) createVMwareDirect(w http.ResponseWriter, r *http.Request, h core.VMwareHost) {
	c, err := d.ProbeVMware(r.Context(), h)
	if err != nil {
		d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("cannot connect to %s: %v", h.Address, err))
		return
	}
	h.Thumbprint, h.SSHHostKey, h.Version, h.APIWrites, h.SSHOK, h.Inventory = c.Thumbprint, c.SSHHostKey, c.Version, c.APIWrites, c.SSHError == nil, c.Inventory
	b := make([]byte, 4)
	rand.Read(b)
	h.RepoDir = d.AgentRepoDir("esxi-"+h.Name, hex.EncodeToString(b))
	id, err := d.CreateVMwareHost(r.Context(), h)
	if err != nil {
		d.RedirectErr(w, r, "/agents#vmware", err)
		return
	}
	if c.SSHError != nil {
		_ = d.SaveVMwareInventory(r.Context(), id, h.APIWrites, false, "SSH: "+c.SSHError.Error())
	}
	d.Audit(r, "vmware.create", "%s (%s), certificate %s", h.Name, h.Address, h.Thumbprint)
	msg := fmt.Sprintf("ESXi host %s added (ESXi %s). Its certificate %s is pinned.", h.Name, h.Version, h.Thumbprint)
	if c.VCenter {
		msg = fmt.Sprintf("vCenter Server %s added (vCenter %s). Its certificate %s is pinned.", h.Name, h.Version, h.Thumbprint)
	}
	if c.Method == vmware.MethodAPI {
		msg += " It is licensed: backups and restores use the vSphere API, SSH is not needed."
	} else if c.SSHError != nil {
		msg += " SSH is not reachable: enable it on the host (Host → Actions → Services → Enable Secure Shell) — restores and backups on the free license need it."
	}
	if h.ProxyAgentID == nil {
		msg += " Choose a proxy agent before creating jobs."
	}
	d.RedirectMsg(w, r, "/agents#vmware", msg)
}

func (d Deps) VMwareRefresh(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := webPathID(r)
	h, err := d.GetVMwareHost(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if h.ViaProxy {
		// The proxy reads it (#51); the page shows the result when it is
		// quick, otherwise a moment later.
		runID, err := d.QueueVMwareProbe(r.Context(), h, "manual")
		if err != nil && !errors.Is(err, ErrProbeQueued) {
			d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("%s: %v", h.Name, err))
			return
		}
		if err == nil {
			if status, message, done := d.WaitProbe(r.Context(), runID, 15*time.Second); done {
				if status != "success" {
					d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("%s: %s", h.Name, message))
					return
				}
				d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "VM list of %s refreshed through the proxy agent.", h.Name))
				return
			}
		}
		d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "The proxy agent reads the VM list of %s as soon as it is free; reload this page in a minute.", h.Name))
		return
	}
	if err := d.RefreshVMwareHost(r.Context(), h); err != nil {
		d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("%s: %v", h.Name, err))
		return
	}
	d.RedirectMsg(w, r, "/agents#vmware", "VM list of "+h.Name+" refreshed.")
}

// vmwareMethod accepts the methods of the host form.
func vmwareMethod(m string) string {
	if m == vmware.MethodSSH || m == vmware.MethodAPI {
		return m
	}
	return vmware.MethodAuto
}

// VMwareMethod serves POST /vmware/{id}/method: how the host is
// changed (automatic, always SSH, always the API); checked at once.
func (d Deps) VMwareMethod(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := webPathID(r)
	h, err := d.GetVMwareHost(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.Method = vmwareMethod(r.FormValue("method"))
	if h.ViaProxy {
		// Checked by the proxy (#51): stored now, its check shows any error.
		if err := d.UpdateVMwareMethod(r.Context(), id, h.Method, h.APIWrites, h.SSHOK); err != nil {
			d.ServerError(w, err)
			return
		}
		d.Audit(r, "vmware.method", "%s: %q (checked through the proxy agent)", h.Name, h.Method)
		_, _ = d.QueueVMwareProbe(r.Context(), h, "manual")
		d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: saved; the proxy agent checks the connection now.", h.Name))
		return
	}
	c, err := d.ProbeVMware(r.Context(), h)
	if err != nil {
		d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("%s: %v", h.Name, err))
		return
	}
	if err := d.UpdateVMwareMethod(r.Context(), id, h.Method, c.APIWrites, c.SSHError == nil); err != nil {
		d.ServerError(w, err)
		return
	}
	d.Audit(r, "vmware.method", "%s: %q, now %s", h.Name, h.Method, c.Method)
	if c.SSHError != nil {
		d.RedirectErr(w, r, "/agents#vmware", errors.New(d.Translate(r, "%s now uses SSH, but SSH is not reachable: %v", h.Name, c.SSHError)))
		return
	}
	if c.Method == vmware.MethodAPI {
		d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: backups and restores now use the vSphere API.", h.Name))
		return
	}
	d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: backups and restores now use SSH.", h.Name))
}

// VMwareCertificate serves POST /vmware/{id}/certificate: an admin
// accepts the new certificate a host presented (after a reinstall, a
// renewed certificate or when vCenter took the host over). Only the
// fingerprint that was shown is accepted, and it is checked at once.
func (d Deps) VMwareCertificate(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := webPathID(r)
	h, err := d.GetVMwareHost(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	fp := r.FormValue("thumbprint")
	if fp == "" || fp != h.NewCertificate() {
		d.RedirectErr(w, r, "/agents#vmware", errors.New(d.Translate(r, "The certificate of %s changed again: refresh it and check the new fingerprint.", h.Name)))
		return
	}
	old := h.Thumbprint
	h.Thumbprint = fp
	if h.ViaProxy {
		// The proxy saw this fingerprint; its next check uses it (#51).
		if err := d.UpdateVMwareThumbprint(r.Context(), id, fp); err != nil {
			d.ServerError(w, err)
			return
		}
		d.ClearVMwareLastError(r.Context(), id)
		d.Audit(r, "vmware.certificate", "%s: certificate %s accepted (was %s), seen by the proxy agent", h.Name, fp, old)
		_, _ = d.QueueVMwareProbe(r.Context(), h, "manual")
		d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: the new certificate %s is pinned.", h.Name, fp))
		return
	}
	if err := d.RefreshVMwareHost(r.Context(), h); err != nil {
		d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("%s: %v", h.Name, err))
		return
	}
	if err := d.UpdateVMwareThumbprint(r.Context(), id, fp); err != nil {
		d.ServerError(w, err)
		return
	}
	d.Audit(r, "vmware.certificate", "%s: certificate %s accepted (was %s)", h.Name, fp, old)
	d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: the new certificate %s is pinned.", h.Name, fp))
}

func (d Deps) VMwareProxy(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := webPathID(r)
	h, err := d.GetVMwareHost(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	aid := webFormID(r, "proxy_agent_id")
	a, err := d.Store.GetAgent(r.Context(), aid)
	if err != nil {
		d.RedirectErr(w, r, "/agents#vmware", errors.New("unknown agent"))
		return
	}
	// A recovery or removed agent never runs the backups; with four-eyes
	// approval an offline one is refused too: a proxy switch must not stop
	// the VMware backups quietly (0.72 review R2-2).
	if a.Recovery || a.RemovedAt != nil || (!a.Online() && d.FourEyes(r.Context())) {
		d.RedirectFlash(w, r, "/agents#vmware", "err", "Choose an installed agent that is online as the proxy agent.")
		return
	}
	if err := d.UserModeJobErr(a); err != nil {
		d.RedirectErr(w, r, "/agents#vmware", err)
		return
	}
	if err := d.UpdateVMwareProxy(r.Context(), id, aid); err != nil {
		d.ServerError(w, err)
		return
	}
	d.Audit(r, "vmware.proxy", "%s via %s", h.Name, a.Hostname)
	if h.ViaProxy {
		h.ProxyAgentID = &aid
		if _, err := d.QueueVMwareProbe(r.Context(), h, "manual"); err != nil && !errors.Is(err, ErrProbeQueued) {
			d.RedirectErr(w, r, "/agents#vmware", fmt.Errorf("%s is now backed up through %s, but its VM list cannot be read through it: %v", h.Name, a.Hostname, err))
			return
		}
	}
	d.RedirectMsg(w, r, "/agents#vmware", fmt.Sprintf("%s is now backed up through %s.", h.Name, a.Hostname))
}

func (d Deps) VMwareDelete(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := webPathID(r)
	h, err := d.GetVMwareHost(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if d.NeedsApproval(w, r, "/agents#vmware", "vmware.delete", id, h.Name) {
		return
	}
	if err := d.DeleteVMwareHost(r.Context(), id); err != nil {
		d.ServerError(w, err)
		return
	}
	d.Audit(r, "vmware.delete", "%s (%s)", h.Name, h.Address)
	d.RedirectMsg(w, r, "/agents#vmware", "ESXi host "+h.Name+" and its jobs removed. Its backups remain on the storage targets.")
}

// VMwareHotAdd serves POST /vmware/{id}/hotadd: hot-add on or off.
// The proxy agent checks itself, at each backup, whether it is a VM of the
// host; if not, or if anything fails, it copies the disks as before.
func (d Deps) VMwareHotAdd(w http.ResponseWriter, r *http.Request, _ string) {
	id, _ := webPathID(r)
	h, err := d.GetVMwareHost(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	on := r.FormValue("hot_add") == "on"
	if err := d.UpdateVMwareHotAdd(r.Context(), id, on); err != nil {
		d.ServerError(w, err)
		return
	}
	d.Audit(r, "vmware.hotadd", "%s: hot-add %v", h.Name, on)
	if on {
		d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: the proxy agent reads the disks of running VMs through its own VM (hot-add) when it can, otherwise it copies them as before.", h.Name))
		return
	}
	d.RedirectMsg(w, r, "/agents#vmware", d.Translate(r, "%s: the disks of running VMs are copied on the datastore.", h.Name))
}
