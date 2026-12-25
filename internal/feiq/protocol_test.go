package feiq

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuildAndParsePacket(t *testing.T) {
	version := BuildVersionField("aabbccddeeff")
	if version != "1_lbt6_0#128#AABBCCDDEEFF#0#0#0#4001#9" {
		t.Fatalf("BuildVersionField = %q", version)
	}
	extra := append(append([]byte{}, encodeOutbound("中文 hello")...), 0)
	extra = append(extra, encodeOutbound("群组")...)
	raw := buildPacket(version, "1780525944", "小明", "主机A", CmdSendMsg|OptSendCheck, extra)

	pkt, err := parsePacket(raw)
	if err != nil {
		t.Fatalf("parsePacket: %v", err)
	}
	if pkt.Version != version || pkt.PacketNo != "1780525944" || pkt.User != "小明" || pkt.Host != "主机A" {
		t.Fatalf("header mismatch: %+v", pkt)
	}
	if pkt.Command != CmdSendMsg|OptSendCheck || pkt.base() != CmdSendMsg || !pkt.has(OptSendCheck) || pkt.has(OptFileAttach) {
		t.Fatalf("command decode mismatch: 0x%X", pkt.Command)
	}
	if pkt.ExtraMain != "中文 hello" || pkt.ExtraExt != "群组" {
		t.Fatalf("extra mismatch: main=%q ext=%q", pkt.ExtraMain, pkt.ExtraExt)
	}
	if pkt.ExtraUTF8 {
		t.Fatalf("GBK packet flagged as UTF-8")
	}
}

func TestParsePacketKeepsColonsInExtra(t *testing.T) {
	raw := buildPacket("1", "7", "u", "h", CmdSendMsg, []byte("a:b:c:d:e:f"))
	pkt, err := parsePacket(raw)
	if err != nil {
		t.Fatalf("parsePacket: %v", err)
	}
	if pkt.ExtraMain != "a:b:c:d:e:f" {
		t.Fatalf("extra = %q", pkt.ExtraMain)
	}
	if pkt.User != "u" || pkt.Host != "h" {
		t.Fatalf("user/host = %q/%q", pkt.User, pkt.Host)
	}
}

func TestParsePacketUTF8Option(t *testing.T) {
	extra := []byte("你好 UTF-8 😀")
	raw := buildPacket("1", "8", "user", "host", CmdSendMsg|OptSendCheck|OptUTF8, extra)
	pkt, err := parsePacket(raw)
	if err != nil {
		t.Fatalf("parsePacket: %v", err)
	}
	if !pkt.ExtraUTF8 || pkt.ExtraMain != "你好 UTF-8 😀" {
		t.Fatalf("UTF-8 extra mismatch: utf8=%v main=%q", pkt.ExtraUTF8, pkt.ExtraMain)
	}
	// User/host are decoded as UTF-8 too when the option is set.
	raw = buildPacket("1", "9", "用户", "主机", CmdAnsEntry|OptUTF8, []byte("昵称\x00组\x00"))
	pkt, err = parsePacket(raw)
	if err != nil {
		t.Fatalf("parsePacket: %v", err)
	}
	if pkt.User != "用户" || pkt.Host != "主机" || pkt.ExtraMain != "昵称" || pkt.ExtraExt != "组" {
		t.Fatalf("UTF-8 header mismatch: %+v", pkt)
	}
}

func TestParsePacketRejectsMalformed(t *testing.T) {
	cases := [][]byte{
		nil,
		[]byte("no-colons"),
		[]byte("1:2:3:4:5"),
		[]byte("1:2:3:4:notanumber:extra"),
		[]byte(":2:3:4:32:extra"),
		[]byte("1::3:4:32:extra"),
		[]byte("1:2:3:4::extra"),
		[]byte("1:2:3:4:999999999999999999999:extra"),
	}
	for _, raw := range cases {
		if pkt, err := parsePacket(raw); err == nil {
			t.Errorf("parsePacket(%q) succeeded with %+v, want error", raw, pkt)
		}
	}
}

func TestGBKRoundTripAndReplacement(t *testing.T) {
	text := "中文 English 123，。！？ 飞秋兼容"
	enc := encodeOutbound(text)
	if bytes.Equal(enc, []byte(text)) {
		t.Fatalf("Chinese text was not converted to GBK")
	}
	if got := decodeInbound(enc); got != text {
		t.Fatalf("GBK round trip = %q, want %q", got, text)
	}
	// GB18030 decodes characters outside GBK; inbound must accept them.
	gb18030 := []byte{0x81, 0x35, 0xF4, 0x37} // U+1E3F? valid 4-byte GB18030 sequence
	if got := decodeInbound(gb18030); got == "" || got == string([]byte{0x81, 0x35, 0xF4, 0x37}) {
		t.Fatalf("GB18030 four-byte sequence not decoded: %q", got)
	}
	// Unsupported runes are replaced rather than failing the whole message.
	enc = encodeOutbound("表情😀完")
	got := decodeInbound(enc)
	if !strings.HasPrefix(got, "表情") || !strings.HasSuffix(got, "完") || !strings.Contains(got, "?") {
		t.Fatalf("replacement encoding lost text: %q (decoded %q)", enc, got)
	}
	if string(enc[len(enc)-2:]) != string(encodeOutbound("完")) {
		t.Fatalf("replacement encoding damaged trailing text: %q", enc)
	}
	if !bytes.Contains(enc, []byte{'?'}) {
		t.Fatalf("replacement encoding lost text: %q", enc)
	}
	if !utf8.ValidString(decodeInbound([]byte{0xff, 0xff, 'a'})) {
		t.Fatalf("malformed GB18030 did not decode to valid UTF-8")
	}
}

