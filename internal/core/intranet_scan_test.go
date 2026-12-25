package core

import (
	"context"
	"encoding/binary"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestIntranetSubnetBasesCountSkipLocalAndPriorityOrder(t *testing.T) {
	all := intranetSubnetBases(nil, nil)
	if len(all) != 256+4096+65536 {
		t.Fatalf("RFC1918 /24 count = %d, want 69888", len(all))
	}
	seen := make(map[uint32]bool, len(all))
	for _, b := range all {
		if b&0xff != 0 {
			t.Fatalf("base %#x is not a /24 network base", b)
		}
		if seen[b] {
			t.Fatalf("duplicate base %#x", b)
		}
		seen[b] = true
	}
	// Must never include public ranges.
	if seen[uint32(8)<<24] || seen[uint32(223)<<24] {
		t.Fatal("public IPv4 range leaked into RFC1918 candidates")
	}

	// Local 10.22.105.20/24: its own /24 is skipped, and 10.22.* neighbours go first.
	local := map[uint32]bool{uint32(10)<<24 | uint32(22)<<16 | uint32(105)<<8: true}
	bases := intranetSubnetBases(local, nil)
	if len(bases) != len(all)-1 {
		t.Fatalf("with one local /24 excluded count = %d, want %d", len(bases), len(all)-1)
	}
	selfBase := uint32(10)<<24 | uint32(22)<<16 | uint32(105)<<8
	wantFirst := 255 // 10.22.* has 256 /24s minus the local 10.22.105.0/24
	if len(bases) < wantFirst {
		t.Fatal("too few candidates")
	}
	for i := 0; i < wantFirst; i++ {
		if bases[i]>>16 != (uint32(10)<<8|uint32(22)) || bases[i] == selfBase {
			t.Fatalf("candidate[%d] = %s, want non-local 10.22.*.0/24 first", i, uint32IPv4(bases[i]))
		}
	}
	for _, b := range bases {
		if b == selfBase {
			t.Fatal("local current /24 was not skipped")
		}
	}
}

func TestSubnet24RangeSeedFormatAndCoverage(t *testing.T) {
	base := uint32(10)<<24 | uint32(22)<<16 | uint32(108)<<8
	seed := subnet24RangeSeed(base)
	if seed != "10.22.108.1-10.22.108.255" {
		t.Fatalf("subnet24RangeSeed = %q, want 10.22.108.1-10.22.108.255", seed)
	}
	targets := ExpandSeedEntry(seed, 24256)
	if len(targets) != 255 || targets[0] != "10.22.108.1:24256" || targets[len(targets)-1] != "10.22.108.255:24256" {
		t.Fatalf("unexpected expanded targets count=%d first=%v last=%v", len(targets), targets[0], targets[len(targets)-1])
	}

	covered := coveredRangeSubnets24([]string{"10.22.108.0/24", "10.22.109.50"}, 24256)
	if !covered[base] {
		t.Fatal("existing CIDR seed did not cover its /24")
	}
	if covered[uint32(10)<<24|uint32(22)<<16|uint32(109)<<8] {
		t.Fatal("a single-IP seed must not be treated as covering the whole /24")
	}
}

func TestDirectSlash24BasesByRealInterfaceMask(t *testing.T) {
	cases := []struct {
		ip   string
		cidr string
		want []string
	}{
		{"10.22.111.28", "10.22.111.28/22", []string{"10.22.108.0", "10.22.109.0", "10.22.110.0", "10.22.111.0"}},
		{"192.168.1.50", "192.168.1.50/24", []string{"192.168.1.0"}},
		{"10.0.0.130", "10.0.0.130/25", []string{"10.0.0.0"}}, // /25 direct subnet lives inside 10.0.0.0/24
		{"172.16.5.6", "172.16.5.6/23", []string{"172.16.4.0", "172.16.5.0"}},
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		_, ipNet, err := net.ParseCIDR(tc.cidr)
		if err != nil {
			t.Fatal(err)
		}
		got := directSlash24Bases(ip, ipNet.Mask)
		if len(got) != len(tc.want) {
			t.Fatalf("directSlash24Bases(%s) count = %d, want %d (%v)", tc.cidr, len(got), len(tc.want), got)
		}
		for _, w := range tc.want {
			if !got[ipv4Uint32(net.ParseIP(w))] {
				t.Fatalf("directSlash24Bases(%s) missing expected /24 base %s: %v", tc.cidr, w, got)
			}
		}
	}
	// /16 must yield all 256 /24 blocks, none outside.
	_, ipNet16, _ := net.ParseCIDR("10.20.5.9/16")
	got16 := directSlash24Bases(net.ParseIP("10.20.5.9"), ipNet16.Mask)
	if len(got16) != 256 || got16[ipv4Uint32(net.ParseIP("10.20.0.0"))] == false || got16[ipv4Uint32(net.ParseIP("10.20.255.0"))] == false {
		t.Fatalf("/16 should expand to 256 /24s in 10.20.*, got %d", len(got16))
	}
	if got16[ipv4Uint32(net.ParseIP("10.21.0.0"))] {
		t.Fatal("/16 expanded outside its network")
	}

	// Real system integration: every active interface's direct subnet /24 blocks
	// must all appear in localSubnet24Prefixes.
	sysSkip := localSubnet24Prefixes()
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP.To4() == nil || ipNet.IP.IsLinkLocalUnicast() || ipNet.IP.IsLoopback() {
				continue
			}
			want := directSlash24Bases(ipNet.IP, ipNet.Mask)
			for b := range want {
				if !sysSkip[b] {
					t.Fatalf("localSubnet24Prefixes missing direct /24 base %s for interface mask %v", uint32IPv4(b), ipNet)
				}
			}
		}
	}
}

