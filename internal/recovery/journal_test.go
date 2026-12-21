package recovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournalAppendReadVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery-journal.jsonl")
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	e1 := JournalEntry{Operation: "system-restore", RepositoryID: "repo-1", SnapshotID: "snap-1", Target: "/dev/sdb", Outcome: "success"}
	e2 := JournalEntry{Operation: "system-restore", SnapshotID: "snap-2", Target: "/dev/sdc", Outcome: "failed", Message: "stopped"}
	if err := AppendJournal(path, e1, t0); err != nil {
		t.Fatal(err)
	}
	if err := AppendJournal(path, e2, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := ReadJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Hash == "" || got[1].Previous != got[0].Hash || got[1].Outcome != "failed" {
		t.Fatalf("journal = %+v", got)
	}
	raw, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(raw), "failed", "success", 1)), 0o600)
	if _, err := ReadJournal(path); err == nil || !strings.Contains(err.Error(), "hash") {
		t.Fatalf("edited journal accepted: %v", err)
	}
}

func TestJournalMissingIsEmpty(t *testing.T) {
	got, err := ReadJournal(filepath.Join(t.TempDir(), "missing.jsonl"))
	if err != nil || len(got) != 0 {
		t.Fatalf("missing journal = %v, %v", got, err)
	}
}

func TestKeyedJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery-journal.jsonl")
	key := JournalKey("repo-password")
	if len(key) == 0 || JournalKey("") != nil {
		t.Fatal("journal key derivation differs")
	}
	e := JournalEntry{Operation: "system-restore", SnapshotID: "snap", Outcome: "success"}
	if err := AppendJournalKeyed(path, e, time.Now(), key); err != nil {
		t.Fatal(err)
	}
	got, err := ReadJournalKeyed(path, key)
	if err != nil || len(got) != 1 || got[0].Auth != "hmac-sha256" {
		t.Fatalf("keyed journal = %+v, %v", got, err)
	}
	if _, err := ReadJournal(path); err == nil || !strings.Contains(err.Error(), "requires its repository key") {
		t.Fatalf("keyed journal accepted without key: %v", err)
	}
	plain := filepath.Join(t.TempDir(), "plain.jsonl")
	if err := AppendJournal(plain, e, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJournalKeyed(plain, key); err == nil || !strings.Contains(err.Error(), "not authenticated") {
		t.Fatalf("plain journal accepted as keyed: %v", err)
	}
}