func TestCleanInboundText(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"plain", "你好，世界", "你好，世界"},
		{"font tag", "1 {/font;-16 0 0 0 400 0 0 0 134 0 0 2 32 微软雅黑 8404992;}", "1"},
		{"font tag no space", "正文{/font;0 0 0;}", "正文"},
		{"multiple tags", "A {/font;x;} B {/font;y;}", "A B"},
		{"image only", "/~#>64ea4edd<B~{/font;-16 0 0 0 400 0 0 0 134 0 0 2 32 微软雅黑 8404992;}", ""},
		{"image marker only", "/~#>abcd<B~", ""},
		{"image with text", "看图 /~#>abcd<B~ 这里", "看图 这里"},
		{"emoticon stays", "/:)", "/:)"},
		{"multiline", "第一行\r\n第二行\r第三行", "第一行\n第二行\n第三行"},
		{"blank", "   \n\t ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanInboundText(tc.raw); got != tc.want {
				t.Fatalf("cleanInboundText(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestBuildFileExtraMatchesWireFormat(t *testing.T) {
	name := "中文 报告:final.txt"
	extra := buildFileExtra(name, 0x1234, 0x18f0a1b2c3d)
	nul := bytes.IndexByte(extra, 0)
	if nul < 0 {
		t.Fatalf("file extra has no NUL: %q", extra)
	}
	label := decodeInbound(extra[:nul])
	if label != "[文件] "+name {
		t.Fatalf("label = %q", label)
	}
	rest := decodeInbound(extra[nul+1:])
	want := "0:中文 报告::final.txt:1234:18f0a1b2c3d:1:\x07"
	if rest != want {
		t.Fatalf("file item = %q, want %q", rest, want)
	}
	entries := parseFileEntries(extra[nul+1:], false)
	if len(entries) != 1 {
		t.Fatalf("parseFileEntries = %d entries", len(entries))
	}
	e := entries[0]
	if e.FileID != "0" || e.Name != name || e.Size != 0x1234 || e.MTime != 0x18f0a1b2c3d || !e.isRegular() {
		t.Fatalf("parsed entry = %+v", e)
	}
}

func TestParseFileEntries(t *testing.T) {
	// Regular file with extra fields, a directory, a ret-parent marker, a
	// malformed item and an item with a colon-escaped name.
	items := []string{
		"0:readme.txt:1f4:18f0a1b2c3d:1:",
		"1:文件夹:0:0:2:",
		"2:..:0:0:3:",
		"3:中文::冒号.txt:a:0:1:extra=value,more",
		"bad-item",
		"4:no-size:zz:0:1:",
		"5:big:100000000:0:1:",
	}
	var raw []byte
	for _, it := range items {
		raw = append(raw, encodeOutbound(it)...)
		raw = append(raw, 0x07)
	}
	// Trailing NULs are tolerated.
	raw = append(raw, 0, 0)
	entries := parseFileEntries(raw, false)
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(entries), entries)
	}
	if entries[0].FileID != "0" || entries[0].Name != "readme.txt" || entries[0].Size != 500 || entries[0].MTime != 0x18f0a1b2c3d {
		t.Fatalf("entry 0 = %+v", entries[0])
	}
	if entries[1].FileID != "3" || entries[1].Name != "中文:冒号.txt" || entries[1].Size != 10 || entries[1].MTime != 0 {
		t.Fatalf("entry 1 = %+v", entries[1])
	}
	if entries[2].FileID != "5" || entries[2].Size != 0x100000000 {
		t.Fatalf("entry 2 = %+v", entries[2])
	}
	// UTF-8 names with UTF8OPT.
	utf8Raw := []byte("0:中文😀.txt:5:0:1:\x07")
	entries = parseFileEntries(utf8Raw, true)
	if len(entries) != 1 || entries[0].Name != "中文😀.txt" {
		t.Fatalf("UTF-8 file entry = %+v", entries)
	}
	if got := parseFileEntries(nil, false); len(got) != 0 {
		t.Fatalf("nil list returned entries: %+v", got)
	}
}

