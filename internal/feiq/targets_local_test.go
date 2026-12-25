package feiq

import (
	"net"
	"testing"
)

func TestSubnetHostIPsCoversLocalAttachedSegment(t *testing.T) {
	// Example: a host in 10.22.111.28/22; 10.22.111.26 is the
	// online FeiQ peer on the same directly attached segment and must be
	// included even though 「好友与网段」 skips the local broadcast domain.
	_, net22, err := net.ParseCIDR("10.22.108.0/22")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	hosts := subnetHostIPs(net.ParseIP("10.22.111.28"), net22.Mask, maxLocalSubnetHosts)
	if len(hosts) != 1021 {
		t.Fatalf("local /22 host count = %d, want 1021 (1022 minus self)", len(hosts))
	}
	set := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		set[h] = true
	}
	if !set["10.22.111.26"] {
		t.Fatal("10.22.111.26 missing from local /22 host list")
	}
	for _, excluded := range []string{"10.22.108.0", "10.22.111.255", "10.22.111.28"} {
		if set[excluded] {
			t.Fatalf("excluded address %s present in host list", excluded)
		}
	}
	if hosts[0] != "10.22.108.1" || hosts[len(hosts)-1] != "10.22.111.254" {
		t.Fatalf("host range = %s..%s, want 10.22.108.1..10.22.111.254", hosts[0], hosts[len(hosts)-1])
	}

	// /24: ordinary subnet minus network, last address and self.
	_, net24, _ := net.ParseCIDR("192.168.1.0/24")
	h24 := subnetHostIPs(net.ParseIP("192.168.1.10"), net24.Mask, maxLocalSubnetHosts)
	if len(h24) != 253 {
		t.Fatalf("/24 host count = %d, want 253", len(h24))
	}
	in24 := false
	for _, h := range h24 {
		if h == "192.168.1.26" {
			in24 = true
		}
		if h == "192.168.1.10" || h == "192.168.1.0" || h == "192.168.1.255" {
			t.Fatalf("/24 list contains excluded %s", h)
		}
	}
	if !in24 {
		t.Fatal("/24 list misses 192.168.1.26")
	}

	// Oversized subnets are narrowed to the /24 around the local address so a
	// /16 interface never queues tens of thousands of probes per sweep.
	_, net16, _ := net.ParseCIDR("10.1.0.0/16")
	h16 := subnetHostIPs(net.ParseIP("10.1.5.5"), net16.Mask, maxLocalSubnetHosts)
	if len(h16) != 253 || h16[0] != "10.1.5.1" || h16[len(h16)-1] != "10.1.5.254" {
		t.Fatalf("narrowed /16 list = %d hosts (%v..%v), want 253 in 10.1.5.1..254", len(h16), h16[0], h16[len(h16)-1])
	}

	// /31, /32 and malformed masks are rejected.
	_, net31, _ := net.ParseCIDR("10.0.0.0/31")
	if got := subnetHostIPs(net.ParseIP("10.0.0.1"), net31.Mask, maxLocalSubnetHosts); len(got) != 0 {
		t.Fatalf("/31 produced %d hosts", len(got))
	}
	if got := subnetHostIPs(net.ParseIP("10.0.0.1"), nil, maxLocalSubnetHosts); len(got) != 0 {
		t.Fatalf("nil mask produced %d hosts", len(got))
	}
	if got := subnetHostIPs(net.ParseIP("fe80::1"), net24.Mask, maxLocalSubnetHosts); len(got) != 0 {
		t.Fatalf("IPv6 input produced %d hosts", len(got))
	}
}

func TestLocalSubnetFilters(t *testing.T) {
	for _, tc := range []struct {
		iface string
		skip  bool
	}{
		{"以太网", false},
		{"WLAN", false},
		{"VMware Network Adapter VMnet8", true},
		{"vEthernet (WSL)", true},
		{"DockerNAT", true},
		{"VirtualBox Host-Only Network", true},
		{"Hyper-V Virtual Ethernet Adapter", true},
		{"Bluetooth Device (PAN)", true},
		{"蓝牙网络连接", true},
		{"Tailscale", true},
		{"", false},
	} {
		if got := skipLocalSubnetIface(tc.iface); got != tc.skip {
			t.Errorf("skipLocalSubnetIface(%q) = %v, want %v", tc.iface, got, tc.skip)
		}
	}
	for _, ip := range []string{"10.22.111.26", "172.16.0.1", "172.31.255.1", "192.168.0.1"} {
		if !isPrivateIPv4(net.ParseIP(ip)) {
			t.Errorf("isPrivateIPv4(%s) = false, want true", ip)
		}
	}
	for _, ip := range []string{"127.0.0.1", "169.254.1.1", "8.8.8.8", "172.15.0.1", "172.32.0.1", "192.169.0.1", "fe80::1"} {
		if isPrivateIPv4(net.ParseIP(ip)) {
			t.Errorf("isPrivateIPv4(%s) = true, want false", ip)
		}
	}
}

// TestLocalSubnetIPsSanity checks the interface enumeration helper returns
// only private IPv4 literals without touching the network.
func TestLocalSubnetIPsSanity(t *testing.T) {
	ips := LocalSubnetIPs()
	has262 := false
	for _, ip := range ips {
		parsed := net.ParseIP(ip)
		if parsed == nil || parsed.To4() == nil || parsed.String() != ip {
			t.Fatalf("LocalSubnetIPs returned non-canonical IPv4 %q", ip)
		}
		if !isPrivateIPv4(parsed) {
			t.Fatalf("LocalSubnetIPs returned non-private address %q", ip)
		}
		if ip == "10.22.111.26" {
			has262 = true
		}
	}
	t.Logf("local subnet hosts=%d contains 10.22.111.26=%v", len(ips), has262)
}
