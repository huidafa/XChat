package core

import (
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"qingchat/internal/model"
)

// FeiQ-style IPv4 subnet discovery.
//
// A seed line may be a single address (host, host:port, IP or IP:port) or an
// IPv4 range in any of these forms:
//
//	192.168.2.0/24          CIDR (network/broadcast skipped for /30 or larger)
//	192.168.2.0/24:24256    CIDR with an explicit port
//	192.168.2.*             wildcard last octet (.1 … .254)
//	192.168.2.10-20         short range on the last octet (inclusive)
//	192.168.2.10-192.168.2.20   full IPv4 range (inclusive)
//
// Ranges without an explicit port use the local connection port, matching the
// existing behaviour of single seeds without a port. Range entries are stored
// verbatim in config.seeds, so they survive restarts and can be edited in the
// same text field as individual friends' addresses.
const (
	maxRangeHostsPerEntry = 1024
	// maxRangeTargetsTotal allows multiple auto-discovered /24 subnets to
	// coexist (one /24 range expands to 255 targets, so 32,768 covers ~128
	// subnets plus manual entries). Large sets are swept in rotating batches
	// of rangeScanBatchSize so later subnets are never starved by earlier ones.
	maxRangeTargetsTotal = 32768
	rangeScanBatchSize   = 4096

	priorityProbeWorkers = 32

	rangeProbeConcurrency = 32
	rangeProbeTimeout     = 1200 * time.Millisecond
	rangeSweepInterval    = 15 * time.Second
	rangeInitialDelay     = 700 * time.Millisecond
)

type rangeSeedSpec struct {
	targets      []string
	canonical    string
	port         int
	explicitPort bool
}

func seedPort(port int) int {
	if port < 1 || port > 65535 {
		return model.DefaultQUICPort
	}
	return port
}

func parseIPv4Dotted(s string) (uint32, bool) {
	s = strings.TrimSpace(s)
	if strings.Count(s, ".") != 3 || strings.ContainsAny(s, ": /\\*") {
		return 0, false
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return 0, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return 0, false
	}
	return binary.BigEndian.Uint32(v4), true
}

func ipv4String(v uint32) string {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return net.IPv4(b[0], b[1], b[2], b[3]).String()
}

func parsePortNumber(s string) (int, bool) {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || p < 1 || p > 65535 {
		return 0, false
	}
	return p, true
}

