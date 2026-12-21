// Command backupzit-recovery-journal creates Ed25519 keys and signs or
// verifies an offline recovery journal. It is independent of the console.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/max-zit/backupzit/internal/recovery"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "backupzit-recovery-journal:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "keygen":
		fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
		privatePath := fs.String("private", "recovery-sign.pem", "private signing key to create")
		publicPath := fs.String("public", "recovery-sign.pub.pem", "public verification key to create")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return keygen(*privatePath, *publicPath)
	case "sign":
		fs := flag.NewFlagSet("sign", flag.ContinueOnError)
		keyPath := fs.String("key", "", "Ed25519 private key (PEM)")
		journalPath := fs.String("journal", "", "recovery journal to sign")
		outPath := fs.String("out", "", "detached signature file to write")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *keyPath == "" || *journalPath == "" || *outPath == "" {
			return errors.New("usage: sign -key KEY.pem -journal FILE -out FILE.sig")
		}
		priv, err := readPrivateKey(*keyPath)
		if err != nil {
			return err
		}
		sig, err := recovery.SignJournal(*journalPath, priv)
		if err != nil {
			return err
		}
		return os.WriteFile(*outPath, sig, 0o600)
	case "verify":
		fs := flag.NewFlagSet("verify", flag.ContinueOnError)
		keyPath := fs.String("key", "", "pinned Ed25519 public key (PEM)")
		journalPath := fs.String("journal", "", "recovery journal to verify")
		sigPath := fs.String("sig", "", "detached signature file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *keyPath == "" || *journalPath == "" || *sigPath == "" {
			return errors.New("usage: verify -key PUBLIC.pem -journal FILE -sig FILE.sig")
		}
		pub, err := readPublicKey(*keyPath)
		if err != nil {
			return err
		}
		sig, err := os.ReadFile(*sigPath)
		if err != nil {
			return err
		}
		if err := recovery.VerifyJournalSignature(*journalPath, sig, pub); err != nil {
			return err
		}
		fmt.Println("journal signature OK")
		return nil
	default:
		return usage()
	}
}

func usage() error {
	return errors.New("usage: backupzit-recovery-journal keygen|sign|verify [options] (see --help for a command)")
}

func keygen(privatePath, publicPath string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return err
	}
	if err := writeNew(privatePath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), 0o600); err != nil {
		return err
	}
	return writeNew(publicPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o644)
}

func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm) // #nosec G304 -- key path named by the operator
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func readPrivateKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- key path named by the operator
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("private key is not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("private key is not Ed25519")
	}
	return priv, nil
}

func readPublicKey(path string) (ed25519.PublicKey, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- key path named by the operator
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("public key is not PEM")
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("public key is not Ed25519")
	}
	return pub, nil
}
