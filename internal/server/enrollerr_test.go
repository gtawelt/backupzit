package server_test

import (
	"bytes"
	"crypto/tls"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/api"
)

func postEnroll(t *testing.T, e *env, body string) (int, string) {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, Timeout: 10 * time.Second}
	resp, err := c.Post(e.ts.URL+api.PathEnroll, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// N-5: /enroll takes anyone's requests. A refused token still says why, but a
// failure of the database is answered generically; its text stays in the log.
func TestEnrollDoesNotLeakDatabaseErrors(t *testing.T) {
	e := setup(t)

	code, body := postEnroll(t, e, `{"token":"not-a-token","hostname":"h"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "invalid or expired enrollment token") {
		t.Fatalf("bad token: %d %s", code, body)
	}

	token, _, err := e.store.CreateEnrollmentToken(e.ctx, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	code, body = postEnroll(t, e, `{"token":"`+token+`","hostname":" "}`)
	if code != http.StatusForbidden || !strings.Contains(body, "hostname is required") {
		t.Fatalf("no hostname: %d %s", code, body)
	}

	e.pool.Close() // every query now fails with a driver error
	code, body = postEnroll(t, e, `{"token":"`+token+`","hostname":"h"}`)
	if code != http.StatusInternalServerError {
		t.Fatalf("database down: %d %s", code, body)
	}
	for _, leak := range []string{"pool", "closed", "pgx", "SQLSTATE", "relation"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(leak)) {
			t.Errorf("response leaks %q: %s", leak, body)
		}
	}
}
