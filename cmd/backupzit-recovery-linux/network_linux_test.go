//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNetworkFile(t *testing.T) {
	for _, c := range []struct {
		name string
		s    netSettings
		want string
	}{
		{"static", netSettings{Interface: "eno1", Address: netip.MustParsePrefix("192.168.1.50/24"),
			Gateway: netip.MustParseAddr("192.168.1.1"), DNS: []netip.Addr{netip.MustParseAddr("192.168.1.10"), netip.MustParseAddr("1.1.1.1")}},
			"[Match]\nName=eno1\n\n[Network]\nAddress=192.168.1.50/24\nGateway=192.168.1.1\nDNS=192.168.1.10\nDNS=1.1.1.1\n"},
		{"no gateway", netSettings{Interface: "eno1", Address: netip.MustParsePrefix("10.0.0.5/8")},
			"[Match]\nName=eno1\n\n[Network]\nAddress=10.0.0.5/8\n"},
		{"gateway on the link", netSettings{Interface: "eth0", Address: netip.MustParsePrefix("203.0.113.7/32"),
			Gateway: netip.MustParseAddr("172.31.1.1")},
			"[Match]\nName=eth0\n\n[Network]\nAddress=203.0.113.7/32\n\n[Route]\nGateway=172.31.1.1\nGatewayOnLink=yes\n"},
	} {
		if got := c.s.networkFile(); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

func TestBroadcast(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.0/24": "192.168.1.255",
		"10.0.0.0/8":     "10.255.255.255",
		"10.0.0.0/31":    "10.0.0.1",
		"10.0.0.4/30":    "10.0.0.7",
		"172.16.0.0/12":  "172.31.255.255",
	} {
		if got := broadcast(netip.MustParsePrefix(in).Masked()); got.String() != want {
			t.Errorf("broadcast(%s) = %s, want %s", in, got, want)
		}
	}
}

