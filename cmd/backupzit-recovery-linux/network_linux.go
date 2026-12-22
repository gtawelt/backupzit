//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// The recovery medium takes its address by DHCP, twice over: dhclient of
// ifupdown (live-config writes /etc/network/interfaces) and systemd-networkd
// (80-dhcp.network in build-iso.sh); dhclient writes /etc/resolv.conf.
// Many server networks have no DHCP: "backupzit-recovery-linux network"
// (the start script's 'network') sets a fixed address, gateway and DNS
// servers for one adapter, or DHCP again, as the Windows recovery's Network
// dialog does. The settings go to /run, so they last until the medium is
// switched off; the file sorts before the DHCP one.
const (
	staticNetworkFile = "/run/systemd/network/10-backupzit-recovery.network"
	resolvConf        = "/etc/resolv.conf"
)

// netSettings is what the administrator chose for one adapter; an invalid
// Address means DHCP.
type netSettings struct {
	Interface string
	Address   netip.Prefix
	Gateway   netip.Addr
	DNS       []netip.Addr
}

// networkFile is the systemd-networkd configuration of a fixed address.
func (s netSettings) networkFile() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Match]\nName=%s\n\n[Network]\n", s.Interface)
	fmt.Fprintf(&b, "Address=%s\n", s.Address)
	onLink := s.Gateway.IsValid() && !s.Address.Masked().Contains(s.Gateway)
	if s.Gateway.IsValid() && !onLink {
		fmt.Fprintf(&b, "Gateway=%s\n", s.Gateway)
	}
	for _, d := range s.DNS {
		fmt.Fprintf(&b, "DNS=%s\n", d)
	}
	if onLink {
		// A gateway outside the address's network (as some hosters
		// assign a /32): reachable on the link itself.
		fmt.Fprintf(&b, "\n[Route]\nGateway=%s\nGatewayOnLink=yes\n", s.Gateway)
	}
	return b.String()
}

// adapters are the network adapters of the machine, without loopback.
func adapters() ([]net.Interface, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []net.Interface
	for _, i := range all {
		if i.Flags&net.FlagLoopback == 0 {
			out = append(out, i)
		}
	}
	return out, nil
}

// hostAddress reports whether a is usable as a host address in p: not the
// network or broadcast address of an IPv4 subnet (a /31 or /32 has no
// such pair), not multicast, not a mapped IPv4 address in IPv6 notation,
// and with a prefix that is not /0.
func hostAddress(p netip.Prefix) error {
	a := p.Addr()
	switch {
	case p.Bits() == 0:
		return errors.New(t("Präfixlänge 0", "prefix length 0"))
	case a.Zone() != "" || a.IsMulticast() || a.IsUnspecified() || a.IsLoopback() || a.Is4In6():
		return errors.New(t("keine Host-Adresse", "not a host address"))
	case a.Is4() && p.Bits() < 31:
		m := p.Masked()
		if a == m.Addr() || a == broadcast(m) {
			return errors.New(t("Netz- oder Broadcast-Adresse", "network or broadcast address"))
		}
	}
	return nil
}

// broadcast is the last address of an IPv4 prefix (the masked one).
func broadcast(p netip.Prefix) netip.Addr {
	b := p.Addr().As4()
	ones := p.Bits()
	for i := 0; i < 4; i++ {
		// the host bits of byte i, all set
		hostBits := 8 - min(8, max(0, ones-8*i))
		mask := 1<<hostBits - 1
		b[i] |= byte(mask)
	}
	return netip.AddrFrom4(b)
}

// askNetwork asks for the settings of one of names: an address with its
// prefix length (Enter: DHCP), a gateway in that network and DNS servers.
// Nothing is taken that is not an adapter name or a usable address.
func (a asker) askNetwork(names []string) (netSettings, error) {
	var s netSettings
	switch len(names) {
	case 0:
		return s, errors.New(t("kein Netzwerkadapter gefunden", "no network adapter was found"))
	case 1:
		s.Interface = names[0]
	default:
		fmt.Fprintln(a.out, t("Netzwerkadapter:", "Network adapters:"))
		for i, n := range names {
			fmt.Fprintf(a.out, "  %d) %s\n", i+1, n)
		}
		line, err := a.line(tf("Adapter [1-%d]: ", "Adapter [1-%d]: ", len(names)), "")
		if err != nil {
			return s, err
		}
		n, err := strconv.Atoi(line)
		if err != nil || n < 1 || n > len(names) {
			return s, errors.New(t("ungültige Adapternummer", "invalid adapter number"))
		}
		s.Interface = names[n-1]
	}
	line, err := a.line(tf("IP-Adresse von %s mit Präfixlänge (z. B. 192.168.1.50/24), Enter für DHCP: ",
		"IP address of %s with prefix length (e.g. 192.168.1.50/24), Enter for DHCP: ", s.Interface), "")
	if err != nil || line == "" {
		return s, err
	}
	if s.Address, err = netip.ParsePrefix(line); err != nil {
		return s, errors.New(tf("%s ist keine Adresse mit Präfixlänge, z. B. 192.168.1.50/24", "%s is no address with a prefix length, e.g. 192.168.1.50/24", line))
	}
	if err := hostAddress(s.Address); err != nil {
		return s, errors.New(tf("%s ist keine nutzbare Adresse (%s)", "%s is no usable address (%s)", line, err))
	}
	if line, err = a.line(t("Gateway (Enter für keines): ", "Gateway (Enter for none): "), ""); err != nil {
		return s, err
	}
	if line != "" {
		gw, perr := netip.ParseAddr(line)
		if perr != nil || gw.Zone() != "" || gw.IsMulticast() || gw.IsUnspecified() || gw.Is4In6() ||
			gw == s.Address.Addr() || gw.Is4() != s.Address.Addr().Is4() || hostAddress(netip.PrefixFrom(gw, gw.BitLen())) != nil ||
			(gw.Is4() && s.Address.Bits() < 31 && gw == broadcast(s.Address.Masked())) {
			return s, errors.New(tf("%s ist kein Gateway für %s", "%s is no gateway for %s", line, s.Address))
		}
		s.Gateway = gw
	}
	if line, err = a.line(t("DNS-Server, durch Leerzeichen getrennt (Enter für keine): ", "DNS servers, separated by spaces (Enter for none): "), ""); err != nil {
		return s, err
	}
	for _, f := range strings.Fields(line) {
		d, perr := netip.ParseAddr(f)
		if perr != nil || d.Zone() != "" || d.IsUnspecified() || d.IsMulticast() {
			return s, errors.New(tf("%s ist keine IP-Adresse", "%s is no IP address", f))
		}
		s.DNS = append(s.DNS, d)
	}
	return s, nil
}

