package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"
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

	for _, next := range []string{"https%3A%2F%2Fexample.com%2F", "%2F%5Cexample.com"} {
		bad := newClient(t, e)
		bad.do("GET", "/login?next="+next, nil)
		_, loc, _ = bad.do("POST", "/login", url.Values{"username": {"admin"}, "password": {"admin-pass-123"}})
		if loc != "/" {
			t.Fatalf("unsafe return %q accepted: %q", next, loc)
		}
	}
}
