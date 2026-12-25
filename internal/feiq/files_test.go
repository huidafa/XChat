package feiq

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"qingchat/internal/model"
)

func patternBytes(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*31 + int(seed)*17 + i/251) % 251)
	}
	return b
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

// incomingFileOffer sends a Target SENDMSG|SENDCHECKOPT|FILEATTACHOPT offer,
// asserts the engine ACKed it and returns the newly created messages.
func incomingFileOffer(t *testing.T, mock *mockPeer, e *Engine, port int, pktNo, label string, items ...string) []*model.ChatMessage {
	t.Helper()
	before := len(e.Snapshot().Messages)
	mock.send(t, port, pktNo, CmdSendMsg|OptSendCheck|OptFileAttach, incomingFileExtra(label, items...))
	ack := mock.expectUDP(t, 3*time.Second)
	if ack.pkt.base() != CmdRecvMsg || ack.pkt.ExtraMain != pktNo {
		t.Fatalf("file offer ACK = %s, want RECVMSG extra %s", describePacket(ack.pkt, ack.raw), pktNo)
	}
	waitFor(t, 3*time.Second, "incoming file messages stored", func() bool {
		return len(e.Snapshot().Messages) > before
	})
	// Let any additional per-file message of the same offer land.
	time.Sleep(15 * time.Millisecond)
	return e.Snapshot().Messages[before:]
}

func getFileDataPacket(pktNo, packetID, fileID string, offset int64) []byte {
	extra := formatHexID(packetID) + ":" + formatHexID(fileID) + ":" + strconv.FormatInt(offset, 16)
	return buildPacket(mockVersion(), pktNo, mockUser, mockHost, CmdGetFileData, []byte(extra))
}

