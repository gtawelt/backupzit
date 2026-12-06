package server_test

import (
	"net/url"
	"strings"
	"testing"
)

// A value for the expiry that is not a number must not become 0, which means
// "never expires": the token is not created and the user is told to fix it.
func TestTokenCreateRejectsInvalidDays(t *testing.T) {
	e := setup(t)
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")

	for _, days := range []string{"", "abc", "1e9", "30 days", "99999999999999999999", "-1", "5000"} {
		form := url.Values{"name": {"tool-" + days}, "role": {"viewer"}, "days": {days}, "reauth_password": {"admin-pass-123"}}
		code, loc, body := admin.do("POST", "/account/tokens", form)
		if strings.Contains(body, `id="newtok"`) {
			t.Errorf("days=%q created a token (%d %s)", days, code, loc)
		}
		if !strings.Contains(loc, "err=") {
			t.Errorf("days=%q: no error shown (%d %q)", days, code, loc)
		}
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM api_tokens WHERE name LIKE 'tool-%'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("tokens stored for invalid expiry: %d %v", n, err)
	}

	form := url.Values{"name": {"tool-ok"}, "role": {"viewer"}, "days": {"30"}, "reauth_password": {"admin-pass-123"}}
	if _, loc, body := admin.do("POST", "/account/tokens", form); !strings.Contains(body, `id="newtok"`) {
		t.Errorf("valid expiry refused: %s", loc)
	}
}