func TestRandomSubnetSampleIPsIn1To254AndDistinct(t *testing.T) {
	base := uint32(10)<<24 | uint32(22)<<16 | uint32(108)<<8
	for trial := 0; trial < 200; trial++ {
		samples := randomSubnetSampleIPs(base)
		if len(samples) != 8 {
			t.Fatalf("sample count = %d, want 8", len(samples))
		}
		seen := make(map[uint32]bool)
		for _, ip := range samples {
			host := ip & 0xff
			if ip&0xffffff00 != base || host < 1 || host > 254 {
				t.Fatalf("sample %s outside allowed range .1-.254", uint32IPv4(ip))
			}
			if seen[ip] {
				t.Fatalf("duplicate sample %s", uint32IPv4(ip))
			}
			seen[ip] = true
		}
	}
}

func TestTwoStagePreScanFiltersAndStreamsImmediateAdd(t *testing.T) {
	for round := 0; round < 5; round++ {
		var bases []uint32
		wantBases := map[uint32]bool{}
		for b3 := uint32(1); b3 <= 12; b3++ {
			base := uint32(10)<<24 | uint32(200)<<16 | b3<<8
			bases = append(bases, base)
			if b3%2 == 1 { // odd subnets: gateway reachable -> host scan reachable
				wantBases[base] = true
			}
		}

		var mu sync.Mutex
		probesPerBase := map[uint32]int{}
		ping77Calls := 0
		ping := func(ip uint32, _ uint32) bool {
			base := ip & 0xffffff00
			host := ip & 0xff
			b3 := (ip >> 8) & 0xff
			mu.Lock()
			probesPerBase[base]++
			mu.Unlock()
			if b3%2 == 1 {
				// Slow down all subnets except the first (b3=1) so subnet 1's
				// add deterministically happens before pre-scan finishes all.
				if b3 != 1 {
					time.Sleep(20 * time.Millisecond)
				}
				return true // odd subnets: both gateway and host probes answer
			}
			// Even subnets: gateways .1/.254 do NOT answer; only host .77 answers.
			if host == 77 {
				mu.Lock()
				ping77Calls++
				mu.Unlock()
				return true
			}
			return false
		}

		var muRes sync.Mutex
		found := map[uint32]bool{}
		preDoneCount := 0
		preDoneAtFirstAdd := -1
		got, prePassed := scanSubnetBases(context.Background(), bases, 32, 32, 50, 64,
			func() (subnetProber, func()) { return ping, nil },
			subnetSweepHooks{
				onBatch: func(batch []uint32) int {
					muRes.Lock()
					defer muRes.Unlock()
					if preDoneAtFirstAdd < 0 {
						preDoneAtFirstAdd = preDoneCount
					}
					for _, b := range batch {
						found[b] = true
					}
					return len(batch)
				},
				onPreDone: func() {
					muRes.Lock()
					preDoneCount++
					muRes.Unlock()
				},
			})

		if got != len(wantBases) || len(found) != len(wantBases) {
			t.Fatalf("round %d: added %d found %d, want %d", round, got, len(found), len(wantBases))
		}
		for b := range wantBases {
			if !found[b] {
				t.Fatalf("round %d: missing reachable subnet %s", round, uint32IPv4(b))
			}
		}
		if preDoneCount != len(bases) {
			t.Fatalf("round %d: onPreDone = %d, want exactly %d", round, preDoneCount, len(bases))
		}
		if ping77Calls != 0 {
			t.Fatalf("round %d: gateway-unreachable subnets were host-scanned (.77 probed %d times)", round, ping77Calls)
		}
		mu.Lock()
		for b3 := uint32(2); b3 <= 12; b3 += 2 {
			base := uint32(10)<<24 | uint32(200)<<16 | b3<<8
			if n := probesPerBase[base]; n > 2 {
				t.Fatalf("round %d: skipped subnet %s received %d probes, want <=2 gateway probes", round, uint32IPv4(base), n)
			}
		}
		mu.Unlock()
		if preDoneAtFirstAdd < 0 || preDoneAtFirstAdd >= len(bases) {
			t.Fatalf("round %d: onBatch ran at preDone=%d (must stream before sweep completes)", round, preDoneAtFirstAdd)
		}
		// Verify slow-sweep input: all gateway-passing subnets collected and
		// exclusion lists cover pinged gateways (.1/.254).
		if len(prePassed) != len(wantBases) {
			t.Fatalf("round %d: prePassed count = %d, want %d", round, len(prePassed), len(wantBases))
		}
		for _, p := range prePassed {
			ex := map[uint32]bool{}
			for _, ip := range p.excludeIPs {
				ex[ip] = true
			}
			if len(ex) == 0 || (!ex[p.base|1] && !ex[p.base|254]) {
				t.Fatalf("round %d: prePassed %s excludeIPs missing replied gateway IPs: %v", round, uint32IPv4(p.base), p.excludeIPs)
			}
		}
	}
}

