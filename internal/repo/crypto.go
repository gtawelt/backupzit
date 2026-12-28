package repo

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"golang.org/x/crypto/argon2"
)

// Encryption: every blob, pack header, index file and snapshot file is
// sealed with AES-256-GCM under a random master key (12 byte random nonce
// prefixed, 16 byte tag appended), which also authenticates the data.
// The master key and the chunker polynomial live in keys/<id>, sealed with
// a key derived from the repository password with Argon2id. The plaintext
// config only says that the repository is encrypted.

// EncryptionAES256GCM is the only supported scheme.
const EncryptionAES256GCM = "aes256-gcm"

// ErrPasswordRequired is returned when opening an encrypted repository
// without a password.
var ErrPasswordRequired = errors.New("repository is encrypted: a password (recovery key) is required")

// ErrNotEncrypted is returned when a repository opened with a password
// (recovery key) says it is not encrypted: its config may have been
// replaced on the storage, and nothing is written to it in plaintext.
var ErrNotEncrypted = errors.New("the repository is not encrypted although a recovery key was given (its config may have been changed on the storage); nothing is written to it")

// ErrPackDamaged marks a pack that is proven damaged on the storage: it is
// missing, or a read of all its bytes does not match its content hash.
// Errors without it (a download cut short, a timeout) say nothing about
// the pack itself: it may only be the way to this machine (#38).
var ErrPackDamaged = errors.New("damaged on the storage")

// ErrWrongPassword means no key file could be opened with the password.
var ErrWrongPassword = errors.New("wrong repository password (recovery key)")

// Option configures Init and Open.
type Option func(*options)

type options struct {
	password      string
	indexProgress func(done, total int)
	log           *slog.Logger
	settle        time.Duration
}

// Password sets the repository password. With Init it creates an encrypted
// repository; with Open it unlocks one.
func Password(pw string) Option { return func(o *options) { o.password = pw } }

// IndexProgress is called with Open as the index files are read (done of
// total), from several goroutines on object stores; it must be quick.
func IndexProgress(f func(done, total int)) Option { return func(o *options) { o.indexProgress = f } }

// Log sets where the repository logs events outside a run's log, such as a
// failing lock refresh. Nil (the default) logs nowhere.
func Log(l *slog.Logger) Option { return func(o *options) { o.log = l } }

type keyFile struct {
	KDF     string    `json:"kdf"`
	Time    uint32    `json:"time"`
	Memory  uint32    `json:"memory_kib"`
	Threads uint8     `json:"threads"`
	Salt    []byte    `json:"salt"`
	Data    []byte    `json:"data"` // sealed masterKey JSON
	Created time.Time `json:"created"`
}

type masterKey struct {
	Key               []byte `json:"key"`
	ChunkerPolynomial string `json:"chunker_polynomial"`
}

// Argon2id parameters (RFC 9106 second recommended option).
const (
	kdfTime    = 3
	kdfMemory  = 64 * 1024
	kdfThreads = 4
	// maxKeyFiles is how many valid key files an open tries, maxKeyListing
	// how many it reads at all.
	maxKeyFiles   = 32
	maxKeyListing = 1000
	// Limits for key files found in the storage: anyone who can write
	// there can plant one, and a costly key derivation per open would
	// exhaust the agent's or the console's memory and time. BackupZit only
	// ever wrote kdfTime/kdfMemory/kdfThreads.
	maxKDFMemory   = 256 * 1024 // KiB
	maxKDFTime     = 4
	maxKDFThreads  = 16
	maxKeyFileSize = 64 << 10
)

// ErrTooManyKeyFiles: none of the key files tried fit the password, but
// more were in the storage than an open tries (planted ones?). It is an
// ErrWrongPassword, so callers that try several keys go on.
var ErrTooManyKeyFiles = fmt.Errorf("%w; the repository has more key files than are tried (check its keys folder for files that do not belong there)", ErrWrongPassword)

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func openWith(a cipher.AEAD, c []byte) ([]byte, error) {
	if len(c) < a.NonceSize()+a.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	return a.Open(nil, c[:a.NonceSize()], c[a.NonceSize():], nil)
}

// Format v2 (FMT-01): every sealed object binds its type and name as AEAD
// associated data. A v2 object starts with objV2Magic; an object without it
// is format v1 (nonce, ciphertext, tag, no associated data). Only the magic
// decides which format is read: a failed v2 authentication is never retried
// as v1. Unencrypted repositories store plain text, so there is nothing to
// bind there; they read the same either way.
var objV2Magic = []byte("BZOBJ2\n")

// errObjAuth is the one message for a failed decryption/authentication.
var errObjAuth = errors.New("decryption failed (data corrupted or modified)")

// objAAD is the associated data of an object: a fixed prefix, its kind and
// its name. A kind never contains a newline, so the three parts are
// unambiguous.
func objAAD(kind, name string) []byte {
	return []byte("backupzit object v2\n" + kind + "\n" + name)
}

