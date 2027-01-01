package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/update"
)

// The network handlers parse and validate the form and hand the request
// to the root helper through Deps; redirects and audit go through the
// same callbacks, so the test pins the behaviour without a server.
func TestNetworkHandlers(t *testing.T) {
	var got update.Request
	var audits []string
	var redirectTo, redirectMsg string
	var redirectErr error
	d := Deps{
		Audit: func(_ *http.Request, action, _ string, _ ...any) {
			audits = append(audits, action)
		},
		RedirectErr: func(_ http.ResponseWriter, _ *http.Request, to string, err error) {
			redirectTo, redirectErr = to, err
		},
		RedirectMsg: func(_ http.ResponseWriter, _ *http.Request, to, msg string) {
			redirectTo, redirectMsg = to, msg
		},
		RequestHelper: func(req update.Request) error {
			got = req
			return nil
		},
		ConfirmAdmin: func(*http.Request) error { return nil },
	}

	post := func(handler func(http.ResponseWriter, *http.Request, string), form url.Values) *httptest.ResponseRecorder {
		redirectTo, redirectMsg, redirectErr = "", "", nil
		got = update.Request{}
		r := httptest.NewRequest(http.MethodPost, "/settings/network", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		handler(w, r, "admin")
		return w
	}

	// Static without a prefix length is refused before the helper.
	post(d.NetworkSettings, url.Values{"mode": {"static"}, "address": {"192.168.1.20"}})
	if redirectErr == nil || got.Action != "" {
		t.Errorf("invalid address: err=%v req=%+v", redirectErr, got)
	}
	// DHCP is accepted and handed over with the user.
	post(d.NetworkSettings, url.Values{"mode": {"dhcp"}, "hostname": {"backup01"}})
	if redirectErr != nil || redirectMsg == "" {
		t.Fatalf("dhcp: err=%v msg=%q", redirectErr, redirectMsg)
	}
	if got.Action != update.ActionNetwork || got.User != "admin" || got.Network == nil || !got.Network.DHCP || got.Network.Hostname != "backup01" {
		t.Errorf("network request %+v", got)
	}
	// A refused helper request surfaces as redirect error.
	d.RequestHelper = func(update.Request) error { return errors.New("no helper") }
	post(d.NetworkSettings, url.Values{"mode": {"dhcp"}})
	if redirectErr == nil || !strings.Contains(redirectErr.Error(), "no helper") {
		t.Errorf("helper refusal not shown: %v", redirectErr)
	}
	d.RequestHelper = func(req update.Request) error { got = req; return nil }

	// SSH port must be a number.
	post(d.SSHSettings, url.Values{"port": {"abc"}})
	if redirectErr == nil {
		t.Error("non-numeric SSH port accepted")
	}
	post(d.SSHSettings, url.Values{"enabled": {"on"}, "port": {"2222"}})
	if got.Action != update.ActionSSH || got.SSH == nil || !got.SSH.Enabled || got.SSH.Port != 2222 {
		t.Errorf("ssh request %+v", got)
	}
	// A stolen session alone neither opens SSH nor changes the network.
	d.ConfirmAdmin = func(*http.Request) error { return errors.New("wrong password") }
	post(d.NetworkSettings, url.Values{"mode": {"dhcp"}})
	if redirectErr == nil || got.Action != "" {
		t.Errorf("network without confirmation: err=%v req=%+v", redirectErr, got)
	}
	post(d.SSHSettings, url.Values{"enabled": {"on"}, "port": {"22"}})
	if redirectErr == nil || got.Action != "" {
		t.Errorf("SSH without confirmation: err=%v req=%+v", redirectErr, got)
	}
	d.ConfirmAdmin = func(*http.Request) error { return nil }
	// Time zone is validated by netcfg.
	post(d.TimeZoneSettings, url.Values{"zone": {"../etc"}})
	if redirectErr == nil {
		t.Error("path as time zone accepted")
	}
	post(d.TimeZoneSettings, url.Values{"zone": {"Europe/Berlin"}})
	if got.Action != update.ActionTimeZone || got.TimeZone != "Europe/Berlin" {
		t.Errorf("timezone request %+v", got)
	}
	wantAudits := []string{"settings.network", "settings.ssh", "settings.timezone"}
	if len(audits) != 3 {
		t.Fatalf("audits %v", audits)
	}
	for i, a := range wantAudits {
		if audits[i] != a {
			t.Errorf("audit %d = %q, want %q", i, audits[i], a)
		}
	}
	_ = redirectTo
}
