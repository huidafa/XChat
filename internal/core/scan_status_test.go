package core

import (
	"testing"
	"time"
)

func TestEstimateIntranetFinishAndNextWindow(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.Local)

	// Not running -> no estimate; not enabled -> no window.
	st := ScanStatus{IntranetEnabled: true, IntranetTotal: 100, IntranetDone: 50}
	if _, _, ok := st.EstimateIntranetFinish(now); ok {
		t.Fatal("estimate should be unavailable when not running")
	}

	// Real-world small sample (done=2 in 2.2s on 69,887 subnets): must NOT
	// extrapolate to hours/days; stays bounded by physical min rate (~96/s).
	st = ScanStatus{
		IntranetEnabled:   true,
		IntranetRunning:   true,
		IntranetRound:     1,
		IntranetTotal:     69887,
		IntranetDone:      2,
		IntranetStartedAt: now.Add(-2200 * time.Millisecond),
	}
	_, remain, ok := st.EstimateIntranetFinish(now)
	if !ok || remain > 15*time.Minute || remain < 60*time.Second {
		t.Fatalf("small-sample estimate must stay within [1m, 15m], got %v", remain)
	}

	// Observed rate 500/s is below the physical minRate floor (768/s at 1536
	// pre-scan workers), so estimate clamps to minRate: 19887/768 = 25.9s -> 30s.
	st.IntranetTotal = 69887
	st.IntranetDone = 50000
	st.IntranetStartedAt = now.Add(-100 * time.Second)
	_, remain, ok = st.EstimateIntranetFinish(now)
	if !ok || remain != 30*time.Second {
		t.Fatalf("floor-clamped estimate = %v, want 30s (rounded up to 5s)", remain)
	}

	// Next window = estimated finish + 30min, with [-2min, +3min] tolerance.
	_, remain, _ = st.EstimateIntranetFinish(now)
	ws, we, ok := st.NextIntranetWindow(now)
	wantNext := now.Add(remain + 30*time.Minute)
	if !ok || !ws.Equal(wantNext.Add(-2*time.Minute)) || !we.Equal(wantNext.Add(3*time.Minute)) {
		t.Fatalf("running next window = (%v, %v), want around %v", ws, we, wantNext)
	}

	// Resting: exact next start yields a 1-minute window [next, next+1m).
	nextStart := now.Add(18 * time.Minute)
	st.IntranetRunning = false
	st.IntranetNextStartAt = nextStart
	ws, we, ok = st.NextIntranetWindow(now)
	if !ok || !ws.Equal(nextStart) || !we.Equal(nextStart.Add(time.Minute)) {
		t.Fatalf("resting next window = (%v, %v), want (%v, %v)", ws, we, nextStart, nextStart.Add(time.Minute))
	}

	// Disabled: no window.
	st.IntranetEnabled = false
	if _, _, ok := st.NextIntranetWindow(now); ok {
		t.Fatal("disabled scan must not report a next window")
	}
}

func TestServiceScanStatusSnapshotTracking(t *testing.T) {
	svc, err := NewService(Options{DataDir: t.TempDir(), QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	// disableDiscovery=true disables intranet auto scan by default -> IntranetEnabled=false.
	if st := svc.ScanStatus(); st.IntranetEnabled {
		t.Fatal("ScanStatus.IntranetEnabled should be false with -no-discovery")
	}

	svc.beginIntranetRound(1, 1000)
	svc.incrIntranetDone()
	svc.incrIntranetDone()
	svc.addIntranetAdded(3)
	svc.incrIntranetGatewayPassed()
	st := svc.ScanStatus()
	if !st.IntranetRunning || st.IntranetRound != 1 || st.IntranetTotal != 1000 || st.IntranetDone != 2 || st.IntranetAdded != 3 || st.IntranetGatewayPassed != 1 {
		t.Fatalf("unexpected intranet running snapshot: %+v", st)
	}
	next := time.Now().Add(30 * time.Minute)
	svc.endIntranetRound(next)
	if st := svc.ScanStatus(); st.IntranetRunning || !st.IntranetNextStartAt.Equal(next) {
		t.Fatalf("unexpected intranet resting snapshot: %+v", st)
	}

	svc.beginFriendBatch(1200, 500, 200)
	for i := 0; i < 5; i++ {
		svc.incrFriendDone()
	}
	st = svc.ScanStatus()
	if !st.FriendScanning || st.FriendTargetTotal != 1200 || st.FriendBatchTotal != 500 || st.FriendBatchDone != 5 {
		t.Fatalf("unexpected friend batch snapshot: %+v", st)
	}
	svc.endFriendBatch()
	if st := svc.ScanStatus(); st.FriendScanning || st.FriendLastSweepEnd.IsZero() {
		t.Fatalf("friend batch did not end cleanly: %+v", st)
	}
}
