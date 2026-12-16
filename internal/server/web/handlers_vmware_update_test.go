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

var _ = errors.New
var _ core.VMwareHost
