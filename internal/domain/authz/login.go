package authz

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// LoginProtection holds the brute-force protection settings.
type LoginProtection struct {
	MaxAttempts     int      `json:"max_attempts"`
	WindowMinutes   int      `json:"window_minutes"`
	BlockMinutes    int      `json:"block_minutes"`
	Progressive     bool     `json:"progressive"`
	MaxUserAttempts int      `json:"max_user_attempts"`
	TrustedNetworks []string `json:"trusted_networks,omitempty"`
	TrustedProxies  []string `json:"trusted_proxies,omitempty"`
	Notify          bool     `json:"notify"`
}

// DefaultLoginProtection are the built-in protection settings.
var DefaultLoginProtection = LoginProtection{
	MaxAttempts: 5, WindowMinutes: 15, BlockMinutes: 30, Progressive: true, MaxUserAttempts: 20, Notify: true,
}

// MaxBlock is the longest block, even for repeated offenders.
const MaxBlock = 7 * 24 * time.Hour

// Validate checks the configured numeric limits and network lists.
func (x LoginProtection) Validate() error {
	switch {
	case x.MaxAttempts < 3 || x.MaxAttempts > 100:
		return errors.New("failed attempts per address must be between 3 and 100")
	case x.WindowMinutes < 1 || x.WindowMinutes > 1440:
		return errors.New("the counting period must be between 1 minute and 24 hours")
	case x.BlockMinutes < 1 || x.BlockMinutes > 10080:
		return errors.New("the block must last between 1 minute and 7 days")
	case x.MaxUserAttempts < x.MaxAttempts || x.MaxUserAttempts > 1000:
		return errors.New("failed attempts per username must be between the per-address limit and 1000")
	}
	for _, list := range [][]string{x.TrustedNetworks, x.TrustedProxies} {
		if len(list) > 50 {
			return errors.New("at most 50 trusted networks or proxies")
		}
		for _, n := range list {
			if _, err := ParsePrefix(n); err != nil {
				return fmt.Errorf("%q is not an IP address or network (e.g. 192.168.1.0/24)", n)
			}
		}
	}
	return nil
}

func (x LoginProtection) Window() time.Duration { return time.Duration(x.WindowMinutes) * time.Minute }

// BlockFor is the length of the strikes-th block of an address.
func (x LoginProtection) BlockFor(strikes int) time.Duration {
	d := time.Duration(x.BlockMinutes) * time.Minute
	if x.Progressive {
		for i := 1; i < strikes && d < MaxBlock; i++ {
			d *= 2
		}
	}
	return min(d, MaxBlock)
}

// ParsePrefix accepts "10.0.0.0/8", "192.168.1.5" and IPv6 forms.
func ParsePrefix(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		return p.Masked(), err
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
}

// InPrefixes reports whether ip is in any of the configured prefixes.
func InPrefixes(ip string, list []string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, n := range list {
		if p, err := ParsePrefix(n); err == nil && p.Contains(a) {
			return true
		}
	}
	return false
}

// SplitNetworks reads a textarea of networks (one per line or comma separated).
func SplitNetworks(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' || r == ' ' || r == '\r' || r == '\t' }) {
		out = append(out, f)
	}
	return out
}
