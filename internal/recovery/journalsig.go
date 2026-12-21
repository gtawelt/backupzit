package recovery

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// JournalSignature is the detached signature of a whole journal file. The
// public key is embedded for identification, but verification must pin an
// independently known public key: otherwise a replacement signature from
// another key would verify too.
type JournalSignature struct {
	Format    string `json:"format"`
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	Signature string `json:"signature"`
}

const journalSignatureFormat = "backupzit-recovery-journal-signature"

// JournalKeyID identifies a signing public key in audit records.
func JournalKeyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

// SignJournal signs the exact bytes of the journal file.
func SignJournal(path string, priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key")
	}
	data, err := os.ReadFile(path) // #nosec G304 -- journal path chosen by the recovery operator
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	signature := ed25519.Sign(priv, data)
	return json.Marshal(JournalSignature{
		Format: journalSignatureFormat, Version: 1, Algorithm: "ed25519",
		KeyID: JournalKeyID(pub), PublicKey: base64.StdEncoding.EncodeToString(pub),
		Signature: base64.StdEncoding.EncodeToString(signature),
	})
}

// VerifyJournalSignature verifies sigBlob against the exact journal bytes and
// the pinned public key. A signature embedded under another key is refused.
func VerifyJournalSignature(path string, sigBlob []byte, pinned ed25519.PublicKey) error {
	if len(pinned) != ed25519.PublicKeySize {
		return errors.New("invalid pinned Ed25519 public key")
	}
	var sig JournalSignature
	if err := json.Unmarshal(sigBlob, &sig); err != nil {
		return fmt.Errorf("journal signature: %w", err)
	}
	if sig.Format != journalSignatureFormat || sig.Version != 1 || sig.Algorithm != "ed25519" {
		return errors.New("journal signature: unsupported format")
	}
	embedded, err := base64.StdEncoding.DecodeString(sig.PublicKey)
	if err != nil || len(embedded) != ed25519.PublicKeySize {
		return errors.New("journal signature: invalid embedded public key")
	}
	if !equalBytes(embedded, pinned) {
		return errors.New("journal signature: signed by another key")
	}
	if sig.KeyID != JournalKeyID(pinned) {
		return errors.New("journal signature: key id does not match the pinned key")
	}
	rawSig, err := base64.StdEncoding.DecodeString(sig.Signature)
	if err != nil || len(rawSig) != ed25519.SignatureSize {
		return errors.New("journal signature: invalid signature value")
	}
	data, err := os.ReadFile(path) // #nosec G304 -- journal path chosen by the recovery operator
	if err != nil {
		return err
	}
	if !ed25519.Verify(pinned, data, rawSig) {
		return errors.New("journal signature: journal was changed after signing")
	}
	return nil
}

func equalBytes(a []byte, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
