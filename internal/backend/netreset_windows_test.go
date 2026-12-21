//go:build windows

package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/testutil"
)

// #120: a connection reset on Windows (WSAECONNRESET, WSAECONNABORTED,
// WSAETIMEDOUT) is transient like ECONNRESET on Linux, also wrapped the way
// a ranged read reports it.
func TestTransientS3WindowsReset(t *testing.T) {
	ctx := context.Background()
	for _, errno := range []syscall.Errno{10054, 10053, 10060} {
		op := &net.OpError{Op: "read", Net: "tcp", Err: &os.SyscallError{Syscall: "wsarecv", Err: errno}}
		err := fmt.Errorf("read data/b5/b535@16025845+416669: %w", op)
		if !transientS3(ctx, err) {
			t.Errorf("errno %d not transient: %v", errno, err)
		}
	}
	if transientS3(ctx, &net.OpError{Op: "read", Net: "tcp", Err: &os.SyscallError{Syscall: "wsarecv", Err: syscall.Errno(10013)}}) {
		t.Error("access denied (10013) counted as transient")
	}
	if transientS3(ctx, &net.OpError{Op: "read", Net: "tcp", Err: &os.SyscallError{Syscall: "wsarecv", Err: syscall.Errno(10065)}}) {
		t.Error("host unreachable (10065) counted as transient")
	}
}

// S3R-01: a pack PUT whose TCP connection is reset mid-transfer is classified
// transient and retried; the retry stores the pack.
func TestTransientS3RealReset(t *testing.T) {
	fake, err := testutil.StartS3Server("bkt")
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	target, _ := url.Parse("http://" + fake.Host)
	proxy := httputil.NewSingleHostReverseProxy(target)
	var resetArmed atomic.Bool
	resetArmed.Store(true) // step 1 gets the reset
	wrapper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/data/") && resetArmed.CompareAndSwap(true, false) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("the test server does not support hijacking")
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
			_ = conn.Close() // no response: a real RST the client sees as wsasend/wsarecv
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer wrapper.Close()

	ctx := context.Background()
	payload := bytes.Repeat([]byte("backupzit"), (8<<20)/9)

	// Step 1: the real error chain is classified as transient.
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, wrapper.URL+"/bkt/data/aa/pack", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("the PUT was not reset (status %s)", resp.Status)
	}
	if !transientS3(ctx, err) {
		t.Fatalf("real reset not classified transient: %v", err)
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		t.Skipf("the reset carried no syscall.Errno on this host: %v", err)
	}

	// Step 2: the retry path stores the pack after the first PUT is reset.
	resetArmed.Store(true)
	old := s3Backoff
	s3Backoff = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
	t.Cleanup(func() { s3Backoff = old })
	be, err := Open(ctx, "s3://"+strings.TrimPrefix(wrapper.URL, "http://")+"/bkt/p?tls=false", Options{S3AccessKey: "k", S3SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if err := be.Save(ctx, "data/aa/pack", payload); err != nil {
		t.Fatalf("save after a reset: %v", err)
	}
	if resetArmed.Load() {
		t.Error("the first PUT of the Save was not reset")
	}
	got, err := be.Load(ctx, "data/aa/pack")
	if err != nil {
		t.Fatalf("load after retry: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("stored pack differs: %d bytes, want %d", len(got), len(payload))
	}
}
