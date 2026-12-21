package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	privPath := filepath.Join(dir, "sign.pem")
	pubPath := filepath.Join(dir, "sign.pub.pem")
	if err := keygen(privPath, pubPath); err != nil {
		t.Fatal(err)
	}
	if err := keygen(privPath, pubPath); err == nil {
		t.Fatal("keygen overwrote existing key")
	}
	journalPath := filepath.Join(dir, "journal.jsonl")
	if err := os.WriteFile(journalPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sigPath := filepath.Join(dir, "journal.sig")
	if err := run([]string{"sign", "-key", privPath, "-journal", journalPath, "-out", sigPath}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "-key", pubPath, "-journal", journalPath, "-sig", sigPath}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, []byte("{} \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "-key", pubPath, "-journal", journalPath, "-sig", sigPath}); err == nil {
		t.Fatal("changed journal verified")
	}
}
