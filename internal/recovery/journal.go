package recovery

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// JournalEntry is one offline recovery action. The hash covers all fields
// except Hash and links the entry to Previous, so removing, reordering or
// editing an earlier line makes the chain fail. A signature can be added by
// a later package format without changing the action recording.
type JournalEntry struct {
	Version      int       `json:"version"`
	Time         time.Time `json:"time"`
	Operation    string    `json:"operation"`
	RepositoryID string    `json:"repository_id,omitempty"`
	SnapshotID   string    `json:"snapshot_id,omitempty"`
	Target       string    `json:"target,omitempty"`
	Outcome      string    `json:"outcome"`
	Message      string    `json:"message,omitempty"`
	// Auth is empty for the original unkeyed journal and "hmac-sha256"
	// when the chain is keyed with JournalKey(RepositoryPassword).
	Auth     string `json:"auth,omitempty"`
	Previous string `json:"previous,omitempty"`
	Hash     string `json:"hash"`
}

func journalHash(e JournalEntry, key []byte) (string, error) {
	e.Hash = ""
	b, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	if len(key) == 0 {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:]), nil
	}
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(b)
	return hex.EncodeToString(m.Sum(nil)), nil
}

// JournalKey derives the optional HMAC key of an offline recovery journal
// from the repository password or recovery key the restore already has in
// memory. An empty password gives no key (unencrypted repository).
func JournalKey(repositoryPassword string) []byte {
	if repositoryPassword == "" {
		return nil
	}
	h := sha256.Sum256([]byte("backupzit recovery journal v1\n" + repositoryPassword))
	return h[:]
}

// ReadJournal reads and verifies the hash chain. A missing file is an empty
// journal; a damaged or edited chain is an error.
func ReadJournal(path string) ([]JournalEntry, error) {
	return readJournal(path, nil, false)
}

// ReadJournalKeyed reads and verifies a journal whose entries are
// authenticated with JournalKey(repositoryPassword). Unkeyed legacy entries
// are refused rather than silently accepted at the weaker level.
func ReadJournalKeyed(path string, key []byte) ([]JournalEntry, error) {
	if len(key) == 0 {
		return nil, errors.New("a key is required for an authenticated recovery journal")
	}
	return readJournal(path, key, true)
}

func readJournal(path string, key []byte, keyed bool) ([]JournalEntry, error) {
	f, err := os.Open(path) // #nosec G304 -- journal path chosen by the recovery operator
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []JournalEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	prev := ""
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e JournalEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("journal line %d: %w", len(out)+1, err)
		}
		if e.Version != 1 {
			return nil, fmt.Errorf("journal line %d: unsupported version %d", len(out)+1, e.Version)
		}
		if keyed && e.Auth != "hmac-sha256" {
			return nil, fmt.Errorf("journal line %d: entry is not authenticated", len(out)+1)
		}
		if !keyed && e.Auth != "" {
			return nil, fmt.Errorf("journal line %d: authenticated entry requires its repository key", len(out)+1)
		}
		if e.Previous != prev {
			return nil, fmt.Errorf("journal line %d: previous hash does not match", len(out)+1)
		}
		want, err := journalHash(e, key)
		if err != nil {
			return nil, err
		}
		if e.Hash != want {
			return nil, fmt.Errorf("journal line %d: hash does not match", len(out)+1)
		}
		prev = e.Hash
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AppendJournal appends one entry to path. If now is zero, the current time
// is used. It refuses to extend a damaged journal.
//
// shortcut: one recovery process owns a journal file at a time; add a
// cross-process file lock if concurrent writers become possible.
func AppendJournal(path string, e JournalEntry, now time.Time) error {
	return appendJournal(path, e, now, nil)
}

// AppendJournalKeyed appends an entry authenticated with key to a fresh or
// already keyed journal. Mixing keyed and unkeyed entries is refused.
func AppendJournalKeyed(path string, e JournalEntry, now time.Time, key []byte) error {
	if len(key) == 0 {
		return errors.New("a key is required for an authenticated recovery journal")
	}
	e.Auth = "hmac-sha256"
	return appendJournal(path, e, now, key)
}

func appendJournal(path string, e JournalEntry, now time.Time, key []byte) error {
	var entries []JournalEntry
	var err error
	if len(key) > 0 {
		entries, err = ReadJournalKeyed(path, key)
	} else {
		entries, err = ReadJournal(path)
	}
	if err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now()
	}
	if len(key) == 0 {
		e.Auth = ""
	}
	e.Version = 1
	e.Time = now.UTC()
	if len(entries) > 0 {
		e.Previous = entries[len(entries)-1].Hash
	} else {
		e.Previous = ""
	}
	hash, err := journalHash(e, key)
	if err != nil {
		return err
	}
	e.Hash = hash
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 -- journal path chosen by the recovery operator
	if err != nil {
		return err
	}
	_, writeErr := f.Write(append(line, '\n'))
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if closeErr := f.Close(); writeErr == nil {
		writeErr = closeErr
	}
	return writeErr
}
