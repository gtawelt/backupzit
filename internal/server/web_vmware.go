package server

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/max-zit/backupzit/internal/vmware"
)

// The VMware host handlers live in internal/server/web (plan 05-08);
// these wrappers keep the routes and package-internal tests unchanged.
// The periodic inventory refresh below stays here: it is a Store
// behaviour of the server, not a web handler.

// storeVMwareDirect connects to a host with its confirmed fingerprints and
// stores it with what it read there. sshErr: SSH does not work.
func (s *Server) storeVMwareDirect(ctx context.Context, h VMwareHost) (_ VMwareHost, c *vmware.Client, sshErr, err error) {
	inv, c, sshErr, err := probeVMware(ctx, h)
	if err != nil {
		return h, nil, nil, fmt.Errorf("cannot connect to %s: %v", h.Address, err)
	}
	// The SSH host key stays the confirmed one: one seen only now (SSH was
	// off a moment ago) is confirmed on the Agents page.
	h.Thumbprint, h.Version, h.APIWrites, h.SSHOK, h.Inventory = c.Thumbprint, c.Version, c.APIWrites, sshErr == nil, inv
	h.RepoDir = newVMwareRepoDir(h.Name)
	if h.ID, err = s.store.CreateVMwareHost(ctx, h); err != nil {
		return h, nil, nil, err
	}
	if sshErr != nil {
		_ = s.store.saveVMwareInventory(ctx, h.ID, nil, "", h.APIWrites, false, c.SSHHostKey, "SSH: "+sshErr.Error())
	}
	return h, c, sshErr, nil
}

// acceptVMwareSSHKey pins the confirmed SSH host key and checks the host
// with it; the result of the check shows in the host's row.
func (s *Server) acceptVMwareSSHKey(ctx context.Context, h VMwareHost, key string) error {
	if err := s.store.confirmVMwareSSHKey(ctx, h.ID, key); err != nil {
		return err
	}
	h.SSHHostKey = key
	if h.ViaProxy {
		_, _ = s.store.db.Exec(ctx, `UPDATE vmware_hosts SET last_error='' WHERE id=$1`, h.ID)
		_, _ = s.store.queueVMwareProbe(ctx, h, "manual")
		return nil
	}
	_ = s.store.RefreshVMwareHost(ctx, h)
	return nil
}

var (
	vmwareRefreshing atomic.Bool
	vmwareTried      sync.Map // host ID → time of the last attempt
)

// refreshVMware re-reads the VM lists of ESXi hosts every 10 minutes.
func (s *Store) refreshVMware(ctx context.Context, now time.Time) {
	if !vmwareRefreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer vmwareRefreshing.Store(false)
		hosts, err := s.ListVMwareHosts(ctx)
		if err != nil {
			return
		}
		s.pruneProbeRuns(ctx)
		for _, h := range hosts {
			if t, ok := vmwareTried.Load(h.ID); ok && now.Sub(t.(time.Time)) < 10*time.Minute {
				continue
			}
			if h.InventoryAt == nil || now.Sub(*h.InventoryAt) >= 10*time.Minute {
				vmwareTried.Store(h.ID, now)
				if h.ViaProxy {
					// The proxy reads it (#51); a busy or offline proxy just
					// leaves the list as it is.
					_, _ = s.queueVMwareProbe(ctx, h, "scheduled")
					continue
				}
				_ = s.RefreshVMwareHost(ctx, h)
			}
		}
	}()
}

// auditProbe records that the console, or the proxy agent via, read the
// fingerprints of a host that is being added (no password is sent yet):
// it connects to any address the user enters, so the attempt is logged
// also when the host is not added.
func (s *Server) auditProbe(r *http.Request, address, via, fp, sfp string, err error) {
	who := ""
	if via != "" {
		who = " through " + via
	}
	switch {
	case err != nil:
		s.audit(r, "vmware.probe", "%s%s: fingerprints not read: %v", address, who, err)
	case sfp == "":
		s.audit(r, "vmware.probe", "%s%s: certificate %s shown for confirmation", address, who, fp)
	default:
		s.audit(r, "vmware.probe", "%s%s: certificate %s, SSH host key %s shown for confirmation", address, who, fp, sfp)
	}
}

// confirmVMware shows the fingerprints of an ESXi host or vCenter for
// confirmation (B3).
func (s *Server) confirmVMware(w http.ResponseWriter, r *http.Request, user string, p *pendingConnect, fp, sfp string) {
	p.Prints = []identityPrint{{Label: "HTTPS certificate", Value: fp}}
	if sfp != "" {
		p.Prints = append(p.Prints, identityPrint{Label: "SSH host key", Value: sfp})
	}
	s.renderConfirmIdentity(w, r, user, p, "/vmware/confirm", "/agents#vmware",
		"On the host's console (DCUI or ESXi Shell): openssl x509 -in /etc/vmware/ssl/rui.crt -noout -fingerprint -sha256 shows the certificate (as hexadecimal); the host client shows it under Manage → Security & users → Certificates.")
}

func (s *Server) handleVMwareCreate(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareCreate(w, r, user)
}

func (s *Server) handleVMwareConfirm(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareConfirm(w, r, user)
}

func (s *Server) handleVMwareRefresh(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareRefresh(w, r, user)
}

func (s *Server) handleVMwareMethod(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareMethod(w, r, user)
}

func (s *Server) handleVMwareCertificate(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareCertificate(w, r, user)
}

func (s *Server) handleVMwareSSHKey(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareSSHKey(w, r, user)
}

func (s *Server) handleVMwareProxy(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareProxy(w, r, user)
}

func (s *Server) handleVMwareDelete(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareDelete(w, r, user)
}

func (s *Server) handleVMwareHotAdd(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().VMwareHotAdd(w, r, user)
}
