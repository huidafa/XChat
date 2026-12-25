package feiq

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// IPMsg / FeiQ command numbers (low 8 bits of the command word).
const (
	CmdNoOperation  uint32 = 0x00
	CmdBrEntry      uint32 = 0x01
	CmdBrExit       uint32 = 0x02
	CmdAnsEntry     uint32 = 0x03
	CmdBrAbsence    uint32 = 0x04
	CmdSendMsg      uint32 = 0x20
	CmdRecvMsg      uint32 = 0x21
	CmdGetInfo      uint32 = 0x40
	CmdSendInfo     uint32 = 0x41
	CmdGetFileData  uint32 = 0x60
	CmdReleaseFiles uint32 = 0x61
	CmdGetDirFiles  uint32 = 0x62

	// FeiQ private image transfer commands: SENDIMAGE carries 512-byte
	// fragments of an image; SENDIMAGE_DATA (0xC1) is the per-chunk ack.
	CmdSendImage     uint32 = 0xC0
	CmdSendImageData uint32 = 0xC1
)

// Option bits (upper 24 bits of the command word).
const (
	OptSendCheck  uint32 = 0x00000100
	OptFileAttach uint32 = 0x00200000
	OptUTF8       uint32 = 0x00800000
)

// File attributes (low byte of the fileattr field in an attachment list).
const (
	FileAttrRegular = 0x01
	FileAttrDir     = 0x02
)

const (
	versionPrefix = "1_lbt6_0#128#"
	versionSuffix = "#0#0#0#4001#9"
)

// BuildVersionField returns the FeiQ style version field for a 12 hex digit MAC.
// The adapter always advertises the lbt6 flavour; standard "1" is accepted on
// input and classified as IPMsg.
func BuildVersionField(mac string) string {
	return versionPrefix + strings.ToUpper(mac) + versionSuffix
}

// packet is one decoded IPMsg datagram. Extra is split at the first NUL byte
// into ExtraMain (text / nickname) and ExtraExtRaw (attachment list etc.).
type packet struct {
	Version     string
	PacketNo    string
	User        string
	Host        string
	Command     uint32
	ExtraMain   string
	ExtraExt    string
	ExtraExtRaw []byte
	ExtraUTF8   bool
}

func (p *packet) base() uint32 { return p.Command & 0xFF }

func (p *packet) has(opt uint32) bool { return p.Command&opt != 0 }

var errBadPacket = errors.New("malformed feiq packet")

// parsePacket decodes a FeiQ/IPMsg datagram. The first five ':' bytes separate
// the ASCII header fields; everything after the fifth colon is the extra
// section, decoded as UTF-8 when the UTF8 option bit is present and as
// GB18030/GBK otherwise (so inbound GBK and GB18030 both work).
func parsePacket(data []byte) (*packet, error) {
	idx := make([]int, 0, 5)
	for i := 0; i < len(data) && len(idx) < 5; i++ {
		if data[i] == ':' {
			idx = append(idx, i)
		}
	}
	if len(idx) < 5 {
		return nil, errBadPacket
	}
	version := string(data[:idx[0]])
	pktNo := strings.TrimSpace(string(data[idx[0]+1 : idx[1]]))
	cmdRaw := strings.TrimSpace(string(data[idx[3]+1 : idx[4]]))
	if version == "" || pktNo == "" || cmdRaw == "" {
		return nil, errBadPacket
	}
	cmd64, err := strconv.ParseUint(cmdRaw, 10, 32)
	if err != nil {
		return nil, errBadPacket
	}
	cmd := uint32(cmd64)
	utf8Mode := cmd&OptUTF8 != 0
	decode := decodeInbound
	if utf8Mode {
		decode = decodeUTF8
	}
	user := decode(data[idx[1]+1 : idx[2]])
	host := decode(data[idx[2]+1 : idx[3]])
	extra := data[idx[4]+1:]
	mainRaw := extra
	var extRaw []byte
	if nul := bytes.IndexByte(extra, 0); nul >= 0 {
		mainRaw = extra[:nul]
		extRaw = extra[nul+1:]
	}
	extMainRaw := extRaw
	if nul := bytes.IndexByte(extRaw, 0); nul >= 0 {
		extMainRaw = extRaw[:nul]
	}
	return &packet{
		Version:     strings.TrimSpace(version),
		PacketNo:    pktNo,
		User:        user,
		Host:        host,
		Command:     cmd,
		ExtraMain:   decode(mainRaw),
		ExtraExt:    decode(extMainRaw),
		ExtraExtRaw: extRaw,
		ExtraUTF8:   utf8Mode,
	}, nil
}

