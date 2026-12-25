package core

import (
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qingchat/internal/model"
	"qingchat/internal/store"
)

// Intranet two-stage subnet discovery:
//
//  1. Pre-scan (gateway liveness): every candidate RFC1918 /24 (excluding the
//     machine's current /24s, /24s already in seeds and manually removed ones)
//     is tested concurrently on its gateway candidates .1 and .254. If NEITHER
//     answers ping, the subnet is skipped immediately and never host-scanned.
//  2. Real scan (host sampling): only subnets whose gateway pre-scan passed
//     immediately get 8 distinct random IPs from 1..254 probed concurrently.
//     If at least one answers, the /24 is persisted right away as
//     X.Y.Z.1-X.Y.Z.255 into config.seeds (not waiting for the sweep to finish)
//     and priority friend probes + range scanning start immediately.
//
// Both stages run concurrently in their own multi-threaded worker pools
// (streaming pipeline: pre-scan feeds real-scan continuously).
const (
	intranetScanInitialDelay = 5 * time.Second
	intranetScanInterval     = 30 * time.Minute

	// Pre-scan probes only 2 gateway IPs per /24 concurrently; real scan probes
	// 8 random host IPs per gateway-passing subnet concurrently.
	//
	// High concurrency is required for speed: every unreachable probe costs
	// ~0.5s inside Windows ICMP, so 1,536 workers yield ~3,000 probes/s (~45s
	// per full sweep) while 192 workers take ~5.7 minutes. Each probe uses the
	// async IcmpSendEcho2 with a bounded ~1.45s wait (see intranet_ping_windows.go)
	// so a stalled kernel request can never freeze a worker.
	intranetPreScanWorkers  = 1536
	intranetRealScanWorkers = 512
	intranetPingTimeoutMS   = 250

	// maxAutoAddedSubnets caps how many NEW /24 ranges a single sweep may add.
	maxAutoAddedSubnets = 64

	subnetSampleCount    = 8
	subnetSampleMinHost  = 1   // user spec: random 8 IPs between 1 and 254
	subnetSampleHostPool = 254 // 254 - 1 + 1 = 254
	gatewayProbeCount    = 2

	intranetScanEnv = "QINGCHAT_INTRANET_SCAN" // "1"/"true" force on, "0"/"false" off
)

// gatewaySampleHosts are the two gateway addresses probed in pre-scan.
var gatewaySampleHosts = [gatewayProbeCount]uint32{1, 254}

// subnetProber reports whether a single IPv4 address answers ping.
type subnetProber func(ip uint32, timeoutMS uint32) bool

// intranetAutoScanEnabled decides whether the background periodic sweep runs.
func intranetAutoScanEnabled(disableDiscovery bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(intranetScanEnv))) {
	case "0", "false":
		return false
	}
	if disableDiscovery {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(intranetScanEnv))) {
	case "1", "true":
		return true
	}
	if flag.Lookup("test.v") != nil || strings.HasSuffix(strings.ToLower(os.Args[0]), ".test.exe") {
		return false
	}
	for _, key := range []string{"QINGCHAT_UI_SCRIPT", "QINGCHAT_UI_SCRIPT_FILE", "QINGCHAT_SNAPSHOT", "QINGCHAT_TEST_INSTANCE_SCOPE"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return false
		}
	}
	if strings.TrimSpace(os.Getenv("QINGCHAT_TEST_MULTI")) == "1" {
		return false
	}
	return true
}

func ipv4Uint32(ip net.IP) uint32 {
	v4 := ip.To4()
	if v4 == nil {
		return 0
	}
	return binary.BigEndian.Uint32(v4)
}

func uint32IPv4(v uint32) net.IP {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, v)
	return net.IP(out)
}

