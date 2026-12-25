package feiq

import (
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

// maxLocalSubnetHosts bounds how many host addresses one local interface may
// contribute; larger subnets are narrowed to the local /24.
const maxLocalSubnetHosts = 1024

// LocalSubnetIPs returns the IPv4 host addresses of every private IPv4 subnet
// this machine is directly attached to, using each interface's real netmask.
// XChat's 「好友与网段」 auto-discovery deliberately skips the directly attached
// broadcast domain (its own UDP discovery covers that segment), while FeiQ only
// talks unicast — so the adapter adds the local subnets here to discover peers
// such as 192.168.1.20 on the same LAN segment. Loopback, APIPA, non-private
// ranges and common virtual adapters are skipped; subnets larger than
// maxLocalSubnetHosts are narrowed to the /24 around the local address.
func LocalSubnetIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if skipLocalSubnetIface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || !isPrivateIPv4(v4) {
				continue
			}
			for _, host := range subnetHostIPs(v4, ipNet.Mask, maxLocalSubnetHosts) {
				if seen[host] {
					continue
				}
				seen[host] = true
				out = append(out, host)
			}
		}
	}
	return out
}

func skipLocalSubnetIface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	for _, bad := range []string{
		"loopback", "vmware", "virtualbox", "vbox", "hyper-v", "vethernet",
		"wsl", "docker", "bluetooth", "蓝牙", "tap-", "tun", "zerotier", "tailscale",
	} {
		if strings.Contains(n, bad) {
			return true
		}
	}
	return false
}

func isPrivateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4[0] == 10 {
		return true
	}
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return true
	}
	return v4[0] == 192 && v4[1] == 168
}

// subnetHostIPs expands the usable host addresses of the subnet described by
// ip/mask (network and last address skipped, the local ip itself skipped).
// Subnets with more than maxHosts hosts are narrowed to the /24 containing ip.
func subnetHostIPs(ip net.IP, mask net.IPMask, maxHosts int) []string {
	v4 := ip.To4()
	if v4 == nil || len(mask) != net.IPv4len {
		return nil
	}
	ones, bits := mask.Size()
	if bits != 32 || ones < 8 || ones > 30 {
		return nil
	}
	if maxHosts <= 0 {
		maxHosts = maxLocalSubnetHosts
	}
	ipv := binary.BigEndian.Uint32(v4)
	maskv := binary.BigEndian.Uint32(mask)
	netv := ipv & maskv
	lastv := netv | ^maskv
	hostCount := uint64(lastv) - uint64(netv) - 1
	if hostCount > uint64(maxHosts) {
		netv = ipv & 0xffffff00
		lastv = netv | 0xff
		hostCount = 254
	}
	out := make([]string, 0, hostCount)
	for v := uint64(netv) + 1; v < uint64(lastv); v++ {
		addr := uint32(v)
		if addr == ipv {
			continue
		}
		out = append(out, ipv4FromUint32(addr))
	}
	return out
}

func ipv4FromUint32(v uint32) string {
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).String()
}

// targetEntry is one validated candidate peer address derived from XChat's
// shared 「好友与网段」 entries. The IPv4 literal is the peer identity; the
// port defaults to the adapter's configured compatibility port unless the
// entry carried an explicit ":port" (used by tests and the feiqcheck helper).
type targetEntry struct {
	ip   string
	port int
	addr string
	udp  *net.UDPAddr
	tcp  string
}

// parseTargetEntry validates one candidate ("IP" or "IP:port"). Host names,
// IPv6 and malformed entries are rejected so no DNS lookup or stray target is
// ever introduced.
func parseTargetEntry(raw string, defaultPort int) (targetEntry, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return targetEntry{}, false
	}
	host := raw
	port := defaultPort
	if h, p, err := net.SplitHostPort(raw); err == nil {
		host = h
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return targetEntry{}, false
		}
		port = n
	} else if strings.Contains(raw, ":") {
		return targetEntry{}, false
	}
	if port < 1 || port > 65535 {
		return targetEntry{}, false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return targetEntry{}, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return targetEntry{}, false
	}
	ipStr := v4.String()
	addr := net.JoinHostPort(ipStr, strconv.Itoa(port))
	return targetEntry{
		ip:   ipStr,
		port: port,
		addr: addr,
		udp:  &net.UDPAddr{IP: append(net.IP(nil), v4...), Port: port},
		tcp:  addr,
	}, true
}