// blobAADKind is the object kind of a blob: its blob type, so a blob cannot
// be passed off as one of another type (data, tree, map).
func blobAADKind(t BlobType) string { return "blob:" + t.String() }

// sealObject seals p as the object kind/name in format v2 (an unencrypted
// repository returns p unchanged).
func (r *Repository) sealObject(kind, name string, p []byte) []byte {
	if r.aead == nil {
		return p
	}
	return sealV2(r.aead, objAAD(kind, name), p)
}

// sealV2 wraps plain in the v2 envelope: magic, nonce, ciphertext + tag.
func sealV2(a cipher.AEAD, aad, plain []byte) []byte {
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	out := make([]byte, 0, len(objV2Magic)+len(nonce)+len(plain)+a.Overhead())
	out = append(out, objV2Magic...)
	out = append(out, nonce...)
	return a.Seal(out, nonce, plain, aad)
}

// isV2 reports whether c carries the format v2 envelope magic.
func isV2(c []byte) bool { return bytes.HasPrefix(c, objV2Magic) }

// openV2 opens a v2 object with the associated data of its kind and name.
func openV2(a cipher.AEAD, aad, c []byte) ([]byte, error) {
	if !isV2(c) {
		return nil, errObjAuth
	}
	c = c[len(objV2Magic):]
	if len(c) < a.NonceSize()+a.Overhead() {
		return nil, errObjAuth
	}
	p, err := a.Open(nil, c[:a.NonceSize()], c[a.NonceSize():], aad)
	if err != nil {
		return nil, errObjAuth
	}
	return p, nil
}

// openObject opens the sealed object kind/name: format v2 when the envelope
// magic is there (authenticated with kind and name), format v1 otherwise
// (no associated data). The bool tells which format it was. An unencrypted
// repository returns c unchanged.
func (r *Repository) openObject(kind, name string, c []byte) ([]byte, bool, error) {
	if r.aead == nil {
		return c, false, nil
	}
	if isV2(c) {
		p, err := openV2(r.aead, objAAD(kind, name), c)
		return p, true, err
	}
	p, err := openWith(r.aead, c)
	if err != nil {
		return nil, false, errObjAuth
	}
	return p, false, nil
}

// sealKeyFile / openKeyFile apply the key-file rule (FMT-05): a fixed type
// "key" and an empty name. A key file is read before the master key (and so
// any name) exists; binding a name would be circular. New key files use the
// v2 envelope; old v1 key files (no magic, no associated data) stay
// readable.
func sealKeyFile(kek cipher.AEAD, plain []byte) []byte { return sealV2(kek, objAAD("key", ""), plain) }

func openKeyFile(kek cipher.AEAD, c []byte) ([]byte, error) {
	if isV2(c) {
		return openV2(kek, objAAD("key", ""), c)
	}
	p, err := openWith(kek, c)
	if err != nil {
		return nil, errObjAuth
	}
	return p, nil
}

// Encrypted reports whether the repository is encrypted.
func (r *Repository) Encrypted() bool { return r.aead != nil }

// createKey generates a master key, stores it sealed under password and
// returns it with the name of its key file.
func createKey(ctx context.Context, be backend.Backend, password string, pol string) (*masterKey, string, error) {
	mk := &masterKey{Key: make([]byte, 32), ChunkerPolynomial: pol}
	if _, err := rand.Read(mk.Key); err != nil {
		return nil, "", err
	}
	name, err := addKey(ctx, be, mk, password)
	if err != nil {
		return nil, "", err
	}
	return mk, name, nil
}

// addKey stores another key file that unlocks mk with password and returns
// its name.
func addKey(ctx context.Context, be backend.Backend, mk *masterKey, password string) (string, error) {
	kf := keyFile{KDF: "argon2id", Time: kdfTime, Memory: kdfMemory, Threads: kdfThreads,
		Salt: make([]byte, 32), Created: time.Now().UTC()}
	if _, err := rand.Read(kf.Salt); err != nil {
		return "", err
	}
	kek, err := newAEAD(argon2.IDKey([]byte(password), kf.Salt, kf.Time, kf.Memory, kf.Threads, 32))
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(mk)
	if err != nil {
		return "", err
	}
	kf.Data = sealKeyFile(kek, plain)
	b, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return "", err
	}
	name := "keys/" + Hash(b).String()
	return name, be.Save(ctx, name, b)
}

// unlock tries every key file with password, first the one the
// configuration names ("": it names none).
func unlock(ctx context.Context, be backend.Backend, password, first string) (*masterKey, error) {
	mk, _, err := unlockFile(ctx, be, password, first)
	return mk, err
}

