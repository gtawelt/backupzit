package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/server/core"
	"github.com/max-zit/backupzit/internal/vmware"
)

// VMware create: an invalid address is refused before any connection.
func TestVMwareCreateValidation(t *testing.T) {
	var redirErr error
	d := Deps{
		ValidAddress: func(a string) bool { return a == "esxi.local" },
		RedirectErr: func(_ http.ResponseWriter, _ *http.Request, _ string, err error) {
			redirErr = err
		},
		RedirectMsg: func(_ http.ResponseWriter, _ *http.Request, _, _ string) {},
	}
	r := httptest.NewRequest(http.MethodPost, "/vmware", strings.NewReader(url.Values{
		"address": {"bad..host"}, "username": {"root"}, "password": {"x"},
	}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	d.VMwareCreate(httptest.NewRecorder(), r, "admin")
	if redirErr == nil {
		t.Fatal("invalid address accepted")
	}
	r = httptest.NewRequest(http.MethodPost, "/vmware", strings.NewReader(url.Values{
		"address": {"esxi.local"}, "username": {""}, "password": {"x"},
	}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	redirErr = nil
	d.VMwareCreate(httptest.NewRecorder(), r, "admin")
	if redirErr == nil {
		t.Fatal("missing username accepted")
	}
}

// Update settings: a non-https source is refused before saving.
func TestUpdateSettingsValidation(t *testing.T) {
	var redirErr error
	saved := false
	d := Deps{
		UpdateSettings: func(context.Context) UpdateSettings {
			return UpdateSettings{Notify: true, AutoAgents: true, Source: DefaultUpdateSource}
		},
		SaveUpdateSettings: func(context.Context, UpdateSettings) error { saved = true; return nil },
		RedirectErr: func(_ http.ResponseWriter, _ *http.Request, _ string, err error) {
			redirErr = err
		},
		RedirectMsg: func(_ http.ResponseWriter, _ *http.Request, _, _ string) {},
		Audit:       func(*http.Request, string, string, ...any) {},
	}
	r := httptest.NewRequest(http.MethodPost, "/settings/updates", strings.NewReader(url.Values{
		"source": {"ftp://example.com"},
	}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	d.UpdateSettingsPost(httptest.NewRecorder(), r, "")
	if redirErr == nil || saved {
		t.Fatalf("bad source: err=%v saved=%v", redirErr, saved)
	}
	// Keep-limit out of range is refused too.
	redirErr = nil
	r = httptest.NewRequest(http.MethodPost, "/settings/updates", strings.NewReader(url.Values{
		"source": {"https://example.com"}, "keep_agent_versions": {"101"},
	}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	d.UpdateSettingsPost(httptest.NewRecorder(), r, "")
	if redirErr == nil || saved {
		t.Fatalf("keep 101: err=%v saved=%v", redirErr, saved)
	}
	// A valid form is saved.
	var got UpdateSettings
	d.SaveUpdateSettings = func(_ context.Context, u UpdateSettings) error { got = u; saved = true; return nil }
	d.HasUpdater = func() bool { return false }
	// Another source, or updates and their notices off, need the password.
	d.ConfirmAdmin = func(*http.Request) error { return errors.New("wrong password") }
	post := func(f url.Values) {
		redirErr, saved = nil, false
		r := httptest.NewRequest(http.MethodPost, "/settings/updates", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		d.UpdateSettingsPost(httptest.NewRecorder(), r, "")
	}
	post(url.Values{"source": {"https://example.com"}, "notify": {"on"}})
	if redirErr == nil || saved {
		t.Fatalf("other source without confirmation: err=%v saved=%v", redirErr, saved)
	}
	post(url.Values{"source": {DefaultUpdateSource}})
	if redirErr == nil || saved {
		t.Fatalf("notices off without confirmation: err=%v saved=%v", redirErr, saved)
	}
	post(url.Values{"source": {""}, "notify": {"on"}}) // empty is the default source
	if redirErr != nil || !saved {
		t.Fatalf("unchanged source: err=%v saved=%v", redirErr, saved)
	}
	d.ConfirmAdmin = func(*http.Request) error { return nil }
	redirErr = nil
	r = httptest.NewRequest(http.MethodPost, "/settings/updates", strings.NewReader(url.Values{
		"source": {"https://example.com"}, "auto_agents": {"on"}, "keep_pre_upgrade": {"5"},
	}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	d.UpdateSettingsPost(httptest.NewRecorder(), r, "")
	if redirErr != nil || !saved || got.Source != "https://example.com" || !got.AutoAgents || got.KeepPreUpgrade == nil || *got.KeepPreUpgrade != 5 {
		t.Fatalf("valid form: err=%v saved=%v got=%+v", redirErr, saved, got)
	}
}

// proxyAgents knows every agent.
type proxyAgents struct{ core.Backend }

func (proxyAgents) GetAgent(_ context.Context, id int64) (core.Agent, error) {
	return core.Agent{ID: id, Hostname: "proxy"}, nil
}

// What hands the password of a VMware host to somebody else stops at the
// confirmation and at the approval, and a fingerprint other than the one the
// host presented is never accepted.
func TestVMwareTrustChanges(t *testing.T) {
	const key = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	h := core.VMwareHost{ID: 3, Name: "esx", Thumbprint: "SHA256:old", NewSSHKey: key,
		LastError: "certificate changed (" + key + ", expected SHA256:old)"}
	stepUp, waits := true, false
	var did, asked []string
	var redirErr error
	d := Deps{
		GetVMwareHost: func(context.Context, int64) (core.VMwareHost, error) { return h, nil },
		Store:         core.NewStore(proxyAgents{}),
		StepUp: func(http.ResponseWriter, *http.Request, string, string, string, string, ...string) bool {
			return stepUp
		},
		VMwareNeedsApproval: func(_ http.ResponseWriter, _ *http.Request, action string, _ core.VMwareHost, c VMwareChange) bool {
			asked = append(asked, action)
			if c.Thumbprint == "" && c.SSHHostKey == "" && c.Proxy == nil {
				t.Errorf("%s: the request does not say what changes", action)
			}
			return waits
		},
		CheckVMwareProxy: func(context.Context, int64) error { return nil },
		AcceptVMwareCertificate: func(_ context.Context, _ core.VMwareHost, fp string) error {
			did = append(did, "certificate "+fp)
			return nil
		},
		AcceptVMwareSSHKey: func(_ context.Context, _ core.VMwareHost, k string) error {
			did = append(did, "key "+k)
			return nil
		},
		ChangeVMwareProxy: func(context.Context, core.VMwareHost, int64) (probeErr, err error) {
			did = append(did, "proxy")
			return nil, nil
		},
		Translate:   func(_ *http.Request, s string, _ ...any) string { return s },
		Audit:       func(*http.Request, string, string, ...any) {},
		RedirectErr: func(_ http.ResponseWriter, _ *http.Request, _ string, err error) { redirErr = err },
		RedirectMsg: func(http.ResponseWriter, *http.Request, string, string) {},
	}
	for name, x := range map[string]struct {
		handler func(http.ResponseWriter, *http.Request, string)
		good    url.Values
		bad     url.Values
		action  string
		done    string
	}{
		"certificate": {d.VMwareCertificate, url.Values{"thumbprint": {key}}, url.Values{"thumbprint": {"SHA256:other"}}, "vmware.certificate", "certificate " + key},
		"ssh key":     {d.VMwareSSHKey, url.Values{"ssh_key": {key}}, url.Values{"ssh_key": {""}}, "vmware.ssh_key", "key " + key},
		"proxy":       {d.VMwareProxy, url.Values{"proxy_agent_id": {"7"}}, nil, "vmware.proxy", "proxy"},
	} {
		post := func(f url.Values) {
			did, asked, redirErr = nil, nil, nil
			r := httptest.NewRequest(http.MethodPost, "/vmware/3/x", strings.NewReader(f.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.SetPathValue("id", "3")
			x.handler(httptest.NewRecorder(), r, "admin")
		}
		stepUp, waits = false, false
		if post(x.good); len(did)+len(asked) != 0 {
			t.Errorf("%s without confirmation: %q, asked %q", name, did, asked)
		}
		stepUp, waits = true, true
		if post(x.good); len(did) != 0 || len(asked) != 1 || asked[0] != x.action {
			t.Errorf("%s waiting for approval: %q, asked %q", name, did, asked)
		}
		waits = false
		if post(x.good); redirErr != nil || len(did) != 1 || did[0] != x.done {
			t.Errorf("%s: %q, %v", name, did, redirErr)
		}
		if x.bad == nil {
			continue
		}
		if post(x.bad); redirErr == nil || len(did)+len(asked) != 0 {
			t.Errorf("%s with another fingerprint: %q, asked %q, %v", name, did, asked, redirErr)
		}
	}
}

// A host switched to SSH whose key nobody confirmed keeps the key it showed,
// so that the page can offer it.
func TestVMwareMethodKeepsSeenSSHKey(t *testing.T) {
	var redirErr error
	var saved ProbeResult
	d := Deps{
		GetVMwareHost: func(context.Context, int64) (core.VMwareHost, error) {
			return core.VMwareHost{ID: 3, Name: "esx"}, nil
		},
		ProbeVMware: func(context.Context, core.VMwareHost) (ProbeResult, error) {
			return ProbeResult{SSHHostKey: "SHA256:seen", SSHError: &vmware.SSHKeyError{}}, nil
		},
		UpdateVMwareMethod: func(context.Context, int64, string, bool, bool) error { return nil },
		SaveVMwareSSHError: func(_ context.Context, _ int64, c ProbeResult) error { saved = c; return nil },
		Translate:          func(_ *http.Request, s string, _ ...any) string { return s },
		Audit:              func(*http.Request, string, string, ...any) {},
		RedirectErr:        func(_ http.ResponseWriter, _ *http.Request, _ string, err error) { redirErr = err },
	}
	r := httptest.NewRequest(http.MethodPost, "/vmware/3/method", strings.NewReader("method=ssh"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "3")
	d.VMwareMethod(httptest.NewRecorder(), r, "admin")
	if saved.SSHHostKey != "SHA256:seen" || redirErr == nil || !strings.Contains(redirErr.Error(), "not confirmed yet") {
		t.Errorf("saved %+v, %v", saved, redirErr)
	}
}