func TestICMPReplyStatusCheckAndLoopbackPing(t *testing.T) {
	buf := make([]byte, 64)
	binary.LittleEndian.PutUint32(buf[4:8], 0)
	if !icmpReplySucceeded(1, buf, 0) {
		t.Fatal("Status=0 with replyCount=1 should succeed")
	}
	// Router answered with ICMP Destination Host Unreachable (11003): count is
	// still 1, but the subnet is NOT reachable.
	binary.LittleEndian.PutUint32(buf[4:8], 11003)
	if icmpReplySucceeded(1, buf, 0) {
		t.Fatal("Status=IP_DEST_HOST_UNREACHABLE must not count as reachable")
	}
	if icmpReplySucceeded(0, buf, 0) {
		t.Fatal("replyCount=0 must be unreachable")
	}
	// Address cross-check: a reply for another target must not count even when
	// Status is IP_SUCCESS.
	binary.LittleEndian.PutUint32(buf[4:8], 0)
	binary.BigEndian.PutUint32(buf[0:4], 0x0A166C01) // 10.22.108.1
	if !icmpReplySucceeded(1, buf, 0x0A166C01) {
		t.Fatal("matching reply Address should succeed")
	}
	if icmpReplySucceeded(1, buf, 0x0A166C02) {
		t.Fatal("reply Address mismatch must not count as reachable")
	}

	p, err := newICMPPinger()
	if err != nil {
		t.Fatalf("IcmpCreateFile: %v", err)
	}
	defer p.close()
	loopback := ipv4Uint32(net.ParseIP("127.0.0.1"))
	if !p.ping(loopback, 1000) {
		t.Fatal("ping 127.0.0.1 should succeed without admin rights")
	}
}

