package core

import "time"

// ScanStatus is an immutable snapshot of the two background scans:
// the intranet /24 ICMP sampling sweep (periodic, 30-minute interval) and the
// normal friend range scanner (QUIC probes over seeds ranges).
type ScanStatus struct {
	IntranetEnabled       bool
	IntranetRunning       bool
	IntranetRound         int
	IntranetTotal         int
	IntranetDone          int
	IntranetAdded         int
	IntranetGatewayPassed int
	IntranetStartedAt     time.Time
	IntranetNextStartAt   time.Time // resting/slow-sweep: exact next concentrated round time

	SlowRunning          bool
	SlowCompleted        bool // finished early and idling until next concentrated round
	SlowStartedAt        time.Time
	SlowRemainingSubnets int
	SlowProbedIPs        int
	SlowAddedSubnets     int

	FriendScanning     bool
	FriendBatchTotal   int
	FriendBatchDone    int
	FriendTargetTotal  int
	FriendLastSweepEnd time.Time
}

// EstimateIntranetFinish returns the estimated finish time and remaining
// duration of the in-progress intranet sampling sweep.
func (st ScanStatus) EstimateIntranetFinish(now time.Time) (finish time.Time, remaining time.Duration, ok bool) {
	if !st.IntranetEnabled || !st.IntranetRunning || st.IntranetTotal <= 0 {
		return time.Time{}, 0, false
	}
	remainingCount := st.IntranetTotal - st.IntranetDone
	if remainingCount < 0 {
		remainingCount = 0
	}
	elapsed := now.Sub(st.IntranetStartedAt)
	if elapsed < time.Millisecond {
		elapsed = time.Millisecond
	}
	// Pre-scan progress tracks gateway pre-scan (each /24 costs 1..2 gateway
	// pings, effective ~0.5s each on unreachable targets). Pre-scan pool is
	// intranetPreScanWorkers, so physical throughput sits around workers/0.5 / 2
	// subnets/s; allow a 0.5x margin below that bound.
	const effectiveProbeSec = 0.5
	maxRate := float64(intranetPreScanWorkers) / effectiveProbeSec
	minRate := maxRate / gatewayProbeCount / 2 // 0.5x margin

	// Blend observed throughput with a prior rate so the first few probes never
	// extrapolate into hours, then clamp to the [minRate, maxRate] envelope.
	const priorRate = 500.0
	const priorElapsedSec = 10.0
	obsElapsedSec := elapsed.Seconds()
	rate := (float64(st.IntranetDone) + priorRate*priorElapsedSec) / (obsElapsedSec + priorElapsedSec)
	if rate < minRate {
		rate = minRate
	}
	if rate > maxRate {
		rate = maxRate
	}
	remainSec := float64(remainingCount) / rate
	remaining = roundDurationUp(time.Duration(remainSec*float64(time.Second)), 5*time.Second)
	return now.Add(remaining), remaining, true
}

// NextIntranetWindow returns the expected time window [start, end) for the next
// intranet sampling sweep to start.
func (st ScanStatus) NextIntranetWindow(now time.Time) (start, end time.Time, ok bool) {
	if !st.IntranetEnabled {
		return time.Time{}, time.Time{}, false
	}
	if !st.IntranetRunning {
		if st.IntranetNextStartAt.IsZero() {
			return time.Time{}, time.Time{}, false
		}
		start = st.IntranetNextStartAt
		return start, start.Add(time.Minute), true
	}
	finish, _, ok := st.EstimateIntranetFinish(now)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	next := finish.Add(intranetScanInterval)
	// Predicted future start: allow a +/- tolerance window around the estimate.
	return next.Add(-2 * time.Minute), next.Add(3 * time.Minute), true
}

func roundDurationUp(d, step time.Duration) time.Duration {
	if step <= 0 {
		return d
	}
	if d <= 0 {
		return 0
	}
	return ((d + step - 1) / step) * step
}

type scanStatusFields struct {
	intranetRunning       bool
	intranetRound         int
	intranetTotal         int
	intranetDone          int
	intranetAdded         int
	intranetGatewayPassed int
	intranetStartedAt     time.Time
	intranetNextStartAt   time.Time

	slowRunning          bool
	slowCompleted        bool
	slowStartedAt        time.Time
	slowRemainingSubnets int
	slowProbedIPs        int
	slowAddedSubnets     int

	friendScanning     bool
	friendBatchTotal   int
	friendBatchDone    int
	friendTargetTotal  int
	friendLastSweepEnd time.Time
}

