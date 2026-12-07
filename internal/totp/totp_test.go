package totp

import (
	"testing"
	"time"
)

func TestRFC6238AndReplay(t *testing.T) {
	// RFC 6238 SHA-1 test vectors (last 6 digits).
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" // "12345678901234567890"
	for ts, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		got, err := Code(secret, ts/Step)
		if err != nil || got != want {
			t.Errorf("t=%d: %s, want %s", ts, got, want)
		}
	}
	now := time.Unix(1234567890, 0)
	code, _ := Code(secret, now.Unix()/Step)
	step, ok := Verify(secret, code, now, 0)
	if !ok {
		t.Fatal("current code rejected")
	}
	if _, ok := Verify(secret, code, now, step); ok {
		t.Error("replayed code accepted")
	}
	if _, ok := Verify(secret, code, now.Add(2*time.Minute), 0); ok {
		t.Error("old code accepted")
	}
	if _, ok := Verify(secret, "000000", now, 0); ok && code != "000000" {
		t.Error("wrong code accepted")
	}
}
