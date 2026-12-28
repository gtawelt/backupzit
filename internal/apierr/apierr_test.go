package apierr

import (
	"net/http"
	"testing"
)

func TestCode(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusBadRequest:            "invalid_request",
		http.StatusUnauthorized:          "unauthorized",
		http.StatusForbidden:             "forbidden",
		http.StatusNotFound:              "not_found",
		http.StatusMethodNotAllowed:      "method_not_allowed",
		http.StatusConflict:              "conflict",
		http.StatusTooManyRequests:       "rate_limited",
		http.StatusRequestEntityTooLarge: "too_large",
		http.StatusServiceUnavailable:    "unavailable",
		http.StatusInternalServerError:   "internal_error",
		599:                              "internal_error",
	} {
		if got := Code(status); got != want {
			t.Errorf("Code(%d) = %q; want %q", status, got, want)
		}
	}
	body := Body(http.StatusNotFound, "missing")
	if body["error"] != "missing" || body["code"] != "not_found" {
		t.Fatalf("body = %v", body)
	}
}

func TestWantsProblem(t *testing.T) {
	for accept, want := range map[string]bool{
		"": false, "*/*": false, "application/json": false, "application/*": false, "text/html, */*;q=0.8": false,
		"application/problem+json":                         true,
		"application/json, application/problem+json;q=0.5": true,
		"Application/Problem+JSON; charset=utf-8":          true,
		"application/problem+json;q=0":                     false,
		"application/problem+json;q=x":                     false,
	} {
		if got := WantsProblem(accept); got != want {
			t.Errorf("WantsProblem(%q) = %v, want %v", accept, got, want)
		}
	}
	p := Problem(http.StatusConflict, "busy")
	if p["type"] != "about:blank" || p["title"] != "Conflict" || p["status"] != 409 || p["detail"] != "busy" || p["code"] != "conflict" {
		t.Errorf("problem = %v", p)
	}
}