// directSlash24Bases returns every /24 network base covered by an interface's
// real direct subnet (ip + mask as configured in Windows). For a /22 interface
// (10.22.111.28/22) this yields .108, .109, .110 and .111; for a /24 only its own
// /24; for a /25 the single /24 containing that direct subnet.
func directSlash24Bases(ip net.IP, mask net.IPMask) map[uint32]bool {
	out := make(map[uint32]bool)
	v4 := ip.To4()
	if v4 == nil {
		return out
	}
	ones, bits := mask.Size()
	if bits != 32 || ones < 0 || ones > 32 {
		return out
	}
	base24 := ipv4Uint32(v4) & 0xffffff00
	if ones >= 24 {
		out[base24] = true
		return out
	}
	mask32 := binary.BigEndian.Uint32(net.CIDRMask(ones, 32))
	netBase := ipv4Uint32(v4) & mask32
	count := uint64(1) << uint(24-ones)
	if count > 65536 {
		count = 65536
	}
	for i := uint64(0); i < count; i++ {
		out[netBase+uint32(i)*256] = true
	}
	return out
}

// localSubnet24Prefixes returns the set of /24 bases belonging to the local
// machine's direct broadcast domains, computed from each active interface's
// REAL subnet mask (not hardcoded /24). E.g. a /22 Ethernet interface causes
// its entire 4-CIDR range to be skipped by /24 scanning (covered by UDP bcast).
func localSubnet24Prefixes() map[uint32]bool {
	skip := make(map[uint32]bool)
	ifs, err := net.Interfaces()
	if err != nil {
		return skip
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsMulticast() || v4.IsUnspecified() {
				continue
			}
			for base := range directSlash24Bases(v4, ipNet.Mask) {
				skip[base] = true
			}
		}
	}
	return skip
}

// rfc1918Classes returns the three RFC 1918 private network classes:
// 10.0.0.0/8, 172.16.0.0/12 and 192.168.0.0/16.
func rfc1918Classes() []*net.IPNet {
	out := make([]*net.IPNet, 0, 3)
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		_, n, _ := net.ParseCIDR(cidr)
		out = append(out, n)
	}
	return out
}

// privateClassOfIP maps an IPv4 address to its RFC 1918 class (10/8, 172.16/12
// or 192.168/16), or nil if it is not in any of the three private ranges.
func privateClassOfIP(ip net.IP) *net.IPNet {
	v4 := ip.To4()
	if v4 == nil {
		return nil
	}
	switch {
	case v4[0] == 10:
		return rfc1918Classes()[0]
	case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
		return rfc1918Classes()[1]
	case v4[0] == 192 && v4[1] == 168:
		return rfc1918Classes()[2]
	}
	return nil
}

