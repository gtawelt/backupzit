package authz

import (
	"strings"
	"testing"
)

func TestValidUsername(t *testing.T) {
	for _, name := range []string{"admin", "a", "first.last@example.com", "user_name-1"} {
		if !ValidUsername(name) {
			t.Errorf("ValidUsername(%q) = false", name)
		}
	}
	for _, name := range []string{"", ".admin", "-admin", "with space", "üser", strings.Repeat("a", 65)} {
		if ValidUsername(name) {
			t.Errorf("ValidUsername(%q) = true", name)
		}
	}
}

func TestCheckPassword(t *testing.T) {
	if err := CheckPassword("abcdefghij"); err != nil {
		t.Fatalf("ten characters refused: %v", err)
	}
	if err := CheckPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := CheckPassword(strings.Repeat("a", 73)); err == nil {
		t.Fatal("over 72 bytes accepted")
	}
	if err := CheckPassword("äöüäöüäöüä"); err != nil {
		t.Fatalf("ten unicode runes should count as ten characters: %v", err)
	}
}
