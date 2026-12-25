package core

import (
	"context"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"
)

// Slow-sweep ("silent low-power gap-filler"):
// Runs in the window between one concentrated round's completion and the next
// round's scheduled start. It reuses THIS round's pre-scan-passed subnets (no
// pre-scan again) and probes the host IPs NOT already pinged this round. Any
// subnet already present in seeds (or added externally during the slow sweep)
// is excluded from slow sweeping. Low concurrency (24 workers) + packet-rate
// cap (40 pings/s) give minimal CPU/network footprint while still probing fast.
const (
	slowSweepWorkers     = 24
	slowSweepMaxPPS      = 40
	slowSweepCheckPeriod = 2 * time.Second
)

type slowJob struct {
	task *slowSubnetTask
	ip   uint32
}

type slowSubnetTask struct {
	base uint32
	ips  []uint32

	dispatched atomic.Int32 // count handed to jobs queue by feeder
	processed  atomic.Int32 // count finished (probed OR skipped because done)
	done       atomic.Bool  // marked out of slow sweep (hit / externally added / exhausted)
	settled    atomic.Bool  // removed from the active-subnet counter exactly once
}

func (t *slowSubnetTask) finish(activeCount *atomic.Int32) {
	if t.settled.CompareAndSwap(false, true) {
		activeCount.Add(-1)
	}
}

func (t *slowSubnetTask) stop(activeCount *atomic.Int32) {
	t.done.Store(true)
	t.finish(activeCount)
}

type slowSweepHooks struct {
	// onSubnetReachable persists one gap-filled subnet immediately into seeds
	// and starts priority friend probes. Returns subnets actually added.
	onSubnetReachable func(base uint32) int
	// getSeeds returns the latest seeds list for dynamic external-addition
	// exclusion; nil uses the initial seeds slice.
	getSeeds func() []string
	// onProgress reports remaining active subnets, cumulative probed IP count
	// and subnets added during the slow sweep so far.
	onProgress func(remainingSubnets, probedIPs, addedSubnets int)
}

