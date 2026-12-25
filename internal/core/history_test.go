package core

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestClearHistoryRemovesMessagesAndPersists(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	// A little of everything: delivered text, a completed incoming file and an
	// offline pending text that must not be resurrected after clearing.
	textID := ""
	sent, err := a.svc.SendText(b.svc.id.NodeID, "清空前的消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	textID = sent.ID
	waitFor(t, 5*time.Second, "Bob receives the first text", func() bool {
		m := b.msg(textID)
		return m != nil && m.Text == "清空前的消息"
	})
	waitFor(t, 5*time.Second, "first text delivered", func() bool {
		m := a.msg(textID)
		return m != nil && m.Status == model.TextDelivered
	})

	data := make([]byte, 512<<10+777)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "清空前发送的文件.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	fileID := created[0].ID
	_, in := waitFileDone(t, a, b, fileID, 20*time.Second)
	savedPath := in.File.SavedPath
	if savedPath == "" {
		t.Fatal("completed incoming file has no SavedPath")
	}

	// Stop Bob so a new outgoing text stays in the local offline queue.
	b.svc.Stop()
	waitFor(t, 6*time.Second, "Alice notices Bob offline", func() bool { return !a.online(b.svc.id.NodeID) })
	offline, err := a.svc.SendText(b.svc.id.NodeID, "离线待发，将被清空")
	if err != nil {
		t.Fatalf("SendText offline: %v", err)
	}
	if m := a.msg(offline.ID); m == nil || m.Status != model.TextPending {
		t.Fatalf("offline text should be pending locally: %+v", m)
	}
	before := a.svc.store.Messages()
	if len(before) != 3 {
		t.Fatalf("Alice history before clear = %d messages, want 3", len(before))
	}

	if err := a.svc.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	if got := a.svc.store.Messages(); len(got) != 0 {
		t.Fatalf("store still has %d messages after clear", len(got))
	}
	if got := a.svc.Snapshot().Messages; len(got) != 0 {
		t.Fatalf("snapshot still has %d messages after clear", len(got))
	}
	histPath := filepath.Join(a.dir, "history.jsonl")
	if st, err := os.Stat(histPath); err != nil {
		t.Fatalf("stat history.jsonl after clear: %v", err)
	} else if st.Size() != 0 {
		t.Fatalf("history.jsonl after clear: size=%d, want 0", st.Size())
	}
	// Contacts and the online/last-known peer information survive.
	if _, ok := a.svc.store.Contact(b.svc.id.NodeID); !ok {
		t.Fatal("contact was removed by ClearHistory")
	}
	if len(a.svc.Peers()) == 0 {
		t.Fatal("peer list is empty after ClearHistory")
	}
	// Bob's own local history and the downloaded file are independent.
	if m := b.msg(textID); m == nil {
		t.Fatal("ClearHistory on Alice removed Bob's local history")
	}
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("downloaded file was removed by ClearHistory: %v", err)
	}

	// Restart: the cleared state must be durable, and contacts/config intact.
	a2 := restartTestNode(t, a)
	if got := a2.svc.store.Messages(); len(got) != 0 {
		t.Fatalf("history resurrected after restart: %d messages", len(got))
	}
	if _, ok := a2.svc.store.Contact(b.svc.id.NodeID); !ok {
		t.Fatal("contact missing after restart following clear")
	}

	// Sending after a clear must work and persist only the new message.
	fresh, err := a2.svc.SendText(b.svc.id.NodeID, "清空后的新消息")
	if err != nil {
		t.Fatalf("SendText after clear: %v", err)
	}
	msgs := a2.svc.store.Messages()
	if len(msgs) != 1 || msgs[0].ID != fresh.ID || msgs[0].Text != "清空后的新消息" {
		t.Fatalf("messages after new send = %+v", msgs)
	}
	if err := a2.svc.ClearHistory(); err != nil {
		t.Fatalf("second ClearHistory: %v", err)
	}
	if len(a2.svc.store.Messages()) != 0 {
		t.Fatal("second clear left messages behind")
	}
	if st, err := os.Stat(histPath); err != nil || st.Size() != 0 {
		t.Fatalf("history.jsonl after second clear not empty: err=%v", err)
	}
}

func TestClearHistoryRejectsActiveTransfer(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	data := make([]byte, 8<<20+555)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "清空保护测试.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Slow the sender a little so both sides are measurably mid-stream.
	a.svc.testChunkDelay = 25 * time.Millisecond
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	id := created[0].ID
	waitFor(t, 10*time.Second, "outgoing transfer actively streaming", func() bool {
		m := a.msg(id)
		return m != nil && m.File != nil && m.File.Status == model.FileTransferring && m.File.Bytes > 0 && m.File.Bytes < m.File.Size
	})

	if err := a.svc.ClearHistory(); !errors.Is(err, ErrTransferInProgress) {
		t.Fatalf("sender ClearHistory during active transfer = %v, want ErrTransferInProgress", err)
	}
	if err := b.svc.ClearHistory(); !errors.Is(err, ErrTransferInProgress) {
		t.Fatalf("receiver ClearHistory during active transfer = %v, want ErrTransferInProgress", err)
	}
	// Nothing may have been lost by the refused attempts.
	if a.msg(id) == nil || b.msg(id) == nil {
		t.Fatal("refused ClearHistory removed transfer messages")
	}
	if len(a.svc.store.Messages()) == 0 || len(b.svc.store.Messages()) == 0 {
		t.Fatal("refused ClearHistory emptied local history")
	}

	a.svc.testChunkDelay = 0
	_, in := waitFileDone(t, a, b, id, 30*time.Second)
	savedPath := in.File.SavedPath
	if savedPath == "" {
		t.Fatal("transfer did not finish with a saved file")
	}
	// Once the transfer is idle, clearing is allowed.
	if err := a.svc.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory after transfer finished: %v", err)
	}
	if len(a.svc.store.Messages()) != 0 {
		t.Fatal("history not cleared after transfer finished")
	}
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("completed downloaded file should remain after clear: %v", err)
	}
}
