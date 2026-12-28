// Package totp implements time-based one-time passwords (RFC 6238), their
// otpauth URI and QR code, and single-use recovery codes.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- TOTP (RFC 6238) uses HMAC-SHA1
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"

	"rsc.io/qr"
)

// 30-second steps, 6 digits, HMAC-SHA1, as used by Google/Microsoft
// Authenticator, Authy, 1Password, Bitwarden …

// Step is the length of a time step in seconds.
const Step = 30

// NewSecret returns a new random base32 secret.
func NewSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// Code is the code of a time step counter.
func Code(secret string, counter int64) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return "", err
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter)) // #nosec G115 -- the TOTP time step is positive
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1000000), nil
}

// Verify accepts the code of the current step or one step around it,
// but never a step at or before lastUsed (no replay). It returns the step.
func Verify(secret, code string, now time.Time, lastUsed int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return 0, false
	}
	cur := now.Unix() / Step
	for _, c := range []int64{cur, cur - 1, cur + 1} {
		if c <= lastUsed {
			continue
		}
		want, err := Code(secret, c)
		if err == nil && hmac.Equal([]byte(want), []byte(code)) {
			return c, true
		}
	}
	return 0, false
}

// URI is the otpauth:// URI an authenticator app imports.
func URI(secret, account string) string {
	v := url.Values{"secret": {secret}, "issuer": {"BackupZit"}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + url.PathEscape("BackupZit:"+account) + "?" + v.Encode()
}

// QR is a QR code as squares for an inline SVG (no images, CSP friendly).
type QR struct {
	Size  int
	Cells []struct{ X, Y int }
}

// QRFor encodes text as a QR code.
func QRFor(text string) (*QR, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	q := &QR{Size: c.Size + 8}
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				q.Cells = append(q.Cells, struct{ X, Y int }{x + 4, y + 4})
			}
		}
	}
	return q, nil
}

// HashCode is the stored form of a recovery code.
func HashCode(c string) string {
	// Dashes and spaces are only for reading: "K7QM-2XRD-5P3F-AB9W",
	// "k7qm 2xrd 5p3f ab9w" and the 8-character codes of versions before
	// 0.72 are compared without them.
	c = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(c)))
	h := sha256.Sum256([]byte("backupzit-recovery-code:" + c))
	return hex.EncodeToString(h[:])
}

// NewRecoveryCodes returns ten codes with 80 bits of entropy each
// (10 bytes, 16 base32 characters). A database dump must not make unused
// codes guessable offline: the login guard throttles online attempts, but
// it does not reach into a stolen copy of the database.
func NewRecoveryCodes() (plain, hashed []string) {
	for i := 0; i < 10; i++ {
		b := make([]byte, 10)
		rand.Read(b)
		c := strings.ToUpper(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)) // 16 chars
		plain = append(plain, c[:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:])
		hashed = append(hashed, HashCode(c))
	}
	return
}