// buildPacket assembles one IPMsg packet. The returned slice is freshly
// allocated. user/host must already be free of colons/newlines; they are
// written in GBK (FeiQ's encoding) unless the UTF8 option is present in cmd,
// in which case they are written as UTF-8.
func buildPacket(version, packetNo, user, host string, cmd uint32, extra []byte) []byte {
	out := make([]byte, 0, len(version)+len(packetNo)+len(user)+len(host)+len(extra)+32)
	out = append(out, version...)
	out = append(out, ':')
	out = append(out, packetNo...)
	out = append(out, ':')
	if cmd&OptUTF8 != 0 {
		out = append(out, user...)
		out = append(out, ':')
		out = append(out, host...)
	} else {
		out = append(out, encodeOutbound(user)...)
		out = append(out, ':')
		out = append(out, encodeOutbound(host)...)
	}
	out = append(out, ':')
	out = append(out, strconv.FormatUint(uint64(cmd), 10)...)
	out = append(out, ':')
	out = append(out, extra...)
	return out
}

// encodeOutbound converts text to FeiQ's default GBK wire encoding. Runes that
// GBK cannot represent are replaced with '?' so a message is never dropped
// just because it contains, for example, an emoji.
func encodeOutbound(s string) []byte {
	if out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s)); err == nil {
		return out
	}
	var buf []byte
	for _, r := range s {
		if b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(string(r))); err == nil && len(b) > 0 {
			buf = append(buf, b...)
			continue
		}
		buf = append(buf, '?')
	}
	return buf
}

// decodeInbound decodes inbound text without the UTF8 option. GB18030 is a
// superset of GBK/GB2312, so Chinese text from FeiQ, classic IPMsg and newer
// clients decodes uniformly. Malformed sequences become U+FFFD.
func decodeInbound(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if out, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil {
		return string(out)
	}
	// Best-effort salvage: decode valid runs, replacing bad bytes.
	var sb strings.Builder
	for i := 0; i < len(b); {
		if b[i] < 0x80 {
			sb.WriteByte(b[i])
			i++
			continue
		}
		matched := false
		for _, n := range []int{4, 3, 2} {
			if i+n <= len(b) {
				if out, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b[i : i+n]); err == nil && len(out) > 0 {
					sb.Write(out)
					i += n
					matched = true
					break
				}
			}
		}
		if !matched {
			sb.WriteRune(utf8.RuneError)
			i++
		}
	}
	return sb.String()
}

