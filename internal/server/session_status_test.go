package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/server"
)

func TestSessionStatusDoesNotKeepSessionAlive(t *testing.T) {
	e := setup(t)
	c := newClient(t, e)
	if !c.login("admin", "admin-pass-123") {
		t.Fatal("login")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE sessions SET last_seen_at=now()-interval '40 minutes'`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		code, _, body := c.do("GET", "/session/status", nil)
		if code != http.StatusOK {
			t.Fatalf("status %d: %s", code, body)
		}
		var got map[string]bool
		if json.Unmarshal([]byte(body), &got) != nil || !got["active"] {
			t.Fatalf("status body %s", body)
		}
	}
	var last time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT max(last_seen_at) FROM sessions`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if age := time.Since(last); age < 39*time.Minute {
		t.Fatalf("status refreshed the idle timer: age %s", age)
	}
	req, _ := http.NewRequest("GET", c.url+"/session/status", nil)
	resp, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control: %q", got)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET disabled=true WHERE username='admin'`); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := c.do("GET", "/session/status", nil); code != http.StatusUnauthorized {
		t.Fatalf("disabled user status: %d", code)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET disabled=false WHERE username='admin'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE sessions SET last_seen_at=now()-interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := c.do("GET", "/session/status", nil); code != http.StatusUnauthorized {
		t.Fatalf("expired status: %d", code)
	}
}

func TestLoginReturnsToSafeConsolePath(t *testing.T) {
	e := setup(t)
	c := newClient(t, e)
	c.do("GET", "/login?next=%2Fjobs%3Ftab%3Drecent", nil)
	code, loc, _ := c.do("POST", "/login", url.Values{"username": {"admin"}, "password": {"admin-pass-123"}})
	if code != http.StatusSeeOther || loc != "/jobs?tab=recent" {
		t.Fatalf("safe return: %d %q", code, loc)
	}

	for _, next := range []string{
		"https%3A%2F%2Fexample.com%2F",
		"%2F%2Fexample.com%2Fjobs",
		"%2F%00jobs",
		"%2Flogin%3Fnext%3D%252Fjobs",
		"%2F%5Cexample.com",
		"jobs",
	} {
		bad := newClient(t, e)
		bad.do("GET", "/login?next="+next, nil)
		_, loc, _ = bad.do("POST", "/login", url.Values{"username": {"admin"}, "password": {"admin-pass-123"}})
		if loc != "/" {
			t.Fatalf("unsafe return %q accepted: %q", next, loc)
		}
	}

	// A cookie with a valid path encoding but no valid signature is ignored.
	tampered := newClient(t, e)
	u, _ := url.Parse(tampered.url)
	tampered.c.Jar.SetCookies(u, []*http.Cookie{{Name: "bz_return", Value: "L2pvYnM_Y3VzdG9tPWJhZA.invalid"}})
	if _, loc, _ := tampered.do("POST", "/login", url.Values{"username": {"admin"}, "password": {"admin-pass-123"}}); loc != "/" {
		t.Fatalf("tampered return cookie accepted: %q", loc)
	}
}

func TestTwoFactorLoginReturnsToSafeConsolePath(t *testing.T) {
	e := setup(t)
	now := time.Unix(1_800_000_000, 0)
	server.SetClock(e.srv, func() time.Time { return now })

	admin := newClient(t, e)
	if !admin.login("admin", "admin-pass-123") {
		t.Fatal("login")
	}
	_, _, page := admin.do("GET", "/account/2fa", nil)
	m := regexp.MustCompile(`<code class="secret">([A-Z2-7 ]+)</code>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("two-factor setup page has no secret")
	}
	secret := strings.ReplaceAll(m[1], " ", "")
	if code, _, body := admin.do("POST", "/account/2fa/enable", url.Values{
		"code": {server.TOTPCodeForTest(secret, now)}, "password": {"admin-pass-123"},
	}); code != http.StatusOK {
		t.Fatalf("enable two-factor: %d %.300s", code, body)
	}

	now = now.Add(30 * time.Second)
	c := newClient(t, e)
	c.do("GET", "/login?next=%2Fjobs%3Ftab%3Drecent", nil)
	if _, loc, _ := c.do("POST", "/login", url.Values{"username": {"admin"}, "password": {"admin-pass-123"}}); loc != "/login/2fa" {
		t.Fatalf("password step: %q", loc)
	}
	if _, loc, _ := c.do("POST", "/login/2fa", url.Values{"code": {server.TOTPCodeForTest(secret, now)}}); loc != "/jobs?tab=recent" {
		t.Fatalf("two-factor return: %q", loc)
	}
}
