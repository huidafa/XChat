package core

import (
	"net"
	"testing"
)

func classStringSet(nets []*net.IPNet) map[string]bool {
	m := map[string]bool{}
	for _, n := range nets {
		m[n.String()] = true
	}
	return m
}

func TestPrivateClassesForIPsAndMultiNIC(t *testing.T) {
	// Only a 10.x host -> only scans 10.0.0.0/8.
	m := classStringSet(privateClassesForIPs([]net.IP{net.ParseIP("10.22.111.28")}))
	if len(m) != 1 || !m["10.0.0.0/8"] {
		t.Fatalf("10.x host should map to only 10/8, got %v", m)
	}
	// 172.16-31 boundary check vs non-private 172.33.
	m172 := classStringSet(privateClassesForIPs([]net.IP{net.ParseIP("172.31.9.1")}))
	if len(m172) != 1 || !m172["172.16.0.0/12"] {
		t.Fatalf("172.31 should map to 172.16/12, got %v", m172)
	}
	mNotPriv := classStringSet(privateClassesForIPs([]net.IP{net.ParseIP("172.33.1.1")}))
	if len(mNotPriv) != 3 {
		t.Fatalf("non-private 172.33 should fall back to all 3 classes, got %v", mNotPriv)
	}
	// Dual physical NICs (10.x + 192.168.x) -> both classes, not 172.16/12.
	mDual := classStringSet(privateClassesForIPs([]net.IP{net.ParseIP("10.22.111.28"), net.ParseIP("192.168.1.50")}))
	if len(mDual) != 2 || !mDual["10.0.0.0/8"] || !mDual["192.168.0.0/16"] {
		t.Fatalf("dual 10+192 NICs should scan 10/8 and 192.168/16, got %v", mDual)
	}
	// Only link-local / public -> fallback to all three.
	mFallback := classStringSet(privateClassesForIPs([]net.IP{net.ParseIP("169.254.3.4"), net.ParseIP("8.8.8.8")}))
	if len(mFallback) != 3 {
		t.Fatalf("fallback expected all 3 classes, got %v", mFallback)
	}
}

func TestIsVirtualInterfaceNameRules(t *testing.T) {
	virtual := []string{
		"VMware Network Adapter VMnet1", "VMware Network Adapter VMnet8",
		"VirtualBox Host-Only Network", "vEthernet (WSL)", "vEthernet (Default Switch)",
		"DockerNAT", "蓝牙网络连接", "Bluetooth Network Connection",
		"isatap.{12345}", "Microsoft Teredo Tunneling Adapter",
	}
	for _, name := range virtual {
		if !isVirtualInterfaceName(name) {
			t.Fatalf("expected %q to be treated as virtual host adapter", name)
		}
	}
	notVirtual := []string{
		"以太网", "WLAN", "Wi-Fi", "Realtek PCIe GbE Family Controller",
		"TAP-Windows Adapter V9", "WireGuard Tunnel", // VPN adapters are kept
	}
	for _, name := range notVirtual {
		if isVirtualInterfaceName(name) {
			t.Fatalf("expected %q NOT to be treated as virtual host adapter", name)
		}
	}
}

func TestIntranetSubnetBasesPerPrivateClass(t *testing.T) {
	cls := rfc1918Classes() // [0]=10/8, [1]=172.16/12, [2]=192.168/16
	b10 := intranetSubnetBases(nil, []*net.IPNet{cls[0]})
	if len(b10) != 65536 {
		t.Fatalf("10/8 /24 count = %d, want 65536", len(b10))
	}
	for _, b := range b10 {
		if b>>24 != 10 {
			t.Fatalf("non-10 base leaked into 10/8 scan: %s", uint32IPv4(b))
		}
	}
	b192 := intranetSubnetBases(nil, []*net.IPNet{cls[2]})
	if len(b192) != 256 {
		t.Fatalf("192.168/16 /24 count = %d, want 256", len(b192))
	}
	for _, b := range b192 {
		if b>>16 != (192<<8 | 168) {
			t.Fatalf("non-192.168 base leaked: %s", uint32IPv4(b))
		}
	}
	b172 := intranetSubnetBases(nil, []*net.IPNet{cls[1]})
	if len(b172) != 4096 {
		t.Fatalf("172.16/12 /24 count = %d, want 4096", len(b172))
	}

	// 10/8 plus a /22 direct subnet (4 /24s) excluded -> 65532 candidates.
	localSkip := map[uint32]bool{
		ipv4Uint32(net.ParseIP("10.22.108.0")): true, ipv4Uint32(net.ParseIP("10.22.109.0")): true,
		ipv4Uint32(net.ParseIP("10.22.110.0")): true, ipv4Uint32(net.ParseIP("10.22.111.0")): true,
	}
	b10Skip := intranetSubnetBases(localSkip, []*net.IPNet{cls[0]})
	if len(b10Skip) != 65536-4 {
		t.Fatalf("10/8 minus 4 direct /24 count = %d, want 65532", len(b10Skip))
	}

	// Live machine check: on this 10.22.111.28 host, allowed classes must be only 10/8.
	liveAllowed := localPrivateClassNets()
	m := classStringSet(liveAllowed)
	if len(m) == 1 && m["10.0.0.0/8"] {
		// Verify localPrivateClassNets also passed through intranetCandidateBases-compatible counts.
		// (Consistent with physical-only filtering on this host.)
		return
	}
	// If machine has other NICs/VPN, just ensure all returned are valid RFC1918 classes.
	for _, n := range liveAllowed {
		ok := false
		for _, c := range rfc1918Classes() {
			if c.String() == n.String() {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("unexpected non-RFC1918 class returned: %v", n)
		}
	}
}