// parseRangeSeed recognises IPv4 segment syntax. It intentionally returns
// false for single addresses and host names, which are handled separately.
func parseRangeSeed(raw string, defaultPort int) (rangeSeedSpec, bool) {
	var spec rangeSeedSpec
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return spec, false
	}
	port := seedPort(defaultPort)
	explicit := false
	body := raw

	// Optional :port suffix. IPv4 range syntax has no other colons.
	if strings.Contains(raw, ":") {
		if strings.Count(raw, ":") != 1 {
			return spec, false
		}
		i := strings.LastIndexByte(raw, ':')
		if p, ok := parsePortNumber(raw[i+1:]); ok {
			port = p
			explicit = true
			body = raw[:i]
		} else {
			return spec, false
		}
	}
	if body == "" || strings.Contains(body, ":") {
		return spec, false
	}

	var (
		canonicalBase string
		targets       []string
	)
	addTarget := func(v uint32) {
		targets = append(targets, net.JoinHostPort(ipv4String(v), strconv.Itoa(port)))
	}

	switch {
	case strings.Contains(body, "/"):
		if strings.Count(body, "/") != 1 {
			return spec, false
		}
		ip, network, err := net.ParseCIDR(body)
		if err != nil || ip.To4() == nil || network.IP.To4() == nil {
			return spec, false
		}
		// Reject IPv4-mapped IPv6 or whitespace tricks: require dotted IPv4.
		if _, ok := parseIPv4Dotted(strings.SplitN(body, "/", 2)[0]); !ok {
			return spec, false
		}
		ones, bits := network.Mask.Size()
		if bits != 32 || ones < 0 || ones > 32 {
			return spec, false
		}
		total := uint64(1) << uint(32-ones)
		networkV := uint64(binary.BigEndian.Uint32(network.IP.To4()))
		var usable uint64
		if ones <= 30 {
			usable = total - 2 // skip network and broadcast
		} else {
			usable = total // /31 point-to-point pair and /32 host
		}
		if usable == 0 || usable > maxRangeHostsPerEntry {
			return spec, false
		}
		start := networkV
		if ones <= 30 {
			start++
		}
		for i := uint64(0); i < usable; i++ {
			addTarget(uint32(start + i))
		}
		canonicalBase = network.String()

	case strings.Contains(body, "*"):
		parts := strings.Split(body, ".")
		if len(parts) != 4 || parts[3] != "*" {
			return spec, false
		}
		octets := make([]int, 3)
		for i := 0; i < 3; i++ {
			n, err := strconv.Atoi(parts[i])
			if err != nil || n < 0 || n > 255 {
				return spec, false
			}
			octets[i] = n
		}
		base := uint32(octets[0])<<24 | uint32(octets[1])<<16 | uint32(octets[2])<<8
		for host := 1; host <= 254; host++ { // skip .0 and .255
			addTarget(base | uint32(host))
		}
		canonicalBase = fmt.Sprintf("%d.%d.%d.*", octets[0], octets[1], octets[2])

	case strings.Contains(body, "-"):
		if strings.Count(body, "-") != 1 {
			return spec, false
		}
		left, right, _ := strings.Cut(body, "-")
		startV, ok := parseIPv4Dotted(left)
		if !ok {
			return spec, false
		}
		var endV uint32
		if v, ok := parseIPv4Dotted(right); ok {
			endV = v
		} else {
			n, err := strconv.Atoi(strings.TrimSpace(right))
			if err != nil || n < 0 || n > 255 {
				return spec, false
			}
			endV = (startV & 0xffffff00) | uint32(n)
		}
		if endV < startV {
			return spec, false
		}
		count := uint64(endV) - uint64(startV) + 1
		if count == 0 || count > maxRangeHostsPerEntry {
			return spec, false
		}
		for v := startV; ; v++ {
			addTarget(v)
			if v == endV {
				break
			}
		}
		canonicalBase = ipv4String(startV) + "-" + ipv4String(endV)

	default:
		return spec, false
	}

	spec.port = port
	spec.explicitPort = explicit
	spec.targets = targets
	spec.canonical = canonicalBase
	if explicit {
		spec.canonical += ":" + strconv.Itoa(port)
	}
	return spec, true
}

func validSeedHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-'
			if !ok {
				return false
			}
			if c == '-' && (i == 0 || i == len(label)-1) {
				return false
			}
		}
	}
	return true
}

// normalizeSeedSingle validates a single friend address (IP, IP:port, host or
// host:port) and returns its canonical dial address. Unlike normalizeDialAddr
// (which is forgiving for internally stored data), this rejects malformed
// range-like strings and invalid IPs so user input can be validated.
func normalizeSeedSingle(raw string, defaultPort int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n,;*\\/") {
		return ""
	}
	port := seedPort(defaultPort)
	if ip := net.ParseIP(raw); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return net.JoinHostPort(v4.String(), strconv.Itoa(port))
		}
		return net.JoinHostPort(raw, strconv.Itoa(port))
	}
	if host, portStr, err := net.SplitHostPort(raw); err == nil {
		if host == "" || portStr == "" {
			return ""
		}
		p, ok := parsePortNumber(portStr)
		if !ok {
			return ""
		}
		if net.ParseIP(host) == nil && !validSeedHostname(host) {
			return ""
		}
		return net.JoinHostPort(host, strconv.Itoa(p))
	}
	if strings.Contains(raw, ":") {
		return ""
	}
	// A numeric dotted prefix followed by a hyphen is a malformed or
	// over-large IPv4 range (e.g. 10.0.0.0-10.0.4.0), never a host name.
	if i := strings.IndexByte(raw, '-'); i > 0 {
		left := raw[:i]
		if strings.Contains(left, ".") && strings.Trim(left, "0123456789.") == "" {
			return ""
		}
	}
	if !validSeedHostname(raw) {
		return ""
	}
	// All-numeric dotted strings are malformed IPv4 literals, not host names.
	if !strings.ContainsAny(raw, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-") {
		return ""
	}
	return net.JoinHostPort(raw, strconv.Itoa(port))
}

