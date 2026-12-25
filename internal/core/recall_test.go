package core

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
)

func waitRecalledBoth(t *testing.T, a, b *testNode, id string) {
	t.Helper()
	waitFor(t, 6*time.Second, "recalled tombstone on both sides", func() bool {
		am, bm := a.msg(id), b.msg(id)
		return am != nil && bm != nil && am.Recalled && bm.Recalled
	})
}

func TestRecallDeliveredTextCompactsAndPersists(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	const secret = "只有我们知道的秘密内容-RECALL-ME"
	sent, err := a.svc.SendText(b.svc.id.NodeID, secret)
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives the text", func() bool {
		m := b.msg(sent.ID)
		return m != nil && m.Text == secret
	})
	waitFor(t, 5*time.Second, "Alice sees delivered", func() bool {
		m := a.msg(sent.ID)
		return m != nil && m.Status == model.TextDelivered
	})
	if !a.svc.CanRecall(sent.ID) {
		t.Fatal("delivered outgoing text should be recallable")
	}
	if b.svc.CanRecall(sent.ID) {
		t.Fatal("incoming message must not be recallable by the receiver")
	}
	if err := b.svc.RecallMessage(sent.ID); !errors.Is(err, ErrRecallNotOwn) {
		t.Fatalf("receiver RecallMessage = %v, want ErrRecallNotOwn", err)
	}

	// Read receipts arriving after a successful recall must not revive status.
	b.svc.MarkRead(a.svc.id.NodeID)
	waitFor(t, 5*time.Second, "Alice sees read", func() bool {
		m := a.msg(sent.ID)
		return m != nil && m.Status == model.TextRead
	})
	if !a.svc.CanRecall(sent.ID) {
		t.Fatal("read outgoing text should still be recallable while peer is online")
	}

	if err := a.svc.RecallMessage(sent.ID); err != nil {
		t.Fatalf("RecallMessage: %v", err)
	}
	waitRecalledBoth(t, a, b, sent.ID)

	for name, n := range map[string]*testNode{"Alice": a, "Bob": b} {
		m := n.msg(sent.ID)
		if !m.Recalled || m.Text != "" || m.File != nil || m.Status != "" {
			t.Fatalf("%s tombstone not scrubbed: %+v", name, m)
		}
		if m.Direction != model.DirectionOut && name == "Alice" {
			t.Fatalf("Alice tombstone direction = %q", m.Direction)
		}
		if m.Direction != model.DirectionIn && name == "Bob" {
			t.Fatalf("Bob tombstone direction = %q", m.Direction)
		}
		raw, err := os.ReadFile(filepath.Join(n.dir, "history.jsonl"))
		if err != nil {
			t.Fatalf("%s history: %v", name, err)
		}
		if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("RECALL-ME")) {
			t.Fatalf("%s history.jsonl still contains recalled content", name)
		}
		if !bytes.Contains(raw, []byte(`"recalled":true`)) {
			t.Fatalf("%s history.jsonl lacks the tombstone", name)
		}
	}
	if err := a.svc.RecallMessage(sent.ID); !errors.Is(err, ErrRecallAlready) {
		t.Fatalf("second RecallMessage = %v, want ErrRecallAlready", err)
	}

	// The conversation keeps working after a recall.
	next, err := a.svc.SendText(b.svc.id.NodeID, "撤回之后的新消息")
	if err != nil {
		t.Fatalf("SendText after recall: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives text after recall", func() bool {
		m := b.msg(next.ID)
		return m != nil && m.Text == "撤回之后的新消息" && !m.Recalled
	})
	waitFor(t, 5*time.Second, "text after recall delivered", func() bool {
		m := a.msg(next.ID)
		return m != nil && m.Status == model.TextDelivered
	})

	// Tombstones survive restarts; recoverPending must not resend or rewrite
	// them as pending messages.
	a2 := restartTestNode(t, a)
	b2 := restartTestNode(t, b)
	waitOnline(t, a2, b2)
	for name, n := range map[string]*testNode{"Alice": a2, "Bob": b2} {
		m := n.msg(sent.ID)
		if m == nil || !m.Recalled || m.Text != "" || m.File != nil {
			t.Fatalf("%s tombstone after restart: %+v", name, m)
		}
		raw, err := os.ReadFile(filepath.Join(n.dir, "history.jsonl"))
		if err != nil {
			t.Fatalf("%s history after restart: %v", name, err)
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("%s history.jsonl resurrected recalled content", name)
		}
	}
	if got := b2.msg(next.ID); got == nil || got.Text != "撤回之后的新消息" || got.Recalled {
		t.Fatalf("Bob lost the post-recall message after restart: %+v", got)
	}
	// A fresh message after restart still arrives normally.
	third, err := a2.svc.SendText(b2.svc.id.NodeID, "重启后的新消息")
	if err != nil {
		t.Fatalf("SendText after restart: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives message after restart", func() bool {
		m := b2.msg(third.ID)
		return m != nil && m.Text == "重启后的新消息"
	})
}

func TestRecallDeliveredFileRemovesReceiverCopy(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	data := make([]byte, 384<<10+321)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "含机密-将被撤回.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	id := created[0].ID
	_, in := waitFileDone(t, a, b, id, 20*time.Second)
	saved := in.File.SavedPath
	if _, err := os.Stat(saved); err != nil {
		t.Fatalf("saved file missing before recall: %v", err)
	}
	if !a.svc.CanRecall(id) {
		t.Fatal("completed outgoing file should be recallable")
	}
	if err := a.svc.RecallMessage(id); err != nil {
		t.Fatalf("RecallMessage(file): %v", err)
	}
	waitRecalledBoth(t, a, b, id)

	for name, n := range map[string]*testNode{"Alice": a, "Bob": b} {
		m := n.msg(id)
		if !m.Recalled || m.File != nil || m.Text != "" {
			t.Fatalf("%s recalled file tombstone still carries content: %+v", name, m)
		}
		raw, err := os.ReadFile(filepath.Join(n.dir, "history.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("含机密-将被撤回")) || bytes.Contains(raw, []byte(saved)) {
			t.Fatalf("%s history.jsonl still contains recalled file metadata", name)
		}
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("receiver's auto-saved copy should be removed on recall, err=%v", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("sender's original source file must not be deleted: %v", err)
	}
}

func TestRecallEligibilityRules(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, false) // manual file accept
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	// 1) A delivered message cannot be recalled while the peer is offline; once
	// the peer returns, recall is allowed again.
	first, err := a.svc.SendText(b.svc.id.NodeID, "上线时送达，稍后撤回")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "first message delivered", func() bool {
		m := a.msg(first.ID)
		return m != nil && m.Status == model.TextDelivered
	})
	b.svc.Stop()
	waitFor(t, 6*time.Second, "Alice notices Bob offline", func() bool { return !a.online(b.svc.id.NodeID) })
	if a.svc.CanRecall(first.ID) {
		t.Fatal("cannot recall while peer is offline")
	}
	if err := a.svc.RecallMessage(first.ID); !errors.Is(err, ErrRecallPeerOffline) {
		t.Fatalf("recall offline = %v, want ErrRecallPeerOffline", err)
	}
	if m := a.msg(first.ID); m == nil || m.Recalled || m.Text == "" {
		t.Fatalf("failed offline recall changed the message: %+v", m)
	}
	b2 := restartTestNode(t, b)
	waitOnline(t, a, b2)
	if !a.svc.CanRecall(first.ID) {
		t.Fatal("delivered message should be recallable again once peer is online")
	}

	// 2) An offline-queued message that has not been delivered cannot be
	// recalled or turned into a tombstone.
	b2.svc.Stop()
	waitFor(t, 6*time.Second, "Alice notices Bob offline again", func() bool { return !a.online(b2.svc.id.NodeID) })
	queued, err := a.svc.SendText(b2.svc.id.NodeID, "离线排队，不应允许撤回")
	if err != nil {
		t.Fatal(err)
	}
	if m := a.msg(queued.ID); m == nil || m.Status != model.TextPending {
		t.Fatalf("queued message status = %+v", m)
	}
	if a.svc.CanRecall(queued.ID) {
		t.Fatal("pending offline message must not be recallable")
	}
	if err := a.svc.RecallMessage(queued.ID); err == nil {
		t.Fatal("RecallMessage on pending offline message succeeded")
	}
	if m := a.msg(queued.ID); m == nil || m.Recalled || m.Text == "" {
		t.Fatalf("pending message changed by refused recall: %+v", m)
	}

	// 3) The first (delivered) message still recalls once Bob comes back; the
	// queued message is then delivered normally and remains recallable.
	b3 := restartTestNode(t, b2)
	waitOnline(t, a, b3)
	if err := a.svc.RecallMessage(first.ID); err != nil {
		t.Fatalf("recall after peer returns: %v", err)
	}
	waitRecalledBoth(t, a, b3, first.ID)
	waitFor(t, 5*time.Second, "queued message delivered after peer returns", func() bool {
		m := b3.msg(queued.ID)
		return m != nil && m.Text == "离线排队，不应允许撤回"
	})
	waitFor(t, 5*time.Second, "queued message acked", func() bool {
		m := a.msg(queued.ID)
		return m != nil && m.Status == model.TextDelivered
	})

	// 4) A file still waiting for manual acceptance is not "delivered" yet.
	small := filepath.Join(t.TempDir(), "等待接收.bin")
	if err := os.WriteFile(small, make([]byte, 64<<10+7), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := a.svc.SendFiles(b3.svc.id.NodeID, []string{small})
	if err != nil {
		t.Fatalf("SendFiles(manual): %v", err)
	}
	fileID := created[0].ID
	waitFor(t, 8*time.Second, "receiver pending manual accept", func() bool {
		m := b3.msg(fileID)
		return m != nil && m.File != nil && m.File.Status == model.FilePendingAccept
	})
	if a.svc.CanRecall(fileID) {
		t.Fatal("file waiting for manual acceptance must not be recallable")
	}
	if err := a.svc.RecallMessage(fileID); !errors.Is(err, ErrRecallNotDelivered) {
		t.Fatalf("recall pending file = %v, want ErrRecallNotDelivered", err)
	}
	if m := a.msg(fileID); m == nil || m.Recalled || m.File == nil {
		t.Fatalf("refused file recall changed message: %+v", m)
	}
	// Manual acceptance completes the file; it can then be recalled.
	if err := b3.svc.AcceptFile(fileID); err != nil {
		t.Fatalf("AcceptFile: %v", err)
	}
	waitFileDone(t, a, b3, fileID, 20*time.Second)
	if !a.svc.CanRecall(fileID) {
		t.Fatal("completed file should be recallable")
	}
	if err := a.svc.RecallMessage(fileID); err != nil {
		t.Fatalf("recall completed file: %v", err)
	}
	waitRecalledBoth(t, a, b3, fileID)
}
