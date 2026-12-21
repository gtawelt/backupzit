package backend

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- transport checksum, not a security hash (MISC-01)
	"encoding/base64"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/testutil"
)

func openAzureTestBackend(t *testing.T) (Backend, *testutil.AzureServer) {
	t.Helper()
	srv, err := testutil.StartAzureServer("cont")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("k"), 32))
	be, err := Open(context.Background(), "azure://acct/cont?endpoint="+srv.Endpoint, Options{AzureKey: key})
	if err != nil {
		t.Fatalf("open azure backend: %v", err)
	}
	return be, srv
}

func azureTestPayload(n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(i % 251)
	}
	return p
}

func checkOneAzurePut(t *testing.T, srv *testutil.AzureServer, payload []byte) {
	t.Helper()
	puts := srv.Puts()
	if len(puts) != 1 {
		t.Fatalf("%d Put Blob requests, want exactly 1", len(puts))
	}
	sum := md5.Sum(payload) // #nosec G401 -- transport checksum, not a security hash (MISC-01)
	if want := base64.StdEncoding.EncodeToString(sum[:]); puts[0].ContentMD5 != want {
		t.Errorf("Content-MD5 = %q, want %q", puts[0].ContentMD5, want)
	}
	if !bytes.Equal(puts[0].Body, payload) {
		t.Errorf("body differs: %d bytes, want %d", len(puts[0].Body), len(payload))
	}
	if !strings.HasSuffix(puts[0].Path, "/data/aa/pack") {
		t.Errorf("Put path = %q, want a path ending in /data/aa/pack", puts[0].Path)
	}
}

// MISC-01: one Azure pack upload is one Put Blob carrying Content-MD5 over
// the whole payload; the body reaches the service unchanged.
func TestAzureUploadSendsContentMD5(t *testing.T) {
	be, srv := openAzureTestBackend(t)
	payload := azureTestPayload(1 << 20)
	if err := be.Save(context.Background(), "data/aa/pack", payload); err != nil {
		t.Fatalf("save: %v", err)
	}
	checkOneAzurePut(t, srv, payload)
}

// MISC-01: a payload above the 8 MiB block size of UploadBuffer still goes out
// as one Put Blob with Content-MD5 (no silent fallback to the multipart API,
// which rejects a prepared checksum with UnsupportedChecksum).
func TestAzureUploadAboveBlockSizeIsOnePUT(t *testing.T) {
	be, srv := openAzureTestBackend(t)
	payload := azureTestPayload(20 << 20)
	if err := be.Save(context.Background(), "data/aa/pack", payload); err != nil {
		t.Fatalf("save 20 MiB: %v", err)
	}
	checkOneAzurePut(t, srv, payload)
}
