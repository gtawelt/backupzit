package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/netcfg"
	"github.com/max-zit/backupzit/internal/update"
)

// Settings → Network: the appliance's address, server name and SSH,
// applied by the root helper (the console itself runs unprivileged).

// netSystem is the system whose network the page shows (tests replace it).
var netSystem = netcfg.Default

type networkPage struct {
	Available bool   // the appliance with the root helper
	Appliance bool   // the BackupZit appliance (#177: the Settings entry says why not)
	Reason    string // why not
	Status    *netcfg.Status
	SSH       netcfg.SSHConfig
	TimeZone  string   // system time zone, e.g. Europe/Belgrade
	Zones     []string // the zones the system knows
	Result    *update.OSResult
	Pending   bool
	DNS       string
	Address   string // for the form: the static address or the current one
}

func (s *Server) networkPageData(ctx context.Context) networkPage {
	var p networkPage
	p.Appliance = netSystem.IsAppliance() && !InContainer()
	switch {
	case InContainer():
		p.Reason = "This console runs in a container: its network is set on the Docker host and in docker-compose.yml."
		return p
	case !netSystem.IsAppliance():
		p.Reason = "Network settings are managed here only on the BackupZit appliance. On this server, change them with the tools of its operating system."
		return p
	case s.upd == nil || !s.upd.helper:
		p.Reason = "The root helper of the console package is missing, so the console cannot change network settings."
		return p
	}
	p.Available = true
	p.Status, _ = netSystem.Current(ctx)
	if p.Status != nil {
		p.DNS = strings.Join(p.Status.DNS, ", ")
		p.Address = p.Status.Address
		if p.Address == "" && len(p.Status.Addresses) > 0 {
			p.Address = p.Status.Addresses[0]
		}
	}
	p.SSH = netSystem.SSH(ctx)
	p.TimeZone = netSystem.TimeZone()
	if out, err := netSystem.Run(ctx, "timedatectl", "list-timezones"); err == nil {
		p.Zones = strings.Fields(out)
	}
	var res update.OSResult
	if update.ReadJSON(filepath.Join(s.upd.dir, "net-result.json"), &res) == nil {
		p.Result = &res
	}
	if _, err := os.Stat(filepath.Join(s.upd.dir, "request.json")); err == nil {
		p.Pending = true
	}
	return p
}

// requestHelper hands a request to the root helper.
func (s *Server) requestHelper(req update.Request) error {
	if s.upd == nil || !s.upd.helper || !netSystem.IsAppliance() {
		return errors.New("network settings can only be changed on the BackupZit appliance")
	}
	if _, err := os.Stat(filepath.Join(s.upd.dir, "request.json")); err == nil {
		return errors.New("another task of the server is in progress; try again in a minute")
	}
	req.Requested = time.Now().UTC()
	return update.WriteJSON(filepath.Join(s.upd.dir, "request.json"), req, 0o640)
}

// The POST handlers live in internal/server/web (plan 05-08, tracer:
// the network settings); these wrappers keep the routes and the
// package-internal tests unchanged. networkPageData stays here: it is
// page data of the settings template, rendered in this package.

func (s *Server) handleNetworkSettings(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().NetworkSettings(w, r, user)
}

func (s *Server) handleSSHSettings(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().SSHSettings(w, r, user)
}

func (s *Server) handleTimeZoneSettings(w http.ResponseWriter, r *http.Request, user string) {
	s.webDeps().TimeZoneSettings(w, r, user)
}
