package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A18: webhooks follow no redirects and reach no link-local address.
func TestChatClientLimits(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirect followed")
	}))
	defer inner.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, inner.URL, http.StatusFound)
	}))
	defer redir.Close()
	req, _ := http.NewRequestWithContext(context.Background(), "POST", redir.URL, nil)
	resp, err := chatClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("status %d", resp.StatusCode)
	}
	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fe80::1]:80/"} {
		req, _ := http.NewRequestWithContext(context.Background(), "POST", u, nil)
		_, err := chatClient.Do(req)
		if err == nil || !strings.Contains(err.Error(), "link-local") {
			t.Errorf("%s: %v", u, err)
		}
	}
}

// B11: Teams cards carry text as TextRuns, which Teams does not read as
// markdown, so a job name with [text](link) stays text.
func TestTeamsTextNoMarkdown(t *testing.T) {
	b := teamsText("[click](http://evil.example) **bold**", true, "Attention")
	if b["type"] != "RichTextBlock" {
		t.Fatalf("block %v", b)
	}
	runs, _ := b["inlines"].([]any)
	if len(runs) != 1 {
		t.Fatalf("inlines %v", runs)
	}
	run := runs[0].(map[string]any)
	if run["type"] != "TextRun" || run["text"] != "[click](http://evil.example) **bold**" || run["weight"] != "Bolder" || run["color"] != "Attention" {
		t.Errorf("run %v", run)
	}
}

// N-6: with a proxy configured, the connection goes to the proxy and the
// dial check never sees the webhook's address. The target is checked before
// the proxy is used.
func TestChatClientChecksTargetBehindProxy(t *testing.T) {
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()
	old := proxyFromEnv
	proxyFromEnv = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	defer func() { proxyFromEnv = old }()

	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fe80::1]:80/", "https://169.254.169.254/"} {
		req, _ := http.NewRequestWithContext(context.Background(), "POST", u, nil)
		resp, err := chatClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "link-local") {
			t.Errorf("%s through a proxy: %v", u, err)
		}
	}
	if hits != 0 {
		t.Errorf("the proxy was asked to fetch a link-local address %d times", hits)
	}

	// An ordinary webhook still goes through the proxy.
	req, _ := http.NewRequestWithContext(context.Background(), "POST", "http://webhook.invalid.example/hook", nil)
	if _, err := chatClient.Do(req); err != nil && strings.Contains(err.Error(), "link-local") {
		t.Errorf("an ordinary target was refused: %v", err)
	}
	if hits != 1 {
		t.Errorf("proxy hits for an ordinary webhook: %d", hits)
	}
}