// NormalizeSeedEntry validates one seed line. It accepts a single friend
// address or an IPv4 CIDR / wildcard / range (optionally suffixed with :port)
// and returns a canonical form. An empty result means invalid input.
func NormalizeSeedEntry(raw string, defaultPort int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if spec, ok := parseRangeSeed(raw, defaultPort); ok {
		return spec.canonical
	}
	return normalizeSeedSingle(raw, defaultPort)
}

// ExpandSeedEntry returns the individual dial targets for one seed entry. A
// single address yields one target; an IPv4 range yields one target per host.
// Invalid input yields nil.
func ExpandSeedEntry(raw string, defaultPort int) []string {
	if spec, ok := parseRangeSeed(raw, defaultPort); ok {
		return spec.targets
	}
	if addr := normalizeSeedSingle(raw, defaultPort); addr != "" {
		return []string{addr}
	}
	return nil
}

// ExpandSeedIPs returns the de-duplicated IPv4 addresses described by the
// configured seeds: single IPv4 hosts and IPv4 range entries (CIDR / wildcard /
// explicit range). Explicit ports are ignored and host names are skipped, so
// callers always receive plain IPv4 literals. It is the shared target list for
// the optional FeiQ compatibility channel, which uses the same 「好友与网段」
// entries as XChat's own discovery.
func ExpandSeedIPs(seeds []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 64)
	add := func(addr string) bool {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = addr
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return true
		}
		v4 := ip.To4()
		if v4 == nil {
			return true
		}
		s := v4.String()
		if seen[s] {
			return true
		}
		seen[s] = true
		out = append(out, s)
		return len(out) < maxRangeTargetsTotal
	}
	for _, raw := range seeds {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if spec, ok := parseRangeSeed(raw, model.DefaultQUICPort); ok {
			for _, target := range spec.targets {
				if !add(target) {
					return out
				}
			}
			continue
		}
		addr := normalizeSeedSingle(raw, model.DefaultQUICPort)
		if addr == "" {
			continue
		}
		if !add(addr) {
			return out
		}
	}
	return out
}

// expandSeedRanges expands every range entry in seeds, de-duplicating targets
// in seed order and capping the total to avoid a misconfiguration from
// flooding the LAN. Individual (non-range) entries are ignored here; they are
// handled by the normal dialer.
func expandSeedRanges(seeds []string, defaultPort, maxTotal int) []string {
	if maxTotal <= 0 {
		maxTotal = maxRangeTargetsTotal
	}
	seen := make(map[string]bool)
	out := make([]string, 0, 64)
	for _, raw := range seeds {
		spec, ok := parseRangeSeed(raw, defaultPort)
		if !ok {
			continue
		}
		for _, target := range spec.targets {
			if seen[target] {
				continue
			}
			seen[target] = true
			out = append(out, target)
			if len(out) >= maxTotal {
				return out
			}
		}
	}
	return out
}

// ---------- Background subnet scanner ----------

func (s *Service) wakeRangeScanner() {
	if s.rangeWake == nil {
		return
	}
	select {
	case s.rangeWake <- struct{}{}:
	default:
	}
}

// rangeScannerLoop periodically probes every IPv4 in the configured ranges.
// It is deliberately separate from the regular seed/contact dialer: a /24 (or
// /22) produces hundreds of one-shot probes with a short timeout and bounded
// concurrency, while individual friends keep the normal retry/backoff logic.
func (s *Service) rangeScannerLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(rangeSweepInterval)
	defer ticker.Stop()
	initial := time.NewTimer(rangeInitialDelay)
	defer initial.Stop()
	// UpdateSettings may have queued a wakeup before Start; the initial sweep
	// covers it.
	select {
	case <-s.rangeWake:
	default:
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-initial.C:
		case <-ticker.C:
		case <-s.rangeWake:
		}
		s.scanSeedRanges()
	}
}

// reserveRangeTarget marks addr as being probed. It skips targets that are
// already being dialed or already have a live connection, so repeated sweeps
// never churn healthy sessions.
func (s *Service) reserveRangeTarget(addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserveRangeTargetLocked(addr)
}