// slowTargetsForSubnet builds the slow-sweep IP list for one /24 base from
// host octets 1..254, excluding excludeIPs (already-tested random samples and
// pinged gateways from this round), shuffled for unbiased probing order.
func slowTargetsForSubnet(base uint32, exclude []uint32) []uint32 {
	ex := make(map[uint32]bool, len(exclude))
	for _, ip := range exclude {
		ex[ip] = true
	}
	out := make([]uint32, 0, 254-len(ex))
	for h := uint32(1); h <= 254; h++ {
		ip := (base & 0xffffff00) | h
		if !ex[ip] {
			out = append(out, ip)
		}
	}
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// runSlowSweep executes a low-power rate-limited sweep until:
//   - all candidate subnets finish (probed or excluded) -> returns true (completed early);
//   - ctx is cancelled (next concentrated round due or app exit) -> returns false.
func runSlowSweep(
	ctx context.Context,
	candidates []prePassedSubnet,
	seeds []string,
	port int,
	removed map[uint32]bool,
	workers, maxPPS int,
	checkPeriod time.Duration,
	newProber func() (subnetProber, func()),
	hooks slowSweepHooks,
) bool {
	covered := coveredRangeSubnets24(seeds, port)
	var tasks []*slowSubnetTask
	for _, c := range candidates {
		base := c.base & 0xffffff00
		if covered[base] || removed[base] {
			continue
		}
		ips := slowTargetsForSubnet(base, c.excludeIPs)
		if len(ips) == 0 {
			continue
		}
		tasks = append(tasks, &slowSubnetTask{base: base, ips: ips})
	}
	if len(tasks) == 0 || workers <= 0 || maxPPS <= 0 || newProber == nil {
		return true
	}
	if checkPeriod <= 0 {
		checkPeriod = slowSweepCheckPeriod
	}

	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var activeCount atomic.Int32
	activeCount.Store(int32(len(tasks)))
	var probedIPs atomic.Int32
	var addedSubnets atomic.Int32
	report := func() {
		if hooks.onProgress != nil {
			hooks.onProgress(int(activeCount.Load()), int(probedIPs.Load()), int(addedSubnets.Load()))
		}
	}
	report()

	hitCh := make(chan uint32, 64)
	jobs := make(chan slowJob, 512)

	// Token-bucket rate limiter: maxPPS tokens/sec, burst capped at maxPPS.
	tokens := make(chan struct{}, maxPPS)
	limiterDone := make(chan struct{})
	go func() {
		defer close(limiterDone)
		interval := time.Second / time.Duration(maxPPS)
		if interval <= 0 {
			interval = time.Millisecond
		}
		tk := time.NewTicker(interval)
		defer tk.Stop()
		for {
			select {
			case <-subCtx.Done():
				return
			case <-tk.C:
				select {
				case tokens <- struct{}{}:
				default:
				}
			}
		}
	}()

	var wgWorkers sync.WaitGroup
	for i := 0; i < workers; i++ {
		wgWorkers.Add(1)
		go func() {
			defer wgWorkers.Done()
			ping, closer := newProber()
			if closer != nil {
				defer closer()
			}
			for job := range jobs {
				if subCtx.Err() != nil {
					return
				}
				t := job.task
				if t.done.Load() {
					t.processed.Add(1)
					continue
				}
				// Rate-limit before probing; never exceed maxPPS.
				select {
				case <-tokens:
				case <-subCtx.Done():
					return
				}
				if t.done.Load() {
					t.processed.Add(1)
					continue
				}
				ok := ping(job.ip, intranetPingTimeoutMS)
				probedIPs.Add(1)
				t.processed.Add(1)
				report()
				if ok {
					if !t.done.Swap(true) {
						t.finish(&activeCount)
						select {
						case hitCh <- t.base:
						case <-subCtx.Done():
							return
						}
					}
					continue
				}
				// If every scheduled IP for this subnet has been processed, retire it.
				if int(t.dispatched.Load()) == len(t.ips) && t.processed.Load() == t.dispatched.Load() {
					t.stop(&activeCount)
				}
			}
		}()
	}

	// Feeder interleaves 1 IP per subnet round-robin across subnets so reachable
	// subnets surface early instead of scanning one /24 to exhaustion first.
	feederDone := make(chan struct{})
	go func() {
		defer close(feederDone)
		defer close(jobs)
		nextIdx := make([]int, len(tasks))
		for subCtx.Err() == nil && activeCount.Load() > 0 {
			allDone := true
			for i, t := range tasks {
				if subCtx.Err() != nil {
					return
				}
				if t.done.Load() {
					continue
				}
				if nextIdx[i] >= len(t.ips) {
					// Already fully dispatched; check whether processing caught up.
					if int(t.processed.Load()) == len(t.ips) {
						t.stop(&activeCount)
					}
					continue
				}
				allDone = false
				ip := t.ips[nextIdx[i]]
				select {
				case jobs <- slowJob{task: t, ip: ip}:
					nextIdx[i]++
					t.dispatched.Store(int32(nextIdx[i]))
				case <-subCtx.Done():
					return
				}
			}
			if allDone {
				// Wait briefly for in-flight workers to finish so completion fires.
				if activeCount.Load() == 0 {
					break
				}
				select {
				case <-time.After(20 * time.Millisecond):
				case <-subCtx.Done():
					return
				}
			}
		}
	}()

	workersDone := make(chan struct{})
	go func() {
		wgWorkers.Wait()
		close(workersDone)
	}()

	checker := time.NewTicker(checkPeriod)
	defer checker.Stop()
	defer func() {
		cancel() // stop limiter and feeder immediately on return
	}()

	for {
		select {
		case <-workersDone:
			<-feederDone
			cancel()
			<-limiterDone
			// Drain any hit notifications already delivered before workers exited.
			for {
				select {
				case base := <-hitCh:
					if hooks.onSubnetReachable != nil {
						addedSubnets.Add(int32(hooks.onSubnetReachable(base)))
					}
				default:
					report()
					return true // all slow-sweep candidates finished before next round
				}
			}
		case base := <-hitCh:
			// Gap-fill hit: persist immediately + start priority friend probes.
			n := 0
			if hooks.onSubnetReachable != nil {
				n = hooks.onSubnetReachable(base)
			}
			addedSubnets.Add(int32(n))
			report()
		case <-checker.C:
			// Dynamic exclusion: skip any subnet added to seeds (by user or other
			// scans) or manually removed during this run.
			curSeeds := seeds
			if hooks.getSeeds != nil {
				curSeeds = hooks.getSeeds()
			}
			cov := coveredRangeSubnets24(curSeeds, port)
			for _, t := range tasks {
				if t.done.Load() {
					continue
				}
				if cov[t.base] {
					t.stop(&activeCount)
				}
			}
			// Also retire subnets whose tasks are all processed.
			for _, t := range tasks {
				if t.done.Load() {
					continue
				}
				if int(t.dispatched.Load()) == len(t.ips) && t.processed.Load() == t.dispatched.Load() {
					t.stop(&activeCount)
				}
			}
			report()
		case <-ctx.Done():
			cancel()
			// Bounded teardown: workers never write config/seeds (only the main
			// loop above calls onSubnetReachable), so after a short grace period
			// we return regardless of any in-flight ICMP call finishing late.
			allGone := make(chan struct{})
			go func() {
				<-feederDone
				<-limiterDone
				<-workersDone
				close(allGone)
			}()
			select {
			case <-allGone:
			case <-time.After(2 * time.Second):
			}
			return false
		}
	}
}

// EstimateSlowSweepFinish estimates remaining slow-sweep duration bounded by
// the next concentrated round's start time (slow sweep never runs past it).
func EstimateSlowSweepFinish(probedIPs, remainingSubnets int, startedAt, nextStartAt, now time.Time) (remaining time.Duration) {
	if remainingSubnets <= 0 || !nextStartAt.After(now) {
		return 0
	}
	deadlineRem := nextStartAt.Sub(now)
	if probedIPs < 10 || startedAt.IsZero() || !now.After(startedAt) {
		return deadlineRem
	}
	rate := float64(probedIPs) / now.Sub(startedAt).Seconds()
	if rate > slowSweepMaxPPS {
		rate = slowSweepMaxPPS
	}
	if rate < 1 {
		rate = 1
	}
	// Conservative average of remaining unprobed IPs per active subnet (~160).
	const avgRemainingIPsPerSubnet = 160.0
	est := time.Duration(float64(remainingSubnets) * avgRemainingIPsPerSubnet / rate * float64(time.Second))
	if est > deadlineRem {
		return deadlineRem
	}
	if est < 5*time.Second {
		return 5 * time.Second
	}
	return roundDurationUp(est, 5*time.Second)
}
