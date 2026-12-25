package feiq

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"qingchat/internal/model"
)

func imageExtra(header string, data []byte) []byte {
	extra := append([]byte(header), 0)
	return append(extra, data...)
}

func TestParseImageFragment(t *testing.T) {
	id := "abcd1234"
	total := 1300
	header := fmt.Sprintf("%s|%d|0|3|1|512|0|2|0|00000000#", id, total)
	chunk := patternBytes(512, 7)
	raw := buildPacket(mockVersion(), "4001", mockUser, mockHost, CmdSendImage|OptFileAttach, imageExtra(header, chunk))
	pkt, err := parsePacket(raw)
	if err != nil {
		t.Fatalf("parsePacket: %v", err)
	}
	f, ok := parseImageFragment(pkt)
	if !ok {
		t.Fatalf("parseImageFragment rejected a valid chunk; ExtraMain=%q ExtraExtLen=%d", pkt.ExtraMain, len(pkt.ExtraExtRaw))
	}
	if f.id != id || f.total != total || f.offset != 0 || f.chunks != 3 || f.index != 1 || f.chunkLen != 512 || f.code != imageCodeJPEG {
		t.Fatalf("parsed header = %+v", f)
	}
	if !bytes.Equal(f.data, chunk) {
		t.Fatal("parsed chunk data differs from payload")
	}

	// Header without '#', short data, bad ranges and bad numbers are rejected.
	badCases := []struct {
		name   string
		header string
		data   []byte
	}{
		{"no hash", fmt.Sprintf("%s|%d|0|3|1|512|0|2|0|00000000", id, total), chunk},
		{"short data", header, chunk[:10]},
		{"zero total", fmt.Sprintf("%s|0|0|3|1|512|0|2|0|00000000#", id), chunk},
		{"index out of range", fmt.Sprintf("%s|%d|0|3|4|512|0|2|0|00000000#", id, total), chunk},
		{"offset past total", fmt.Sprintf("%s|%d|1000|3|1|512|0|2|0|00000000#", id, total), chunk},
		{"bad chunkLen", fmt.Sprintf("%s|%d|0|3|1|abc|0|2|0|00000000#", id, total), chunk},
		{"too few fields", fmt.Sprintf("%s|%d|0|3|1#", id, total), chunk},
		{"non-hex id", "zzzzzzzz|1300|0|3|1|512|0|2|0|00000000#", chunk},
	}
	for _, tc := range badCases {
		raw := buildPacket(mockVersion(), "4002", mockUser, mockHost, CmdSendImage|OptFileAttach, imageExtra(tc.header, tc.data))
		pkt, perr := parsePacket(raw)
		if perr != nil {
			continue // malformed packet is also an acceptable rejection
		}
		if _, ok := parseImageFragment(pkt); ok {
			t.Errorf("%s: malformed image chunk accepted", tc.name)
		}
	}
}

