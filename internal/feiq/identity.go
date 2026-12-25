package feiq

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/user"
	"strings"
)

// normalizeMAC accepts "F8B46AA55B28", "f8:b4:6a:a5:5b:28" or the dash/dot
// separated forms and returns 12 upper-case hex digits.
func normalizeMAC(s string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			b.WriteRune(r)
		}
	}
	if b.Len() != 12 {
		return "", false
	}
	return b.String(), true
}

// detectMAC picks the first real non-loopback interface MAC. If no usable
// interface is found (or the interface API fails) a stable locally
// administered address is derived from the host and user names, so the
// advertised lbt6 version field stays stable across restarts.
func detectMAC() string {
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			if len(iface.HardwareAddr) != 6 {
				continue
			}
			mac := strings.ToUpper(strings.ReplaceAll(iface.HardwareAddr.String(), ":", ""))
			if mac == "" || mac == "000000000000" {
				continue
			}
			if norm, ok := normalizeMAC(mac); ok {
				return norm
			}
		}
	}
	host, _ := os.Hostname()
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	sum := sha256.Sum256([]byte("xchat-feiq|" + host + "|" + name))
	b := sum[:6]
	b[0] = (b[0] & 0xFE) | 0x02 // locally administered, unicast
	return strings.ToUpper(hex.EncodeToString(b))
}

// sanitizeIdentity cleans a nickname / login name used in packet headers and
// entry extras. ':' is the packet field separator, so it becomes ';'; line
// breaks and control characters become spaces or are dropped. Empty input
// yields an empty string (callers apply their own fallback).
func sanitizeIdentity(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == ':':
			b.WriteRune(';')
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f:
			// drop
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if rs := []rune(out); len(rs) > 64 {
		out = strings.TrimSpace(string(rs[:64]))
	}
	return out
}

// defaultNickname returns the OS user name, or "XChat" when it cannot be
// determined. It is only used when neither Options.Nickname nor a nickname
// saved through SetNickname is available.
func defaultNickname() string {
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if name == "" {
		name = os.Getenv("USERNAME")
	}
	if name == "" {
		name = os.Getenv("USER")
	}
	if i := strings.LastIndexAny(name, `\/`); i >= 0 {
		name = name[i+1:]
	}
	if name = sanitizeIdentity(name); name == "" {
		name = "XChat"
	}
	return name
}

func localHostname() string {
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	if host = sanitizeIdentity(host); host == "" {
		host = "xchat"
	}
	return host
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// sanitizeFileName reduces a remote-supplied file name to a safe basename for
// saving on Windows:
//   - both '/' and '\' and any drive/UNC prefix are stripped (basename only);
//   - NUL, control characters and the Windows-illegal characters < > : " | ? *
//     are removed/replaced, so a remote name can never select another
//     directory, an alternate data stream or a drive;
//   - "." / "..", trailing dots/spaces and reserved device names (CON, NUL,
//     COM1, ...) are neutralised;
//   - empty results fall back to "file".
//
// The result never contains a path separator.
func sanitizeFileName(raw string) string {
	s := strings.ReplaceAll(raw, "\x00", "")
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case ':', '<', '>', '"', '|', '?', '*':
			r = '_'
		}
		b.WriteRune(r)
	}
	s = strings.TrimSpace(b.String())
	s = strings.TrimRight(s, ". ")
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return "file"
	}
	base := s
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	if windowsReservedNames[strings.ToUpper(strings.TrimSpace(base))] {
		s = "_" + s
	}
	// Keep names comfortably below the Windows path component limit while
	// preserving the extension where possible.
	if rs := []rune(s); len(rs) > 180 {
		ext := ""
		if dot := strings.LastIndexByte(s, '.'); dot > 0 {
			if e := []rune(s[dot:]); len(e) <= 32 {
				ext = string(e)
			}
		}
		keep := 180 - len([]rune(ext))
		if keep < 1 {
			keep = 1
		}
		s = strings.TrimRight(string(rs[:keep]), ". ") + ext
		if s == "" {
			s = "file"
		}
	}
	return s
}
