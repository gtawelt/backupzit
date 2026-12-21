package server_test

import (
	"strings"
	"testing"
)

func TestRESTErrorResponseCarriesStableCode(t *testing.T) {
	e := setup(t)
	code, body := apiCall(t, e, "", "GET", "/api/v1/agents")
	if code != 401 || !strings.Contains(body, `"code":"unauthorized"`) || !strings.Contains(body, `"error":"missing, invalid or expired API token"`) {
		t.Fatalf("missing token: %d %s", code, body)
	}
	code, body = apiCall(t, e, "bzt_not-a-token", "GET", "/api/v1/agents")
	if code != 401 || !strings.Contains(body, `"code":"unauthorized"`) {
		t.Fatalf("invalid token: %d %s", code, body)
	}
}
