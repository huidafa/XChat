package feiq

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestBadConfigFallsBackToDefaults(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"malformed json", "{not json"},
		{"empty object", "{}"},
		{"wrong types", `{"enabled":"yes","port":1425}`},
		{"partial fields", `{"enabled":true}`},
		{"port zero", `{"enabled":true,"port":0}`},
		{"port too large", `{"enabled":true,"port":65536}`},
		{"port negative", `{"enabled":true,"port":-1}`},
		{"legacy target ignored with valid port", `{"enabled":true,"port":1426,"target":"localhost:1425"}`},
		{"json array", `[1,2,3]`},
		{"empty file", ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "feiq-compat"), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			writeTestFile(t, testConfigPath(dir), []byte(tc.data))
			e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC})
			if err != nil {
				t.Fatalf("New returned a fatal error for bad config: %v", err)
			}
			t.Cleanup(e.Stop)
			if tc.name == "legacy target ignored with valid port" {
				// Older config.json files still carry a "target" field; it is now
				// ignored and only enabled/port are kept.
				if got := e.Config(); got != (Config{Enabled: true, Port: 1426}) {
					t.Fatalf("legacy config not normalised: %+v", got)
				}
				return
			}
			if got := e.Config(); got != (Config{Enabled: false, Port: DefaultPort}) {
				t.Fatalf("bad config did not fall back to defaults: %+v", got)
			}
			st := e.Status()
			if st.Enabled || st.Running || st.Port != DefaultPort {
				t.Fatalf("status after bad config = %+v", st)
			}
			if snap := e.Snapshot(); len(snap.Peers) != 0 || len(snap.Messages) != 0 {
				t.Fatalf("snapshot after bad config not empty: %+v", snap)
			}
			if err := e.Start(); err != nil {
				t.Fatalf("Start after bad config (disabled fallback) = %v, want nil no-op", err)
			}
			if e.Status().Running {
				t.Fatalf("bad config fallback started the adapter")
			}
		})
	}

	// A valid config and a sanitised stored nickname are loaded.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "feiq-compat"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeTestFile(t, testConfigPath(dir), []byte(`{"enabled":true,"port":14250,"target":"127.0.0.1:2425","nickname":"已保存:昵称\n甲"}`))
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Stop)
	if got := e.Config(); got != (Config{Enabled: true, Port: 14250}) {
		t.Fatalf("valid config = %+v", got)
	}
	e.mu.Lock()
	nick := e.nickname
	e.mu.Unlock()
	if nick != "已保存;昵称 甲" {
		t.Fatalf("stored nickname = %q", nick)
	}
	// Nothing was sent by New.
	if st := e.Status(); st.Running || st.OnlineCount != 0 {
		t.Fatalf("New started networking: %+v", st)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func TestHistoryRecoveryRulesAndCorruptionTolerance(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	port := freePort(t)
	if err := os.MkdirAll(filepath.Join(dir, "feiq-compat"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Persisted valid config + stored nickname.
	if err := writeConfigFile(testConfigPath(dir), Config{Enabled: true, Port: port}, "恢复昵称"); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	ts := int64(1700000000000)
	peerID := "feiq:127.0.0.1"
	recs := []storedMessage{
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-text", PeerID: peerID, SenderID: "who", Direction: model.DirectionIn, Kind: model.KindText, Text: "保留的入站文字", Timestamp: ts + 1}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-pending", PeerID: peerID, SenderID: "me", Direction: model.DirectionOut, Kind: model.KindText, Text: "待确认文字", Status: model.TextPending, Timestamp: ts + 2}, PacketNo: "111"},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-delivered", PeerID: peerID, Direction: model.DirectionOut, Kind: model.KindText, Text: "已确认文字", Status: model.TextDelivered, Timestamp: ts + 3}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-text-read", PeerID: peerID, Direction: model.DirectionIn, Kind: model.KindText, Text: "已读入站文字", Read: true, Timestamp: ts + 4}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-file-pending", PeerID: peerID, Direction: model.DirectionIn, Kind: model.KindFile, Timestamp: ts + 5,
			File: &model.FileInfo{Name: `dir/子目录/待接收 文件.txt`, Size: 1000, Status: model.FilePendingAccept}}, PacketNo: "222", FileID: "7"},
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-file-receiving", PeerID: peerID, Direction: model.DirectionIn, Kind: model.KindFile, Timestamp: ts + 6,
			File: &model.FileInfo{Name: "接收中断.bin", Size: 1000, Status: model.FileReceiving, Bytes: 333}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-file-offering", PeerID: peerID, Direction: model.DirectionOut, Kind: model.KindFile, Timestamp: ts + 7,
			File: &model.FileInfo{Name: "发送中断.bin", Size: 2000, Status: model.FileOffering, Bytes: 111, SourcePath: "C:\\data\\发送中断.bin"}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-file-transferring", PeerID: peerID, Direction: model.DirectionOut, Kind: model.KindFile, Timestamp: ts + 8,
			File: &model.FileInfo{Name: "发送中.bin", Size: 3000, Status: model.FileTransferring, Bytes: 222}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-file-waiting", PeerID: peerID, Direction: model.DirectionOut, Kind: model.KindFile, Timestamp: ts + 9,
			File: &model.FileInfo{Name: "等待中.bin", Size: 3000, Status: model.FileWaiting}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-file-verifying", PeerID: peerID, Direction: model.DirectionOut, Kind: model.KindFile, Timestamp: ts + 10,
			File: &model.FileInfo{Name: "校验中.bin", Size: 3000, Status: model.FileVerifying, Bytes: 500}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-out-file-done", PeerID: peerID, Direction: model.DirectionOut, Kind: model.KindFile, Timestamp: ts + 11,
			File: &model.FileInfo{Name: "发送完成.bin", Size: 1000, Bytes: 1000, Status: model.FileDone, SavedPath: ""}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-file-failed", PeerID: peerID, Direction: model.DirectionIn, Kind: model.KindFile, Timestamp: ts + 12,
			File: &model.FileInfo{Name: "接收失败.bin", Size: 1000, Status: model.FileFailed, Bytes: 444, Error: "旧错误"}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-file-done", PeerID: peerID, Direction: model.DirectionIn, Kind: model.KindFile, Timestamp: ts + 13,
			File: &model.FileInfo{Name: "接收完成.bin", Size: 1000, Status: model.FileDone, Bytes: 1000, SavedPath: `D:\downloads\接收完成.bin`}}},
		{ChatMessage: model.ChatMessage{ID: "feiqm-in-file-cancelled", PeerID: peerID, Direction: model.DirectionIn, Kind: model.KindFile, Timestamp: ts + 14,
			File: &model.FileInfo{Name: "已取消.bin", Size: 1000, Status: model.FileCancelled}}},
	}

	var lines []string
	lines = append(lines,
		"this is not json at all",
		"",
		`{"id":"feiqm-no-direction","kind":"text","direction":"","text":"missing direction"}`,
		`{"id":"feiqm-bad-direction","kind":"text","direction":"sideways","text":"bad direction"}`,
		`{"id":"feiqm-bad-kind","kind":"voice","direction":"in","text":"bad kind"}`,
		`{"id":"feiqm-file-nil","kind":"file","direction":"in","ts":1}`,
		`{"direction":"in","kind":"text","text":"missing id"}`,
		`{"id":"feiqm-no-peer","kind":"text","direction":"in","text":"missing peer"}`,
		`{"id":"feiqm-bad-peer","peer_id":"feiq:not-an-ip","kind":"text","direction":"in","text":"bad peer"}`,
	)
	for i, rec := range recs {
		lines = append(lines, mustJSON(t, rec))
		if i == 2 {
			// duplicate ID later in the file must be skipped
			lines = append(lines, mustJSON(t, rec))
		}
		if i == 5 {
			lines = append(lines, "{truncated json", "")
		}
	}
	lines = append(lines, "trailing garbage")
	writeTestFile(t, testHistoryPath(dir), []byte(strings.Join(lines, "\n")))

	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Targets: func() []string { return []string{mock.target()} }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	t.Cleanup(e.Stop)
	if got := e.Config(); got != (Config{Enabled: true, Port: port}) {
		t.Fatalf("loaded config = %+v", got)
	}
	e.mu.Lock()
	nick := e.nickname
	e.mu.Unlock()
	if nick != "恢复昵称" {
		t.Fatalf("loaded nickname = %q", nick)
	}
	snap := e.Snapshot()
	if len(snap.Peers) != 1 || snap.Peers[0].ID != peerID || snap.Peers[0].Name != "127.0.0.1" || snap.Peers[0].Online || snap.Peers[0].Addr != mock.target() {
		t.Fatalf("peers after recovery = %+v", snap.Peers)
	}
	if len(snap.Messages) != len(recs) {
		t.Fatalf("recovered %d messages, want %d", len(snap.Messages), len(recs))
	}
	byID := make(map[string]*model.ChatMessage, len(snap.Messages))
	for i, m := range snap.Messages {
		byID[m.ID] = m
		if m.ID != recs[i].ID {
			t.Fatalf("message order changed at %d: %q, want %q", i, m.ID, recs[i].ID)
		}
		wantSender := peerID
		if m.Direction == model.DirectionOut {
			wantSender = selfID
		}
		if m.PeerID != peerID || m.SenderID != wantSender {
			t.Fatalf("message %s not re-associated: peer=%q sender=%q", m.ID, m.PeerID, m.SenderID)
		}
	}
	expectText := func(id, status string, read bool) {
		t.Helper()
		m := byID[id]
		if m == nil {
			t.Fatalf("message %s missing", id)
		}
		if m.Kind != model.KindText || m.Status != status || m.Read != read {
			t.Fatalf("message %s = kind %q status %q read %v, want text/%q/%v", id, m.Kind, m.Status, m.Read, status, read)
		}
	}
	expectText("feiqm-in-text", "", false)
	expectText("feiqm-out-pending", model.TextFailed, false)
	expectText("feiqm-out-delivered", model.TextDelivered, false)
	expectText("feiqm-in-text-read", "", true)

	expectFile := func(id, status string, bytes int64, savedPath, errText string) *model.FileInfo {
		t.Helper()
		m := byID[id]
		if m == nil || m.File == nil {
			t.Fatalf("file message %s missing", id)
		}
		f := m.File
		if f.Status != status || f.Bytes != bytes || f.SavedPath != savedPath || (errText == "" && f.Error != "") || (errText != "" && f.Error != errText) {
			t.Fatalf("file message %s = %+v, want status=%q bytes=%d saved=%q err=%q", id, f, status, bytes, savedPath, errText)
		}
		return f
	}
	pending := expectFile("feiqm-in-file-pending", model.FilePendingAccept, 0, "", "")
	if pending.Name != "待接收 文件.txt" || pending.Size != 1000 {
		t.Fatalf("pending_accept file after recovery = %+v (name should be sanitised)", pending)
	}
	expectFile("feiqm-in-file-receiving", model.FileFailed, 333, "", "上次传输未完成，请重试")
	expectFile("feiqm-out-file-offering", model.FileFailed, 111, "", "上次传输未完成，请重试")
	expectFile("feiqm-out-file-transferring", model.FileFailed, 222, "", "上次传输未完成，请重试")
	expectFile("feiqm-out-file-waiting", model.FileFailed, 0, "", "上次传输未完成，请重试")
	expectFile("feiqm-out-file-verifying", model.FileFailed, 500, "", "上次传输未完成，请重试")
	expectFile("feiqm-out-file-done", model.FileDone, 1000, "", "")
	expectFile("feiqm-in-file-failed", model.FileFailed, 444, "", "旧错误")
	expectFile("feiqm-in-file-done", model.FileDone, 1000, `D:\downloads\接收完成.bin`, "")
	expectFile("feiqm-in-file-cancelled", model.FileCancelled, 0, "", "")
	if fm := byID["feiqm-in-file-receiving"]; fm.File.Size != 1000 || fm.File.Name != "接收中断.bin" {
		t.Fatalf("recovered receiving file metadata = %+v", fm.File)
	}

	// Metadata needed to resume an accepted download survives: packet 222, file 7.
	stored := storedMessageByID(t, e, "feiqm-in-file-pending")
	if stored.PacketNo != "222" || stored.FileID != "7" {
		t.Fatalf("recovered pending_accept metadata = packet %q file %q", stored.PacketNo, stored.FileID)
	}
	// The recovered history file was rewritten: no corrupt lines, no in-flight
	// states, plain valid JSON lines, protocol metadata preserved.
	recoveredJSON := readHistoryLines(t, dir)
	if len(recoveredJSON) != len(recs) {
		t.Fatalf("rewritten history has %d lines, want %d", len(recoveredJSON), len(recs))
	}
	joined := strings.Join(recoveredJSON, "\n")
	for _, bad := range []string{"not json", "truncated", "trailing garbage", `"status":"pending"`, `"status":"offering"`, `"status":"transferring"`, `"status":"receiving"`, `"status":"waiting"`, `"status":"verifying"`} {
		if strings.Contains(joined, bad) {
			t.Fatalf("rewritten history still contains %q:\n%s", bad, joined)
		}
	}
	reloaded := make([]storedMessage, 0, len(recoveredJSON))
	for _, line := range recoveredJSON {
		var sm storedMessage
		if err := json.Unmarshal([]byte(line), &sm); err != nil {
			t.Fatalf("rewritten history line invalid: %v: %q", err, line)
		}
		reloaded = append(reloaded, sm)
	}
	var pendingRec *storedMessage
	for i := range reloaded {
		if reloaded[i].ID == "feiqm-in-file-pending" {
			pendingRec = &reloaded[i]
		}
	}
	if pendingRec == nil || pendingRec.PacketNo != "222" || pendingRec.FileID != "7" || pendingRec.File == nil || pendingRec.File.Status != model.FilePendingAccept {
		t.Fatalf("pending_accept not persisted with metadata: %+v", pendingRec)
	}

	// A second New over the rewritten history is idempotent.
	e2, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC})
	if err != nil {
		t.Fatalf("second New: %v", err)
	}
	tuneEngine(e2)
	t.Cleanup(e2.Stop)
	if snap2 := e2.Snapshot(); len(snap2.Messages) != len(recs) {
		t.Fatalf("second load has %d messages, want %d", len(snap2.Messages), len(recs))
	}

	// Starting the recovered engine lets the preserved pending_accept file be
	// accepted using the metadata loaded from history (fileID 7, packet 222).
	if err := e.Start(); err != nil {
		t.Fatalf("Start recovered engine: %v", err)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.pkt.User != "恢复昵称" {
		t.Fatalf("recovered engine BR_ENTRY = %s", describePacket(entry.pkt, entry.raw))
	}
	mock.sendAnsEntry(t, port, "9210", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "recovered peer online", func(p Peer) bool { return p.Online })
	payload := patternBytes(1000, 91)
	saveDir := t.TempDir()
	ch := mock.serveFileAsync(payload, serveOpts{})
	if err := e.AcceptFile("feiqm-in-file-pending", saveDir); err != nil {
		t.Fatalf("AcceptFile recovered pending_accept: %v", err)
	}
	done := waitMessage(t, e, "feiqm-in-file-pending", 5*time.Second, "recovered pending_accept done", func(m *model.ChatMessage) bool {
		return m.File.Status == model.FileDone
	})
	res := <-ch
	if res.err != nil {
		t.Fatalf("mock serve recovered: %v", res.err)
	}
	if res.req == nil || res.req.packetID != "222" || res.req.fileID != "7" || res.req.offset != 0 {
		t.Fatalf("recovered GETFILEDATA request = %+v, want packet 222 file 7 offset 0", res.req)
	}
	if done.File.SavedPath != filepath.Join(saveDir, "待接收 文件.txt") || !bytes.Equal(readTestFile(t, done.File.SavedPath), payload) {
		t.Fatalf("recovered file saved incorrectly: %+v", done.File)
	}

	if err := e.ApplyConfig(Config{Enabled: false, Port: port}); err != nil {
		t.Fatalf("disable recovered engine: %v", err)
	}
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit {
		t.Fatalf("recovered engine disable bye = %s", describePacket(bye.pkt, bye.raw))
	}
	if snap := e.Snapshot(); len(snap.Peers) != 0 || len(snap.Messages) != 0 {
		t.Fatalf("disabled snapshot not empty: %+v", snap)
	}
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("re-enable recovered engine: %v", err)
	}
	_ = mock.expectUDP(t, 2*time.Second) // BR_ENTRY
	if snap := e.Snapshot(); len(snap.Messages) != len(recs) {
		t.Fatalf("re-enabled snapshot has %d messages, want %d", len(snap.Messages), len(recs))
	}
}