func TestIncomingImagePlaceholderAndFragmentsSaved(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, nil)
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	const imgID = "abcd1234"
	// FeiQ sends the placeholder text first; it must be ACKed but not stored
	// as a text bubble.
	placeholder := "/~#>" + imgID + "<B~{/font;-16 0 0 0 400 0 0 0 134 0 0 2 32 微软雅黑 8404992;}"
	mock.sendText(t, port, "8001", placeholder, 0)
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.base() != CmdRecvMsg || ack.pkt.ExtraMain != "8001" {
		t.Fatalf("placeholder ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	time.Sleep(40 * time.Millisecond)
	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("image placeholder created %d text messages", got)
	}

	payload := patternBytes(1300, 33)
	const chunkSize = 512
	total := len(payload)
	chunks := (total + chunkSize - 1) / chunkSize
	sendChunk := func(index int, pktNo string) {
		t.Helper()
		offset := (index - 1) * chunkSize
		end := offset + chunkSize
		if end > total {
			end = total
		}
		part := payload[offset:end]
		header := fmt.Sprintf("%s|%d|%d|%d|%d|%d|0|%d|0|00000000#", imgID, total, offset, chunks, index, len(part), imageCodeJPEG)
		mock.send(t, port, pktNo, CmdSendImage|OptFileAttach, imageExtra(header, part))
		a := mock.expectUDP(t, 2*time.Second)
		if a.pkt.base() != CmdSendImageData || a.pkt.Command != CmdSendImageData {
			t.Fatalf("chunk %d ack = %s, want SENDIMAGE_DATA 0x%X", index, describePacket(a.pkt, a.raw), CmdSendImageData)
		}
		if want := fmt.Sprintf("%s|%d#", imgID, index); a.pkt.ExtraMain != want {
			t.Fatalf("chunk %d ack extra = %q, want %q", index, a.pkt.ExtraMain, want)
		}
	}

	// Out of order, with a duplicate: every valid chunk is acked, the image is
	// assembled once.
	sendChunk(2, "8102")
	sendChunk(2, "8103")
	sendChunk(1, "8101")
	if len(e.Snapshot().Messages) != 0 {
		t.Fatal("image message created before all chunks arrived")
	}
	sendChunk(3, "8104")

	waitFor(t, 2*time.Second, "assembled image message", func() bool { return len(e.Snapshot().Messages) == 1 })
	msg := e.Snapshot().Messages[0]
	if msg.Direction != model.DirectionIn || msg.Kind != model.KindFile || msg.PeerID != "feiq:127.0.0.1" || msg.File == nil {
		t.Fatalf("image message fields = %+v", msg)
	}
	if msg.File.Status != model.FileDone || msg.File.Size != int64(total) || msg.File.Bytes != int64(total) || msg.File.Error != "" {
		t.Fatalf("image file state = %+v", msg.File)
	}
	if !strings.HasPrefix(msg.File.Name, "飞秋图片_") || !strings.HasSuffix(msg.File.Name, ".jpg") {
		t.Fatalf("image saved name = %q", msg.File.Name)
	}
	if !strings.HasPrefix(msg.File.SavedPath, e.imagesDir) {
		t.Fatalf("image saved outside images dir: %q (dir %q)", msg.File.SavedPath, e.imagesDir)
	}
	if got, err := os.ReadFile(msg.File.SavedPath); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("saved image bytes mismatch (err=%v, len=%d)", err, len(got))
	}

	// A retransmitted chunk after completion is acked again but never creates
	// a second message.
	sendChunk(1, "8105")
	time.Sleep(40 * time.Millisecond)
	if got := len(e.Snapshot().Messages); got != 1 {
		t.Fatalf("duplicate chunk after completion created %d messages", got)
	}
	lines := parsedHistory(t, dir)
	if len(lines) != 1 || lines[0].File == nil || lines[0].File.Status != model.FileDone || lines[0].File.SavedPath != msg.File.SavedPath {
		t.Fatalf("persisted image history = %+v", lines)
	}
}

func TestIncomingLZWImageSavedRaw(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, nil)
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	const imgID = "0badcafe"
	payload := append([]byte("LZW!"), patternBytes(200, 44)...)
	header := fmt.Sprintf("%s|%d|0|1|1|%d|0|%d|0|00000000#", imgID, len(payload), len(payload), imageCodeLZW)
	mock.send(t, port, "8201", CmdSendImage|OptFileAttach, imageExtra(header, payload))
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.base() != CmdSendImageData || ack.pkt.ExtraMain != imgID+"|1#" {
		t.Fatalf("LZW chunk ack = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "LZW image message", func() bool { return len(e.Snapshot().Messages) == 1 })
	msg := e.Snapshot().Messages[0]
	if msg.File == nil || msg.File.Status != model.FileDone || !strings.HasSuffix(msg.File.Name, ".lzw") {
		t.Fatalf("LZW image message = %+v", msg.File)
	}
	if got, err := os.ReadFile(msg.File.SavedPath); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("saved LZW bytes mismatch (err=%v)", err)
	}
}

func TestBuildFileRequestUsesFeiQTrailingColonAndNul(t *testing.T) {
	e, err := New(Options{DataDir: t.TempDir(), Logger: testLogger(), MAC: testMAC, Nickname: testNickname})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	t.Cleanup(e.Stop)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	e.mu.Lock()
	gen := e.gen
	e.mu.Unlock()
	const offerPkt = int64(1798120618)
	req, err := e.buildFileRequest(gen, strconv.FormatInt(offerPkt, 10), "0", 0)
	if err != nil {
		t.Fatalf("buildFileRequest: %v", err)
	}
	wantExtra := strconv.FormatInt(offerPkt, 16) + ":0:0:"
	if !bytes.HasSuffix(req, append([]byte(wantExtra), 0)) {
		t.Fatalf("request suffix = %q, want extra %q + trailing NUL", req, wantExtra)
	}
	if got := bytes.Count(req, []byte(":")); got != 8 {
		t.Fatalf("request colon count = %d, want 8 (5 header + packet:file:offset:): %q", got, req)
	}
}

