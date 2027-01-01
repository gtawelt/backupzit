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
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	// ConfirmAdmin makes the user prove who they are (password or code).
	ConfirmAdmin func(r *http.Request) error

	// VMware hosts (handlers_vmware.go): store operations and the
	// server-side probe/confirm machinery behind callbacks; the core
	// DTO is core.VMwareHost.
	ValidAddress   func(a string) bool
	UserModeJobErr func(a core.Agent) error // for VM jobs (server JobVM)
	FourEyes       func(ctx context.Context) bool

	GetVMwareHost           func(ctx context.Context, id int64) (core.VMwareHost, error)
	SaveVMwareSSHError      func(ctx context.Context, id int64, c ProbeResult) error
	RefreshVMwareHost       func(ctx context.Context, h core.VMwareHost) error
	UpdateVMwareMethod      func(ctx context.Context, id int64, method string, apiWrites, sshOK bool) error
	AcceptVMwareCertificate func(ctx context.Context, h core.VMwareHost, fp string) error
	AcceptVMwareSSHKey      func(ctx context.Context, h core.VMwareHost, key string) error
	CheckVMwareProxy        func(ctx context.Context, agentID int64) error
	// ChangeVMwareProxy: probeErr tells that the VM list cannot be read
	// through the new proxy.
	ChangeVMwareProxy  func(ctx context.Context, h core.VMwareHost, agentID int64) (probeErr, err error)
	UpdateVMwareHotAdd func(ctx context.Context, id int64, on bool) error
	DeleteVMwareHost   func(ctx context.Context, id int64) error
	QueueVMwareProbe   func(ctx context.Context, h core.VMwareHost, trigger string) (int64, error)
	WaitProbe          func(ctx context.Context, runID int64, d time.Duration) (status, message string, done bool)
	ProbeVMware        func(ctx context.Context, h core.VMwareHost) (ProbeResult, error)
	StoreVMwareDirect  func(ctx context.Context, h core.VMwareHost) (core.VMwareHost, ProbeResult, error)

	// ConfirmVMware shows and stores the pending confirmation;
	// CreateVMwareViaProxy/AddVMwareViaProxy run the proxy flows.
	ConfirmVMware        func(w http.ResponseWriter, r *http.Request, user string, h core.VMwareHost, fp, sfp string)
	CreateVMwareViaProxy func(w http.ResponseWriter, r *http.Request, h core.VMwareHost)
	AddVMwareViaProxy    func(w http.ResponseWriter, r *http.Request, h core.VMwareHost)
	TakePendingVMware    func(id, user string) (h core.VMwareHost, prints []string, via, ok bool)
	NeedsApproval        func(w http.ResponseWriter, r *http.Request, back, action string, id int64, name string) bool
	// StepUp asks for a confirmation with password or code; the change goes
	// on when it is true.
	StepUp func(w http.ResponseWriter, r *http.Request, user, heading, text, back string, keep ...string) bool
	// NewVMwareNeedsApproval and VMwareNeedsApproval record the request of a
	// change that waits for a second user, and tell whether the handler stops.
	NewVMwareNeedsApproval func(w http.ResponseWriter, r *http.Request, h core.VMwareHost) bool
	VMwareNeedsApproval    func(w http.ResponseWriter, r *http.Request, action string, h core.VMwareHost, c VMwareChange) bool

	// Console self-update (handlers_update.go).
	Version            string
	MaxKeep            int // keep-limit ceiling of the settings form (0 = 100)
	MaxAutoDays        int // longest wait before an automatic update
	ErrAutoDays        error
	UpdateSettings     func(ctx context.Context) UpdateSettings
	SaveUpdateSettings func(ctx context.Context, u UpdateSettings) error
	CheckUpdates       func(ctx context.Context) error
	HasUpdater         func() bool
	AvailableUpdate    func() (version string, ok bool)
	AvailableManifest  func() (m *update.Manifest, raw []byte, sig string)
	StageUpdate        func(ctx context.Context, m *update.Manifest, raw []byte, sig string, fetch func(f update.File, dst string) error, user string) error
	CleanupDist        func(ctx context.Context) (removed []string, freed int64, err error)
	PrunePreUpgrade    func(kept int) int64
	RequestOS          func(ctx context.Context, action string, enable bool, user string) error
}

// ErrProbeQueued is returned by QueueVMwareProbe when a check of the
// host is queued or running already (the server's errProbeQueued).
var ErrProbeQueued = errors.New("the proxy agent checks the host already")

// ProbeResult is what a direct host probe learned (server probeVMware).
type ProbeResult struct {
	Thumbprint string
	SSHHostKey string
	Version    string
	Method     string
	APIWrites  bool
	VCenter    bool
	SSHError   error // SSH unreachable (nil on the API method)
}

// VMwareChange is what a change hands the password of a VMware host to: its
// new certificate, its SSH host key or another proxy agent.
type VMwareChange struct {
	Thumbprint string
	SSHHostKey string
	Proxy      *core.Agent
}

func webPathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func webFormID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.FormValue(name), 10, 64)
	return id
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
	// Another address or DNS server cuts the agents off or sends the
	// console elsewhere: not with a stolen session alone.
	if err := d.ConfirmAdmin(r); err != nil {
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
	// SSH is a way into the server itself: not with a stolen session alone.
	if err := d.ConfirmAdmin(r); err != nil {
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