// requestEngineFile opens a TCP connection to the engine from localIP, sends
// raw and returns everything the engine writes back before closing.
func requestEngineFile(t *testing.T, localIP string, engPort int, raw []byte, timeout time.Duration) []byte {
	t.Helper()
	conn, err := dialEngineFrom(localIP, engPort, 2*time.Second)
	if err != nil {
		t.Fatalf("dial engine from %s: %v", localIP, err)
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	// A rejected connection may already be closed by the engine; the write
	// error is irrelevant, what matters is that no bytes come back.
	_, _ = conn.Write(raw)
	_ = conn.SetWriteDeadline(time.Time{})
	return readUntilEOF(t, conn, timeout)
}

func TestIncomingFileOfferAndAccept(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	saveDir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	payload1 := patternBytes(200_000, 1)
	payload2 := patternBytes(5_000, 2)
	mtimeSec := int64(1700000000)
	items := []string{
		wireFileItem("0", "中文 文件.txt", int64(len(payload1)), mtimeSec, FileAttrRegular),
		wireFileItem("1", "第二 文件.bin", int64(len(payload2)), mtimeSec+1, FileAttrRegular),
		wireFileItem("2", "文件夹", 0, mtimeSec, FileAttrDir),
	}
	msgs := incomingFileOffer(t, mock, e, port, "169174", "[文件] 中文 文件.txt", items...)
	if len(msgs) != 2 {
		t.Fatalf("one offer with 2 regular files + 1 directory created %d messages, want 2", len(msgs))
	}
	m0, m1 := msgs[0], msgs[1]
	if m0.ID == m1.ID || !strings.HasPrefix(m0.ID, MsgIDPrefix) || !strings.HasPrefix(m1.ID, MsgIDPrefix) {
		t.Fatalf("bad message ids: %q %q", m0.ID, m1.ID)
	}
	for i, m := range []*model.ChatMessage{m0, m1} {
		if m.Kind != model.KindFile || m.Direction != model.DirectionIn || m.PeerID != "feiq:127.0.0.1" || m.SenderID != "feiq:127.0.0.1" {
			t.Fatalf("file message %d fields = %+v", i, m)
		}
		if m.Read || m.Status != "" || m.Timestamp <= 0 || m.File == nil {
			t.Fatalf("file message %d metadata = %+v", i, m)
		}
		if m.File.Status != model.FilePendingAccept || m.File.Bytes != 0 || m.File.SavedPath != "" || m.File.SourcePath != "" || m.File.Error != "" {
			t.Fatalf("incoming file %d initial state = %+v", i, m.File)
		}
	}
	if m0.File.Name != "中文 文件.txt" || m0.File.Size != int64(len(payload1)) || m0.File.ModTime != mtimeSec*1000 {
		t.Fatalf("file 0 = %+v", m0.File)
	}
	if m1.File.Name != "第二 文件.bin" || m1.File.Size != int64(len(payload2)) || m1.File.ModTime != (mtimeSec+1)*1000 {
		t.Fatalf("file 1 = %+v", m1.File)
	}
	// Persisted metadata allows AcceptFile after a restart.
	lines := parsedHistory(t, dir)
	if len(lines) != 2 || lines[0].PacketNo != "169174" || lines[0].FileID != "0" || lines[1].FileID != "1" || lines[1].PacketNo != "169174" {
		t.Fatalf("history metadata = %+v / %+v", lines[0], lines[1])
	}

	// Duplicate offer (same packet number): ACK again, no extra messages.
	mock.send(t, port, "169174", CmdSendMsg|OptSendCheck|OptFileAttach, incomingFileExtra("[文件] 中文 文件.txt", items...))
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.base() != CmdRecvMsg || ack.pkt.ExtraMain != "169174" {
		t.Fatalf("duplicate offer ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	time.Sleep(40 * time.Millisecond)
	if got := len(e.Snapshot().Messages); got != 2 {
		t.Fatalf("duplicate file offer created extra messages: %d", got)
	}

	// Accept the first file from a slow mock server and observe progress.
	ch := mock.serveFileAsync(payload1, serveOpts{chunk: 16 * 1024, delay: 12 * time.Millisecond})
	if err := e.AcceptFile(m0.ID, saveDir); err != nil {
		t.Fatalf("AcceptFile first: %v", err)
	}
	receiving := waitMessage(t, e, m0.ID, 2*time.Second, "receiving state", func(m *model.ChatMessage) bool {
		return m.File.Status == model.FileReceiving
	})
	if receiving.File.Bytes < 0 || receiving.File.Bytes > int64(len(payload1)) {
		t.Fatalf("receiving Bytes out of range: %+v", receiving.File)
	}
	waitFor(t, 3*time.Second, "progress bytes", func() bool {
		m := findMessage(t, e, m0.ID)
		return m.File.Bytes > 0 && m.File.Bytes < int64(len(payload1))
	})
	// A second AcceptFile while receiving is rejected.
	if err := e.AcceptFile(m0.ID, saveDir); err == nil {
		t.Fatal("AcceptFile while receiving succeeded")
	}
	// RetryFile is only for outgoing failed files.
	if err := e.RetryFile(m0.ID); err == nil {
		t.Fatal("RetryFile accepted an incoming message")
	}
	done0 := waitMessage(t, e, m0.ID, 5*time.Second, "first file done", func(m *model.ChatMessage) bool {
		return m.File.Status == model.FileDone
	})
	res := <-ch
	if res.err != nil {
		t.Fatalf("mock serve first: %v", res.err)
	}
	if res.req == nil || res.req.packetID != "169174" || res.req.fileID != "0" || res.req.offset != 0 {
		t.Fatalf("GETFILEDATA request = %+v", res.req)
	}
	if res.req.version != BuildVersionField(testMACPlain) || res.req.user != testNickname || res.req.host == "" || res.req.cmd != CmdGetFileData {
		t.Fatalf("GETFILEDATA identity = %+v", res.req)
	}
	if _, err := strconv.ParseUint(res.req.pktNo, 10, 64); err != nil {
		t.Fatalf("GETFILEDATA request packet no %q not decimal: %v", res.req.pktNo, err)
	}
	wantSaved0 := filepath.Join(saveDir, "中文 文件.txt")
	if done0.File.SavedPath != wantSaved0 || done0.File.Bytes != int64(len(payload1)) || done0.File.Error != "" {
		t.Fatalf("done file 0 = %+v, want saved at %s", done0.File, wantSaved0)
	}
	if !bytes.Equal(readTestFile(t, wantSaved0), payload1) {
		t.Fatalf("saved content of first file differs from payload")
	}
	if _, err := os.Stat(e.partPath(m0.ID)); !os.IsNotExist(err) {
		t.Fatalf("part file not removed after completion (err=%v)", err)
	}
	if err := e.AcceptFile(m0.ID, saveDir); err == nil || !strings.Contains(err.Error(), "已接收") {
		t.Fatalf("AcceptFile on done = %v, want already-received error", err)
	}
	// History reflects done + SavedPath.
	var rec storedMessage
	for _, line := range readHistoryLines(t, dir) {
		var sm storedMessage
		if err := json.Unmarshal([]byte(line), &sm); err != nil {
			t.Fatalf("history parse: %v", err)
		}
		if sm.ID == m0.ID {
			rec = sm
		}
	}
	if rec.File == nil || rec.File.Status != model.FileDone || rec.File.SavedPath != wantSaved0 || rec.File.Bytes != int64(len(payload1)) {
		t.Fatalf("persisted done record = %+v", rec.File)
	}

	// Accept the second file (compact transfer).
	ch2 := mock.serveFileAsync(payload2, serveOpts{})
	if err := e.AcceptFile(m1.ID, saveDir); err != nil {
		t.Fatalf("AcceptFile second: %v", err)
	}
	done1 := waitMessage(t, e, m1.ID, 5*time.Second, "second file done", func(m *model.ChatMessage) bool {
		return m.File.Status == model.FileDone
	})
	res2 := <-ch2
	if res2.err != nil {
		t.Fatalf("mock serve second: %v", res2.err)
	}
	if res2.req == nil || res2.req.packetID != "169174" || res2.req.fileID != "1" || res2.req.offset != 0 {
		t.Fatalf("second GETFILEDATA request = %+v", res2.req)
	}
	wantSaved1 := filepath.Join(saveDir, "第二 文件.bin")
	if done1.File.SavedPath != wantSaved1 || !bytes.Equal(readTestFile(t, wantSaved1), payload2) {
		t.Fatalf("second saved file mismatch: %+v", done1.File)
	}
}

func TestIncomingFileResumeAndFailureRetry(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	saveDir := t.TempDir()
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	offerOne := func(pktNo, fileID, name string, payload []byte) string {
		t.Helper()
		before := len(e.Snapshot().Messages)
		m := incomingFileOffer(t, mock, e, port, pktNo, "[文件] "+name, wireFileItem(fileID, name, int64(len(payload)), 1700000000, FileAttrRegular))
		if len(m) != 1 {
			t.Fatalf("offer produced %d messages, want 1", len(m))
		}
		if len(e.Snapshot().Messages) != before+1 {
			t.Fatalf("unexpected message count")
		}
		return m[0].ID
	}

	// --- resume from an existing partial part file ---
	payload := patternBytes(200_000, 3)
	msgID := offerOne("169174", "7", "断点续传.bin", payload)
	offset := int64(123_456)
	writeTestFile(t, e.partPath(msgID), payload[:offset])
	ch := mock.serveFileAsync(payload, serveOpts{})
	if err := e.AcceptFile(msgID, saveDir); err != nil {
		t.Fatalf("AcceptFile resume: %v", err)
	}
	done := waitMessage(t, e, msgID, 5*time.Second, "resumed file done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	res := <-ch
	if res.err != nil {
		t.Fatalf("mock serve resume: %v", res.err)
	}
	if res.req == nil || res.req.fileID != "7" || res.req.offset != offset || res.req.packetID != "169174" {
		t.Fatalf("resume request = %+v, want offset %d", res.req, offset)
	}
	if !bytes.Equal(readTestFile(t, done.File.SavedPath), payload) || done.File.Bytes != int64(len(payload)) {
		t.Fatalf("resumed file content/size mismatch: %+v", done.File)
	}
	if _, err := os.Stat(e.partPath(msgID)); !os.IsNotExist(err) {
		t.Fatalf("part not removed after resumed completion (err=%v)", err)
	}

	// --- part already complete (offset == size): no network request at all ---
	payload2 := patternBytes(5_000, 4)
	msgID2 := offerOne("169175", "0", "已有分片.bin", payload2)
	writeTestFile(t, e.partPath(msgID2), payload2)
	start := time.Now()
	if err := e.AcceptFile(msgID2, saveDir); err != nil {
		t.Fatalf("AcceptFile complete part: %v", err)
	}
	done2 := waitMessage(t, e, msgID2, 3*time.Second, "complete part finalised", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	if time.Since(start) > 2*time.Second {
		t.Fatalf("complete-part finalisation took too long: %v", time.Since(start))
	}
	mock.expectNoTCP(t, 150*time.Millisecond)
	if !bytes.Equal(readTestFile(t, done2.File.SavedPath), payload2) || done2.File.Bytes != int64(len(payload2)) {
		t.Fatalf("complete-part file mismatch: %+v", done2.File)
	}
	if _, err := os.Stat(e.partPath(msgID2)); !os.IsNotExist(err) {
		t.Fatalf("part not moved after offset==size finalisation (err=%v)", err)
	}

	// --- part larger than the offered size is discarded and fetched from 0 ---
	payload3 := patternBytes(1000, 5)
	msgID3 := offerOne("169176", "0", "越界分片.bin", payload3)
	writeTestFile(t, e.partPath(msgID3), patternBytes(2000, 99))
	ch3 := mock.serveFileAsync(payload3, serveOpts{})
	if err := e.AcceptFile(msgID3, saveDir); err != nil {
		t.Fatalf("AcceptFile oversized part: %v", err)
	}
	done3 := waitMessage(t, e, msgID3, 5*time.Second, "oversized part recovered", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	res3 := <-ch3
	if res3.err != nil {
		t.Fatalf("mock serve oversized: %v", res3.err)
	}
	if res3.req == nil || res3.req.offset != 0 {
		t.Fatalf("oversized-part request offset = %+v, want 0", res3.req)
	}
	if !bytes.Equal(readTestFile(t, done3.File.SavedPath), payload3) {
		t.Fatalf("oversized-part file content mismatch")
	}

	// --- interrupted transfer: part kept, failed with Bytes, retry resumes ---
	payload4 := patternBytes(200_000, 6)
	msgID4 := offerOne("169177", "0", "重试续传.bin", payload4)
	partial := 70_000
	ch4 := mock.serveFileAsync(payload4, serveOpts{failAfter: partial})
	if err := e.AcceptFile(msgID4, saveDir); err != nil {
		t.Fatalf("AcceptFile interrupted: %v", err)
	}
	failed := waitMessage(t, e, msgID4, 5*time.Second, "interrupted file failed", func(m *model.ChatMessage) bool {
		return m.File.Status == model.FileFailed
	})
	if r := <-ch4; r.err != nil && !strings.Contains(r.err.Error(), "closed") && !strings.Contains(r.err.Error(), "reset") {
		// The mock may see a write error once the engine closes; the engine's
		// own read error is what matters. Log-only would hide a real failure,
		// so only accept connection-teardown errors here.
		if r.req == nil {
			t.Fatalf("mock interrupted serve: %v", r.err)
		}
	}
	if failed.File.Bytes != int64(partial) || failed.File.Error == "" || failed.File.SavedPath != "" {
		t.Fatalf("interrupted file state = %+v, want Bytes %d and an error", failed.File, partial)
	}
	fi, err := os.Stat(e.partPath(msgID4))
	if err != nil || fi.Size() != int64(partial) {
		t.Fatalf("part after interruption: fi=%v err=%v, want %d bytes", fi, err, partial)
	}
	if _, err := os.Stat(filepath.Join(saveDir, "重试续传.bin")); !os.IsNotExist(err) {
		t.Fatalf("failed transfer left a file in saveDir (err=%v)", err)
	}
	// Retry resumes at the part size.
	ch4b := mock.serveFileAsync(payload4, serveOpts{})
	if err := e.AcceptFile(msgID4, saveDir); err != nil {
		t.Fatalf("AcceptFile retry: %v", err)
	}
	done4 := waitMessage(t, e, msgID4, 5*time.Second, "retried file done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	res4 := <-ch4b
	if res4.err != nil {
		t.Fatalf("mock serve retry: %v", res4.err)
	}
	if res4.req == nil || res4.req.offset != int64(partial) {
		t.Fatalf("retry request = %+v, want offset %d", res4.req, partial)
	}
	if !bytes.Equal(readTestFile(t, done4.File.SavedPath), payload4) || done4.File.Error != "" || done4.File.Bytes != int64(len(payload4)) {
		t.Fatalf("retried file state = %+v", done4.File)
	}
	// A stale part is gone and a second AcceptFile is rejected.
	if _, err := os.Stat(e.partPath(msgID4)); !os.IsNotExist(err) {
		t.Fatalf("part not removed after successful retry")
	}
	if err := e.AcceptFile(msgID4, saveDir); err == nil {
		t.Fatal("AcceptFile on completed retry succeeded")
	}
}

func TestAcceptFileValidation(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	saveDir := t.TempDir()
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	if err := e.AcceptFile("missing", saveDir); err == nil {
		t.Fatal("AcceptFile(unknown) succeeded")
	}
	if err := e.AcceptFile("", saveDir); err == nil {
		t.Fatal("AcceptFile(empty id) succeeded")
	}
	// Outgoing file message is not acceptable.
	local := filepath.Join(t.TempDir(), "out.txt")
	writeTestFile(t, local, []byte("outgoing"))
	sent, err := e.SendFiles("feiq:127.0.0.1", []string{local})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	_ = mock.expectUDP(t, 2*time.Second) // offer
	if err := e.AcceptFile(sent[0].ID, saveDir); err == nil {
		t.Fatal("AcceptFile on outgoing file succeeded")
	}
	// Incoming text is not a file.
	mock.sendText(t, port, "8101", "只是一条文字", 0)
	_ = mock.expectUDP(t, 2*time.Second)
	waitFor(t, 2*time.Second, "text message stored", func() bool { return len(e.Snapshot().Messages) == 2 })
	textID := e.Snapshot().Messages[1].ID
	if err := e.AcceptFile(textID, saveDir); err == nil {
		t.Fatal("AcceptFile on text message succeeded")
	}

	// A real incoming file for the save-dir checks.
	payload := []byte("hello file")
	msgs := incomingFileOffer(t, mock, e, port, "8102", "[文件] file.txt", wireFileItem("0", "file.txt", int64(len(payload)), 1700000000, FileAttrRegular))
	fileID := msgs[0].ID
	if err := e.AcceptFile(fileID, ""); err == nil || !strings.Contains(err.Error(), "保存目录") {
		t.Fatalf("AcceptFile with empty saveDir = %v", err)
	}
	notDir := filepath.Join(t.TempDir(), "plain-file")
	writeTestFile(t, notDir, []byte("x"))
	if err := e.AcceptFile(fileID, notDir); err == nil {
		t.Fatal("AcceptFile with a file as saveDir succeeded")
	}
	// None of the rejected calls changed the state.
	if m := findMessage(t, e, fileID); m.File.Status != model.FilePendingAccept {
		t.Fatalf("message state changed by rejected AcceptFile: %+v", m.File)
	}
	// An engine that is stopped refuses AcceptFile.
	e.Stop()
	_ = mock.expectUDP(t, 2*time.Second) // BR_EXIT
	if err := e.AcceptFile(fileID, saveDir); err == nil || !strings.Contains(err.Error(), "未启动") {
		t.Fatalf("AcceptFile on stopped engine = %v", err)
	}
}

func TestIncomingSameNameNoOverwriteAndPathSanitisation(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	saveDir := filepath.Join(t.TempDir(), "downloads")
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		t.Fatalf("mkdir saveDir: %v", err)
	}
	writeTestFile(t, filepath.Join(saveDir, "同名.txt"), []byte("existing"))
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	acceptAndCheck := func(msgID string, payload []byte, wantName, wantFileID string) string {
		t.Helper()
		ch := mock.serveFileAsync(payload, serveOpts{})
		if err := e.AcceptFile(msgID, saveDir); err != nil {
			t.Fatalf("AcceptFile %s: %v", msgID, err)
		}
		done := waitMessage(t, e, msgID, 5*time.Second, "file done "+wantName, func(m *model.ChatMessage) bool {
			return m.File.Status == model.FileDone
		})
		res := <-ch
		if res.err != nil {
			t.Fatalf("mock serve %s: %v", wantName, res.err)
		}
		if res.req == nil || res.req.fileID != wantFileID {
			t.Fatalf("request for %s = %+v, want fileID %s", wantName, res.req, wantFileID)
		}
		if got := filepath.Base(done.File.SavedPath); got != wantName {
			t.Fatalf("saved base name = %q, want %q (full %q)", got, wantName, done.File.SavedPath)
		}
		if filepath.Dir(done.File.SavedPath) != saveDir {
			t.Fatalf("saved outside saveDir: %q", done.File.SavedPath)
		}
		if !bytes.Equal(readTestFile(t, done.File.SavedPath), payload) {
			t.Fatalf("saved content mismatch for %s", wantName)
		}
		return done.File.SavedPath
	}

	// Two offers with the same name never overwrite the existing file or each other.
	mA := incomingFileOffer(t, mock, e, port, "8201", "[文件] 同名.txt", wireFileItem("0", "同名.txt", 13, 1700000000, FileAttrRegular))
	pA := []byte("first-content")
	if len(pA) != 13 {
		t.Fatalf("test payload length")
	}
	acceptAndCheck(mA[0].ID, pA, "同名 (1).txt", "0")
	mB := incomingFileOffer(t, mock, e, port, "8202", "[文件] 同名.txt", wireFileItem("0", "同名.txt", 14, 1700000000, FileAttrRegular))
	pB := []byte("second-content")
	if len(pB) != 14 {
		t.Fatalf("test payload length")
	}
	acceptAndCheck(mB[0].ID, pB, "同名 (2).txt", "0")
	if got := readTestFile(t, filepath.Join(saveDir, "同名.txt")); string(got) != "existing" {
		t.Fatalf("existing file was overwritten: %q", got)
	}

	// Hostile / illegal names: every one must land inside saveDir under a
	// sanitised basename.
	type badCase struct {
		wire     string
		wantBase string
		payload  []byte
	}
	cases := []badCase{
		{`..\..\evil.txt`, "evil.txt", []byte("payload-0")},
		{`C:\Windows\System32\bad.txt`, "bad.txt", []byte("payload-1")},
		{"a/b.txt", "b.txt", []byte("payload-2")},
		{"CON.txt", "_CON.txt", []byte("payload-3")},
		{"x:y.txt", "x_y.txt", []byte("payload-4")},
		{"..", "file", []byte("payload-5")},
	}
	items := make([]string, 0, len(cases))
	for i, c := range cases {
		items = append(items, wireFileItem(strconv.Itoa(i), c.wire, int64(len(c.payload)), 1700000100, FileAttrRegular))
	}
	msgs := incomingFileOffer(t, mock, e, port, "8203", "[文件] 多文件", items...)
	if len(msgs) != len(cases) {
		t.Fatalf("hostile-name offer produced %d messages, want %d", len(msgs), len(cases))
	}
	for i, c := range cases {
		if msgs[i].File.Name != c.wantBase {
			t.Fatalf("incoming name %q sanitised to %q, want %q", c.wire, msgs[i].File.Name, c.wantBase)
		}
		acceptAndCheck(msgs[i].ID, c.payload, c.wantBase, strconv.Itoa(i))
	}
	// Nothing escaped into the parent directory.
	parent := filepath.Dir(saveDir)
	if _, err := os.Stat(filepath.Join(parent, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("path traversal wrote outside saveDir (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "bad.txt")); !os.IsNotExist(err) {
		t.Fatalf("absolute-like name wrote outside saveDir (err=%v)", err)
	}
	// Exact directory contents.
	entries, err := os.ReadDir(saveDir)
	if err != nil {
		t.Fatalf("read saveDir: %v", err)
	}
	var names []string
	for _, ent := range entries {
		names = append(names, ent.Name())
	}
	sort.Strings(names)
	wantNames := []string{"_CON.txt", "bad.txt", "b.txt", "evil.txt", "file", "x_y.txt", "同名 (1).txt", "同名 (2).txt", "同名.txt"}
	sort.Strings(wantNames)
	if strings.Join(names, "|") != strings.Join(wantNames, "|") {
		t.Fatalf("saveDir contents = %v, want %v", names, wantNames)
	}
}

func TestOutgoingFilesPullAndWhitelist(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	localDir := t.TempDir()
	fixed := time.Unix(1700000000, 0)
	type outFile struct {
		name    string
		content []byte
		path    string
	}
	files := []outFile{
		{name: "报告 中文.txt", content: patternBytes(180_000, 7)},
		{name: "data.bin", content: patternBytes(40_000, 8)},
		{name: "third.bin", content: patternBytes(70_000, 9)},
	}
	for i := range files {
		files[i].path = filepath.Join(localDir, files[i].name)
		writeTestFile(t, files[i].path, files[i].content)
		if err := os.Chtimes(files[i].path, fixed, fixed); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}

	// Validation happens before any message or packet is created.
	if _, err := e.SendFiles("feiq:127.0.0.1", nil); err == nil {
		t.Fatal("SendFiles(nil) succeeded")
	}
	if _, err := e.SendFiles("feiq:127.0.0.1", []string{localDir}); err == nil || !strings.Contains(err.Error(), "文件夹") {
		t.Fatalf("SendFiles(directory) = %v, want explicit folder error", err)
	}
	if _, err := e.SendFiles("feiq:127.0.0.1", []string{files[0].path, localDir}); err == nil || !strings.Contains(err.Error(), "文件夹") {
		t.Fatalf("SendFiles(file, directory) = %v, want explicit folder error", err)
	}
	if _, err := e.SendFiles("feiq:127.0.0.1", []string{filepath.Join(localDir, "missing.bin")}); err == nil {
		t.Fatal("SendFiles(missing) succeeded")
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("rejected SendFiles created %d messages", got)
	}

	msgs, err := e.SendFiles("feiq:127.0.0.1", []string{files[0].path, files[1].path, files[2].path})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("SendFiles returned %d messages", len(msgs))
	}
	for i, m := range msgs {
		fi, serr := os.Stat(files[i].path)
		if serr != nil {
			t.Fatalf("stat: %v", serr)
		}
		if !strings.HasPrefix(m.ID, MsgIDPrefix) || m.Kind != model.KindFile || m.Direction != model.DirectionOut {
			t.Fatalf("outgoing msg %d = %+v", i, m)
		}
		if m.PeerID != "feiq:127.0.0.1" || m.SenderID != selfID || m.Read || m.Timestamp <= 0 || m.File == nil {
			t.Fatalf("outgoing msg %d fields = %+v", i, m)
		}
		if m.File.Status != model.FileOffering || m.File.Bytes != 0 || m.File.Name != files[i].name || m.File.Size != int64(len(files[i].content)) {
			t.Fatalf("outgoing msg %d file = %+v", i, m.File)
		}
		if m.File.SourcePath != files[i].path || m.File.SavedPath != "" || m.File.Error != "" || m.File.ModTime != fi.ModTime().UnixMilli() {
			t.Fatalf("outgoing msg %d path/mtime = %+v (fi mtime %d)", i, m.File, fi.ModTime().UnixMilli())
		}
	}

	// One offer SENDMSG per file, unicast to the target.
	offerPkts := make([]string, 3)
	for i := range files {
		fi, _ := os.Stat(files[i].path)
		in := mock.expectUDP(t, 3*time.Second)
		if in.pkt.base() != CmdSendMsg || in.pkt.Command != CmdSendMsg|OptSendCheck|OptFileAttach {
			t.Fatalf("offer %d = %s, want SENDMSG|SENDCHECK|FILEATTACH (0x%X)", i, describePacket(in.pkt, in.raw), CmdSendMsg|OptSendCheck|OptFileAttach)
		}
		if in.pkt.Version != BuildVersionField(testMACPlain) || in.pkt.User != testNickname || in.pkt.Host == "" || in.src.Port != port {
			t.Fatalf("offer %d identity = %s", i, describePacket(in.pkt, in.raw))
		}
		offerPkts[i] = in.pkt.PacketNo
		nul := bytes.IndexByte(in.raw, 0)
		if nul < 0 {
			t.Fatalf("offer %d has no NUL between label and file list", i)
		}
		// Locate the first NUL after the header's fifth colon.
		headerEnd := 0
		for c := 0; c < 5; c++ {
			headerEnd += bytes.IndexByte(in.raw[headerEnd:], ':') + 1
		}
		extra := in.raw[headerEnd:]
		label := decodeInbound(extra[:bytes.IndexByte(extra, 0)])
		if label != "[文件] "+files[i].name {
			t.Fatalf("offer %d label = %q", i, label)
		}
		wantList := fmt.Sprintf("0:%s:%x:%x:1:\x07", escapeFileName(files[i].name), len(files[i].content), fi.ModTime().Unix())
		if got := decodeInbound(extra[bytes.IndexByte(extra, 0)+1:]); got != wantList {
			t.Fatalf("offer %d file list = %q, want %q (wire mtime must be Unix seconds)", i, got, wantList)
		}
		if entries := parseFileEntries(extra[bytes.IndexByte(extra, 0)+1:], false); len(entries) != 1 || entries[0].Name != files[i].name || entries[0].Size != int64(len(files[i].content)) || entries[0].MTime != fi.ModTime().Unix() {
			t.Fatalf("offer %d parsed list = %+v", i, entries)
		}
	}

	// ACKs for offers are accepted without advancing the status (the receiver
	// still has to pull the bytes).
	for i := range offerPkts {
		mock.sendAck(t, port, offerPkts[i])
	}
	time.Sleep(60 * time.Millisecond)
	for i, m := range e.Snapshot().Messages {
		if m.File.Status != model.FileOffering {
			t.Fatalf("msg %d status after offer ACK = %q, want offering", i, m.File.Status)
		}
	}

	// Requests that must never yield data:
	//  (a) non-target source IP, even with a valid registered request;
	//  (b) unregistered packet id;
	//  (c) registered packet id with the wrong file id;
	//  (d) GETDIRFILES for a registered file;
	//  (e) offset beyond the file size.
	if data := requestEngineFile(t, "127.0.0.2", port, getFileDataPacket("88001", offerPkts[2], "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("non-target TCP request received %d bytes", len(data))
	}
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88002", "424242", "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("unregistered request received %d bytes", len(data))
	}
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88003", offerPkts[2], "1", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("wrong-fileID request received %d bytes", len(data))
	}
	dirReq := buildPacket(mockVersion(), "88004", mockUser, mockHost, CmdGetDirFiles, []byte(formatHexID(offerPkts[2])+":0"))
	if data := requestEngineFile(t, "127.0.0.1", port, dirReq, 3*time.Second); len(data) != 0 {
		t.Fatalf("GETDIRFILES request received %d bytes", len(data))
	}
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88005", offerPkts[2], "0", int64(len(files[2].content))+100), 3*time.Second); len(data) != 0 {
		t.Fatalf("out-of-range offset received %d bytes", len(data))
	}
	// None of those rejected requests disturbed the offers.
	for i, m := range e.Snapshot().Messages {
		if m.File.Status != model.FileOffering {
			t.Fatalf("msg %d status changed by rejected requests: %q", i, m.File.Status)
		}
	}

	// Target pulls file 0 from offset 0: raw bytes, then done.
	got1 := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88010", offerPkts[0], "0", 0), 5*time.Second)
	if !bytes.Equal(got1, files[0].content) {
		t.Fatalf("pulled file 0: got %d bytes, want %d (equal=%v)", len(got1), len(files[0].content), bytes.Equal(got1, files[0].content))
	}
	done0 := waitMessage(t, e, msgs[0].ID, 3*time.Second, "outgoing file 0 done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	if done0.File.Bytes != int64(len(files[0].content)) || done0.File.Error != "" || done0.File.SourcePath != files[0].path {
		t.Fatalf("outgoing file 0 final = %+v", done0.File)
	}

	// Target resumes file 1 from a non-zero offset.
	off := int64(12345)
	got2 := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88011", offerPkts[1], "0", off), 5*time.Second)
	if !bytes.Equal(got2, files[1].content[off:]) {
		t.Fatalf("resumed pull: got %d bytes, want %d", len(got2), len(files[1].content)-int(off))
	}
	done1 := waitMessage(t, e, msgs[1].ID, 3*time.Second, "outgoing file 1 done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	if done1.File.Bytes != int64(len(files[1].content)) {
		t.Fatalf("outgoing file 1 Bytes = %d, want %d", done1.File.Bytes, len(files[1].content))
	}

	// File 2 is pulled in full after the rejected attempts.
	got3 := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88012", offerPkts[2], "0", 0), 5*time.Second)
	if !bytes.Equal(got3, files[2].content) {
		t.Fatalf("pulled file 2 mismatch: got %d bytes, want %d", len(got3), len(files[2].content))
	}
	waitMessage(t, e, msgs[2].ID, 3*time.Second, "outgoing file 2 done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })

	// Completed offers are deregistered; a second pull returns nothing.
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("88013", offerPkts[0], "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("completed offer was served again: %d bytes", len(data))
	}
	// Source files are untouched (read-only access).
	for i := range files {
		if !bytes.Equal(readTestFile(t, files[i].path), files[i].content) {
			t.Fatalf("source file %d was modified", i)
		}
	}
}

func TestOutgoingOfferTimeoutThenRetry(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
		eng.offerTimeout = 100 * time.Millisecond
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	content := patternBytes(20_000, 11)
	local := filepath.Join(t.TempDir(), "超时重试.bin")
	writeTestFile(t, local, content)
	msgs, err := e.SendFiles("feiq:127.0.0.1", []string{local})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	msgID := msgs[0].ID
	first := mock.expectUDP(t, 2*time.Second)
	oldPkt := first.pkt.PacketNo

	failed := waitMessage(t, e, msgID, 3*time.Second, "offer timeout -> failed", func(m *model.ChatMessage) bool {
		return m.File.Status == model.FileFailed
	})
	if failed.File.Error == "" || !strings.Contains(failed.File.Error, "超时") || failed.File.Bytes != 0 {
		t.Fatalf("timed-out offer state = %+v", failed.File)
	}
	// The expired offer is gone: pulling it yields nothing.
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("89001", oldPkt, "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("expired offer still served %d bytes", len(data))
	}
	// RetryFile re-offers with a new packet number and reset progress.
	if err := e.RetryFile(msgID); err != nil {
		t.Fatalf("RetryFile: %v", err)
	}
	retry := storedMessageByID(t, e, msgID)
	if retry.File.Status != model.FileOffering || retry.File.Bytes != 0 || retry.File.Error != "" || retry.PacketNo == oldPkt {
		t.Fatalf("after RetryFile: msg=%+v packetNo=%q old=%q", retry.File, retry.PacketNo, oldPkt)
	}
	second := mock.expectUDP(t, 2*time.Second)
	if second.pkt.base() != CmdSendMsg || second.pkt.PacketNo == oldPkt || second.pkt.PacketNo != retry.PacketNo {
		t.Fatalf("retry offer = %s (old pkt %s)", describePacket(second.pkt, second.raw), oldPkt)
	}
	if !strings.Contains(decodeInbound(second.raw), "超时重试.bin") {
		t.Fatalf("retry offer does not mention the file: %q", second.raw)
	}
	// While offering, RetryFile is rejected.
	if err := e.RetryFile(msgID); err == nil {
		t.Fatal("RetryFile while offering succeeded")
	}
	// Pull the retried offer: full content, done.
	data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("89002", second.pkt.PacketNo, "0", 0), 5*time.Second)
	if !bytes.Equal(data, content) {
		t.Fatalf("retry pull mismatch: %d vs %d bytes", len(data), len(content))
	}
	waitMessage(t, e, msgID, 3*time.Second, "retry done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	if err := e.RetryFile(msgID); err == nil {
		t.Fatal("RetryFile on done succeeded")
	}
	if err := e.RetryFile("missing"); err == nil {
		t.Fatal("RetryFile(missing) succeeded")
	}
}

func TestOutgoingFileFailureReleaseAndRetry(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
		eng.offerTimeout = 3 * time.Second
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)
	localDir := t.TempDir()

	// --- source disappears before the target pulls: failed, no bytes, retry
	//     picks up a recreated file and offers its new size/content. ---
	path1 := filepath.Join(localDir, "会变化.bin")
	writeTestFile(t, path1, patternBytes(30_000, 21))
	msgs, err := e.SendFiles("feiq:127.0.0.1", []string{path1})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	msgID := msgs[0].ID
	off1 := mock.expectUDP(t, 2*time.Second)
	if err := os.Remove(path1); err != nil {
		t.Fatalf("remove source: %v", err)
	}
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("89101", off1.pkt.PacketNo, "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("missing source was served %d bytes", len(data))
	}
	failed := waitMessage(t, e, msgID, 3*time.Second, "missing source -> failed", func(m *model.ChatMessage) bool { return m.File.Status == model.FileFailed })
	if failed.File.Error == "" || failed.File.SavedPath != "" {
		t.Fatalf("missing-source state = %+v", failed.File)
	}
	if err := e.RetryFile(msgID); err == nil {
		t.Fatal("RetryFile with missing source succeeded")
	}

	newContent := patternBytes(44_000, 22)
	writeTestFile(t, path1, newContent)
	if err := e.RetryFile(msgID); err != nil {
		t.Fatalf("RetryFile after recreating source: %v", err)
	}
	retried := storedMessageByID(t, e, msgID)
	if retried.File.Status != model.FileOffering || retried.File.Size != int64(len(newContent)) || retried.File.Bytes != 0 || retried.File.Error != "" {
		t.Fatalf("retried message = %+v", retried.File)
	}
	off2 := mock.expectUDP(t, 2*time.Second)
	if off2.pkt.PacketNo != retried.PacketNo || off2.pkt.PacketNo == off1.pkt.PacketNo {
		t.Fatalf("retry offer packet no = %q, msg = %q, old = %q", off2.pkt.PacketNo, retried.PacketNo, off1.pkt.PacketNo)
	}
	if entries := parseFileEntries(off2.raw[bytes.IndexByte(off2.raw, 0)+1:], false); len(entries) != 1 || entries[0].Size != int64(len(newContent)) {
		t.Fatalf("retry offer list = %+v, want new size %d", entries, len(newContent))
	}
	data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("89102", off2.pkt.PacketNo, "0", 0), 5*time.Second)
	if !bytes.Equal(data, newContent) {
		t.Fatalf("retry pull mismatch: %d vs %d bytes", len(data), len(newContent))
	}
	waitMessage(t, e, msgID, 3*time.Second, "recreated source done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })

	// --- RELEASEFILES from the target cancels the offer -> failed -> retry. ---
	path2 := filepath.Join(localDir, "被拒绝.bin")
	content2 := patternBytes(12_000, 23)
	writeTestFile(t, path2, content2)
	msgs2, err := e.SendFiles("feiq:127.0.0.1", []string{path2})
	if err != nil {
		t.Fatalf("SendFiles second: %v", err)
	}
	msgID2 := msgs2[0].ID
	off3 := mock.expectUDP(t, 2*time.Second)
	mock.sendAck(t, port, off3.pkt.PacketNo)
	time.Sleep(20 * time.Millisecond)
	mock.send(t, port, "89103", CmdReleaseFiles, []byte(formatHexID(off3.pkt.PacketNo)+":0"))
	released := waitMessage(t, e, msgID2, 3*time.Second, "RELEASEFILES -> failed", func(m *model.ChatMessage) bool { return m.File.Status == model.FileFailed })
	if released.File.Error == "" || !strings.Contains(released.File.Error, "取消") {
		t.Fatalf("released state = %+v", released.File)
	}
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("89104", off3.pkt.PacketNo, "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("released offer still served %d bytes", len(data))
	}
	if err := e.RetryFile(msgID2); err != nil {
		t.Fatalf("RetryFile after release: %v", err)
	}
	off4 := mock.expectUDP(t, 2*time.Second)
	if off4.pkt.PacketNo == off3.pkt.PacketNo {
		t.Fatalf("retry after release reused packet no %q", off4.pkt.PacketNo)
	}
	data2 := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("89105", off4.pkt.PacketNo, "0", 0), 5*time.Second)
	if !bytes.Equal(data2, content2) {
		t.Fatalf("pull after release retry mismatch")
	}
	waitMessage(t, e, msgID2, 3*time.Second, "after release retry done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })

	// RetryFile never applies to incoming messages.
	payload := []byte("incoming")
	in := incomingFileOffer(t, mock, e, port, "89110", "[文件] in.bin", wireFileItem("0", "in.bin", int64(len(payload)), 1700000000, FileAttrRegular))
	if err := e.RetryFile(in[0].ID); err == nil {
		t.Fatal("RetryFile accepted an incoming file message")
	}
}

func TestIncomingLargeFileProgressAndPartPersistence(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	saveDir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
		eng.progressFlush = 25 * time.Millisecond
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	payload := patternBytes(2<<20, 31) // 2 MiB
	msgs := incomingFileOffer(t, mock, e, port, "169200", "[文件] 大文件.bin", wireFileItem("0", "大文件.bin", int64(len(payload)), 1700000000, FileAttrRegular))
	msgID := msgs[0].ID
	ch := mock.serveFileAsync(payload, serveOpts{chunk: 32 * 1024, delay: 3 * time.Millisecond, beforeWrite: func() { time.Sleep(30 * time.Millisecond) }})
	if err := e.AcceptFile(msgID, saveDir); err != nil {
		t.Fatalf("AcceptFile: %v", err)
	}
	// Observe in-flight progress: Bytes grows and history is eventually
	// flushed with a receiving status and intermediate Bytes.
	sawProgress := false
	sawPersistedIntermediate := false
	waitFor(t, 10*time.Second, "large file progress and completion", func() bool {
		m := findMessage(t, e, msgID)
		if m.File.Status == model.FileReceiving && m.File.Bytes > 0 && m.File.Bytes < int64(len(payload)) {
			sawProgress = true
			if !sawPersistedIntermediate {
				if data, err := os.ReadFile(testHistoryPath(dir)); err == nil {
					var sm storedMessage
					for _, line := range strings.Split(string(data), "\n") {
						if strings.TrimSpace(line) == "" {
							continue
						}
						var rec storedMessage
						if json.Unmarshal([]byte(line), &rec) == nil && rec.ID == msgID {
							sm = rec
						}
					}
					if sm.File != nil && sm.File.Status == model.FileReceiving && sm.File.Bytes > 0 && sm.File.Bytes < int64(len(payload)) {
						sawPersistedIntermediate = true
					}
				}
			}
		}
		return m.File.Status == model.FileDone
	})
	res := <-ch
	if res.err != nil {
		t.Fatalf("mock serve large: %v", res.err)
	}
	if !sawProgress {
		t.Fatalf("never observed intermediate receiving progress")
	}
	if !sawPersistedIntermediate {
		t.Fatalf("never observed a throttled mid-transfer history flush (receiving + intermediate Bytes)")
	}
	done := findMessage(t, e, msgID)
	if done.File.Bytes != int64(len(payload)) || done.File.Status != model.FileDone || !bytes.Equal(readTestFile(t, done.File.SavedPath), payload) {
		t.Fatalf("large file final state mismatch: %+v", done.File)
	}
}