func (s *Service) reserveRangeTargetLocked(addr string) bool {
	if s.dialing[addr] {
		return false
	}
	if nodeID, ok := s.dialNodes[addr]; ok {
		if _, connected := s.conns[nodeID]; connected {
			return false
		}
	}
	if conn, ok := s.connsForAddrLocked(addr); ok && conn {
		return false
	}
	s.dialing[addr] = true
	return true
}

// priorityProbeLoop immediately probes friend targets from newly added subnets.
func (s *Service) priorityProbeLoop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case addr := <-s.priorityProbe:
			if addr == "" || s.ctx.Err() != nil {
				continue
			}
			s.probeRangeTarget(addr)
		}
	}
}

// enqueuePriorityFriendProbes reserves and enqueues all targets of newly added
// subnets so 32 dedicated workers start finding friends in them immediately.
// Targets already dialing or connected are skipped via reserveRangeTargetLocked.
func (s *Service) enqueuePriorityFriendProbes(bases []uint32) {
	queued := 0
	for _, base := range bases {
		for _, target := range ExpandSeedEntry(subnet24RangeSeed(base), s.quicPort) {
			s.mu.Lock()
			if s.reserveRangeTargetLocked(target) {
				select {
				case s.priorityProbe <- target:
					queued++
				default:
					// Queue full: roll back reservation so normal scanner can retry.
					delete(s.dialing, target)
				}
			}
			s.mu.Unlock()
		}
	}
	if queued > 0 {
		s.log.Info("priority friend probes started for new subnets", "targets", queued)
	}
}

func (s *Service) probeRangeTarget(addr string) {
	nodeID, err := s.dialAndHandshakeWithTimeout(addr, rangeProbeTimeout)
	s.mu.Lock()
	delete(s.dialing, addr)
	if err == nil {
		s.dialNodes[addr] = nodeID
		s.dialFails[addr] = 0
		delete(s.dialNext, addr)
	} else if s.ctx == nil || s.ctx.Err() == nil {
		s.log.Debug("range probe failed", "addr", addr, "err", err)
	}
	s.mu.Unlock()
}

func (s *Service) scanSeedRanges() {
	if s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	seeds := s.store.Config().Seeds
	targets := expandSeedRanges(seeds, s.quicPort, maxRangeTargetsTotal)
	if len(targets) == 0 {
		s.beginFriendBatch(0, 0, 0)
		return
	}
	s.mu.Lock()
	batch := nextRangeBatch(targets, rangeScanBatchSize, &s.rangeScanCursor)
	s.mu.Unlock()
	jobs := make(chan string, len(batch))
	queued := 0
	for _, addr := range batch {
		if s.reserveRangeTarget(addr) {
			jobs <- addr
			queued++
		}
	}
	close(jobs)
	s.beginFriendBatch(len(targets), len(batch), queued)
	if queued == 0 {
		return
	}
	workers := rangeProbeConcurrency
	if queued < workers {
		workers = queued
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range jobs {
				if s.ctx.Err() != nil {
					s.mu.Lock()
					delete(s.dialing, addr)
					s.mu.Unlock()
					s.incrFriendDone()
					continue
				}
				s.probeRangeTarget(addr)
				s.incrFriendDone()
			}
		}()
	}
	wg.Wait()
	s.endFriendBatch()
}

// nextRangeBatch returns up to batchSize targets starting at *cursor and
// advances *cursor circularly. When all targets fit in one batch it returns
// them unchanged and resets the cursor to 0. Callers hold s.mu.
func nextRangeBatch(targets []string, batchSize int, cursor *int) []string {
	if len(targets) == 0 {
		*cursor = 0
		return nil
	}
	if batchSize <= 0 || len(targets) <= batchSize {
		*cursor = 0
		return targets
	}
	start := (*cursor) % len(targets)
	if start < 0 {
		start = 0
	}
	*cursor = (start + batchSize) % len(targets)
	out := make([]string, 0, batchSize)
	for i := 0; i < batchSize; i++ {
		out = append(out, targets[(start+i)%len(targets)])
	}
	return out
}
