package auditchain

import (
	"strings"
	"testing"
	"time"
)

var testKey = []byte("test-key")

func entry(id int64, prev string) Entry {
	at := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)
	e := Entry{ID: id, At: at, Username: "alice", Action: "login", Detail: "ok", Remote: "10.0.0.1", PrevHash: prev}
	e.Hash = Hash(testKey, e.ID, e.At, e.Username, e.Action, e.Detail, e.Remote, prev)
	return e
}

// TestHashVectors pins the hash format: the values below were computed
// with the server's original auditHash (HMAC over the newline-joined
// fields, RFC3339Nano in UTC) and must not change.
func TestHashVectors(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)
	if got := Hash(testKey, 7, at, "alice", "login", "ok", "10.0.0.1", "abc"); got != "8f97bc79f2212ba216c03da7829b4da7906ce33933a72c5bf1eb9de89b843a67" {
		t.Errorf("hash: got %s", got)
	}
	// A nil key falls back to the fixed label, as auditHash always did.
	if got := Hash(nil, 7, at, "alice", "login", "ok", "10.0.0.1", "abc"); got != "e0d0167c5eeb3207392c5aa580aa6b57993fa277fd374678f5c05b783b7a8a1d" {
		t.Errorf("hash without key: got %s", got)
	}
	// The same instant in another zone hashes identically (UTC format).
	berlin, _ := time.LoadLocation("Europe/Berlin")
	if got := Hash(testKey, 7, at.In(berlin), "alice", "login", "ok", "10.0.0.1", "abc"); got != "8f97bc79f2212ba216c03da7829b4da7906ce33933a72c5bf1eb9de89b843a67" {
		t.Errorf("hash in another zone: got %s", got)
	}
}

func chain(n int) []Entry {
	var entries []Entry
	prev := ""
	for i := int64(1); i <= int64(n); i++ {
		e := entry(i, prev)
		entries = append(entries, e)
		prev = e.Hash
	}
	return entries
}

func headOf(entries []Entry) Head {
	last := entries[len(entries)-1]
	return Head{ID: last.ID, Hash: last.Hash}
}

func TestVerify(t *testing.T) {
	entries := chain(3)
	checked := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	res := Verify(testKey, entries, headOf(entries), true, Anchor{}, 0, 0, checked)
	if !res.OK || res.Entries != 3 || !res.Checked.Equal(checked) {
		t.Fatalf("intact chain: %+v", res)
	}
	// Changed entry.
	changed := append([]Entry(nil), entries...)
	changed[1].Detail = "nothing happened"
	if res := Verify(testKey, changed, headOf(entries), true, Anchor{}, 0, 0, checked); res.OK || res.BadID != 2 || !strings.Contains(res.Problem, "changed") {
		t.Errorf("changed entry: %+v", res)
	}
	// Deleted entry in the middle.
	deleted := []Entry{entries[0], entries[2]}
	if res := Verify(testKey, deleted, headOf(entries), true, Anchor{}, 0, 0, checked); res.OK || res.BadID != 3 || !strings.Contains(res.Problem, "deleted") {
		t.Errorf("deleted entry: %+v", res)
	}
	// Newest entries deleted: the head file still names them.
	if res := Verify(testKey, entries[:2], headOf(entries), true, Anchor{}, 0, 0, checked); res.OK || res.BadID != 3 || !strings.Contains(res.Problem, "newest") {
		t.Errorf("truncated chain: %+v", res)
	}
	// Head with a different hash for the same newest ID.
	badHead := Head{ID: 3, Hash: "00"}
	if res := Verify(testKey, entries, badHead, true, Anchor{}, 0, 0, checked); res.OK || !strings.Contains(res.Problem, "newest") {
		t.Errorf("replaced head: %+v", res)
	}
	// Stray entry without a hash after the chain started.
	if res := Verify(testKey, entries, headOf(entries), true, Anchor{}, 1, 9, checked); res.OK || res.BadID != 9 || !strings.Contains(res.Problem, "no hash") {
		t.Errorf("stray entry: %+v", res)
	}
	// Without a head file there is nothing to compare the newest entry to.
	if res := Verify(testKey, entries, Head{}, false, Anchor{}, 0, 0, checked); !res.OK {
		t.Errorf("no head file: %+v", res)
	}
	// An empty chain is intact.
	if res := Verify(testKey, nil, Head{}, false, Anchor{}, 2, 0, checked); !res.OK || res.Legacy != 2 || res.Entries != 0 {
		t.Errorf("empty chain: %+v", res)
	}
}

// Anchored verification: after the retention cleanup removed the oldest
// entries, the chain check starts at the anchor (the last removed entry's
// ID and hash) and stays green; without or with a wrong anchor it fails.
func TestVerifyAnchor(t *testing.T) {
	all := chain(5)
	first3 := chain(3)
	sig := func(id int64, hash string, at time.Time) string { return AnchorSig(testKey, id, hash, at) }
	anchor := Anchor{ID: 3, Hash: all[2].Hash, At: all[2].At, Sig: sig(3, all[2].Hash, all[2].At)}
	retained := all[3:]
	checked := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if res := Verify(testKey, retained, headOf(all), true, anchor, 0, 0, checked); !res.OK || res.Entries != 2 {
		t.Fatalf("anchored chain: %+v", res)
	}
	if res := Verify(testKey, retained, headOf(all), true, Anchor{}, 0, 0, checked); res.OK || res.BadID != 4 {
		t.Errorf("trimmed without an anchor: %+v", res)
	}
	if res := Verify(testKey, retained, headOf(all), true, Anchor{ID: 3, Hash: "00", At: all[2].At, Sig: sig(3, "00", all[2].At)}, 0, 0, checked); res.OK || res.BadID != 4 {
		t.Errorf("wrong anchor: %+v", res)
	}
	// Everything trimmed: the head names the anchor itself.
	if res := Verify(testKey, nil, headOf(first3), true, anchor, 0, 0, checked); !res.OK || res.Entries != 0 {
		t.Errorf("all trimmed, head at anchor: %+v", res)
	}
	// Entries newer than the anchor that are gone are still reported.
	if res := Verify(testKey, nil, headOf(all), true, anchor, 0, 0, checked); res.OK || !strings.Contains(res.Problem, "newest") {
		t.Errorf("head past the anchor, entries gone: %+v", res)
	}
	// An anchor whose signature does not match was changed outside BackupZit.
	if res := Verify(testKey, retained, headOf(all), true, Anchor{ID: 3, Hash: all[2].Hash, At: all[2].At, Sig: "00"}, 0, 0, checked); res.OK || !strings.Contains(res.Problem, "anchor") {
		t.Errorf("forged anchor accepted: %+v", res)
	}
	// An entry at or before the anchor is not accepted as retained.
	if res := Verify(testKey, retained, headOf(all), true, Anchor{ID: 4, Hash: all[3].Hash, At: all[3].At, Sig: sig(4, all[3].Hash, all[3].At)}, 0, 0, checked); res.OK || res.BadID != 4 {
		t.Errorf("entry at the anchor accepted: %+v", res)
	}
}
