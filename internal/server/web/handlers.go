// Package web holds the console's web handlers as a handler subpackage
// (phase 05, plan 05-08), following the REST split of plan 05-07: the
// handlers parse and validate forms, call the service core
// (internal/server/core) for data and reach the server-side services
// they must not import (flash redirects, audit, the root helper, the
// updater, VMware probes) only through Deps callbacks. The gate (s.ui),
// the templates/static/i18n embeds and the page rendering stay in
// internal/server, so no embed path changes (D-04). The server wires
// Deps in its web adapter; the old handler methods remain as thin
// wrappers, so routes and package-internal tests are unchanged.
package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/max-zit/backupzit/internal/netcfg"
	"github.com/max-zit/backupzit/internal/server/core"
	"github.com/max-zit/backupzit/internal/update"
)

// Deps wires the web handlers to the service core and the server-side
// services they must not import.
type Deps struct {
	Store *core.Store

	Audit       func(r *http.Request, action, format string, args ...any)
	RedirectErr func(w http.ResponseWriter, r *http.Request, to string, err error)
	RedirectMsg func(w http.ResponseWriter, r *http.Request, to, msg string)
	// RedirectFlash is redirectErr/redirectMsg with an explicit kind
	// (the proxy refusal of plan 05-08 uses it directly).
	RedirectFlash func(w http.ResponseWriter, r *http.Request, to, kind, text string)
	ServerError   func(w http.ResponseWriter, err error)
	// Translate renders a format string in the request's language the
	// way the server's requestLanguage(r).T does.
	Translate func(r *http.Request, format string, args ...any) string

	// Network and SSH/time zone settings: handed to the root helper.
	RequestHelper func(req update.Request) error
}

// --- Settings → Network (moved from internal/server/web_network.go) ---

// NetworkSettings handles POST /settings/network.
func (d Deps) NetworkSettings(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/network"
	c := netcfg.Config{DHCP: r.FormValue("mode") == "dhcp", Address: r.FormValue("address"), Gateway: r.FormValue("gateway"),
		DNS: strings.FieldsFunc(r.FormValue("dns"), func(r rune) bool { return r == ',' || r == ' ' }), Hostname: strings.TrimSpace(r.FormValue("hostname"))}
	if err := c.Validate(); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	if err := d.RequestHelper(update.Request{Action: update.ActionNetwork, Network: &c, User: user}); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	d.Audit(r, "settings.network", "%s", describeNetwork(c))
	msg := "Applying the network settings. If the address changes, open the console at the new address."
	if !c.DHCP {
		msg = "Applying the network settings: the console moves to the new address in a few seconds. If the gateway does not answer, the previous settings come back after half a minute."
	}
	d.RedirectMsg(w, r, back, msg)
}

func describeNetwork(c netcfg.Config) string {
	d := "DHCP"
	if !c.DHCP {
		d = c.Address + " gateway " + c.Gateway + " DNS " + strings.Join(c.DNS, ",")
	}
	if c.Hostname != "" {
		d += ", name " + c.Hostname
	}
	return d
}

// SSHSettings handles POST /settings/ssh.
func (d Deps) SSHSettings(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/network#ssh"
	port, err := strconv.Atoi(strings.TrimSpace(r.FormValue("port")))
	if err != nil {
		d.RedirectErr(w, r, back, errors.New("the SSH port must be a number"))
		return
	}
	c := netcfg.SSHConfig{Enabled: r.FormValue("enabled") == "on", Port: port}
	if err := c.Validate(); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	if err := d.RequestHelper(update.Request{Action: update.ActionSSH, SSH: &c, User: user}); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	state := "off"
	if c.Enabled {
		state = "on, port " + strconv.Itoa(c.Port)
	}
	d.Audit(r, "settings.ssh", "SSH %s", state)
	d.RedirectMsg(w, r, back, "Applying the SSH settings; reload the page in a few seconds.")
}

// TimeZoneSettings handles POST /settings/timezone.
func (d Deps) TimeZoneSettings(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/network#timezone"
	zone := strings.TrimSpace(r.FormValue("zone"))
	if err := netcfg.ValidTimeZone(zone); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	if err := d.RequestHelper(update.Request{Action: update.ActionTimeZone, TimeZone: zone, User: user}); err != nil {
		d.RedirectErr(w, r, back, err)
		return
	}
	d.Audit(r, "settings.timezone", "time zone %s", zone)
	d.RedirectMsg(w, r, back, "Setting the time zone; the console restarts and is back in a few seconds.")
}