func TestIncomingImageSavedInDownloadDir(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	downloadDir := t.TempDir()
	e, err := New(Options{
		DataDir:  t.TempDir(),
		Logger:   testLogger(),
		MAC:      testMAC,
		Nickname: testNickname,
		Targets:  func() []string { return []string{mock.target()} },
		// Images follow the download directory even when auto-accept is off.
		AutoAcceptFiles: func() (bool, string) { return false, downloadDir },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	t.Cleanup(e.Stop)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	const imgID = "cafe1234"
	payload := patternBytes(600, 19)
	header := fmt.Sprintf("%s|%d|0|1|1|%d|0|%d|0|00000000#", imgID, len(payload), len(payload), imageCodeJPEG)
	mock.send(t, port, "8301", CmdSendImage|OptFileAttach, imageExtra(header, payload))
	mock.expectUDP(t, 2*time.Second)
	waitFor(t, 2*time.Second, "image message", func() bool { return len(e.Snapshot().Messages) == 1 })

	msg := e.Snapshot().Messages[0]
	if msg.File == nil || msg.File.Status != model.FileDone {
		t.Fatalf("image message = %+v", msg.File)
	}
	if filepath.Dir(msg.File.SavedPath) != downloadDir {
		t.Fatalf("image saved to %q, want download dir %q", msg.File.SavedPath, downloadDir)
	}
	if got, err := os.ReadFile(msg.File.SavedPath); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("saved image bytes mismatch (err=%v)", err)
	}
	if entries, err := os.ReadDir(e.imagesDir); err == nil && len(entries) != 0 {
		t.Fatalf("private images dir unexpectedly used: %v", entries)
	}
}

func TestLegacyImagesMigratedToDownloadDir(t *testing.T) {
	dataDir := t.TempDir()
	downloadDir := t.TempDir()
	imagesDir := filepath.Join(dataDir, "feiq-compat", "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		t.Fatalf("mkdir images: %v", err)
	}
	oldPath := filepath.Join(imagesDir, "飞秋图片_20261225_100000_deadbeef.lzw")
	payload := append([]byte("LZW!"), patternBytes(180, 23)...)
	if err := os.WriteFile(oldPath, payload, 0o644); err != nil {
		t.Fatalf("write legacy image: %v", err)
	}
	// A same-name file already in the download dir must not be overwritten.
	if err := os.WriteFile(filepath.Join(downloadDir, filepath.Base(oldPath)), []byte("existing"), 0o644); err != nil {
		t.Fatalf("write download collision: %v", err)
	}
	history := fmt.Sprintf(`{"id":"feiqm-mig","peer_id":"feiq:10.22.111.26","sender_id":"feiq:10.22.111.26","direction":"in","kind":"file","file":{"name":%q,"size":%d,"saved_path":%q,"status":"done","bytes":%d},"ts":1798162510999,"read":true}`+"\n",
		filepath.Base(oldPath), len(payload), oldPath, len(payload))
	if err := os.WriteFile(filepath.Join(dataDir, "feiq-compat", "history.jsonl"), []byte(history), 0o644); err != nil {
		t.Fatalf("write history: %v", err)
	}

	e, err := New(Options{
		DataDir:         dataDir,
		Logger:          testLogger(),
		MAC:             testMAC,
		Nickname:        testNickname,
		AutoAcceptFiles: func() (bool, string) { return true, downloadDir },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Stop)

	e.mu.Lock()
	if len(e.msgs) != 1 || e.msgs[0].File == nil {
		e.mu.Unlock()
		t.Fatalf("history after migration = %v messages", len(e.msgs))
	}
	f := *e.msgs[0].File
	e.mu.Unlock()
	if filepath.Dir(f.SavedPath) != downloadDir || f.SavedPath == oldPath {
		t.Fatalf("migrated SavedPath = %q, want a fresh path in %q", f.SavedPath, downloadDir)
	}
	if f.Name != filepath.Base(f.SavedPath) || !strings.Contains(f.Name, "(1)") {
		t.Fatalf("migrated Name = %q, path = %q, want collision-suffixed name", f.Name, f.SavedPath)
	}
	if got, err := os.ReadFile(f.SavedPath); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("migrated image bytes mismatch (err=%v)", err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("legacy image still at old path (err=%v)", err)
	}
	if got, _ := os.ReadFile(filepath.Join(downloadDir, filepath.Base(oldPath))); string(got) != "existing" {
		t.Fatalf("existing download file was modified: %q", got)
	}
	if _, err := os.Stat(imagesDir); !os.IsNotExist(err) {
		t.Fatalf("empty legacy images dir was not removed (err=%v)", err)
	}
}

func TestIncompleteImageExpires(t *testing.T) {
	e := newTestEngine(t, "", nil)
	now := time.Now()
	e.images["p|stale"] = &incomingImage{id: "stale", createdAt: now.Add(-imageAssemblyTTL - time.Second)}
	e.imagesDone["p|old"] = now.Add(-imageDoneTTL - time.Second)
	e.sweepExpiredImagesLocked(now)
	if len(e.images) != 0 || len(e.imagesDone) != 0 {
		t.Fatalf("stale image state not swept: images=%d done=%d", len(e.images), len(e.imagesDone))
	}
}

func TestIncomingLZWImageDecodedToPNG(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, nil)
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	const imgID = "0dec0de1"
	dib := buildTestDIB(32, 12, func(x, y int) (byte, byte, byte) {
		return byte(x * 5), byte(y * 7), 200
	})
	payload := encodeFeiQLZW(dib)
	header := fmt.Sprintf("%s|%d|0|1|1|%d|0|%d|0|00000000#", imgID, len(payload), len(payload), imageCodeLZW)
	mock.send(t, port, "8251", CmdSendImage|OptFileAttach, imageExtra(header, payload))
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.base() != CmdSendImageData || ack.pkt.ExtraMain != imgID+"|1#" {
		t.Fatalf("LZW chunk ack = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "decoded LZW image message", func() bool { return len(e.Snapshot().Messages) == 1 })
	msg := e.Snapshot().Messages[0]
	if msg.File == nil || msg.File.Status != model.FileDone || !strings.HasPrefix(msg.File.Name, "飞秋图片_") || !strings.HasSuffix(msg.File.Name, ".png") {
		t.Fatalf("decoded LZW image message = %+v", msg.File)
	}
	saved, err := os.ReadFile(msg.File.SavedPath)
	if err != nil {
		t.Fatalf("read decoded png: %v", err)
	}
	if msg.File.Size != int64(len(saved)) || msg.File.Bytes != int64(len(saved)) {
		t.Fatalf("decoded image size fields = %d/%d, want %d", msg.File.Size, msg.File.Bytes, len(saved))
	}
	img, err := png.Decode(bytes.NewReader(saved))
	if err != nil {
		t.Fatalf("saved image is not a valid PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 12 {
		t.Fatalf("png bounds = %v, want 32x12", b)
	}
}

func TestLegacyLZWImageMigratedToPNG(t *testing.T) {
	dataDir := t.TempDir()
	downloadDir := t.TempDir()
	dib := buildTestDIB(20, 6, func(x, y int) (byte, byte, byte) {
		return byte(x * 10), byte(y * 20), 7
	})
	container := encodeFeiQLZW(dib)
	oldPath := filepath.Join(downloadDir, "飞秋图片_20261225_110000_abcdef01.lzw")
	if err := os.WriteFile(oldPath, container, 0o644); err != nil {
		t.Fatalf("write legacy lzw: %v", err)
	}
	compatDir := filepath.Join(dataDir, "feiq-compat")
	if err := os.MkdirAll(compatDir, 0o755); err != nil {
		t.Fatalf("mkdir compat: %v", err)
	}
	history := fmt.Sprintf(`{"id":"feiqm-lzwmig","peer_id":"feiq:10.22.111.26","sender_id":"feiq:10.22.111.26","direction":"in","kind":"file","file":{"name":%q,"size":%d,"saved_path":%q,"status":"done","bytes":%d},"ts":1798162510999,"read":true}`+"\n",
		filepath.Base(oldPath), len(container), oldPath, len(container))
	if err := os.WriteFile(filepath.Join(compatDir, "history.jsonl"), []byte(history), 0o644); err != nil {
		t.Fatalf("write history: %v", err)
	}

	e, err := New(Options{
		DataDir:         dataDir,
		Logger:          testLogger(),
		MAC:             testMAC,
		Nickname:        testNickname,
		AutoAcceptFiles: func() (bool, string) { return true, downloadDir },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Stop)

	e.mu.Lock()
	if len(e.msgs) != 1 || e.msgs[0].File == nil {
		e.mu.Unlock()
		t.Fatalf("history after migration = %v messages", len(e.msgs))
	}
	f := *e.msgs[0].File
	e.mu.Unlock()
	if !strings.HasSuffix(f.Name, ".png") || f.Name != filepath.Base(f.SavedPath) || f.SavedPath == oldPath {
		t.Fatalf("migrated LZW image = %+v", f)
	}
	if filepath.Dir(f.SavedPath) != downloadDir {
		t.Fatalf("migrated path %q outside download dir %q", f.SavedPath, downloadDir)
	}
	saved, err := os.ReadFile(f.SavedPath)
	if err != nil {
		t.Fatalf("read migrated png: %v", err)
	}
	if f.Size != int64(len(saved)) {
		t.Fatalf("migrated size = %d, want %d", f.Size, len(saved))
	}
	img, err := png.Decode(bytes.NewReader(saved))
	if err != nil {
		t.Fatalf("migrated image is not a valid PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 20 || b.Dy() != 6 {
		t.Fatalf("migrated png bounds = %v, want 20x6", b)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("legacy .lzw container still present (err=%v)", err)
	}
}