// privateClassesForIPs returns the unique RFC 1918 classes owning the given IPs.
// Empty result (no private IP present) falls back to all three classes.
func privateClassesForIPs(ips []net.IP) []*net.IPNet {
	all := rfc1918Classes()
	found := make([]bool, len(all))
	for _, ip := range ips {
		cls := privateClassOfIP(ip)
		if cls == nil {
			continue
		}
		for i, n := range all {
			if n.String() == cls.String() {
				found[i] = true
			}
		}
	}
	out := make([]*net.IPNet, 0, len(all))
	for i, ok := range found {
		if ok {
			out = append(out, all[i])
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// isVirtualInterfaceName identifies host-local virtual machine / hypervisor
// adapters (VMware, VirtualBox, Hyper-V/WSL vEthernet, Docker, Bluetooth, etc.)
// so their local-only subnets do not widen the private-class scan scope.
// VPN adapters are intentionally NOT excluded (a VPN puts you on a remote LAN).
func isVirtualInterfaceName(name string) bool {
	s := strings.ToLower(name)
	keywords := []string{
		"vmware", "vmnet", "virtualbox", "host-only", "vethernet",
		"hyper-v", "wsl", "docker", "bluetooth", "蓝牙",
		"loopback", "isatap", "teredo", "6to4",
	}
	for _, kw := range keywords {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// localPrivateClassNets computes which RFC 1918 private classes THIS machine
// belongs to (10/8, 172.16/12, 192.168/16) based on physical/VPN active IPv4
// interfaces: e.g. a 10.22.x.x host only scans 10/8; a 192.168.x.x host only scans
// 192.168/16; dual-homed hosts scan each class they belong to.
func localPrivateClassNets() []*net.IPNet {
	var ips []net.IP
	ifs, err := net.Interfaces()
	if err != nil {
		return rfc1918Classes()
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualInterfaceName(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsMulticast() || v4.IsUnspecified() {
				continue
			}
			ips = append(ips, v4)
		}
	}
	return privateClassesForIPs(ips)
}

// baseInAnyNet reports whether a /24 base falls inside any allowed IPNet.
func baseInAnyNet(base uint32, nets []*net.IPNet) bool {
	if len(nets) == 0 {
		return true
	}
	ip := uint32IPv4(base)
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// intranetSubnetBases builds RFC1918 /24 base addresses within the allowed
// private classes (nil/empty allowedNets = all three), excluding the local
// machine's direct subnets, ordered local-neighbourhood first.
func intranetSubnetBases(localPrefixes map[uint32]bool, allowedNets []*net.IPNet) []uint32 {
	out := make([]uint32, 0, 69888)
	add := func(base uint32) {
		if localPrefixes[base&0xffffff00] || !baseInAnyNet(base, allowedNets) {
			return
		}
		out = append(out, base&0xffffff00)
	}
	for b := 0; b <= 255; b++ {
		add(uint32(192)<<24 | uint32(168)<<16 | uint32(b)<<8)
	}
	for b2 := 16; b2 <= 31; b2++ {
		for b3 := 0; b3 <= 255; b3++ {
			add(uint32(172)<<24 | uint32(b2)<<16 | uint32(b3)<<8)
		}
	}
	for b2 := 0; b2 <= 255; b2++ {
		for b3 := 0; b3 <= 255; b3++ {
			add(uint32(10)<<24 | uint32(b2)<<16 | uint32(b3)<<8)
		}
	}

	tier := func(base uint32) int {
		a, b := base>>24&0xff, base>>16&0xff
		for p := range localPrefixes {
			if p>>24 == a && p>>16&0xff == b && a != 192 {
				return 0
			}
		}
		if a == 192 || a == 172 {
			return 1
		}
		return 2
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := tier(out[i]), tier(out[j])
		if ti != tj {
			return ti < tj
		}
		return out[i] < out[j]
	})
	return out
}

// subnet24RangeSeed formats a reachable /24 as an explicit inclusive range
// (e.g. 10.22.108.1-10.22.108.255) on the default connection port.
func subnet24RangeSeed(base uint32) string {
	b := uint32IPv4(base)
	return fmt.Sprintf("%d.%d.%d.1-%d.%d.%d.255", b[0], b[1], b[2], b[0], b[1], b[2])
}

// coveredRangeSubnets24 returns the set of /24 prefixes already covered by one
// or more range entries in seeds. Single-IP seeds do NOT suppress a whole /24.
func coveredRangeSubnets24(seeds []string, port int) map[uint32]bool {
	covered := make(map[uint32]bool)
	for _, raw := range seeds {
		spec, ok := parseRangeSeed(raw, port)
		if !ok {
			continue
		}
		for _, target := range spec.targets {
			host, _, err := net.SplitHostPort(target)
			if err != nil {
				continue
			}
			if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
				covered[ipv4Uint32(ip)&0xffffff00] = true
			}
		}
	}
	return covered
}

// randomSubnetSampleIPs picks subnetSampleCount (8) distinct random host IPs
// in [base.1, base.254] (host octets 1..254).
func randomSubnetSampleIPs(base uint32) []uint32 {
	out := make([]uint32, 0, subnetSampleCount)
	for len(out) < subnetSampleCount {
		host := uint32(subnetSampleMinHost + rand.IntN(subnetSampleHostPool))
		dup := false
		for _, prev := range out {
			if prev&0xff == host {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, base|host)
		}
	}
	return out
}

// Rescue / stall-abort knobs (vars so tests can shrink them). A Windows
// IcmpSendEcho call can occasionally stall inside the kernel for a long time;
// these bounds ensure a stuck candidate can never freeze the round or leave the
// UI progress parked at 99%.
var (
	scanRescueTick              = 500 * time.Millisecond
	preScanRescueAfter          = 15 * time.Second
	realScanRescueAfter         = 15 * time.Second
	realScanRescueFallbackAfter = 20 * time.Second
	scanStallAbort              = 90 * time.Second
	scanWaitAllBudget           = 2500 * time.Millisecond
)

// twoStageSlot tracks one candidate /24 across pre-scan and real-scan.
type twoStageSlot struct {
	base uint32

	preFails atomic.Int32
	// preState: 0 = pending, 1 = failed (skipped), 2 = passed (enter real scan).
	// A single atomic state avoids any window where a passed slot could be
	// mistaken for a failed one by the rescue ticker.
	preState atomic.Int32
	// preQueuedAt / realQueuedAt record when probe tasks were enqueued so the
	// rescue ticker can force-settle a candidate whose worker got stuck in a
	// long kernel ICMP call.
	preQueuedAt  atomic.Int64
	realQueuedAt atomic.Int64

	realFails   atomic.Int32
	realSettled atomic.Bool
	// realHit records that this subnet was confirmed reachable by real scan.
	// It is checked at round finish so a hit racing with round teardown can
	// never be dropped or delayed to the slow sweep.
	realHit atomic.Bool

	// mu protects the IP history slices below, recorded for the gap-fill
	// slow sweep: tried = real-scan IPs actually pinged; repliedGWs = gateway
	// IPs that answered ping during pre-scan (all of them, even if 2 replied).
	mu         sync.Mutex
	tried      []uint32
	repliedGWs []uint32
}

const (
	preStatePending int32 = 0
	preStateFailed  int32 = 1
	preStatePassed  int32 = 2
)

// prePassedSubnet is a subnet that passed this round's gateway pre-scan plus
// the IP addresses the slow sweep must exclude (already pinged this round).
type prePassedSubnet struct {
	base       uint32
	excludeIPs []uint32
}

// collectPrePassed builds the slow-sweep input from slots after waitAll. A
// straggler worker may still exist after a bounded-wait timeout, so slot.mu
// guards the IP history slices.
func collectPrePassed(slots []twoStageSlot) []prePassedSubnet {
	var out []prePassedSubnet
	for i := range slots {
		if slots[i].preState.Load() != preStatePassed {
			continue
		}
		slots[i].mu.Lock()
		ex := make(map[uint32]bool)
		for _, ip := range slots[i].tried {
			ex[ip] = true
		}
		for _, ip := range slots[i].repliedGWs {
			ex[ip] = true
		}
		slots[i].mu.Unlock()
		exList := make([]uint32, 0, len(ex))
		for ip := range ex {
			exList = append(exList, ip)
		}
		out = append(out, prePassedSubnet{base: slots[i].base, excludeIPs: exList})
	}
	return out
}

// rescueRemaining force-settles every still-pending candidate as not reachable.
// Used by the long-none-progress guard so the round terminates cleanly.
func rescueRemaining(slots []twoStageSlot, hooks subnetSweepHooks) {
	for i := range slots {
		sl := &slots[i]
		if sl.preState.CompareAndSwap(preStatePending, preStateFailed) && hooks.onPreDone != nil {
			hooks.onPreDone()
		}
		if sl.preState.Load() == preStatePassed {
			sl.realSettled.CompareAndSwap(false, true)
		}
	}
}

type ipProbeTask struct {
	slot *twoStageSlot
	ip   uint32
}

type subnetSweepHooks struct {
	// onBatch persists newly confirmed subnets immediately; returns added count.
	onBatch func([]uint32) int
	// onPreDone fires once per candidate subnet when gateway pre-scan resolves.
	onPreDone func()
	// onGatewayPassed fires when a subnet passes gateway pre-scan (enters real scan).
	onGatewayPassed func()
}

// scanSubnetBases runs the two-stage parallel streaming sweep:
//   - preWorkers consume .1/.254 gateway probes across preJobs;
//   - gateway-passing subnets immediately enqueue 8 random 1..254 host probes
//     into realJobs consumed concurrently by realWorkers;
//   - pre-scan skips subnets where neither .1 nor .254 answers;
//   - real-scan emits to foundCh the moment ONE sample answers (8 failures drop
//     the subnet without emitting), so results are added immediately, never
//     waiting for all subnets to finish.
func scanSubnetBases(
	ctx context.Context,
	bases []uint32,
	preWorkers, realWorkers int,
	timeoutMS uint32,
	maxAdded int,
	newProber func() (subnetProber, func()),
	hooks subnetSweepHooks,
) (int, []prePassedSubnet) {
	if len(bases) == 0 || preWorkers <= 0 || realWorkers <= 0 || newProber == nil || hooks.onBatch == nil {
		return 0, nil
	}
	if maxAdded <= 0 {
		maxAdded = maxAutoAddedSubnets
	}
	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	slots := make([]twoStageSlot, len(bases))
	for i, base := range bases {
		slots[i].base = base & 0xffffff00
	}

	preJobs := make(chan ipProbeTask, 512)
	realJobs := make(chan ipProbeTask, 2048)
	foundCh := make(chan uint32, 256)

	// Stage 2: real-scan worker pool (runs concurrently with pre-scan).
	var wgReal sync.WaitGroup
	for i := 0; i < realWorkers; i++ {
		wgReal.Add(1)
		go func() {
			defer wgReal.Done()
			ping, closer := newProber()
			if closer != nil {
				defer closer()
			}
			for task := range realJobs {
				if scanCtx.Err() != nil {
					return
				}
				slot := task.slot
				if slot.realSettled.Load() {
					continue
				}
				// Record every IP actually probed so slow sweep excludes them.
				slot.mu.Lock()
				slot.tried = append(slot.tried, task.ip)
				slot.mu.Unlock()
				ok := ping(task.ip, timeoutMS)
				if scanCtx.Err() != nil {
					return
				}
				if ok {
					if slot.realSettled.CompareAndSwap(false, true) {
						slot.realHit.Store(true)
						select {
						case foundCh <- slot.base:
						case <-scanCtx.Done():
							return
						}
					}
					continue
				}
				if slot.realFails.Add(1) >= subnetSampleCount {
					slot.realSettled.CompareAndSwap(false, true)
				}
			}
		}()
	}

	// Stage 1: pre-scan worker pool (gateway .1 / .254 probes).
	var wgPre sync.WaitGroup
	for i := 0; i < preWorkers; i++ {
		wgPre.Add(1)
		go func() {
			defer wgPre.Done()
			ping, closer := newProber()
			if closer != nil {
				defer closer()
			}
			for task := range preJobs {
				if scanCtx.Err() != nil {
					return
				}
				slot := task.slot
				if slot.preState.Load() != preStatePending {
					continue
				}
				ok := ping(task.ip, timeoutMS)
				if scanCtx.Err() != nil {
					return
				}
				if ok {
					// Record ALL answering gateways before competing on preState,
					// so if both .1 and .254 answer both are excluded in slow sweep.
					slot.mu.Lock()
					slot.repliedGWs = append(slot.repliedGWs, task.ip)
					slot.mu.Unlock()
					if slot.preState.CompareAndSwap(preStatePending, preStatePassed) {
						if hooks.onPreDone != nil {
							hooks.onPreDone()
						}
						if hooks.onGatewayPassed != nil {
							hooks.onGatewayPassed()
						}
						// Immediately feed 8 random host probes to real-scan pool.
						slot.realQueuedAt.Store(time.Now().UnixNano())
						for _, rip := range randomSubnetSampleIPs(slot.base) {
							select {
							case realJobs <- ipProbeTask{slot: slot, ip: rip}:
							case <-scanCtx.Done():
								return
							}
						}
					}
					continue
				}
				// Neither .1 nor .254 answers -> preFails reaches 2 and subnet is skipped.
				if slot.preFails.Add(1) >= gatewayProbeCount {
					if slot.preState.CompareAndSwap(preStatePending, preStateFailed) {
						if hooks.onPreDone != nil {
							hooks.onPreDone()
						}
					}
				}
			}
		}()
	}

	// Pre-scan feeder.
	feederDone := make(chan struct{})
	go func() {
		defer close(feederDone)
		defer close(preJobs)
		for i := range slots {
			slot := &slots[i]
			slot.preQueuedAt.CompareAndSwap(0, time.Now().UnixNano())
			for _, h := range gatewaySampleHosts {
				if scanCtx.Err() != nil {
					return
				}
				if slot.preState.Load() != preStatePending {
					break
				}
				select {
				case preJobs <- ipProbeTask{slot: slot, ip: slot.base | h}:
				case <-scanCtx.Done():
					return
				}
			}
		}
	}()

	// Stage handoff chain: pre-workers done -> close(realJobs) -> real-workers done -> close(foundCh).
	preWorkersDone := make(chan struct{})
	go func() {
		wgPre.Wait()
		close(realJobs)
		close(preWorkersDone)
	}()
	realWorkersDone := make(chan struct{})
	go func() {
		wgReal.Wait()
		close(foundCh)
		close(realWorkersDone)
	}()
	waitAll := func() {
		cancel()
		// Bounded total wait: ICMP probes normally return within ~0.5s after
		// cancellation, so this finishes fast. Never let a straggler worker
		// blocked in a kernel call hold scanSubnetBases -> Service.wg forever.
		deadline := time.Now().Add(scanWaitAllBudget)
		for _, ch := range []<-chan struct{}{feederDone, preWorkersDone, realWorkersDone} {
			remain := time.Until(deadline)
			if remain <= 0 {
				break
			}
			select {
			case <-ch:
			case <-time.After(remain):
			}
		}
	}

	totalAdded := 0
	seen := make(map[uint32]bool)
	recordHit := func(base uint32) bool {
		if seen[base] {
			return false
		}
		seen[base] = true
		if totalAdded >= maxAdded {
			return false
		}
		// Immediate persistence per confirmed subnet: do NOT wait for the
		// rest of the sweep to complete.
		totalAdded += hooks.onBatch([]uint32{base})
		return true
	}
	finish := func() (int, []prePassedSubnet) {
		waitAll()
		// A ticker-driven / rescue / cap finish can race with workers that
		// already confirmed reachable subnets. Drain every buffered hit and
		// every slot whose realHit flag was set before cancelling, so those
		// confirmed subnets are persisted right now instead of being lost and
		// re-discovered later by the slow sweep.
		for totalAdded < maxAdded {
			select {
			case base, ok := <-foundCh:
				if !ok {
					for i := range slots {
						if totalAdded >= maxAdded {
							break
						}
						if slots[i].realHit.Load() {
							recordHit(slots[i].base)
						}
					}
					return totalAdded, collectPrePassed(slots)
				}
				recordHit(base)
			default:
				for i := range slots {
					if totalAdded >= maxAdded {
						break
					}
					if slots[i].realHit.Load() {
						recordHit(slots[i].base)
					}
				}
				return totalAdded, collectPrePassed(slots)
			}
		}
		for i := range slots {
			if slots[i].realHit.Load() {
				recordHit(slots[i].base)
			}
		}
		return totalAdded, collectPrePassed(slots)
	}
	ticker := time.NewTicker(scanRescueTick)
	defer ticker.Stop()
	lastProgressAt := time.Now()
	lastPreSettled := 0
	preScanRescue := int64(preScanRescueAfter)
	realScanRescue := int64(realScanRescueAfter)
	realScanFallback := int64(realScanRescueFallbackAfter)
	for {
		if totalAdded >= maxAdded {
			return finish()
		}
		select {
		case base, ok := <-foundCh:
			if !ok {
				return finish()
			}
			if recordHit(base) {
				lastProgressAt = time.Now()
			}
		case <-ticker.C:
			nowNano := time.Now().UnixNano()
			settled := 0
			allDone := true
			for i := range slots {
				sl := &slots[i]
				st := sl.preState.Load()
				if st != preStatePending {
					settled++
					if st == preStatePassed && !sl.realSettled.Load() {
						// Pre-scan passed, but real-scan never settled: rescue
						// only when its real tasks were queued long ago (or the
						// enqueue step itself appears stuck).
						if rq := sl.realQueuedAt.Load(); rq != 0 {
							if nowNano-rq > realScanRescue {
								sl.realSettled.CompareAndSwap(false, true)
							}
						} else if pq := sl.preQueuedAt.Load(); pq != 0 && nowNano-pq > realScanFallback {
							sl.realSettled.CompareAndSwap(false, true)
						}
					}
					if st == preStatePassed && !sl.realSettled.Load() {
						allDone = false
					}
					continue
				}
				allDone = false
				// A worker stuck in a long kernel ICMP call leaves its candidate
				// pending forever; force-settle it as unreachable once the
				// queued task is far past any normal probe+queue latency.
				if pq := sl.preQueuedAt.Load(); pq != 0 && nowNano-pq > preScanRescue {
					if sl.preState.CompareAndSwap(preStatePending, preStateFailed) {
						settled++
						if hooks.onPreDone != nil {
							hooks.onPreDone()
						}
					}
				}
			}
			if allDone {
				return finish()
			}
			if settled != lastPreSettled {
				lastPreSettled = settled
				lastProgressAt = time.Now()
			} else if time.Since(lastProgressAt) > scanStallAbort {
				// Last-resort guard: no candidate settled for a long time (the
				// kernel ICMP path stalled or every worker is stuck). Abort this
				// round cleanly instead of leaving progress parked at 99%;
				// unprobed candidates stay in the next scheduled round.
				rescueRemaining(slots, hooks)
				return finish()
			}
		case <-ctx.Done():
			waitAll()
			// Context cancelled (shutdown / superseded): do not read slots that
			// any straggler worker might still touch; caller skips slow sweep.
			return totalAdded, nil
		}
	}
}

// recordRemovedRangeSubnets compares seeds before and after a user-initiated
// Settings save. Any /24 prefix that used to be covered by a range entry and is
// no longer covered afterwards is remembered as manually removed for the rest
// of this process lifetime (never re-added by periodic auto-discovery).
func (s *Service) recordRemovedRangeSubnets(oldSeeds, newSeeds []string) {
	oldCov := coveredRangeSubnets24(oldSeeds, s.quicPort)
	if len(oldCov) == 0 {
		return
	}
	newCov := coveredRangeSubnets24(newSeeds, s.quicPort)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.autoRemovedSubnets == nil {
		s.autoRemovedSubnets = make(map[uint32]bool)
	}
	for base := range oldCov {
		if !newCov[base] {
			s.autoRemovedSubnets[base] = true
		}
	}
}

func (s *Service) autoRemovedSubnetSnapshot() map[uint32]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[uint32]bool, len(s.autoRemovedSubnets))
	for base := range s.autoRemovedSubnets {
		out[base] = true
	}
	return out
}

// intranetCandidateBases returns the /24 subnets a new periodic sweep should
// probe: excludes local current /24s, /24s already in seeds (never re-probed or
// removed), and /24s manually removed by the user during this run.
func (s *Service) intranetCandidateBases() []uint32 {
	local := localSubnet24Prefixes()
	allowed := localPrivateClassNets()
	covered := coveredRangeSubnets24(s.store.Config().Seeds, s.quicPort)
	removed := s.autoRemovedSubnetSnapshot()
	all := intranetSubnetBases(local, allowed)
	out := make([]uint32, 0, len(all))
	for _, base := range all {
		if covered[base] || removed[base] {
			continue
		}
		out = append(out, base)
	}
	return out
}

// addAutoDiscoveredSubnets atomically appends confirmed subnets immediately,
// then enqueues priority friend probes for those new subnets right away so
// friends appear online without waiting for the whole sweep.
func (s *Service) addAutoDiscoveredSubnets(bases []uint32) int {
	if len(bases) == 0 {
		return 0
	}
	removed := s.autoRemovedSubnetSnapshot()
	current := s.store.Config().Seeds
	covered := coveredRangeSubnets24(current, s.quicPort)
	needWrite := false
	for _, rawBase := range bases {
		base := rawBase & 0xffffff00
		if !covered[base] && !removed[base] {
			needWrite = true
			break
		}
	}
	if !needWrite {
		return 0
	}

	added := 0
	var addedNames []string
	var addedBases []uint32
	if _, err := s.store.UpdateConfig(func(c *model.Config) error {
		coveredInFn := coveredRangeSubnets24(c.Seeds, s.quicPort)
		for _, rawBase := range bases {
			if len(c.Seeds) >= store.MaxSeedEntries {
				break
			}
			base := rawBase & 0xffffff00
			if coveredInFn[base] || removed[base] {
				continue
			}
			seed := subnet24RangeSeed(base)
			c.Seeds = append(c.Seeds, seed)
			coveredInFn[base] = true
			added++
			addedNames = append(addedNames, seed)
			addedBases = append(addedBases, base)
		}
		return nil
	}); err != nil {
		s.log.Warn("persist auto-discovered subnets failed", "err", err)
		return 0
	}
	if added > 0 {
		s.log.Info("intranet scan added reachable subnets immediately", "count", added, "seeds", strings.Join(addedNames, ","))
		// 1) Queue immediate priority friend probes for just these new subnets.
		s.enqueuePriorityFriendProbes(addedBases)
		// 2) Also wake the regular background range scanner.
		s.wakeRangeScanner()
		s.emit(Event{Type: EventPeers})
	}
	return added
}

// intranetAutoScanLoop runs a sweep shortly after start and then periodically
// every intranetScanInterval AFTER the previous sweep finishes.
func (s *Service) intranetAutoScanLoop() {
	defer s.wg.Done()
	if !intranetAutoScanEnabled(s.disableDiscovery) {
		return
	}
	s.setIntranetNextStartAt(time.Now().Add(intranetScanInitialDelay))
	timer := time.NewTimer(intranetScanInitialDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-s.ctx.Done():
		return
	}

	round := 0
	for {
		bases := s.intranetCandidateBases()
		round++
		s.beginIntranetRound(round, len(bases))
		s.log.Info("intranet two-stage sweep starting", "round", round, "candidates", len(bases))
		sweepStart := time.Now()
		added, prePassed := scanSubnetBases(s.ctx, bases,
			intranetPreScanWorkers, intranetRealScanWorkers, intranetPingTimeoutMS,
			maxAutoAddedSubnets,
			func() (subnetProber, func()) {
				p, err := newICMPPinger()
				if err != nil {
					s.log.Warn("create ICMP handle failed", "err", err)
					return func(uint32, uint32) bool { return false }, nil
				}
				return p.ping, p.close
			},
			subnetSweepHooks{
				onBatch: func(batch []uint32) int {
					n := s.addAutoDiscoveredSubnets(batch)
					s.addIntranetAdded(n)
					return n
				},
				onPreDone: func() {
					s.incrIntranetDone()
				},
				onGatewayPassed: s.incrIntranetGatewayPassed,
			},
		)
		nextStart := time.Now().Add(intranetScanInterval)
		s.endIntranetRound(nextStart)
		s.log.Info("intranet two-stage sweep finished", "round", round, "added", added, "elapsed", time.Since(sweepStart).Round(time.Millisecond).String())
		if s.ctx.Err() != nil {
			return
		}

		// ---- Slow-sweep gap-filling window (before next concentrated round) ----
		// Reuses prePassed from this concentrated round, skips already-added
		// subnets, probes IPs not tested this round, capped at 24 workers/40pps.
		slowCtx, slowCancel := context.WithDeadline(s.ctx, nextStart)
		s.beginSlowSweep()
		slowStart := time.Now()
		slowCompleted := runSlowSweep(slowCtx, prePassed, s.store.Config().Seeds, s.quicPort,
			s.autoRemovedSubnetSnapshot(), slowSweepWorkers, slowSweepMaxPPS, slowSweepCheckPeriod,
			func() (subnetProber, func()) {
				p, err := newICMPPinger()
				if err != nil {
					s.log.Warn("create slow-sweep ICMP handle failed", "err", err)
					return func(uint32, uint32) bool { return false }, nil
				}
				return p.ping, p.close
			},
			slowSweepHooks{
				onSubnetReachable: func(base uint32) int {
					n := s.addAutoDiscoveredSubnets([]uint32{base})
					if n > 0 {
						s.addSlowAdded(n)
					}
					return n
				},
				getSeeds:   func() []string { return s.store.Config().Seeds },
				onProgress: s.updateSlowProgress,
			},
		)
		slowCancel()
		s.endSlowSweep(slowCompleted)
		s.log.Info("intranet slow sweep ended", "round", round, "completed_early", slowCompleted, "elapsed", time.Since(slowStart).Round(time.Millisecond).String())
		if s.ctx.Err() != nil {
			return
		}

		intervalTimer := time.NewTimer(time.Until(nextStart))
		select {
		case <-intervalTimer.C:
		case <-s.ctx.Done():
			intervalTimer.Stop()
			return
		}
	}
}