func decodeUTF8(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// --- rich text / inline image handling -------------------------------------

var (
	fontTagRe   = regexp.MustCompile(`(?s)\s*\{/font;[^}]*\}`)
	inlineImgRe = regexp.MustCompile(`\s*/~#>[^<]*<B~\s*`)
)

// cleanInboundText removes FeiQ's private rich-text {/font;...;} tags and
// inline-image placeholders from an incoming text message. A message that
// consists only of an inline image marker (or is empty after cleaning) yields
// an empty string and is not stored as a text bubble.
func cleanInboundText(raw string) string {
	if raw == "" {
		return ""
	}
	s := fontTagRe.ReplaceAllString(raw, "")
	s = inlineImgRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

// --- file attachment list codec --------------------------------------------

type fileEntry struct {
	FileID string // canonical decimal id
	Name   string // unescaped wire name
	Size   int64
	MTime  int64 // milliseconds since epoch (as sent by peer)
	Attr   uint32
}

func (f fileEntry) isRegular() bool { return f.Attr&0xFF == FileAttrRegular }

// escapeFileName escapes ':' as '::' for the attachment list.
func escapeFileName(name string) string { return strings.ReplaceAll(name, ":", "::") }

// unescapeFileName reverses escapeFileName.
func unescapeFileName(name string) string { return strings.ReplaceAll(name, "::", ":") }

// splitFileFields splits a colon-separated attachment item while keeping "::"
// escapes inside a field. The returned fields retain "::" (call
// unescapeFileName on the name field).
func splitFileFields(s string) []string {
	parts := make([]string, 0, 8)
	var cur strings.Builder
	for i := 0; i < len(s); {
		if s[i] == ':' {
			if i+1 < len(s) && s[i+1] == ':' {
				cur.WriteString("::")
				i += 2
				continue
			}
			parts = append(parts, cur.String())
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(s[i])
		i++
	}
	parts = append(parts, cur.String())
	return parts
}

// parseHexInt parses a non-negative hex field, tolerating an optional 0x
// prefix, surrounding blanks and trailing NULs.
func parseHexInt(s string) (int64, error) {
	s = strings.TrimSpace(strings.TrimRight(s, "\x00"))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if s == "" {
		return 0, errors.New("empty hex field")
	}
	u, err := strconv.ParseUint(s, 16, 64)
	if err != nil || u > uint64(^uint64(0)>>1) {
		return 0, fmt.Errorf("invalid hex field %q", s)
	}
	return int64(u), nil
}

// parseDecimalID parses a file id field. FeiQ sends decimal file ids (0, 1,
// ...); a few clients use hex, so apply a hex fallback.
func parseDecimalID(s string) (int64, error) {
	s = strings.TrimSpace(strings.TrimRight(s, "\x00"))
	if s == "" {
		return 0, errors.New("empty file id")
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		if v < 0 {
			return 0, errors.New("negative file id")
		}
		return v, nil
	}
	return parseHexInt(s)
}

// parseFileEntries decodes the raw attachment list that follows the first NUL
// in a SENDMSG|FILEATTACHOPT extra section. Items are separated by 0x07 (BEL);
// each item is "fileID:name:sizehex:mtimehex:attrhex[:...]". Only regular
// files are returned; directories and malformed items are skipped.
func parseFileEntries(raw []byte, utf8Mode bool) []fileEntry {
	var out []fileEntry
	decode := decodeInbound
	if utf8Mode {
		decode = decodeUTF8
	}
	for _, chunk := range bytes.Split(raw, []byte{0x07}) {
		chunk = bytes.ReplaceAll(chunk, []byte{0}, nil)
		if len(bytes.TrimSpace(chunk)) == 0 {
			continue
		}
		text := decode(chunk)
		fields := splitFileFields(text)
		if len(fields) < 5 {
			continue
		}
		fid, err := parseDecimalID(fields[0])
		if err != nil {
			continue
		}
		name := unescapeFileName(fields[1])
		size, err := parseHexInt(fields[2])
		if err != nil || size < 0 {
			continue
		}
		mtime, err := parseHexInt(fields[3])
		if err != nil || mtime < 0 {
			mtime = 0
		}
		attr64, err := parseHexInt(fields[4])
		if err != nil || attr64 < 0 || attr64 > 0xFFFFFFFF {
			continue
		}
		ent := fileEntry{
			FileID: strconv.FormatInt(fid, 10),
			Name:   name,
			Size:   size,
			MTime:  mtime,
			Attr:   uint32(attr64),
		}
		if !ent.isRegular() {
			continue
		}
		out = append(out, ent)
	}
	return out
}

// buildFileExtra builds the extra section for one outgoing file offer:
// "[文件] name\0" + "0:name:sizehex:mtimehex:1:" + 0x07.
func buildFileExtra(name string, size, mtime int64) []byte {
	label := "[文件] " + name
	item := "0:" + escapeFileName(name) + ":" + strconv.FormatInt(size, 16) + ":" + strconv.FormatInt(mtime, 16) + ":1:"
	out := encodeOutbound(label)
	out = append(out, 0)
	out = append(out, encodeOutbound(item)...)
	out = append(out, 0x07)
	return out
}

// buildEntryExtra builds "nick\0group\0" in GBK, with an empty group.
func buildEntryExtra(nick string) []byte {
	out := encodeOutbound(nick)
	out = append(out, 0, 0)
	return out
}

// formatHexID renders a decimal id string as lowercase hex for GETFILEDATA
// style extras. Unparsable ids are passed through (they were already hex).
func formatHexID(id string) string {
	if v, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64); err == nil && v >= 0 {
		return strconv.FormatInt(v, 16)
	}
	return strings.ToLower(strings.TrimSpace(id))
}

// parseHexID interprets a request field that is hexadecimal and returns its
// canonical decimal form. If the field is not valid hex it is treated as an
// already-decimal id.
func parseHexID(s string) string {
	s = strings.TrimSpace(strings.TrimRight(s, "\x00"))
	if s == "" {
		return ""
	}
	if v, err := strconv.ParseUint(s, 16, 63); err == nil {
		return strconv.FormatUint(v, 10)
	}
	if v, err := strconv.ParseUint(s, 10, 63); err == nil {
		return strconv.FormatUint(v, 10)
	}
	return ""
}

// parseFileRequestExtra parses a GETFILEDATA extra "packetID:fileID:offset" in
// hex (all fields). It returns canonical decimal ids and the byte offset.
func parseFileRequestExtra(extra string) (packetID, fileID string, offset int64, ok bool) {
	extra = strings.TrimSpace(strings.Trim(extra, "\x00\r\n\t "))
	if extra == "" {
		return "", "", 0, false
	}
	fields := strings.Split(extra, ":")
	if len(fields) < 2 {
		return "", "", 0, false
	}
	packetID = parseHexID(fields[0])
	fileID = parseHexID(fields[1])
	if packetID == "" || fileID == "" {
		return "", "", 0, false
	}
	if len(fields) >= 3 && strings.TrimSpace(fields[2]) != "" {
		v, err := parseHexInt(fields[2])
		if err != nil || v < 0 {
			return "", "", 0, false
		}
		offset = v
	}
	return packetID, fileID, offset, true
}