func TestFileFieldEscaping(t *testing.T) {
	for _, name := range []string{"a:b", "a::b", "a:b:c", "普通.txt", "x"} {
		esc := escapeFileName(name)
		if unescaped := unescapeFileName(esc); unescaped != name {
			t.Errorf("escape/unescape %q -> %q -> %q", name, esc, unescaped)
		}
	}
	fields := splitFileFields("3:a::b:c:10:20:1:")
	if len(fields) != 7 || unescapeFileName(fields[1]) != "a:b" || fields[2] != "c" || fields[0] != "3" || fields[3] != "10" {
		t.Fatalf("splitFileFields = %#v", fields)
	}
}

func TestParseFileRequest(t *testing.T) {
	raw := buildPacket(mockVersion(), "55", "u", "h", CmdGetFileData, []byte("294d6:1:7d0"))
	// Feed byte by byte: incomplete prefixes must be "need more", never misparsed.
	for i := 0; i < len(raw)-1; i++ {
		// Until the third extra field starts, the request is incomplete. Once
		// it starts, a prefix such as "..:7" is already a valid offset 7 (the
		// protocol has no delimiter); it must never produce a wrong id.
		if req, st := parseFileRequest(raw[:i], false); st == reqOK {
			if req.packetID != "169174" || req.fileID != "1" || req.offset > 0x7d0 || req.offset < 0 {
				t.Fatalf("prefix %d misparsed: %+v", i, req)
			}
		} else if st == reqInvalid {
			// A truncated hex number can end in a valid digit or be empty;
			// "7d0" has no invalid prefix, so invalid here is a bug.
			t.Fatalf("prefix %d reported invalid: %q", i, raw[:i])
		}
	}
	req, st := parseFileRequest(raw, false)
	if st != reqOK {
		t.Fatalf("complete request state = %v", st)
	}
	if req.packetID != "169174" || req.fileID != "1" || req.offset != 2000 {
		t.Fatalf("parsed request = %+v", req)
	}
	// Missing offset is only accepted in lenient (EOF/timeout) mode.
	raw2 := buildPacket(mockVersion(), "56", "u", "h", CmdGetFileData, []byte("294d6:1"))
	if _, st := parseFileRequest(raw2, false); st != reqNeedMore {
		t.Fatalf("two-field request non-lenient state = %v, want needMore", st)
	}
	req, st = parseFileRequest(raw2, true)
	if st != reqOK || req.packetID != "169174" || req.fileID != "1" || req.offset != 0 {
		t.Fatalf("lenient parsed request = %+v state=%v", req, st)
	}
	// Trailing NUL/newline accepted.
	req, st = parseFileRequest(append(raw, 0, '\n'), false)
	if st != reqOK || req.offset != 2000 {
		t.Fatalf("trailing NUL request = %+v state=%v", req, st)
	}
	// GETDIRFILES is never accepted (no directory support).
	dirRaw := buildPacket(mockVersion(), "57", "u", "h", CmdGetDirFiles, []byte("294d6:0"))
	if _, st := parseFileRequest(dirRaw, true); st != reqInvalid {
		t.Fatalf("GETDIRFILES state = %v, want invalid", st)
	}
	// Non-hex ids / offsets and junk extra fields are invalid.
	bad := [][]byte{
		buildPacket(mockVersion(), "58", "u", "h", CmdGetFileData, []byte("zz:1:0")),
		buildPacket(mockVersion(), "58", "u", "h", CmdGetFileData, []byte("1:1:xyz")),
		buildPacket(mockVersion(), "58", "u", "h", CmdGetFileData, []byte("1:1:0:junk")),
		buildPacket(mockVersion(), "58", "u", "h", CmdSendMsg, []byte("1:1:0")),
		[]byte("1:58:u:h:notanumber:1:1:0"),
	}
	for _, b := range bad {
		if _, st := parseFileRequest(b, true); st != reqInvalid {
			t.Errorf("parseFileRequest(%q) state = %v, want invalid", b, st)
		}
	}
}

func TestParseRawDecimalRequestFallback(t *testing.T) {
	pid, fid, off, ok := parseRawDecimalRequest("169174:0:100")
	if !ok || pid != "169174" || fid != "0" || off != 100 {
		t.Fatalf("decimal fallback = %q %q %d %v", pid, fid, off, ok)
	}
	if _, _, _, ok := parseRawDecimalRequest("abc:0:1"); ok {
		t.Fatalf("non-decimal raw request accepted")
	}
	if pid, fid, _, ok := parseRawDecimalRequest("169174:0"); !ok || pid != "169174" || fid != "0" {
		t.Fatalf("two-field decimal fallback failed")
	}
}

func TestFormatAndParseHexID(t *testing.T) {
	if got := formatHexID("169174"); got != "294d6" {
		t.Fatalf("formatHexID = %q", got)
	}
	if got := parseHexID("294d6"); got != "169174" {
		t.Fatalf("parseHexID = %q", got)
	}
	if got := parseHexID("0"); got != "0" {
		t.Fatalf("parseHexID(0) = %q", got)
	}
	if got := parseHexID("not-hex"); got != "" {
		t.Fatalf("parseHexID(not-hex) = %q", got)
	}
}