// ReplaceKey makes newPassword open the repository instead of oldPassword:
// it adds a key file for newPassword and then removes the key file that
// oldPassword opened (the master key, and so all data, stays the same).
// Used for the console backup, which must not open with the storage's
// recovery key that agents receive (security review A1).
func ReplaceKey(ctx context.Context, be backend.Backend, oldPassword, newPassword string) error {
	if newPassword == "" || newPassword == oldPassword {
		return errors.New("a different new key is needed")
	}
	mk, name, err := unlockFile(ctx, be, oldPassword, "")
	if err != nil {
		return err
	}
	if _, err := addKey(ctx, be, mk, newPassword); err != nil {
		return fmt.Errorf("add the new key: %w", err)
	}
	if _, _, err := unlockFile(ctx, be, newPassword, ""); err != nil {
		return fmt.Errorf("check the new key: %w", err)
	}
	if err := be.Remove(ctx, name); err != nil {
		// Immutable storage keeps the old key file until its lock ends; the
		// new key works already.
		return fmt.Errorf("%w: %v", ErrOldKeyKept, err)
	}
	return nil
}

// KeyReplaced tells whether the key file that password opens came later than
// the repository, made at created: ReplaceKey added it to a master key that
// another key opened before. Init writes both within moments.
func KeyReplaced(ctx context.Context, be backend.Backend, password string, created time.Time) (bool, error) {
	_, name, err := unlockFile(ctx, be, password, "")
	if err != nil {
		return false, err
	}
	b, err := backend.LoadMax(ctx, be, name, maxKeyFileSize)
	if err != nil {
		return false, fmt.Errorf("read key file: %w", err)
	}
	var kf keyFile
	if err := json.Unmarshal(b, &kf); err != nil {
		return false, fmt.Errorf("read key file: %w", err)
	}
	return kf.Created.Sub(created) > time.Hour, nil
}

// ErrOldKeyKept: ReplaceKey added the new key but could not remove the old
// key file (immutable storage); both open the repository.
var ErrOldKeyKept = errors.New("the new key works, but the old key file could not be removed")

// unlockFile is unlock that also names the key file that opened.
func unlockFile(ctx context.Context, be backend.Backend, password, first string) (*masterKey, string, error) {
	if password == "" {
		return nil, "", ErrPasswordRequired
	}
	names, err := be.List(ctx, "keys")
	if err != nil {
		return nil, "", err
	}
	if len(names) == 0 {
		return nil, "", unreadable{errors.New("encrypted repository has no key files")}
	}
	names = preferKey(names, first)
	var loadErr error
	// A repository has a few key files; planted ones must not make every
	// open read thousands of files or try many key derivations. Only valid
	// ones count toward the derivations, so invalid planted files cannot
	// push the real key out (L-N11), and files with BackupZit's own
	// parameters are tried first, so planted files with other (still
	// allowed) parameters cannot either.
	more := len(names) > maxKeyListing
	if more {
		names = names[:maxKeyListing]
	}
	type candidate struct {
		name string
		kf   keyFile
	}
	var own, other []candidate
	for _, n := range names {
		b, err := backend.LoadMax(ctx, be, n, maxKeyFileSize)
		if errors.Is(err, backend.ErrTooLarge) {
			continue
		}
		if err != nil {
			loadErr = err
			continue
		}
		var kf keyFile
		// argon2 panics on 0 rounds or threads, which would end the agent
		// or the console; huge costs would exhaust its memory and time.
		if len(b) > maxKeyFileSize || json.Unmarshal(b, &kf) != nil || kf.KDF != "argon2id" ||
			kf.Memory < 8 || kf.Memory > maxKDFMemory || kf.Time < 1 || kf.Time > maxKDFTime || kf.Threads < 1 || kf.Threads > maxKDFThreads {
			continue
		}
		if kf.Time == kdfTime && kf.Memory == kdfMemory && kf.Threads == kdfThreads {
			own = append(own, candidate{n, kf})
		} else {
			other = append(other, candidate{n, kf})
		}
	}
	all := append(own, other...)
	if len(all) > maxKeyFiles {
		all, more = all[:maxKeyFiles], true
	}
	for _, c := range all {
		kf := c.kf
		kek, err := newAEAD(argon2.IDKey([]byte(password), kf.Salt, kf.Time, kf.Memory, kf.Threads, 32))
		if err != nil {
			continue
		}
		plain, err := openKeyFile(kek, kf.Data)
		if err != nil {
			continue
		}
		var mk masterKey
		if err := json.Unmarshal(plain, &mk); err != nil || len(mk.Key) != 32 {
			return nil, "", unreadable{fmt.Errorf("key file %s is damaged", c.name)}
		}
		return &mk, c.name, nil
	}
	if loadErr != nil {
		// A storage error is not a wrong recovery key.
		return nil, "", fmt.Errorf("read key files: %w", loadErr)
	}
	if more {
		return nil, "", ErrTooManyKeyFiles
	}
	return nil, "", ErrWrongPassword
}
