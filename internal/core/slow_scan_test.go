package core

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSlowTargetsForSubnetExcludesGivenIPs(t *testing.T) {
	base := uint32(10)<<24 | uint32(2)<<16 | uint32(108)<<8
	ex := []uint32{base | 1, base | 254, base | 77, base | 200}
	got := slowTargetsForSubnet(base, ex)
	wantLen := 254 - 4 // 250 IPs left
	if len(got) != wantLen {
		t.Fatalf("slow target count = %d, want %d", len(got), wantLen)
	}
	exMap := map[uint32]bool{}
	for _, ip := range ex {
		exMap[ip] = true
	}
	seen := map[uint32]bool{}
	for _, ip := range got {
		h := ip & 0xff
		if h < 1 || h > 254 || ip&0xffffff00 != base {
			t.Fatalf("invalid slow target %v", uint32IPv4(ip))
		}
		if exMap[ip] {
			t.Fatalf("excluded IP %s present in slow targets", uint32IPv4(ip))
		}
		if seen[ip] {
			t.Fatalf("duplicate slow target %s", uint32IPv4(ip))
		}
		seen[ip] = true
	}
}

func TestRunSlowSweepHitOnlyExitsHitSubnetAndOthersContinue(t *testing.T) {
	b1 := uint32(10)<<24 | uint32(210)<<16 | uint32(1)<<8
	b2 := uint32(10)<<24 | uint32(210)<<16 | uint32(2)<<8
	b3 := uint32(10)<<24 | uint32(210)<<16 | uint32(3)<<8
	ex1 := []uint32{b1 | 1, b1 | 254, b1 | 50} // gateway + already tried random
	cands := []prePassedSubnet{
		{base: b1, excludeIPs: ex1},
		{base: b2, excludeIPs: []uint32{b2 | 1, b2 | 254}},
		{base: b3, excludeIPs: []uint32{b3 | 1}},
	}

	var mu sync.Mutex
	pingCount := map[uint32]int{}
	ping := func(ip uint32, _ uint32) bool {
		base := ip & 0xffffff00
		mu.Lock()
		pingCount[base]++
		mu.Unlock()
		// b1 and b3 become reachable; b2 never answers any host probe.
		return base == b1 || base == b3
	}

	hits := map[uint32]int{}
	completed := runSlowSweep(context.Background(), cands, nil, 24256, nil,
		16, 2000, 10*time.Millisecond,
		func() (subnetProber, func()) { return ping, nil },
		slowSweepHooks{
			onSubnetReachable: func(base uint32) int {
				mu.Lock()
				hits[base]++
				mu.Unlock()
				return 1
			},
		})
	if !completed {
		t.Fatal("expected slow sweep to complete early once all 3 candidate subnets resolved")
	}
	if hits[b1] != 1 || hits[b3] != 1 {
		t.Fatalf("expected b1 and b3 each hit once, got hits=%v", hits)
	}
	if hits[b2] != 0 {
		t.Fatalf("unreachable b2 must not produce a hit: %v", hits)
	}
	// b1 and b3 must NOT be probed to exhaustion (their remaining jobs get skipped),
	// whereas unreachable b2 must be probed across ALL of its remaining candidates.
	mu.Lock()
	c1, c2, c3 := pingCount[b1], pingCount[b2], pingCount[b3]
	mu.Unlock()
	wantB2 := 254 - 2 // b2 had .1 and .254 excluded
	if c2 != wantB2 {
		t.Fatalf("unhit subnet b2 probes = %d, want all remaining %d", c2, wantB2)
	}
	if c1 >= wantB2/2 || c3 >= wantB2/2 {
		t.Fatalf("hit subnets kept probing after hit: b1=%d b3=%d (b2=%d)", c1, c3, c2)
	}
}

func TestRunSlowSweepSkipsAddedAndYieldsOnDeadline(t *testing.T) {
	b1 := uint32(10)<<24 | uint32(211)<<16 | uint32(1)<<8 // already in seeds
	b2 := uint32(10)<<24 | uint32(211)<<16 | uint32(2)<<8 // unreachable, keeps probing
	cands := []prePassedSubnet{{base: b1}, {base: b2}}

	var b1Probes atomic.Int32
	ping := func(ip uint32, _ uint32) bool {
		if ip&0xffffff00 == b1 {
			b1Probes.Add(1)
		}
		return false
	}
	// Deadline after 150ms (simulates next concentrated round starting before slow sweep finishes).
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	completed := runSlowSweep(ctx, cands,
		[]string{"10.211.1.1-10.211.1.255"}, // b1 already added in seeds
		24256, nil, 8, 200, 20*time.Millisecond,
		func() (subnetProber, func()) { return ping, nil },
		slowSweepHooks{})
	if completed {
		t.Fatal("deadline-yield run must report completed=false (yield to next concentrated scan)")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("slow sweep took too long to yield after deadline: %v", elapsed)
	}
	if b1Probes.Load() != 0 {
		t.Fatalf("already-added subnet b1 was slow-probed %d times (must be 0)", b1Probes.Load())
	}
}

func TestRunSlowSweepRateLimitEnforced(t *testing.T) {
	b := uint32(10)<<24 | uint32(212)<<16 | uint32(1)<<8
	var probes atomic.Int32
	ping := func(uint32, _ uint32) bool {
		probes.Add(1)
		return false // instant fake reply
	}
	// Without rate limiting, instant replies would run tens of thousands of probes.
	// With maxPPS=50 for 400ms, total probes (including burst) must stay well bounded.
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	runSlowSweep(ctx, []prePassedSubnet{{base: b}}, nil, 24256, nil,
		4, 50, 50*time.Millisecond,
		func() (subnetProber, func()) { return ping, nil },
		slowSweepHooks{})
	n := probes.Load()
	if n > 45 {
		t.Fatalf("rate limiter maxPPS=50 failed: %d probes in 400ms", n)
	}
	if n < 5 {
		t.Fatalf("rate limiter starved probes: only %d probes in 400ms", n)
	}
}

func TestEstimateSlowSweepFinishBoundedByNextRound(t *testing.T) {
	now := time.Date(2026, 12, 23, 16, 0, 0, 0, time.Local)
	nextStart := now.Add(20 * time.Minute)
	rem := EstimateSlowSweepFinish(200, 50, now.Add(-10*time.Second), nextStart, now)
	if rem <= 0 || rem > nextStart.Sub(now) {
		t.Fatalf("estimate %v outside (0, nextRound=%v]", rem, nextStart.Sub(now))
	}
	// Idle / completed / past-deadline returns 0.
	if EstimateSlowSweepFinish(0, 0, now, nextStart, now) != 0 {
		t.Fatal("zero remaining subnets must give 0 estimate")
	}
}
