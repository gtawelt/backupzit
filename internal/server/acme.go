package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/max-zit/backupzit/internal/cloudflare"
)

// renewBefore is when a Let's Encrypt certificate is renewed.
const renewBefore = 30 * 24 * time.Hour

// accountKey loads or creates the ACME account key.
func (w *webTLS) accountKey() (crypto.Signer, error) {
	p := filepath.Join(w.dir, "acme-account.key")
	b, err := os.ReadFile(p) // #nosec G304 -- file of the console's own data or installer directory, not named by a request
	if err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, errors.New("invalid ACME account key")
		}
		k, err := x509.ParseECPrivateKey(blk.Bytes)
		if err != nil {
			return nil, err
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) { // never replace a key that only cannot be read now
		return nil, fmt.Errorf("ACME account key: %w", err)
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return nil, err
	}
	return k, os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600)
}

// obtainACME gets a certificate for cfg.Hostname from Let's Encrypt and
// installs it.
func (w *webTLS) obtainACME(ctx context.Context, cfg CertSettings, httpClient *http.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	key, err := w.accountKey()
	if err != nil {
		return err
	}
	cl := &acme.Client{Key: key, DirectoryURL: cfg.directory(), UserAgent: "backupzit"}
	if httpClient != nil {
		cl.HTTPClient = httpClient
	}
	acct := &acme.Account{Contact: []string{"mailto:" + cfg.ACMEEmail}}
	if _, err := cl.Register(ctx, acct, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return fmt.Errorf("Let's Encrypt account: %w", err)
	}
	order, err := cl.AuthorizeOrder(ctx, acme.DomainIDs(cfg.Hostname))
	if err != nil {
		return fmt.Errorf("order: %w", err)
	}
	for _, u := range order.AuthzURLs {
		z, err := cl.GetAuthorization(ctx, u)
		if err != nil {
			return err
		}
		if z.Status == acme.StatusValid {
			continue
		}
		if err := w.solve(ctx, cl, cfg, z, httpClient); err != nil {
			return err
		}
	}
	finalize, orderURI := order.FinalizeURL, order.URI
	if order, err = cl.WaitOrder(ctx, order.URI); err != nil {
		return fmt.Errorf("order: %w", err)
	}
	if order.FinalizeURL != "" {
		finalize = order.FinalizeURL
	}
	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: cfg.Hostname}, DNSNames: []string{cfg.Hostname}}, certKey)
	if err != nil {
		return err
	}
	der, _, err := cl.CreateOrderCert(ctx, finalize, csr, true)
	if err != nil && orderURI != "" {
		// Some ACME servers answer the finalize request without the order's
		// address; follow the order by its original address instead.
		if o, werr := cl.WaitOrder(ctx, orderURI); werr == nil && o.CertURL != "" {
			der, err = cl.FetchCert(ctx, o.CertURL, true)
		}
	}
	if err != nil {
		return fmt.Errorf("issue certificate: %w", err)
	}
	kb, err := x509.MarshalECPrivateKey(certKey)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	certPEM := pemEncode(der)
	if _, err := parseKeyPair(certPEM, keyPEM, cfg.Hostname, time.Now()); err != nil {
		return err
	}
	return w.saveCert(certPEM, keyPEM)
}

// solve completes one authorization with the configured challenge.
func (w *webTLS) solve(ctx context.Context, cl *acme.Client, cfg CertSettings, z *acme.Authorization, httpClient *http.Client) error {
	want := "http-01"
	if cfg.Challenge == "cloudflare" {
		want = "dns-01"
	}
	var ch *acme.Challenge
	for _, c := range z.Challenges {
		if c.Type == want {
			ch = c
		}
	}
	if ch == nil {
		return fmt.Errorf("Let's Encrypt offers no %s challenge for %s", want, z.Identifier.Value)
	}
	switch want {
	case "http-01":
		ka, err := cl.HTTP01ChallengeResponse(ch.Token)
		if err != nil {
			return err
		}
		w.mu.Lock()
		if w.acmeKeys == nil {
			w.acmeKeys = map[string]string{}
		}
		w.acmeKeys[ch.Token] = ka
		w.mu.Unlock()
		defer func() {
			w.mu.Lock()
			delete(w.acmeKeys, ch.Token)
			w.mu.Unlock()
		}()
	case "dns-01":
		val, err := cl.DNS01ChallengeRecord(ch.Token)
		if err != nil {
			return err
		}
		cf := cloudflare.Client{Token: cfg.CloudflareToken, HTTP: httpClient, Base: w.cfBase}
		name := "_acme-challenge." + z.Identifier.Value
		zone, rec, err := cf.AddTXT(ctx, name, val)
		if err != nil {
			return fmt.Errorf("Cloudflare: %w", err)
		}
		defer cf.Delete(context.Background(), zone, rec)
		// Give the record time to reach Cloudflare's name servers.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(w.dnsWait()):
		}
	}
	if _, err := cl.Accept(ctx, ch); err != nil {
		return fmt.Errorf("challenge: %w", err)
	}
	if _, err := cl.WaitAuthorization(ctx, z.URI); err != nil {
		hint := "is port 80 of this server reachable from the internet under " + z.Identifier.Value + "?"
		if want == "dns-01" {
			hint = "does the Cloudflare token manage the DNS zone of " + z.Identifier.Value + "?"
		}
		return fmt.Errorf("Let's Encrypt could not verify %s (%s): %w", z.Identifier.Value, hint, err)
	}
	return nil
}

func (w *webTLS) dnsWait() time.Duration {
	if w.dnsDelay > 0 || w.dnsDelaySet {
		return w.dnsDelay
	}
	return 20 * time.Second
}

// renewIfNeeded renews a Let's Encrypt certificate that expires soon.
func (w *webTLS) renewIfNeeded(ctx context.Context) error {
	w.mu.Lock()
	cfg, cur := w.cfg, w.cert
	w.mu.Unlock()
	if cfg.Mode != "acme" {
		return nil
	}
	if cur != nil && cur.Leaf != nil && time.Until(cur.Leaf.NotAfter) > renewBefore {
		return nil
	}
	if err := w.obtainACME(ctx, cfg, nil); err != nil {
		w.setErr(err.Error())
		return err
	}
	w.setErr("")
	return w.apply(cfg)
}
