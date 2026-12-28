package server

import (
	"github.com/max-zit/backupzit/internal/totp"
	"testing"
	"time"
)

func TestMFAToken(t *testing.T) {
	now := time.Unix(1234567890, 0)
	id, ok := parseMFAToken(mfaToken(42, "h", now.Add(time.Minute)), now)
	if !ok || id != 42 {
		t.Error("mfa token")
	}
	if _, ok := parseMFAToken(mfaToken(42, "h", now.Add(-time.Second)), now); ok {
		t.Error("expired mfa token accepted")
	}
	if _, ok := parseMFAToken("43"+mfaToken(42, "h", now.Add(time.Minute))[2:], now); ok {
		t.Error("tampered mfa token accepted")
	}
}

// TOTPCodeForTest lets the HTTP tests compute codes.
func TOTPCodeForTest(secret string, now time.Time) string {
	c, _ := totp.Code(secret, now.Unix()/totp.Step)
	return c
}

// SetClock replaces the server clock in tests.
func SetClock(s *Server, f func() time.Time) { s.clock = f }

// SetTargetTestTimeout shortens storage connection tests in tests.
func SetTargetTestTimeout(d time.Duration) { targetTestTimeout = d }
