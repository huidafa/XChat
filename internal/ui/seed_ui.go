package ui

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"qingchat/internal/core"
)

// seed_ui.go contains the structured representation behind the settings
// network-address table and the fixed-format IPv4 entry popup. User input is
// never a free-form seed string: the popup edits four octet boxes (plus an
// optional port), and table rows are converted back into this representation
// for editing.

type seedKind int

const (
	seedKindSingle seedKind = iota
	seedKindRange
	seedKindLegacy
)

type seedInfo struct {
	raw      string
	kind     seedKind
	badge    string
	start    [4]int
	end      [4]int
	port     string
	editable bool
}

// splitSeedPort separates an optional numeric :port from a seed body. IPv6 is
// intentionally not supported by this UI (matching the IPv4-only range scanner).
func splitSeedPort(raw string) (body, port string) {
	raw = strings.TrimSpace(raw)
	if strings.Count(raw, ":") == 1 {
		i := strings.LastIndexByte(raw, ':')
		p := raw[i+1:]
		if p != "" && strings.Trim(p, "0123456789") == "" {
			return raw[:i], p
		}
	}
	return raw, ""
}

// ipToOctets parses a dotted-decimal IPv4 literal into four octets.
func ipToOctets(s string) ([4]int, bool) {
	var out [4]int
	s = strings.TrimSpace(s)
	if strings.Count(s, ".") != 3 {
		return out, false
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return out, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return out, false
	}
	for i := 0; i < 4; i++ {
		out[i] = int(v4[i])
	}
	return out, true
}

func octetsToUint32(o [4]int) uint32 {
	return uint32(o[0])<<24 | uint32(o[1])<<16 | uint32(o[2])<<8 | uint32(o[3])
}

func uint32ToOctets(v uint32) [4]int {
	return [4]int{int(v >> 24), int(v >> 16 & 0xff), int(v >> 8 & 0xff), int(v & 0xff)}
}

func octetsToIP(o [4]int) string {
	return fmt.Sprintf("%d.%d.%d.%d", o[0], o[1], o[2], o[3])
}

// analyzeSeed converts a saved raw seed into a structured representation when
// possible. Single addresses, CIDR, last-octet wildcards, short ranges and full
// ranges are all editable through the octet popup; legacy hostnames remain
// read-only rows that can only be removed.
func analyzeSeed(raw string) seedInfo {
	info := seedInfo{raw: raw, kind: seedKindLegacy, badge: "旧格式"}
	body, port := splitSeedPort(raw)
	info.port = port
	if body == "" {
		return info
	}

	if strings.Contains(body, "/") {
		ip, network, err := net.ParseCIDR(body)
		if err == nil && ip.To4() != nil && network.IP.To4() != nil && strings.Count(strings.SplitN(body, "/", 2)[0], ".") == 3 {
			ones, bits := network.Mask.Size()
			if bits == 32 && ones >= 0 && ones <= 32 {
				start := octetsToUint32(ipTo4Octets(network.IP))
				total := uint64(1) << uint(32-ones)
				end := uint32(uint64(start) + total - 1)
				if ones <= 30 {
					start++
					end--
				}
				if end >= start {
					info.kind = seedKindRange
					info.badge = "网段"
					info.start = uint32ToOctets(start)
					info.end = uint32ToOctets(end)
					info.editable = true
				}
			}
			return info
		}
		return info
	}

	if strings.HasSuffix(body, ".*") {
		parts := strings.Split(body, ".")
		if len(parts) == 4 && parts[3] == "*" {
			var base [4]int
			ok := true
			for i := 0; i < 3; i++ {
				n, err := strconv.Atoi(parts[i])
				if err != nil || n < 0 || n > 255 {
					ok = false
					break
				}
				base[i] = n
			}
			if ok {
				info.kind = seedKindRange
				info.badge = "网段"
				info.start = [4]int{base[0], base[1], base[2], 1}
				info.end = [4]int{base[0], base[1], base[2], 254}
				info.editable = true
			}
		}
		return info
	}

	if strings.Count(body, "-") == 1 {
		left, right, _ := strings.Cut(body, "-")
		start, ok := ipToOctets(left)
		if !ok {
			return info
		}
		var end [4]int
		if v, ok := ipToOctets(right); ok {
			end = v
		} else {
			n, err := strconv.Atoi(strings.TrimSpace(right))
			if err != nil || n < 0 || n > 255 {
				return info
			}
			end = [4]int{start[0], start[1], start[2], n}
		}
		if octetsToUint32(end) < octetsToUint32(start) {
			return info
		}
		info.kind = seedKindRange
		info.badge = "网段"
		info.start = start
		info.end = end
		info.editable = true
		return info
	}

	if oct, ok := ipToOctets(body); ok {
		info.kind = seedKindSingle
		info.badge = "单地址"
		info.start = oct
		info.end = oct
		info.editable = true
	}
	return info
}

func ipTo4Octets(ip net.IP) [4]int {
	v4 := ip.To4()
	var out [4]int
	if v4 == nil {
		return out
	}
	for i := 0; i < 4; i++ {
		out[i] = int(v4[i])
	}
	return out
}

// canonicalSeed builds the saved string for the structured editor. Empty port
// means the default port; a single address or equal start/end is saved without
// a dash, and everything else as an inclusive full range.
func canonicalSeed(single bool, start, end [4]int, port string) string {
	port = strings.TrimSpace(port)
	ip := octetsToIP(start)
	if !single && octetsToUint32(end) != octetsToUint32(start) {
		ip = octetsToIP(start) + "-" + octetsToIP(end)
	}
	if port != "" {
		ip += ":" + port
	}
	return ip
}

// seedsEquivalent reports whether two raw seed entries expand to the same
// ordered port-qualified targets (so a CIDR and its equivalent explicit range
// or a seed with and without the default port are treated as duplicates).
func seedsEquivalent(a, b string, defaultPort int) bool {
	if strings.TrimSpace(a) == strings.TrimSpace(b) {
		return true
	}
	ea := core.ExpandSeedEntry(a, defaultPort)
	eb := core.ExpandSeedEntry(b, defaultPort)
	if len(ea) == 0 || len(ea) != len(eb) {
		return false
	}
	for i := range ea {
		if ea[i] != eb[i] {
			return false
		}
	}
	return true
}
