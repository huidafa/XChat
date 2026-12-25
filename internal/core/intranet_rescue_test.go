package core

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func saveRescueKnobs(t *testing.T) {
	t.Helper()
	oldTick, oldPre, oldReal, oldFallback, oldStall, oldBudget :=
		scanRescueTick, preScanRescueAfter, realScanRescueAfter, realScanRescueFallbackAfter, scanStallAbort, scanWaitAllBudget
	t.Cleanup(func() {
		scanRescueTick, preScanRescueAfter, realScanRescueAfter, realScanRescueFallbackAfter, scanStallAbort, scanWaitAllBudget =
			oldTick, oldPre, oldReal, oldFallback, oldStall, oldBudget
	})
	scanRescueTick = 20 * time.Millisecond
	preScanRescueAfter = 120 * time.Millisecond
	realScanRescueAfter = 120 * time.Millisecond
	realScanRescueFallbackAfter = 200 * time.Millisecond
	scanStallAbort = 2 * time.Second
	scanWaitAllBudget = 150 * time.Millisecond
}

// A worker stuck forever inside a kernel ICMP call must not freeze the round:
// its candidate is force-settled after the rescue window, onPreDone still fires
// exactly once per candidate, and healthy candidates still get found.
func TestStuckWorkerRescueCompletesScanAndProgress(t *testing.T) {
	saveRescueKnobs(t)

	baseA := ipv4Uint32([]byte{10, 99, 1, 0})
	baseB := ipv4Uint32([]byte{10, 99, 2, 0})
	baseC := ipv4Uint32([]byte{10, 99, 3, 0})
	stuckIP := ipv4Uint32([]byte{10, 99, 1, 1}) // baseA's .1 gateway hangs forever

	release := make(chan struct{})
	defer close(release)

	newProber := func() (subnetProber, func()) {
		return func(ip uint32, timeoutMS uint32) bool {
			if ip == stuckIP {
				<-release // simulate IcmpSendEcho stuck in kernel
				return false
			}
			if ip&0xffffff00 == baseB {
				return true // whole subnet reachable
			}
			return false
		}, nil
	}
	var preDone atomic.Int32
	var onBatchCalls atomic.Int32
	start := time.Now()
	added, prePassed := scanSubnetBases(context.Background(), []uint32{baseA, baseB, baseC}, 4, 2, 50, 64, newProber, subnetSweepHooks{
		onBatch: func(batch []uint32) int {
			onBatchCalls.Add(1)
			return len(batch)
		},
		onPreDone: func() { preDone.Add(1) },
	})
	elapsed := time.Since(start)
	if elapsed > 5*time.Second {
		t.Fatalf("scan with a stuck worker took %v, want bounded completion", elapsed)
	}
	if got := preDone.Load(); got != 3 {
		t.Fatalf("onPreDone count = %d, want 3 (stuck candidate must be force-settled once)", got)
	}
	if added != 1 || onBatchCalls.Load() != 1 {
		t.Fatalf("added = %d onBatchCalls = %d, want 1 and 1", added, onBatchCalls.Load())
	}
	if len(prePassed) != 1 || prePassed[0].base != baseB {
		t.Fatalf("prePassed = %+v, want only reachable base %s", prePassed, uint32IPv4(baseB))
	}
}

// If every worker is stuck (kernel ICMP subsystem stalled), the stall-abort
// guard still terminates the round quickly instead of parking progress at 99%.
func TestAllWorkersStuckStallAbortCompletes(t *testing.T) {
	saveRescueKnobs(t)
	scanStallAbort = 150 * time.Millisecond
	preScanRescueAfter = 10 * time.Second
	realScanRescueAfter = 10 * time.Second
	realScanRescueFallbackAfter = 10 * time.Second

	bases := []uint32{
		ipv4Uint32([]byte{10, 98, 1, 0}),
		ipv4Uint32([]byte{10, 98, 2, 0}),
		ipv4Uint32([]byte{10, 98, 3, 0}),
	}
	release := make(chan struct{})
	defer close(release)
	newProber := func() (subnetProber, func()) {
		return func(ip uint32, timeoutMS uint32) bool {
			<-release // every worker hangs
			return false
		}, nil
	}
	var preDone atomic.Int32
	start := time.Now()
	added, prePassed := scanSubnetBases(context.Background(), bases, 2, 1, 50, 64, newProber, subnetSweepHooks{
		onBatch:   func(batch []uint32) int { return len(batch) },
		onPreDone: func() { preDone.Add(1) },
	})
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("all-stuck scan took %v, want stall-abort termination", elapsed)
	}
	if added != 0 || len(prePassed) != 0 {
		t.Fatalf("all-stuck scan produced unexpected results: added=%d prePassed=%d", added, len(prePassed))
	}
	if got := preDone.Load(); got != int32(len(bases)) {
		t.Fatalf("onPreDone count = %d, want %d after stall rescue", got, len(bases))
	}
}