// ScanStatus returns a thread-safe copy of current scan progress and schedule.
func (s *Service) ScanStatus() ScanStatus {
	s.scanStatusMu.Lock()
	defer s.scanStatusMu.Unlock()
	f := s.scanStatusData
	return ScanStatus{
		IntranetEnabled:       intranetAutoScanEnabled(s.disableDiscovery),
		IntranetRunning:       f.intranetRunning,
		IntranetRound:         f.intranetRound,
		IntranetTotal:         f.intranetTotal,
		IntranetDone:          f.intranetDone,
		IntranetAdded:         f.intranetAdded,
		IntranetGatewayPassed: f.intranetGatewayPassed,
		IntranetStartedAt:     f.intranetStartedAt,
		IntranetNextStartAt:   f.intranetNextStartAt,
		SlowRunning:           f.slowRunning,
		SlowCompleted:         f.slowCompleted,
		SlowStartedAt:         f.slowStartedAt,
		SlowRemainingSubnets:  f.slowRemainingSubnets,
		SlowProbedIPs:         f.slowProbedIPs,
		SlowAddedSubnets:      f.slowAddedSubnets,
		FriendScanning:        f.friendScanning,
		FriendBatchTotal:      f.friendBatchTotal,
		FriendBatchDone:       f.friendBatchDone,
		FriendTargetTotal:     f.friendTargetTotal,
		FriendLastSweepEnd:    f.friendLastSweepEnd,
	}
}

func (s *Service) beginSlowSweep() {
	s.scanStatusMu.Lock()
	s.scanStatusData.slowRunning = true
	s.scanStatusData.slowCompleted = false
	s.scanStatusData.slowStartedAt = time.Now()
	s.scanStatusData.slowProbedIPs = 0
	s.scanStatusData.slowAddedSubnets = 0
	s.scanStatusData.slowRemainingSubnets = 0
	s.scanStatusMu.Unlock()
}

func (s *Service) updateSlowProgress(remaining, probed, added int) {
	s.scanStatusMu.Lock()
	s.scanStatusData.slowRemainingSubnets = remaining
	s.scanStatusData.slowProbedIPs = probed
	s.scanStatusData.slowAddedSubnets = added
	s.scanStatusMu.Unlock()
}

func (s *Service) addSlowAdded(n int) {
	s.scanStatusMu.Lock()
	s.scanStatusData.slowAddedSubnets += n
	s.scanStatusMu.Unlock()
}

func (s *Service) endSlowSweep(completed bool) {
	s.scanStatusMu.Lock()
	s.scanStatusData.slowRunning = false
	s.scanStatusData.slowCompleted = completed
	if completed {
		s.scanStatusData.slowRemainingSubnets = 0
	}
	s.scanStatusMu.Unlock()
}

func (s *Service) setIntranetNextStartAt(t time.Time) {
	s.scanStatusMu.Lock()
	s.scanStatusData.intranetNextStartAt = t
	s.scanStatusMu.Unlock()
}

func (s *Service) beginIntranetRound(round, total int) {
	s.scanStatusMu.Lock()
	s.scanStatusData.intranetRunning = true
	s.scanStatusData.intranetRound = round
	s.scanStatusData.intranetTotal = total
	s.scanStatusData.intranetDone = 0
	s.scanStatusData.intranetAdded = 0
	s.scanStatusData.intranetStartedAt = time.Now()
	s.scanStatusData.intranetNextStartAt = time.Time{}
	s.scanStatusMu.Unlock()
}

func (s *Service) incrIntranetDone() {
	s.scanStatusMu.Lock()
	s.scanStatusData.intranetDone++
	s.scanStatusMu.Unlock()
}

func (s *Service) incrIntranetGatewayPassed() {
	s.scanStatusMu.Lock()
	s.scanStatusData.intranetGatewayPassed++
	s.scanStatusMu.Unlock()
}

func (s *Service) addIntranetAdded(n int) {
	if n == 0 {
		return
	}
	s.scanStatusMu.Lock()
	s.scanStatusData.intranetAdded += n
	s.scanStatusMu.Unlock()
}

func (s *Service) endIntranetRound(nextStart time.Time) {
	s.scanStatusMu.Lock()
	s.scanStatusData.intranetRunning = false
	s.scanStatusData.intranetNextStartAt = nextStart
	s.scanStatusMu.Unlock()
}

func (s *Service) beginFriendBatch(targetTotal, batchTotal, queued int) {
	s.scanStatusMu.Lock()
	s.scanStatusData.friendTargetTotal = targetTotal
	s.scanStatusData.friendBatchTotal = batchTotal
	s.scanStatusData.friendBatchDone = 0
	s.scanStatusData.friendScanning = queued > 0
	s.scanStatusMu.Unlock()
}

func (s *Service) incrFriendDone() {
	s.scanStatusMu.Lock()
	s.scanStatusData.friendBatchDone++
	s.scanStatusMu.Unlock()
}

func (s *Service) endFriendBatch() {
	s.scanStatusMu.Lock()
	s.scanStatusData.friendScanning = false
	s.scanStatusData.friendLastSweepEnd = time.Now()
	s.scanStatusMu.Unlock()
}
