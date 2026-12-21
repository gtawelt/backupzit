package recovery

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJournalSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	if err := AppendJournal(path, JournalEntry{Operation: "system-restore", Outcome: "success"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	sig, err := SignJournal(path, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyJournalSignature(path, sig, pub); err != nil {
		t.Fatalf("fresh signature refused: %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := VerifyJournalSignature(path, sig, otherPub); err == nil {
		t.Fatal("signature accepted under another pinned key")
	}
	raw, _ := os.ReadFile(path)
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyJournalSignature(path, sig, pub); err == nil {
		t.Fatal("changed journal accepted")
	}
}
