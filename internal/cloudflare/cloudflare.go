// Package cloudflare is a minimal Cloudflare DNS client: it creates and removes
// TXT records, which is all the DNS-01 certificate challenge needs.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client manages DNS TXT records through the Cloudflare API.
type Client struct {
	Token string
	HTTP  *http.Client // nil: a client with a 30 second timeout
	Base  string       // API base, for tests; empty: the real API
}

func (c Client) do(ctx context.Context, method, path string, body any, out any) error {
	base := c.Base
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var env struct {
		Success bool                       `json:"success"`
		Errors  []struct{ Message string } `json:"errors"`
		Result  json.RawMessage            `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if !env.Success {
		var msgs []string
		for _, e := range env.Errors {
			msgs = append(msgs, e.Message)
		}
		return fmt.Errorf("%s", strings.Join(msgs, "; "))
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// zoneFor finds the Cloudflare zone that holds name.
func (c Client) zoneFor(ctx context.Context, name string) (string, error) {
	labels := strings.Split(strings.TrimSuffix(name, "."), ".")
	for i := 0; i < len(labels)-1; i++ {
		zone := strings.Join(labels[i:], ".")
		var zs []struct{ ID string }
		if err := c.do(ctx, "GET", "/zones?name="+url.QueryEscape(zone), nil, &zs); err != nil {
			return "", err
		}
		if len(zs) > 0 {
			return zs[0].ID, nil
		}
	}
	return "", fmt.Errorf("no Cloudflare zone for %s is accessible with this token", name)
}

// AddTXT creates a TXT record and returns its zone and record id.
func (c Client) AddTXT(ctx context.Context, name, value string) (zone, id string, err error) {
	if zone, err = c.zoneFor(ctx, name); err != nil {
		return "", "", err
	}
	var rec struct{ ID string }
	err = c.do(ctx, "POST", "/zones/"+zone+"/dns_records", map[string]any{"type": "TXT", "name": name, "content": value, "ttl": 60}, &rec)
	return zone, rec.ID, err
}

// Delete removes a record created by AddTXT; empty ids are ignored.
func (c Client) Delete(ctx context.Context, zone, id string) error {
	if zone == "" || id == "" {
		return nil
	}
	return c.do(ctx, "DELETE", "/zones/"+zone+"/dns_records/"+id, nil, nil)
}
