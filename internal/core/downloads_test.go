package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestDownloadDirUsageAndClear(t *testing.T) {
	n := newTestNode(t, "Alice", freeUDPPort(t), nil, true)
	dir := n.svc.Store().Config().DownloadDir

	write := func(rel string, size int) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("报告.pdf", 100)
	write("sub/照片.png", 250)
	write(".qingchat/parts/abc.part", 64)

	usage := n.svc.DownloadDirUsage()
	if usage.Dir != dir || usage.Files != 3 || usage.Dirs != 3 || usage.Bytes != 414 {
		t.Fatalf("usage = %+v, want dir=%q files=3 dirs=3 bytes=414", usage, dir)
	}

	// Chat messages and files outside the download directory must survive.
	msg := &model.ChatMessage{ID: newID(), PeerID: "peer-1", Direction: model.DirectionIn, Kind: model.KindText, Text: "保留", Timestamp: 1}
	if err := n.svc.store.PutMessage(msg, true); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := n.svc.ClearDownloadDir(); err != nil {
		t.Fatalf("ClearDownloadDir: %v", err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("download dir must remain after clear: err=%v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("download dir not empty after clear: entries=%d err=%v", len(entries), err)
	}
	if got := n.svc.DownloadDirUsage(); got.Files != 0 || got.Dirs != 0 || got.Bytes != 0 {
		t.Fatalf("usage after clear = %+v, want zero", got)
	}
	if _, ok := n.svc.store.Message(msg.ID); !ok {
		t.Fatal("ClearDownloadDir removed chat history")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("ClearDownloadDir touched a file outside the download dir: %v", err)
	}
	if got := n.svc.Store().Config().DownloadDir; got != dir {
		t.Fatalf("DownloadDir changed to %q, want %q", got, dir)
	}
	if err := n.svc.ClearDownloadDir(); err != nil {
		t.Fatalf("second ClearDownloadDir: %v", err)
	}

	// A missing directory reports zero and clearing is a no-op.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if got := n.svc.DownloadDirUsage(); got.Files != 0 || got.Dirs != 0 || got.Bytes != 0 {
		t.Fatalf("usage for missing dir = %+v, want zero", got)
	}
	if err := n.svc.ClearDownloadDir(); err != nil {
		t.Fatalf("ClearDownloadDir missing dir: %v", err)
	}
}

func TestClearDownloadDirDropsIdleIncomingState(t *testing.T) {
	n := newTestNode(t, "Alice", freeUDPPort(t), nil, true)
	n.svc.mu.Lock()
	n.svc.inStates["idle"] = &inTransfer{msgID: "idle", active: false, offset: 12}
	n.svc.mu.Unlock()

	if err := n.svc.ClearDownloadDir(); err != nil {
		t.Fatalf("ClearDownloadDir: %v", err)
	}
	n.svc.mu.Lock()
	defer n.svc.mu.Unlock()
	if len(n.svc.inStates) != 0 {
		t.Fatalf("idle incoming states were not dropped: %+v", n.svc.inStates)
	}
}

func TestOpenDirectoryValidatesPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-dir")
	if err := OpenDirectory(missing); err == nil {
		t.Fatal("OpenDirectory on a missing path should fail")
	}
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := OpenDirectory(file); err == nil {
		t.Fatal("OpenDirectory on a regular file should fail")
	}
}

func TestClearDownloadDirRejectsActiveTransfer(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	data := make([]byte, 8<<20+333)
	for i := range data {
		data[i] = byte(i % 251)
	}
	src := filepath.Join(t.TempDir(), "清空保护.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	a.svc.testChunkDelay = 25 * time.Millisecond
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	id := created[0].ID
	waitFor(t, 10*time.Second, "receiver actively receiving", func() bool {
		m := b.msg(id)
		return m != nil && m.File != nil && m.File.Status == model.FileReceiving && m.File.Bytes > 0 && m.File.Bytes < m.File.Size
	})
	if err := b.svc.ClearDownloadDir(); !errors.Is(err, ErrTransferInProgress) {
		t.Fatalf("receiver ClearDownloadDir during active transfer = %v, want ErrTransferInProgress", err)
	}
	if err := a.svc.ClearDownloadDir(); !errors.Is(err, ErrTransferInProgress) {
		t.Fatalf("sender ClearDownloadDir during active transfer = %v, want ErrTransferInProgress", err)
	}
	if _, err := os.Stat(b.svc.partPath(id)); err != nil {
		t.Fatalf("refused clear removed the .part file: %v", err)
	}

	a.svc.testChunkDelay = 0
	_, in := waitFileDone(t, a, b, id, 30*time.Second)
	savedPath := in.File.SavedPath
	if savedPath == "" {
		t.Fatal("transfer did not finish with a saved file")
	}
	usage := b.svc.DownloadDirUsage()
	if usage.Files != 1 || usage.Bytes != int64(len(data)) {
		t.Fatalf("usage before clear = %+v, want 1 file / %d bytes", usage, len(data))
	}
	if err := b.svc.ClearDownloadDir(); err != nil {
		t.Fatalf("ClearDownloadDir after transfer finished: %v", err)
	}
	if _, err := os.Stat(savedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("downloaded file still exists after clear: err=%v", err)
	}
	if m := b.msg(id); m == nil || m.File == nil || m.File.Status != model.FileDone {
		t.Fatalf("chat message should remain after clearing files: %+v", m)
	}
	if got := b.svc.DownloadDirUsage(); got.Files != 0 || got.Dirs != 0 || got.Bytes != 0 {
		t.Fatalf("usage after clear = %+v, want zero", got)
	}
}