func TestAddAutoDiscoveredSubnetsPersistsAndWakesScanner(t *testing.T) {
	svc, err := NewService(Options{DataDir: t.TempDir(), QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Stop()

	b1 := uint32(10)<<24 | uint32(22)<<16 | uint32(108)<<8
	b2 := uint32(10)<<24 | uint32(22)<<16 | uint32(109)<<8
	b3 := uint32(10)<<24 | uint32(22)<<16 | uint32(110)<<8

	// Seed b3 manually as a range; auto-discovery must not duplicate it.
	if _, err := svc.Store().UpdateConfig(func(c *model.Config) error {
		c.Seeds = []string{"10.22.110.5-10.22.110.20"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	added := svc.addAutoDiscoveredSubnets([]uint32{b1, b2, b1, b3})
	if added != 2 {
		t.Fatalf("addAutoDiscoveredSubnets added = %d, want 2 (b1, b2 only)", added)
	}
	if n := len(svc.rangeWake); n != 1 {
		t.Fatalf("rangeWake signals = %d, want 1 (friend scanner woken)", n)
	}
	// Second call with only already-covered bases must be a no-op.
	if again := svc.addAutoDiscoveredSubnets([]uint32{b1, b3}); again != 0 {
		t.Fatalf("duplicate auto add = %d, want 0", again)
	}

	cfg := svc.Store().Config()
	found := map[string]bool{}
	for _, s := range cfg.Seeds {
		found[s] = true
	}
	if !found["10.22.108.1-10.22.108.255"] || !found["10.22.109.1-10.22.109.255"] || !found["10.22.110.5-10.22.110.20"] {
		t.Fatalf("persisted seeds = %v", cfg.Seeds)
	}
	if len(cfg.Seeds) != 3 {
		t.Fatalf("seeds length = %d, want 3 (no duplicates): %v", len(cfg.Seeds), cfg.Seeds)
	}
}

func TestScanSubnetBasesEndToEndWithFakePingAndCap(t *testing.T) {
	svc, err := NewService(Options{DataDir: t.TempDir(), QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Stop()

	var bases []uint32
	// 10 subnets; fake ping answers on 10.99.1.50 and 10.99.5.200 only.
	for i := uint32(1); i <= 10; i++ {
		bases = append(bases, uint32(10)<<24|uint32(99)<<16|i<<8)
	}
	var pingCalls atomic.Int64
	newProber := func() (subnetProber, func()) {
		return func(ip uint32, _ uint32) bool {
			pingCalls.Add(1)
			b3 := (ip >> 8) & 0xff
			return b3 == 1 || b3 == 5 // subnets 10.99.1.0/24 and 10.99.5.0/24 answer any sample
		}, nil
	}
	got, _ := scanSubnetBases(context.Background(), bases, 4, 4, 50, 64, newProber, subnetSweepHooks{onBatch: svc.addAutoDiscoveredSubnets})
	if got != 2 {
		t.Fatalf("scanSubnetBases added = %d, want 2", got)
	}
	seeds := svc.Store().Config().Seeds
	want := map[string]bool{"10.99.1.1-10.99.1.255": false, "10.99.5.1-10.99.5.255": false}
	for _, s := range seeds {
		if _, ok := want[s]; ok {
			want[s] = true
		} else {
			t.Fatalf("unexpected seed persisted: %q (all=%v)", s, seeds)
		}
	}
	for k, ok := range want {
		if !ok {
			t.Fatalf("expected seed %q in config, got %v", k, seeds)
		}
	}
	if pingCalls.Load() == 0 {
		t.Fatal("ping function never called")
	}

	// Cap check: even with all 20 subnets reachable, maxAdded=3 must persist <=3.
	svc2, err := NewService(Options{DataDir: t.TempDir(), QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService 2: %v", err)
	}
	defer svc2.Stop()
	var many []uint32
	for i := uint32(1); i <= 20; i++ {
		many = append(many, uint32(172)<<24|uint32(20)<<16|i<<8)
	}
	addedCap, _ := scanSubnetBases(context.Background(), many, 4, 4, 50, 3,
		func() (subnetProber, func()) {
			return func(uint32, uint32) bool { return true }, nil
		}, subnetSweepHooks{onBatch: svc2.addAutoDiscoveredSubnets})
	if addedCap != 3 || len(svc2.Store().Config().Seeds) != 3 {
		t.Fatalf("cap maxAdded=3 produced added=%d seeds=%d, want 3 and 3", addedCap, len(svc2.Store().Config().Seeds))
	}
}

func TestNextRangeBatchRotationAndEnableGuards(t *testing.T) {
	targets := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	cur := 0
	b1 := nextRangeBatch(targets, 4, &cur)
	if len(b1) != 4 || b1[0] != "a" || b1[3] != "d" {
		t.Fatalf("batch 1 = %v", b1)
	}
	b2 := nextRangeBatch(targets, 4, &cur)
	if b2[0] != "e" || b2[3] != "h" {
		t.Fatalf("batch 2 = %v", b2)
	}
	b3 := nextRangeBatch(targets, 4, &cur)
	if len(b3) != 4 || b3[0] != "i" || b3[1] != "j" || b3[2] != "a" || b3[3] != "b" {
		t.Fatalf("wrap-around batch 3 = %v", b3)
	}
	small := nextRangeBatch([]string{"x"}, 4, &cur)
	if len(small) != 1 || small[0] != "x" || cur != 0 {
		t.Fatalf("small set handling = %v cursor=%d", small, cur)
	}

	t.Setenv(intranetScanEnv, "")
	t.Setenv("QINGCHAT_UI_SCRIPT", "")
	t.Setenv("QINGCHAT_SNAPSHOT", "")
	t.Setenv("QINGCHAT_TEST_MULTI", "")
	t.Setenv("QINGCHAT_TEST_INSTANCE_SCOPE", "")
	if intranetAutoScanEnabled(false) {
		t.Fatal("intranet auto scan must be disabled inside go test by default")
	}
	if intranetAutoScanEnabled(true) {
		t.Fatal("disableDiscovery (-no-discovery) must always disable auto scan")
	}
	t.Setenv(intranetScanEnv, "1")
	if !intranetAutoScanEnabled(false) {
		t.Fatal("QINGCHAT_INTRANET_SCAN=1 should force-enable in non-discovery-disabled mode")
	}
	if intranetAutoScanEnabled(true) {
		t.Fatal("-no-discovery still overrides force flag")
	}
	t.Setenv(intranetScanEnv, "0")
	if intranetAutoScanEnabled(false) {
		t.Fatal("QINGCHAT_INTRANET_SCAN=0 must disable auto scan")
	}
}

func TestPeriodicCandidatesSkipAddedAndManualRemoved(t *testing.T) {
	svc, err := NewService(Options{DataDir: t.TempDir(), QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Stop()

	b50 := uint32(10)<<24 | uint32(9)<<16 | uint32(50)<<8 // 10.9.50.0/24
	b51 := uint32(10)<<24 | uint32(9)<<16 | uint32(51)<<8 // 10.9.51.0/24
	b52 := uint32(10)<<24 | uint32(9)<<16 | uint32(52)<<8 // 10.9.52.0/24

	hasCandidate := func(base uint32) bool {
		for _, c := range svc.intranetCandidateBases() {
			if c == base {
				return true
			}
		}
		return false
	}

	// 1) Auto-add b50: it is written to seeds, never marked manually removed,
	// and future sweeps skip it while it stays in seeds.
	if added := svc.addAutoDiscoveredSubnets([]uint32{b50}); added != 1 {
		t.Fatalf("initial auto add = %d, want 1", added)
	}
	if hasCandidate(b50) {
		t.Fatal("already-added subnet should be skipped by next periodic sweep")
	}
	if !hasCandidate(b51) {
		t.Fatal("unrelated subnet must remain a candidate")
	}

	// 2) User saves Settings deleting b50's range (keeps other settings).
	cfg := svc.Store().Config()
	if err := svc.UpdateSettings(cfg.Name, cfg.AutoAcceptFiles, cfg.DownloadDir, nil); err != nil {
		t.Fatalf("UpdateSettings removing seed: %v", err)
	}
	if hasCandidate(b50) {
		t.Fatal("manually removed subnet must not become a candidate again in this run")
	}
	if added := svc.addAutoDiscoveredSubnets([]uint32{b50, b52}); added != 1 {
		t.Fatalf("addAutoDiscoveredSubnets after manual removal added = %d, want 1 (only b52)", added)
	}
	seeds := svc.Store().Config().Seeds
	for _, s := range seeds {
		if s == "10.9.50.1-10.9.50.255" {
			t.Fatal("manually removed subnet was auto re-added")
		}
	}

	// 3) Shrinking (editing) a range without removing its /24 coverage should
	// NOT mark that /24 as manually removed.
	b53 := uint32(10)<<24 | uint32(9)<<16 | uint32(53)<<8
	cfg = svc.Store().Config()
	if err := svc.UpdateSettings(cfg.Name, cfg.AutoAcceptFiles, cfg.DownloadDir, append(append([]string(nil), cfg.Seeds...), "10.9.53.10-10.9.53.20")); err != nil {
		t.Fatal(err)
	}
	if !svc.autoRemovedSubnetSnapshot()[b53] {
		// b53 was newly added by user in Settings (not in oldSeeds), so nothing removed.
		// Now shrink it via Settings: still covered by a range -> NOT removed.
		cfg = svc.Store().Config()
		var next []string
		for _, s := range cfg.Seeds {
			if s == "10.9.53.10-10.9.53.20" {
				next = append(next, "10.9.53.10-10.9.53.15")
			} else {
				next = append(next, s)
			}
		}
		if err := svc.UpdateSettings(cfg.Name, cfg.AutoAcceptFiles, cfg.DownloadDir, next); err != nil {
			t.Fatal(err)
		}
		if svc.autoRemovedSubnetSnapshot()[b53] {
			t.Fatal("editing a range to a narrower subset must not count as removing the subnet")
		}
	}
	_ = b51
}

// TestScanSubnetBasesNeverDropsTailHitsOnTickerFinish forces the scan ticker
// to fire while burst hits are still queued behind a slow onBatch callback.
// Every confirmed subnet must be persisted before scanSubnetBases returns,
// never silently dropped for the slow sweep to rediscover later.
func TestScanSubnetBasesNeverDropsTailHitsOnTickerFinish(t *testing.T) {
	oldTick := scanRescueTick
	scanRescueTick = time.Millisecond
	defer func() { scanRescueTick = oldTick }()

	for round := 0; round < 3; round++ {
		const n = 40
		bases := make([]uint32, 0, n)
		for i := uint32(1); i <= n; i++ {
			bases = append(bases, uint32(10)<<24|uint32(250)<<16|i<<8)
		}
		var mu sync.Mutex
		var recorded []uint32
		calls := 0
		got, prePassed := scanSubnetBases(context.Background(), bases, 32, 32, 50, 64,
			func() (subnetProber, func()) {
				return func(uint32, uint32) bool { return true }, nil
			},
			subnetSweepHooks{onBatch: func(batch []uint32) int {
				mu.Lock()
				calls++
				recorded = append(recorded, batch...)
				mu.Unlock()
				time.Sleep(5 * time.Millisecond)
				return len(batch)
			}},
		)
		if got != n || calls != n || len(recorded) != n {
			t.Fatalf("round %d: got=%d calls=%d recorded=%d, want %d (tail hits must be persisted before return)", round, got, calls, len(recorded), n)
		}
		if len(prePassed) != n {
			t.Fatalf("round %d: prePassed=%d, want %d", round, len(prePassed), n)
		}
		uniq := make(map[uint32]bool, n)
		for _, b := range recorded {
			if uniq[b] {
				t.Fatalf("round %d: subnet %s persisted twice", round, uint32IPv4(b))
			}
			uniq[b] = true
		}
	}
}
