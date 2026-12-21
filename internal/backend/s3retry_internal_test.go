package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/testutil"
	"github.com/minio/minio-go/v7"
)

// flakyS3 sits in front of a fake S3 server and fails requests the way a
// slow provider does (issue #38).
type flakyS3 struct {
	next      http.Handler
	putFails  atomic.Int32 // PUTs still to answer with 503
	shortGets atomic.Int32 // ranged GETs still to cut short
	puts      atomic.Int32
}

func (f *flakyS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/data/") {
		f.puts.Add(1)
		if f.putFails.Add(-1) >= 0 {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `<Error><Code>SlowDown</Code><Message>slow down</Message></Error>`)
			return
		}
	}
	if r.Method == http.MethodGet && r.Header.Get("Range") != "" && f.shortGets.Add(-1) >= 0 {
		rec := httptest.NewRecorder()
		f.next.ServeHTTP(rec, r)
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		b := rec.Body.Bytes()
		_, _ = w.Write(b[:len(b)/2]) // the connection "drops" halfway
		return
	}
	f.next.ServeHTTP(w, r)
}

func TestS3RetriesTransientErrors(t *testing.T) {
	fastRetries(t)

	srv, err := testutil.StartS3Server("bkt")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	target, _ := url.Parse("http://" + srv.Host)
	flaky := &flakyS3{next: httputil.NewSingleHostReverseProxy(target)}
	proxy := httptest.NewServer(flaky)
	defer proxy.Close()
	ctx := context.Background()
	be, err := Open(ctx, "s3://"+strings.TrimPrefix(proxy.URL, "http://")+"/bkt/p?tls=false", Options{S3AccessKey: "k", S3SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("backupzit"), 50000)

	// More failures than minio-go retries by itself in one attempt: only
	// our retry saves it. minio-go makes s3ClientRetries PUTs per attempt
	// (reqRetry attempts, not retries). This many failed PUTs outlasts the
	// read ladder (len(s3Backoff)+1 attempts) but fits the upload ladder
	// (len(s3UploadBackoff)+1): a Save on the short ladder would give up.
	flaky.putFails.Store(int32(s3ClientRetries*(len(s3Backoff)+1) + 1))
	if err := be.Save(ctx, "data/aa/pack", data); err != nil {
		t.Fatalf("save with transient errors on the upload ladder: %v", err)
	}
	if n := flaky.puts.Load(); n < s3ClientRetries+2 {
		t.Errorf("only %d PUT attempts", n)
	}

	// A ranged read that comes back short is read again.
	flaky.shortGets.Store(2)
	got, err := be.LoadRange(ctx, "data/aa/pack", 1000, 5000)
	if err != nil || !bytes.Equal(got, data[1000:6000]) {
		t.Fatalf("short read not retried: %v", err)
	}

	// A read that stays short says the file may be damaged.
	flaky.shortGets.Store(100)
	_, err = be.LoadRange(ctx, "data/aa/pack", 1000, 5000)
	if err == nil || !errors.Is(err, errShortRead) || !strings.Contains(err.Error(), "data check") {
		t.Fatalf("persistent short read: %v", err)
	}
	flaky.shortGets.Store(0)

	// Errors that will not go away are not retried.
	if _, err := be.Load(ctx, "data/aa/missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing object: %v", err)
	}
}

