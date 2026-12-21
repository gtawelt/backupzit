package authz

import (
	"errors"
	"fmt"
	"regexp"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)

// ValidUsername reports whether username is allowed for a console account.
func ValidUsername(username string) bool { return usernamePattern.MatchString(username) }

// MinPasswordLength applies to local accounts.
const MinPasswordLength = 10

// CheckPassword validates a local account password. bcrypt silently refuses
// passwords longer than 72 bytes, so reject them explicitly.
func CheckPassword(pw string) error {
	if len([]rune(pw)) < MinPasswordLength {
		return fmt.Errorf("the password must have at least %d characters", MinPasswordLength)
	}
	if len(pw) > 72 {
		return errors.New("the password may have at most 72 bytes")
	}
	return nil
}
