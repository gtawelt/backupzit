// Package apierr defines the stable machine-readable codes in REST error
// bodies. The existing human-readable "error" string and HTTP status stay
// unchanged; "code" is additive so clients do not have to parse messages.
package apierr

import "net/http"

// Body is the JSON error response: the original message plus its stable code.
func Body(status int, message string) map[string]string {
	return map[string]string{"error": message, "code": Code(status)}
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
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "unavailable"
	default:
		return "internal_error"
	}
}
