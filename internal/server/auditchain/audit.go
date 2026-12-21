// Package auditchain holds the pure hash-chain logic extracted from
// internal/server: the HMAC over an audit entry and its predecessor, and
// checking a whole chain (links, hashes, head kept outside the database).
// Appending stays in internal/server (Store.AppendAudit): the advisory
// lock, the head-file fallback and the syslog sink are store state, and
// the entry format is unchanged, so existing chains verify exactly as
// before.
package auditchain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// Entry is one audit-log record as the chain sees it.
type Entry struct {
	ID                               int64
	At                               time.Time
	Username, Action, Detail, Remote string
	PrevHash, Hash                   string
}

// Head is the newest entry of the chain, kept outside the database.
type Head struct {
	ID   int64  `json:"id"`
	Hash string `json:"hash"`
}

// Hash is the HMAC of an entry and the previous hash. A nil key falls
// back to a fixed label (no secrets key configured).
func Hash(key []byte, id int64, at time.Time, user, action, detail, remote, prev string) string {
	if key == nil {
		key = []byte("backupzit audit chain (no secrets key)")
	}
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%d\n%s\n%s\n%s\n%s\n%s\n%s", id, at.UTC().Format(time.RFC3339Nano), user, action, detail, remote, prev)
	return hex.EncodeToString(m.Sum(nil))
}

// Integrity is the result of checking the chain.
type Integrity struct {
	Checked time.Time
	OK      bool
	Entries int   // entries in the chain
	Legacy  int   // older entries without a hash (before the chain existed)
	BadID   int64 // first entry where the chain breaks
	Problem string
}

// Anchor is where the retained chain starts after the retention cleanup
// removed older entries: the ID, hash and time of the last removed entry.
// A zero ID means that no entry was trimmed yet. Sig is an HMAC over the
// anchor under the chain key: without it, someone with database access
// could delete old entries and point the anchor at the first remaining
// entry's PrevHash; verification rejects an anchor without a valid Sig.
type Anchor struct {
	ID   int64
	Hash string
	At   time.Time
	Sig  string
}

// AnchorSig is the HMAC over an anchor under the audit chain key.
func AnchorSig(key []byte, id int64, hash string, at time.Time) string {
	if key == nil {
		key = []byte("backupzit audit chain (no secrets key)")
	}
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "backupzit audit chain anchor\n%d\n%s\n%s", id, hash, at.UTC().Format(time.RFC3339Nano))
	return hex.EncodeToString(m.Sum(nil))
}

// Verify checks the chain formed by entries (in ID order, hash only —
// the caller has already established legacy and stray): every PrevHash
// must name the previous entry's hash, every Hash must recompute, and a
// head kept outside the database must not name an entry past the newest
// one present (or a different hash for it). With an anchor (the last entry
// removed by the retention cleanup) the chain starts at the anchor's hash
// and ID, so the trimmed entries stay covered. stray is the ID of the first
// hashless entry after the chain started, or 0 for none; the caller passes
// it because it comes from a database query, not from entries.
func Verify(key []byte, entries []Entry, head Head, headOK bool, anchor Anchor, legacy int, stray int64, checked time.Time) Integrity {
	res := Integrity{Checked: checked, OK: true, Legacy: legacy}
	fail := func(id int64, format string, args ...any) Integrity {
		res.OK, res.BadID, res.Problem = false, id, fmt.Sprintf(format, args...)
		return res
	}
	if stray != 0 {
		return fail(stray, "entry #%d has no hash: it was added or changed outside BackupZit", stray)
	}
	prev, last := "", int64(0)
	if anchor.ID > 0 {
		if anchor.Sig == "" || !hmac.Equal([]byte(anchor.Sig), []byte(AnchorSig(key, anchor.ID, anchor.Hash, anchor.At))) {
			return fail(anchor.ID, "the audit chain anchor was changed")
		}
		prev, last = anchor.Hash, anchor.ID
	}
	for _, e := range entries {
		if anchor.ID > 0 && e.ID <= anchor.ID {
			return fail(e.ID, "entries before #%d were deleted or changed", e.ID)
		}
		if e.PrevHash != prev {
			return fail(e.ID, "entries before #%d were deleted or changed", e.ID)
		}
		if Hash(key, e.ID, e.At, e.Username, e.Action, e.Detail, e.Remote, e.PrevHash) != e.Hash {
			return fail(e.ID, "entry #%d was changed", e.ID)
		}
		prev, last = e.Hash, e.ID
		res.Entries++
	}
	if headOK && (head.ID > last || (head.ID == last && head.Hash != prev)) {
		return fail(head.ID, "the newest entries (up to #%d) were deleted", head.ID)
	}
	return res
}
