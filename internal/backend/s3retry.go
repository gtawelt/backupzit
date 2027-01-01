package backend

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/minio/minio-go/v7"
)

// Object storage answers slowly or with an error now and then (Hetzner, for
// one, asks clients to retry). minio-go retries a request a few times by
// itself, but each attempt waits at most a minute for the response, so a
// provider that is slow for a few minutes still failed a whole VM (issue
// #38). The S3 backend therefore waits longer for responses and retries
// transient errors itself, with growing pauses. Retrying is safe: packs and
// other files are content-addressed or written whole with one PUT, and with
// Object Lock a repeat only adds a version of the same content.

// s3HeaderTimeout is how long a request waits for the response headers
// after it was sent (minio-go: one minute).
const s3HeaderTimeout = 5 * time.Minute

// s3ClientRetries are minio-go's own attempts per request; ours come on top.
const s3ClientRetries = 3

// s3Backoff are the pauses before our retries of a read request (a variable
// for tests).
var s3Backoff = []time.Duration{5 * time.Second, 20 * time.Second, time.Minute}

// s3UploadBackoff are the pauses before our retries of a pack upload: a
// reset that outlasted the 1.5-minute read window cost run #36 a 65-minute
// backup (S3R-02). Only pack uploads get this long ladder; reads and
// keep-restore-points keep the short one (D-23).
var s3UploadBackoff = []time.Duration{5 * time.Second, 20 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

// s3UploadBudget bounds the sum of the pauses of one upload (D-07): checked
// before sleeping, the upload gives up instead of waiting on.
var s3UploadBudget = 10 * time.Minute

// s3UploadWallClock bounds one upload even when a server accepts and stays
// silent: an attempt may wait up to s3HeaderTimeout (5 min), so the pause
// budget alone would allow roughly 30 minutes (D-09a).
var s3UploadWallClock = 15 * time.Minute

type shortRetryKey struct{}

// WithShortRetry makes a pack upload under ctx run on the short read ladder
// without the upload pause budget: the repository's rescue attempt takes a
// few minutes rather than the full upload window (D-12, D-19).
func WithShortRetry(ctx context.Context) context.Context {
	return context.WithValue(ctx, shortRetryKey{}, true)
}

func shortRetryFrom(ctx context.Context) bool {
	v, _ := ctx.Value(shortRetryKey{}).(bool)
	return v
}

// s3Transport is minio-go's default transport with the longer header
// timeout.
func s3Transport(secure bool) (http.RoundTripper, error) {
	tr, err := minio.DefaultTransport(secure)
	if err != nil {
		return nil, err
	}
	tr.ResponseHeaderTimeout = s3HeaderTimeout
	return tr, nil
}

// errShortRead marks a ranged read that returned fewer bytes than asked.
var errShortRead = errors.New("the storage returned fewer bytes than requested")

// errShortStored marks an upload the storage answered with success but
// kept fewer (or more) bytes of: it is uploaded again.
var errShortStored = errors.New("the storage kept a different size than was uploaded")

// transientS3 reports whether err is worth another attempt: timeouts,
// dropped connections, short reads, server errors and throttling. Missing
// objects, refused access and the caller's own cancellation are not.
func transientS3(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrClockSkew) {
		return false
	}
	if errors.Is(err, errShortRead) || errors.Is(err, errShortStored) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		connDropped(err) || errors.Is(err, syscall.EPIPE) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	// A server error by its number, but a definite answer: the storage does
	// not know this request and will not learn it.
	if notImplemented(err) {
		return false
	}
	// Our own messages wrap the S3 error ("read data/…: %w"); minio's
	// ToErrorResponse only looks at the outermost error.
	var resp minio.ErrorResponse
	errors.As(err, &resp)
	switch resp.Code {
	case "SlowDown", "RequestTimeout", "InternalError", "ServiceUnavailable", "OperationAborted", "BadDigest", "IncompleteBody":
		return true
	}
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout {
		return true
	}
	msg := err.Error()
	for _, s := range []string{"timeout awaiting response headers", "connection reset", "broken pipe",
		// Windows (#120): WSAECONNRESET and WSAECONNABORTED. The German
		// texts are the ones that reached the agent in the field: a relayed
		// or server-forwarded error can arrive as text with no syscall.Errno
		// and must still be retried (D-02/D-04).
		"forcibly closed by the remote host", "established connection was aborted",
		"Eine vorhandene Verbindung wurde vom Remotehost geschlossen",
		"Eine bestehende Verbindung wurde softwaregesteuert durch den Hostcomputer abgebrochen",
		"TLS handshake timeout", "unexpected EOF", "server closed idle connection", "did not respond in time",
		// Windows can show the client its own closed connection when the peer
		// reset it in the middle of a write; a cancelled caller is checked above.
		"use of closed network connection"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// notImplemented reports the storage's answer that it does not support a
// request (501).
func notImplemented(err error) bool {
	var resp minio.ErrorResponse
	return errors.As(err, &resp) && (resp.Code == "NotImplemented" || resp.StatusCode == http.StatusNotImplemented)
}

// retryS3 runs f on the short read ladder until it succeeds, fails for good
// or the retries are used up. Only pack uploads use the long ladder
// (retryS3Upload); reads and keep-restore-points stay here (D-23).
func retryS3(ctx context.Context, what string, f func() error) error {
	return retryWith(ctx, what, s3Backoff, 0, f)
}

// retryS3Upload runs a pack upload on the long upload ladder, bounded by the
// pause budget and the wall clock. With WithShortRetry in ctx (the
// repository's rescue attempt) it uses the short read ladder and no budget.
func retryS3Upload(ctx context.Context, what string, f func() error) error {
	if shortRetryFrom(ctx) {
		return retryWith(ctx, what, s3Backoff, 0, f)
	}
	ctx, cancel := context.WithTimeout(ctx, s3UploadWallClock)
	defer cancel()
	return retryWith(ctx, what, s3UploadBackoff, s3UploadBudget, f)
}

// retryWith runs f until it succeeds, fails for good or the retries are used
// up, pausing (with some jitter) between attempts. Each retry and a final
// give-up are logged (#120): a caught reset, or a network path going bad,
// shows in the agent log before the retries run out. what names the
// operation and object, never credentials. A budget > 0 bounds the sum of
// the pauses: the give-up is logged and returned before sleeping past it.
func retryWith(ctx context.Context, what string, ladder []time.Duration, budget time.Duration, f func() error) error {
	start := time.Now()
	var paused time.Duration
	for i := 0; ; i++ {
		err := f()
		if err == nil || !transientS3(ctx, err) {
			return err
		}
		if i == len(ladder) {
			slog.Warn("storage request failed after retries", "op", what, "attempts", i+1, "total", time.Since(start).Round(time.Second), "err", err)
			return err
		}
		d := ladder[i]
		d += time.Duration(rand.Int64N(int64(d)/5 + 1)) // #nosec G404 -- jitter, not security
		if budget > 0 && paused+d > budget {
			slog.Warn("storage request failed after retries", "op", what, "attempts", i+1, "total", time.Since(start).Round(time.Second), "budget", budget, "err", err)
			return err
		}
		slog.Warn("storage request failed, retrying", "op", what, "attempt", i+1, "of", len(ladder)+1, "pause", d.Round(time.Millisecond), "err", err)
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
			paused += d
		}
	}
}
