package apierr

import (
	"net/http"
	"testing"
)

func TestCode(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusBadRequest:          "invalid_request",
		http.StatusUnauthorized:        "unauthorized",
		http.StatusForbidden:           "forbidden",
		http.StatusNotFound:            "not_found",
		http.StatusMethodNotAllowed:    "method_not_allowed",
		http.StatusConflict:            "conflict",
		http.StatusTooManyRequests:     "rate_limited",
		http.StatusServiceUnavailable:  "unavailable",
		http.StatusInternalServerError: "internal_error",
		599:                            "internal_error",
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