// Addresses that are accepted but cannot work, and the usable ones.
func TestAskNetwork(t *testing.T) {
	two := []string{"ens3", "ens4"}
	for _, c := range []struct {
		name, input string
		names       []string
		want        netSettings
		fail        string
	}{
		{name: "one adapter, DHCP", input: "\n", names: []string{"ens3"}, want: netSettings{Interface: "ens3"}},
		{name: "second adapter, static", input: "2\n192.168.1.50/24\n192.168.1.1\n192.168.1.10 9.9.9.9\n", names: two,
			want: netSettings{Interface: "ens4", Address: netip.MustParsePrefix("192.168.1.50/24"), Gateway: netip.MustParseAddr("192.168.1.1"),
				DNS: []netip.Addr{netip.MustParseAddr("192.168.1.10"), netip.MustParseAddr("9.9.9.9")}}},
		{name: "no gateway, no DNS", input: "10.1.2.3/16\n\n\n", names: []string{"eth0"},
			want: netSettings{Interface: "eth0", Address: netip.MustParsePrefix("10.1.2.3/16")}},
		{name: "point to point /31", input: "10.0.0.0/31\n\n\n", names: []string{"eth0"},
			want: netSettings{Interface: "eth0", Address: netip.MustParsePrefix("10.0.0.0/31")}},
		{name: "gateway outside the /32", input: "10.0.0.7/32\n10.0.0.1\n\n", names: []string{"eth0"},
			want: netSettings{Interface: "eth0", Address: netip.MustParsePrefix("10.0.0.7/32"), Gateway: netip.MustParseAddr("10.0.0.1")}},
		{name: "adapter number", input: "3\n", names: two, fail: "invalid adapter number"},
		{name: "address without prefix", input: "192.168.1.50\n", names: []string{"ens3"}, fail: "no address with a prefix length"},
		{name: "loopback", input: "127.0.0.1/8\n", names: []string{"ens3"}, fail: "no usable address"},
		{name: "network address", input: "192.168.1.0/24\n", names: []string{"ens3"}, fail: "no usable address"},
		{name: "broadcast address", input: "192.168.1.255/24\n", names: []string{"ens3"}, fail: "no usable address"},
		{name: "multicast address", input: "224.0.0.1/24\n", names: []string{"ens3"}, fail: "no usable address"},
		{name: "prefix 0", input: "10.0.0.5/0\n", names: []string{"ens3"}, fail: "no usable address"},
		{name: "IPv4 in IPv6 notation", input: "::ffff:10.0.0.5/24\n", names: []string{"ens3"}, fail: "no usable address"},
		{name: "a name, not an address", input: "ens3; reboot\n", names: []string{"ens3"}, fail: "no address with a prefix length"},
		{name: "gateway is the address", input: "192.168.1.50/24\n192.168.1.50\n", names: []string{"ens3"}, fail: "no gateway for"},
		{name: "gateway is the broadcast address", input: "192.168.1.50/24\n192.168.1.255\n", names: []string{"ens3"}, fail: "no gateway for"},
		{name: "gateway is multicast", input: "192.168.1.50/24\n224.0.0.5\n", names: []string{"ens3"}, fail: "no gateway for"},
		{name: "IPv6 gateway for IPv4", input: "192.168.1.50/24\nfe80::1\n", names: []string{"ens3"}, fail: "no gateway for"},
		{name: "bad DNS server", input: "192.168.1.50/24\n192.168.1.1\ndns.example.com\n", names: []string{"ens3"}, fail: "is no IP address"},
		{name: "DNS with a zone", input: "192.168.1.50/24\n192.168.1.1\nfe80::1%eth0\n", names: []string{"ens3"}, fail: "is no IP address"},
		{name: "DNS 0.0.0.0", input: "192.168.1.50/24\n192.168.1.1\n0.0.0.0\n", names: []string{"ens3"}, fail: "is no IP address"},
		{name: "no adapter", input: "", names: nil, fail: "no network adapter"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := fakeAsker(c.input, nil, nil, io.Discard)
			got, err := a.askNetwork(c.names)
			if c.fail != "" {
				if err == nil || !strings.Contains(err.Error(), c.fail) {
					t.Fatalf("got %+v, %v; want an error with %q", got, err, c.fail)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.networkFile() != c.want.networkFile() {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// fakeRun records the commands and fails the one named failOn.
func fakeRun(failOn string, calls *[]string) func(string, ...string) error {
	return func(name string, args ...string) error {
		*calls = append(*calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		if name == failOn {
			return errors.New(name + " failed")
		}
		return nil
	}
}

func TestConfigureNetwork(t *testing.T) {
	const pingOK = "ping -c 1 -W 3 192.168.7.1"
	const restart = "systemctl restart systemd-networkd"
	for _, c := range []struct {
		name, input, failOn string
		calls               []string
		err, out            string
		keepsFile           bool
		resolv              string // "" means unchanged
	}{
		{name: "static, gateway answers", input: "192.168.7.20/24\n192.168.7.1\n192.168.7.1 9.9.9.9\n",
			calls: []string{"ifdown --force enp1s0", restart, pingOK}, out: "enp1s0: 192.168.7.20/24 set.", keepsFile: true,
			resolv: "nameserver 192.168.7.1\nnameserver 9.9.9.9\n"},
		{name: "gateway silent, administrator keeps it", input: "192.168.7.20/24\n192.168.7.1\n\nyes\n", failOn: "ping",
			calls: []string{"ifdown --force enp1s0", restart, pingOK}, out: "enp1s0: 192.168.7.20/24 set.", keepsFile: true},
		{name: "gateway silent, nothing typed: back to DHCP", input: "192.168.7.20/24\n192.168.7.1\n\n\n", failOn: "ping",
			calls: []string{"ifdown --force enp1s0", restart, pingOK, restart, "ifup enp1s0"}, err: "setting withdrawn"},
		{name: "gateway silent, no as answer: back to DHCP", input: "192.168.7.20/24\n192.168.7.1\n\nno\n", failOn: "ping",
			calls: []string{"ifdown --force enp1s0", restart, pingOK, restart, "ifup enp1s0"}, err: "setting withdrawn"},
		{name: "networkd restart fails: back to DHCP", input: "192.168.7.20/24\n\n\n", failOn: "systemctl",
			calls: []string{"ifdown --force enp1s0", restart, restart, "ifup enp1s0"}, err: "systemctl failed"},
		{name: "no DNS servers: resolv.conf untouched", input: "10.0.0.9/8\n\n\n",
			calls: []string{"ifdown --force enp1s0", restart}, out: "no DNS servers given", keepsFile: true},
		{name: "DHCP", input: "\n", calls: []string{restart, "ifup enp1s0"}, out: "enp1s0: DHCP set."},
		{name: "DHCP, ifup fails: reported", input: "\n", failOn: "ifup", calls: []string{restart, "ifup enp1s0"}, err: "ifup failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			f := netFiles{network: filepath.Join(dir, "network", "10-backupzit-recovery.network"), resolv: filepath.Join(dir, "resolv.conf")}
			if err := os.WriteFile(f.resolv, []byte("nameserver 10.0.2.3\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var calls []string
			var out bytes.Buffer
			a, _ := fakeAsker(c.input, nil, nil, &out)
			err := configureNetwork(a, []string{"enp1s0"}, f, fakeRun(c.failOn, &calls))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Errorf("error %v, want %q", err, c.err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if strings.Join(calls, ",") != strings.Join(c.calls, ",") {
				t.Errorf("ran\n%v\nwant\n%v", calls, c.calls)
			}
			_, serr := os.Stat(f.network)
			if exists := serr == nil; exists != c.keepsFile {
				t.Errorf("network file exists = %v, want %v", exists, c.keepsFile)
			}
			if c.out != "" && !strings.Contains(out.String(), c.out) {
				t.Errorf("output %q lacks %q", out.String(), c.out)
			}
			got, _ := os.ReadFile(f.resolv) // #nosec G304 -- test file
			want := "nameserver 10.0.2.3\n"
			if c.resolv != "" {
				want = c.resolv
			}
			if string(got) != want {
				t.Errorf("resolv.conf %q, want %q", got, want)
			}
		})
	}
}
