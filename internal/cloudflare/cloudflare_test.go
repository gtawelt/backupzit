package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAddAndDeleteTXT(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("authorization header %q", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/zones":
			// Only the parent zone exists: the sub domain lookup comes back empty.
			if r.URL.Query().Get("name") == "example.com" {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"z1"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
			}
		case r.Method == "POST" && r.URL.Path == "/zones/z1/dns_records":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["type"] != "TXT" || body["content"] != "val" {
				t.Errorf("record body %v", body)
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"r1"}}`))
		case r.Method == "DELETE" && r.URL.Path == "/zones/z1/dns_records/r1":
			_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := Client{Token: "tok", Base: srv.URL}
	zone, id, err := c.AddTXT(context.Background(), "_acme-challenge.a.example.com", "val")
	if err != nil || zone != "z1" || id != "r1" {
		t.Fatalf("AddTXT: %q %q %v", zone, id, err)
	}
	if err := c.Delete(context.Background(), zone, id); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(context.Background(), "", ""); err != nil {
		t.Fatal("empty ids must be ignored")
	}
	if len(calls) != 5 {
		t.Errorf("calls: %s", strings.Join(calls, ", "))
	}
}

func TestErrorsAreReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"Message":"bad token"}]}`))
	}))
	defer srv.Close()
	_, _, err := Client{Token: "x", Base: srv.URL}.AddTXT(context.Background(), "a.example.com", "v")
	if err == nil || !strings.Contains(err.Error(), "bad token") {
		t.Fatalf("err = %v", err)
	}
}
