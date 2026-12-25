package core

import (
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// newID returns a random 128-bit identifier encoded as 32 hex characters.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is catastrophic; still avoid returning an empty ID.
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func validWireID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

// cleanDisplayName sanitizes a peer display name and supplies a fallback.
func cleanDisplayName(name, nodeID string) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	for _, r := range name {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r) {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	name = strings.Join(strings.Fields(b.String()), " ")
	if utf8.RuneCountInString(name) > 40 {
		name = string([]rune(name)[:40])
	}
	if name == "" {
		suffix := nodeID
		if len(suffix) > 6 {
			suffix = suffix[:6]
		}
		if suffix == "" {
			suffix = "unknown"
		}
		name = "用户-" + suffix
	}
	return name
}

var reservedWindowsNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// sanitizeFileName turns an untrusted peer-supplied name into a safe base name
// for Windows. It never returns path separators or traversal components.
func sanitizeFileName(name string) string {
	// Treat both slash styles as separators and keep only the last component.
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimSpace(filepath.Base(name))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 32 || r == 127:
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(b.String())
	name = strings.TrimRight(name, ". ")
	if name == "" || name == "." || name == ".." {
		name = "文件"
	}
	// Limit length while keeping the extension when possible.
	const maxRunes = 160
	if utf8.RuneCountInString(name) > maxRunes {
		ext := filepath.Ext(name)
		if utf8.RuneCountInString(ext) > 20 {
			ext = ""
		}
		base := []rune(strings.TrimSuffix(name, ext))
		allowed := maxRunes - utf8.RuneCountInString(ext)
		if allowed < 1 {
			allowed = 1
		}
		if len(base) > allowed {
			base = base[:allowed]
		}
		name = string(base) + ext
	}
	// Windows reserved device names apply with or without an extension.
	base := name
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	if reservedWindowsNames[strings.ToUpper(base)] {
		name = "_" + name
	}
	return name
}

// cleanSeedList trims and de-duplicates a list of seed addresses.
func cleanSeedList(seeds []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(seeds))
	for _, s := range seeds {
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t' }) {
			v := strings.TrimSpace(part)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