// parseTargets turns the provider output into a de-duplicated map plus the
// original order; the first entry for an IP wins.
func parseTargets(list []string, defaultPort int) (map[string]targetEntry, []string) {
	entries := make(map[string]targetEntry, len(list))
	order := make([]string, 0, len(list))
	for _, raw := range list {
		ent, ok := parseTargetEntry(raw, defaultPort)
		if !ok {
			continue
		}
		if _, dup := entries[ent.ip]; dup {
			continue
		}
		entries[ent.ip] = ent
		order = append(order, ent.ip)
	}
	return entries, order
}

// refreshTargets pulls the current candidate set from Options.Targets and
// replaces the allowed target map. Peers that are no longer covered by
// 「好友与网段」 are marked offline (their history stays). The provider is
// called without holding e.mu.
func (e *Engine) refreshTargets() bool {
	e.mu.Lock()
	fn := e.targetsFn
	port := e.cfg.Port
	e.mu.Unlock()
	var raw []string
	if fn != nil {
		raw = fn()
	}
	entries, order := parseTargets(raw, port)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.targets = entries
	e.targetOrder = order
	changed := false
	for ip, ps := range e.peers {
		if ent, ok := entries[ip]; ok {
			ps.addr = ent.addr
		} else if ps.online {
			ps.online = false
			changed = true
		}
	}
	return changed
}

// startSweepNow refreshes targets and queues an immediate discovery round.
func (e *Engine) startSweepNow() {
	changed := e.refreshTargets()
	e.mu.Lock()
	if e.running {
		e.sweepStart = time.Now()
		e.probeQueue = append(e.probeQueue[:0], e.targetOrder...)
	}
	e.mu.Unlock()
	if changed {
		e.signal()
	}
}

// maybeRefreshAndScheduleSweep runs at the start of every housekeeping tick.
// It refreshes the shared targets and queues a new sweep once sweepInterval
// elapsed since the previous one.
func (e *Engine) maybeRefreshAndScheduleSweep(now time.Time) {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	due := e.sweepStart.IsZero() || now.Sub(e.sweepStart) >= e.sweepInterval
	e.mu.Unlock()
	if !due {
		return
	}
	changed := e.refreshTargets()
	e.mu.Lock()
	if e.running {
		e.sweepStart = now
		e.probeQueue = append(e.probeQueue[:0], e.targetOrder...)
	}
	e.mu.Unlock()
	if changed {
		e.signal()
	}
}

// writeUDPForPeerGen sends data to one allowed peer only if the network
// generation still matches; a concurrent Stop or port change can never leak a
// packet to a stale target.
func (e *Engine) writeUDPForPeerGen(gen int, ip string, data []byte) error {
	e.mu.Lock()
	if !e.running || e.gen != gen || e.udp == nil {
		e.mu.Unlock()
		return errors.New("网络状态已变化")
	}
	ent, ok := e.targets[ip]
	if !ok {
		e.mu.Unlock()
		return errors.New("对端不在好友与网段中")
	}
	conn := e.udp
	e.mu.Unlock()
	return writeUDP(conn, ent.udp, data)
}

// onlineTargetUDPLocked returns the UDP addresses of every currently online
// peer that is still covered by the configured targets. Caller holds e.mu.
func (e *Engine) onlineTargetUDPLocked() []*net.UDPAddr {
	out := make([]*net.UDPAddr, 0, len(e.peers))
	for ip, ps := range e.peers {
		if !ps.online {
			continue
		}
		if ent, ok := e.targets[ip]; ok {
			out = append(out, ent.udp)
		}
	}
	return out
}
