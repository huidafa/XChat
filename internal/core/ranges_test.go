package core

import (
	"net"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestSeedEntryParsingAndExpansion(t *testing.T) {
	type want struct {
		norm  string
		count int
		first string
		last  string
	}
	cases := []struct {
		name  string
		in    string
		port  int
		want  want
		valid bool
	}{
		{"single ipv4", "192.168.2.20", 24256, want{"192.168.2.20:24256", 1, "192.168.2.20:24256", "192.168.2.20:24256"}, true},
		{"single ipv4 explicit port", "192.168.2.20:25000", 24256, want{"192.168.2.20:25000", 1, "192.168.2.20:25000", "192.168.2.20:25000"}, true},
		{"hostname", "files.local", 24256, want{"files.local:24256", 1, "files.local:24256", "files.local:24256"}, true},
		{"hostname explicit port", "files.local:25001", 24256, want{"files.local:25001", 1, "files.local:25001", "files.local:25001"}, true},
		{"cidr /24", "192.168.2.0/24", 24256, want{"192.168.2.0/24", 254, "192.168.2.1:24256", "192.168.2.254:24256"}, true},
		{"cidr /24 explicit port", "192.168.2.0/24:25000", 24256, want{"192.168.2.0/24:25000", 254, "192.168.2.1:25000", "192.168.2.254:25000"}, true},
		{"cidr /30", "192.168.2.4/30", 24256, want{"192.168.2.4/30", 2, "192.168.2.5:24256", "192.168.2.6:24256"}, true},
		{"cidr /31", "192.168.2.4/31", 24256, want{"192.168.2.4/31", 2, "192.168.2.4:24256", "192.168.2.5:24256"}, true},
		{"cidr /32", "192.168.2.9/32", 24256, want{"192.168.2.9/32", 1, "192.168.2.9:24256", "192.168.2.9:24256"}, true},
		{"cidr /22 allowed", "10.8.0.0/22", 24256, want{"10.8.0.0/22", 1022, "10.8.0.1:24256", "10.8.3.254:24256"}, true},
		{"cidr /21 too large", "10.8.0.0/21", 24256, want{}, false},
		{"cidr /33 invalid", "192.168.2.0/33", 24256, want{}, false},
		{"cidr malformed octet", "192.168.2.300/24", 24256, want{}, false},
		{"wildcard", "192.168.2.*", 24256, want{"192.168.2.*", 254, "192.168.2.1:24256", "192.168.2.254:24256"}, true},
		{"wildcard explicit port", "192.168.2.*:25000", 24256, want{"192.168.2.*:25000", 254, "192.168.2.1:25000", "192.168.2.254:25000"}, true},
		{"wildcard two octets rejected", "192.168.*.*", 24256, want{}, false},
		{"wildcard bad prefix", "192.168.300.*", 24256, want{}, false},
		{"wildcard partial octet rejected", "192.168.2.3*", 24256, want{}, false},
		{"short range", "192.168.2.10-12", 24256, want{"192.168.2.10-192.168.2.12", 3, "192.168.2.10:24256", "192.168.2.12:24256"}, true},
		{"short range explicit port", "192.168.2.10-12:25000", 24256, want{"192.168.2.10-192.168.2.12:25000", 3, "192.168.2.10:25000", "192.168.2.12:25000"}, true},
		{"full range crosses octet", "192.168.2.253-192.168.3.2", 24256, want{"192.168.2.253-192.168.3.2", 6, "192.168.2.253:24256", "192.168.3.2:24256"}, true},
		{"full range explicit port", "192.168.2.253-192.168.3.2:25000", 24256, want{"192.168.2.253-192.168.3.2:25000", 6, "192.168.2.253:25000", "192.168.3.2:25000"}, true},
		{"single-host range", "192.168.2.5-5", 24256, want{"192.168.2.5-192.168.2.5", 1, "192.168.2.5:24256", "192.168.2.5:24256"}, true},
		{"exact 1024 hosts allowed", "10.0.0.0-10.0.3.255", 24256, want{"10.0.0.0-10.0.3.255", 1024, "10.0.0.0:24256", "10.0.3.255:24256"}, true},
		{"1025 hosts rejected", "10.0.0.0-10.0.4.0", 24256, want{}, false},
		{"reversed range rejected", "192.168.2.20-10", 24256, want{}, false},
		{"bad short range end rejected", "192.168.2.1-256", 24256, want{}, false},
		{"bad explicit range port rejected", "192.168.2.1-3:70000", 24256, want{}, false},
		{"non numeric cidr port rejected", "192.168.2.0/24:abc", 24256, want{}, false},
		{"bad single address rejected", "192.168.2.300", 24256, want{}, false},
		{"malformed numeric hyphen range rejected", "192.168.2.300-400", 24256, want{}, false},
		{"bad single port rejected", "192.168.2.20:70000", 24256, want{}, false},
		{"garbage rejected", "not an address", 24256, want{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			norm := NormalizeSeedEntry(tc.in, tc.port)
			targets := ExpandSeedEntry(tc.in, tc.port)
			if !tc.valid {
				if norm != "" || len(targets) != 0 {
					t.Fatalf("NormalizeSeedEntry(%q)=%q, Expand=%v; want invalid", tc.in, norm, targets)
				}
				return
			}
			if norm != tc.want.norm {
				t.Fatalf("NormalizeSeedEntry(%q)=%q, want %q", tc.in, norm, tc.want.norm)
			}
			if len(targets) != tc.want.count {
				t.Fatalf("ExpandSeedEntry(%q) count=%d, want %d", tc.in, len(targets), tc.want.count)
			}
			if len(targets) == 0 || targets[0] != tc.want.first || targets[len(targets)-1] != tc.want.last {
				t.Fatalf("ExpandSeedEntry(%q) first/last = %v/%v, want %s/%s", tc.in, targets[0], targets[len(targets)-1], tc.want.first, tc.want.last)
			}
			for _, target := range targets {
				host, port, err := net.SplitHostPort(target)
				if err != nil {
					t.Fatalf("target %q is not host:port: %v", target, err)
				}
				if net.ParseIP(host) == nil && host != "files.local" {
					t.Fatalf("target %q has an unexpected host", target)
				}
				_, wantPort, err := net.SplitHostPort(tc.want.first)
				if err != nil || port != wantPort {
					t.Fatalf("target %q port = %q, want %q", target, port, wantPort)
				}
			}
		})
	}
}

func TestExpandSeedIPsSharesFriendRanges(t *testing.T) {
	seeds := []string{
		"192.168.2.20:25000",
		"192.168.2.1-3",
		"192.168.2.2",
		"files.local",
		"files.local:25001",
		"192.168.3.*",
		"fe80::1",
		"not-a-seed",
		"",
	}
	got := ExpandSeedIPs(seeds)
	if len(got) != 4+254 {
		t.Fatalf("ExpandSeedIPs count = %d, want 258", len(got))
	}
	if got[0] != "192.168.2.20" || got[1] != "192.168.2.1" || got[2] != "192.168.2.2" || got[3] != "192.168.2.3" {
		t.Fatalf("unexpected prefix order: %v", got[:4])
	}
	if got[len(got)-1] != "192.168.3.254" {
		t.Fatalf("last ip = %q, want 192.168.3.254", got[len(got)-1])
	}
	seen := map[string]bool{}
	for _, ip := range got {
		if seen[ip] {
			t.Fatalf("duplicate ip %q", ip)
		}
		seen[ip] = true
		if net.ParseIP(ip) == nil || net.ParseIP(ip).To4() == nil || net.ParseIP(ip).String() != ip {
			t.Fatalf("result %q is not a plain IPv4 literal", ip)
		}
	}

	var many []string
	for i := 0; i < 33; i++ {
		start := i * 4
		many = append(many, net.IPv4(10, 0, byte(start), 0).String()+"-"+net.IPv4(10, 0, byte(start+3), 255).String())
	}
	if capped := ExpandSeedIPs(many); len(capped) != maxRangeTargetsTotal {
		t.Fatalf("capped count = %d, want %d", len(capped), maxRangeTargetsTotal)
	}
}

func TestExpandSeedRangesDedupAndCap(t *testing.T) {
	seeds := []string{
		"192.168.2.1-3",
		"192.168.2.20:25000",
		"192.168.2.1-3",
		"192.168.3.*",
		"not-a-seed",
	}
	got := expandSeedRanges(seeds, 24256, 0)
	if len(got) != 3+254 {
		t.Fatalf("expanded count = %d, want 257", len(got))
	}
	seen := map[string]bool{}
	for _, a := range got {
		if seen[a] {
			t.Fatalf("duplicate target %q", a)
		}
		seen[a] = true
	}
	if !seen["192.168.2.1:24256"] || !seen["192.168.3.254:24256"] {
		t.Fatalf("missing expected targets: %v", got[:4])
	}
	if seen["192.168.2.20:24256"] || seen["192.168.2.20:25000"] {
		t.Fatalf("single seed must not be expanded by range scanner")
	}
	// Explicit total cap (used to bound pathological configurations).
	capped := expandSeedRanges(seeds, 24256, 2)
	if len(capped) != 2 {
		t.Fatalf("capped count = %d, want 2", len(capped))
	}
}

// TestIPRangeScanDiscoversPeer exercises the real background range scanner:
// A has no single-seed entry at all, only an IP range whose second address
// reaches B's listener. B must appear online and accept messages without PEX
// or LAN discovery.
func TestIPRangeScanDiscoversPeer(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	// Start A without seeds, then add the range through UpdateSettings to
	// exercise the wake-up path as well as the scanner itself.
	a := newTestNode(t, "Alice", portA, nil, true)
	// Use an explicit port on the range so A and B may run on different ports
	// on the same loopback machine. 127.0.0.2 reaches B because B listens on
	// 0.0.0.0; .1 is the real target here and .3 does not exist.
	entry := "127.0.0.1-127.0.0.3:" + itoa(portB)
	if got := NormalizeSeedEntry(entry, portA); got == "" {
		t.Fatalf("NormalizeSeedEntry(%q) rejected a valid range", entry)
	}
	if err := a.svc.UpdateSettings("Alice", true, a.svc.Self().DownloadDir, []string{entry}); err != nil {
		t.Fatalf("UpdateSettings range: %v", err)
	}
	waitOnline(t, a, b)

	sent, err := a.svc.SendText(b.svc.id.NodeID, "来自网段扫描的问候")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives text discovered through IP range", func() bool {
		m := b.msg(sent.ID)
		return m != nil && m.Text == "来自网段扫描的问候" && m.Direction == model.DirectionIn
	})
	if cfg := a.svc.Self(); len(cfg.Seeds) != 1 || cfg.Seeds[0] != entry {
		t.Fatalf("range entry not preserved in config: %v", cfg.Seeds)
	}
}
