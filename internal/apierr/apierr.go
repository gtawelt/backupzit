// Package apierr defines the stable machine-readable codes in REST error
// bodies. The existing human-readable "error" string and HTTP status stay
// unchanged; "code" is additive so clients do not have to parse messages.
package apierr

import (
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// Body is the JSON error response: the original message plus its stable code.
func Body(status int, message string) map[string]string {
	return map[string]string{"error": message, "code": Code(status)}
}

// ProblemType is the media type of the standard error body (RFC 9457).
const ProblemType = "application/problem+json"

// WantsProblem reports whether a client asked for ProblemType by name in
// its Accept header; */* and application/json get Body as always.
func WantsProblem(accept string) bool {
	for _, part := range strings.Split(accept, ",") {
		typ, params, err := mime.ParseMediaType(part)
		if err != nil || typ != ProblemType {
			continue
		}
		q, err := strconv.ParseFloat(params["q"], 64)
		return params["q"] == "" || err == nil && q > 0
	}
	return false
}

// Problem is the error as RFC 9457 describes it, with the same stable code.
func Problem(status int, message string) map[string]any {
	return map[string]any{"type": "about:blank", "title": http.StatusText(status), "status": status, "detail": message, "code": Code(status)}
}

// Code maps a REST HTTP status to the stable error code.
func Code(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusRequestEntityTooLarge:
		return "too_large"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "unavailable"
	default:
		return "internal_error"
	}
}