func TestTransientS3(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		err  error
		want bool
	}{
		{errors.New(`Put "https://x/y": net/http: timeout awaiting response headers`), true},
		{fmt.Errorf("read: %w", io.ErrUnexpectedEOF), true},
		{errors.New("read tcp 1.2.3.4:443: connection reset by peer"), true},
		{errors.New("write tcp 1.2.3.4:443->5.6.7.8:443: use of closed network connection"), true},
		{minio.ErrorResponse{Code: "SlowDown", StatusCode: 503}, true},
		{minio.ErrorResponse{Code: "InternalError", StatusCode: 500}, true},
		{minio.ErrorResponse{StatusCode: 429}, true},
		{minio.ErrorResponse{Code: "AccessDenied", StatusCode: 403}, false},
		{minio.ErrorResponse{Code: "NoSuchBucket", StatusCode: 404}, false},
		{fmt.Errorf("x: %w", ErrNotFound), false},
		{ErrClockSkew, false},
		{errors.New("s3: bucket does not exist"), false},
	} {
		if got := transientS3(ctx, c.err); got != c.want {
			t.Errorf("transientS3(%v) = %v, want %v", c.err, got, c.want)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if transientS3(cancelled, errors.New("timeout awaiting response headers")) {
		t.Error("retrying after the caller cancelled")
	}
}

// #120: the Windows texts of a dropped connection are transient on every
// platform (an error may arrive as text only, e.g. relayed by the repository
// server).
func TestTransientS3WindowsResetText(t *testing.T) {
	ctx := context.Background()
	for _, msg := range []string{
		"read tcp 10.0.0.5:63115->10.0.0.9:443: wsarecv: An existing connection was forcibly closed by the remote host.",
		"write tcp 10.0.0.5:63115->10.0.0.9:443: wsasend: An established connection was aborted by the software in your host machine.",
		// The German texts the Windows agent reported (#120, run #36).
		"write tcp 10.0.0.5:63115->10.0.0.9:443: wsasend: Eine vorhandene Verbindung wurde vom Remotehost geschlossen.",
		"read tcp 10.0.0.5:63115->10.0.0.9:443: wsarecv: Eine bestehende Verbindung wurde softwaregesteuert durch den Hostcomputer abgebrochen.",
	} {
		if !transientS3(ctx, errors.New(msg)) {
			t.Errorf("not transient: %s", msg)
		}
	}
	if transientS3(ctx, errors.New("access denied")) {
		t.Error("a non-transient text is transient")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if transientS3(cancelled, errors.New("wsarecv: Eine vorhandene Verbindung wurde vom Remotehost geschlossen.")) {
		t.Error("retrying a transient text after the caller cancelled")
	}
}

// #120: every retry writes a WARN line with the operation, the attempt and
// the error, and a last line when the retries run out.
func TestRetryS3LogsEachRetry(t *testing.T) {
	old := s3Backoff
	s3Backoff = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { s3Backoff = old })
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	reset := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}

	calls := 0
	err := retryS3(context.Background(), "load data/ab/abc", func() error {
		calls++
		if calls < 2 {
			return reset
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	out := buf.String()
	if strings.Count(out, "retrying") != 1 || !strings.Contains(out, `op="load data/ab/abc"`) || !strings.Contains(out, "attempt=1") || !strings.Contains(out, "connection reset") {
		t.Errorf("retry not logged: %s", out)
	}
	if strings.Contains(out, "after retries") {
		t.Errorf("a give-up was logged although the request succeeded: %s", out)
	}

	buf.Reset()
	if err := retryS3(context.Background(), "save data/cd/cde", func() error { return reset }); err == nil {
		t.Fatal("no error after the retries ran out")
	}
	out = buf.String()
	if strings.Count(out, "retrying") != len(s3Backoff) || !strings.Contains(out, "failed after retries") || !strings.Contains(out, "attempts=3") {
		t.Errorf("give-up not logged: %s", out)
	}

	buf.Reset()
	retryS3(context.Background(), "load data/ef/efg", func() error { return errors.New("access denied") })
	if buf.Len() != 0 {
		t.Errorf("a permanent error was logged as a retry: %s", buf.String())
	}
}

// S3R-02: the pause budget of an upload ends the ladder before sleeping past
// it; the give-up line names attempts, total and the budget.
func TestRetryS3UploadBudget(t *testing.T) {
	fastRetries(t)
	oldLadder, oldBudget := s3UploadBackoff, s3UploadBudget
	s3UploadBackoff = []time.Duration{50 * time.Millisecond, 50 * time.Millisecond, 50 * time.Millisecond}
	s3UploadBudget = 60 * time.Millisecond
	t.Cleanup(func() { s3UploadBackoff, s3UploadBudget = oldLadder, oldBudget })
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	calls := 0
	start := time.Now()
	err := retryS3Upload(context.Background(), "save data/aa/pack", func() error {
		calls++
		return errors.New("connection reset by peer")
	})
	if err == nil {
		t.Fatal("no error after the budget ran out")
	}
	if calls != 2 {
		t.Errorf("%d attempts, want 2 (the third pause would exceed the budget)", calls)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the budget took %v", d)
	}
	out := buf.String()
	if !strings.Contains(out, "budget") || !strings.Contains(out, "failed after retries") || !strings.Contains(out, "total=") {
		t.Errorf("give-up line without budget/total: %s", out)
	}
}

// S3R-02: the 15-minute wall clock bounds an upload even when the server
// accepts and stays silent; the ladder alone would allow much longer.
func TestRetryS3UploadWallClock(t *testing.T) {
	fastRetries(t)
	oldWall, oldLadder := s3UploadWallClock, s3UploadBackoff
	s3UploadWallClock = 50 * time.Millisecond
	ladder := make([]time.Duration, 20)
	for i := range ladder {
		ladder[i] = 10 * time.Millisecond
	}
	s3UploadBackoff = ladder
	t.Cleanup(func() { s3UploadWallClock, s3UploadBackoff = oldWall, oldLadder })
	calls := 0
	start := time.Now()
	err := retryS3Upload(context.Background(), "save data/aa/pack", func() error {
		calls++
		return errors.New("connection reset by peer")
	})
	if err == nil {
		t.Fatal("no error after the wall clock ran out")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the wall clock took %v", d)
	}
	if calls < 2 || calls >= len(ladder)+1 {
		t.Errorf("%d attempts, want fewer than the %d the ladder allows", calls, len(ladder)+1)
	}
}

// D-12/D-19: WithShortRetry runs a pack upload on the short read ladder, so
// the repository's rescue attempt cannot wait for the long upload window.
func TestRetryS3UploadShortRetry(t *testing.T) {
	fastRetries(t)
	oldBackoff, oldUpload := s3Backoff, s3UploadBackoff
	s3Backoff = []time.Duration{time.Millisecond, time.Millisecond}
	s3UploadBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { s3Backoff, s3UploadBackoff = oldBackoff, oldUpload })
	transient := errors.New("connection reset by peer")
	count := func(ctx context.Context) int {
		n := 0
		_ = retryS3Upload(ctx, "save data/aa/pack", func() error { n++; return transient })
		return n
	}
	if got := count(WithShortRetry(context.Background())); got != len(s3Backoff)+1 {
		t.Errorf("short retry: %d attempts, want %d", got, len(s3Backoff)+1)
	}
	if got := count(context.Background()); got != len(s3UploadBackoff)+1 {
		t.Errorf("upload ladder: %d attempts, want %d", got, len(s3UploadBackoff)+1)
	}
}