// netFiles are the files configureNetwork writes (tests use others).
type netFiles struct{ network, resolv string }

// configureNetwork asks for the settings and applies them.
//
// A fixed address: ifupdown lets go of the adapter (its dhclient would keep
// asking and overwrite the DNS servers), networkd restarts with the file,
// the DNS servers go to resolv.conf. The gateway is then pinged; if it does
// not answer, the administrator decides whether to keep the setting, and
// otherwise DHCP comes back. A failure on the way rolls back the same way.
//
// DHCP: the file goes, networkd restarts, ifupdown asks for a lease
// (dhclient writes resolv.conf). run starts a program.
func configureNetwork(a asker, names []string, f netFiles, run func(name string, args ...string) error) error {
	s, err := a.askNetwork(names)
	if err != nil {
		return err
	}
	if !s.Address.IsValid() {
		if err := os.Remove(f.network); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := run("systemctl", "restart", "systemd-networkd"); err != nil {
			return err
		}
		if err := run("ifup", s.Interface); err != nil {
			return err
		}
		fmt.Fprint(a.out, tf("%s: DHCP eingestellt.\n", "%s: DHCP set.\n", s.Interface))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f.network), 0o755); err != nil { // #nosec G301 -- systemd's own configuration folder
		return err
	}
	if err := os.WriteFile(f.network, []byte(s.networkFile()), 0o644); err != nil { // #nosec G306 -- read by systemd-networkd; no secrets
		return err
	}
	rollback := func(cause error) error {
		// Back to DHCP: the adapter must not be left without an address.
		_ = os.Remove(f.network)
		_ = run("systemctl", "restart", "systemd-networkd")
		_ = run("ifup", s.Interface)
		return cause
	}
	_ = run("ifdown", "--force", s.Interface) // fails when ifupdown does not have it: nothing to let go of
	if err := run("systemctl", "restart", "systemd-networkd"); err != nil {
		return rollback(err)
	}
	if len(s.DNS) > 0 {
		var b strings.Builder
		for _, d := range s.DNS {
			fmt.Fprintf(&b, "nameserver %s\n", d)
		}
		if err := os.WriteFile(f.resolv, []byte(b.String()), 0o644); err != nil { // #nosec G306 -- the system's resolver configuration
			return rollback(err)
		}
	} else {
		fmt.Fprintln(a.out, t("keine DNS-Server angegeben: /etc/resolv.conf bleibt unverändert", "no DNS servers given: /etc/resolv.conf stays as it is"))
	}
	if s.Gateway.IsValid() {
		if err := run("ping", "-c", "1", "-W", "3", s.Gateway.String()); err != nil {
			line, aerr := a.line(tf("Gateway %s antwortet nicht. Einstellung trotzdem behalten? yes eingeben: ",
				"Gateway %s does not answer. Keep the setting anyway? Type yes: ", s.Gateway), "")
			if aerr != nil || !strings.EqualFold(line, "yes") {
				return rollback(errors.New(t("Einstellung zurückgenommen, DHCP ist wieder eingeschaltet", "setting withdrawn, DHCP is on again")))
			}
		}
	}
	fmt.Fprint(a.out, tf("%s: %s eingestellt.\n", "%s: %s set.\n", s.Interface, s.Address))
	return nil
}

// networkCommand is "backupzit-recovery-linux network".
func networkCommand(w io.Writer) error {
	list, err := adapters()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(list))
	for _, i := range list {
		names = append(names, i.Name)
	}
	a := newAsker()
	a.out = w
	return configureNetwork(a, names, netFiles{staticNetworkFile, resolvConf}, func(name string, args ...string) error {
		out, err := exec.Command(name, args...).CombinedOutput() // #nosec G204 -- fixed programs; the adapter name is one of the machine's
		if err != nil {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	})
}