func TestHistoryOnlyGarbageAndMissingFile(t *testing.T) {
	// Missing history file.
	dir := t.TempDir()
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Stop)
	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("missing history produced %d messages", got)
	}
	// Garbage-only history file.
	dir2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir2, "feiq-compat"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeTestFile(t, testHistoryPath(dir2), []byte("garbage\n{}\n{\"id\":\"\"}\nnull\n"))
	e2, err := New(Options{DataDir: dir2, Logger: testLogger(), MAC: testMAC})
	if err != nil {
		t.Fatalf("New garbage history: %v", err)
	}
	t.Cleanup(e2.Stop)
	if got := len(e2.Snapshot().Messages); got != 0 {
		t.Fatalf("garbage history produced %d messages", got)
	}
}

// stripGoComments removes // and /* */ comments so static checks look at code
// only (the package docs deliberately mention that it never broadcasts).
func stripGoComments(src string) string {
	var b strings.Builder
	inLine, inBlock := false, false
	inStr, inRaw := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inLine {
			if c == '\n' {
				inLine = false
				b.WriteByte(c)
			}
			continue
		}
		if inBlock {
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if inStr {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if inRaw {
			b.WriteByte(c)
			if c == '`' {
				inRaw = false
			}
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLine = true
				i++
				continue
			}
			if src[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
		}
		if c == '"' {
			inStr = true
		} else if c == '`' {
			inRaw = true
		}
		b.WriteByte(c)
	}
	return b.String()
}

// TestNoBroadcastNoScanAndCoreIsolation is a static guard over the production
// sources: no broadcast/multicast/discovery APIs or addresses, no imports of
// the XChat core outside the shared data model, and exactly the expected
// dial/write/listen call sites (all aimed at the single configured target or
// the explicit 0.0.0.0 bind).
func TestNoBroadcastNoScanAndCoreIsolation(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	forbidden := []string{
		"255.255.255.255", "IPv4bcast", "ListenMulticastUDP", "SetBroadcast",
		"DialUDP", "net.Broadcast", "224.0.0.0", "239.0.0.0", "239.255.255.250",
		"ff02::", "ff02::1", "multicast", "broadcast", "Multicast", "Broadcast",
		"组播", "广播", "网段扫描", "自动发现",
	}
	pkgImports := regexp.MustCompile(`"qingchat/internal/[a-z]+"`)
	dialCall := regexp.MustCompile(`\.Dial(?:Context|Timeout)?\(`)
	listenCall := regexp.MustCompile(`net\.(?:ListenUDP|ListenTCP|Listen)\(`)
	writeUDP := regexp.MustCompile(`WriteToUDP\(`)
	var source strings.Builder
	fileCount := 0
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fileCount++
		raw, rerr := os.ReadFile(name)
		if rerr != nil {
			t.Fatalf("read %s: %v", name, rerr)
		}
		clean := stripGoComments(string(raw))
		source.WriteString("\n// file: " + name + "\n")
		source.WriteString(clean)

		lower := strings.ToLower(clean)
		for _, bad := range forbidden {
			if strings.Contains(lower, strings.ToLower(bad)) {
				t.Errorf("%s contains forbidden broadcast/scan token %q in code (not comment)", name, bad)
			}
		}
		for _, m := range pkgImports.FindAllString(clean, -1) {
			if m != `"qingchat/internal/model"` {
				t.Errorf("%s imports %s; the adapter may only share the data model, not core/store/protocol/ui", name, m)
			}
		}
	}
	if fileCount < 5 {
		t.Fatalf("only scanned %d source files; expected the full adapter", fileCount)
	}
	src := source.String()
	// Exactly one outbound dial site, and it dials the validated target only.
	dials := dialCall.FindAllStringIndex(src, -1)
	if len(dials) != 1 {
		t.Fatalf("expected exactly 1 Dial call site in production code, found %d", len(dials))
	}
	lineStart := strings.LastIndexByte(src[:dials[0][0]], '\n') + 1
	lineEnd := strings.IndexByte(src[dials[0][0]:], '\n')
	if lineEnd < 0 {
		lineEnd = len(src) - dials[0][0]
	}
	dialLine := src[lineStart : dials[0][0]+lineEnd]
	if !strings.Contains(dialLine, "target") || !strings.Contains(dialLine, `"tcp4"`) {
		t.Fatalf("dial site is not clearly bound to the configured target: %q", strings.TrimSpace(dialLine))
	}
	// Listen calls exist only in bindSockets and bind the wildcard IPv4 address.
	listens := listenCall.FindAllStringIndex(src, -1)
	if len(listens) != 2 {
		t.Fatalf("expected exactly 2 listen call sites (UDP+TCP in bindSockets), found %d", len(listens))
	}
	bindAt := strings.Index(src, "func bindSockets(")
	if bindAt < 0 {
		t.Fatal("bindSockets not found")
	}
	bindEnd := strings.Index(src[bindAt:], "\n}\n")
	if bindEnd < 0 {
		bindEnd = len(src) - bindAt
	}
	for _, idx := range listens {
		if idx[0] < bindAt || idx[0] > bindAt+bindEnd {
			t.Fatalf("listen call outside bindSockets at offset %d", idx[0])
		}
	}
	bindBody := src[bindAt : bindAt+bindEnd]
	if strings.Count(bindBody, "net.IPv4zero") != 2 {
		t.Fatalf("bindSockets must bind 0.0.0.0 (net.IPv4zero) for both sockets:\n%s", bindBody)
	}
	// A single UDP write helper; every send path funnels through it to the
	// captured target address (no WriteToUDP to arbitrary sources anywhere).
	writes := writeUDP.FindAllStringIndex(src, -1)
	if len(writes) != 1 {
		t.Fatalf("expected exactly 1 WriteToUDP call site in production code, found %d", len(writes))
	}
	writeAt := strings.Index(src, "func writeUDP(")
	if writeAt < 0 || writes[0][0] < writeAt || writes[0][0] > writeAt+400 {
		t.Fatalf("WriteToUDP is not confined to the writeUDP helper")
	}
}
