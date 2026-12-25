package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestUnsendOfflineMessageIsNeverDelivered(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	// Bob goes offline; Alice sends a text and a queued file.
	b.svc.Stop()
	waitFor(t, 5*time.Second, "Bob offline at Alice", func() bool { return !a.online(b.svc.id.NodeID) })

	text, err := a.svc.SendText(b.svc.id.NodeID, "离线待发送，将被撤回")
	if err != nil {
		t.Fatalf("offline SendText: %v", err)
	}
	if !a.svc.CanUnsend(text.ID) {
		t.Fatal("offline pending text should be withdrawable")
	}
	if a.svc.CanRecall(text.ID) {
		t.Fatal("pending text must not be reported as online-recallable")
	}
	if a.svc.CanDeleteSent(text.ID) {
		t.Fatal("pending text is not sent successfully yet")
	}
	if err := a.svc.UnsendMessage(text.ID); err != nil {
		t.Fatalf("UnsendMessage(text): %v", err)
	}
	if m := a.msg(text.ID); m == nil || !m.Recalled || m.Text != "" {
		t.Fatalf("unsent text should be a scrubbed tombstone, got %+v", m)
	}
	if a.svc.CanUnsend(text.ID) {
		t.Fatal("recalled tombstone must not be withdrawable again")
	}

	src := filepath.Join(t.TempDir(), "不会被发出的文件.txt")
	if err := os.WriteFile(src, []byte("offline queued file payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("offline SendFiles: %v", err)
	}
	fileID := created[0].ID
	waitFor(t, 5*time.Second, "offline file becomes waiting", func() bool {
		m := a.msg(fileID)
		return m != nil && m.File != nil && m.File.Status == model.FileWaiting && a.svc.CanUnsend(fileID)
	})
	if err := a.svc.UnsendMessage(fileID); err != nil {
		t.Fatalf("UnsendMessage(file): %v", err)
	}
	if m := a.msg(fileID); m == nil || !m.Recalled || m.File != nil {
		t.Fatalf("unsent file should be a scrubbed tombstone, got %+v", m)
	}

	// Bob comes back: neither withdrawn item may be delivered.
	b = restartTestNode(t, b)
	a.svc.triggerDialNow(b.peer(a.svc.id.NodeID).Addr)
	if !a.online(b.svc.id.NodeID) {
		waitOnline(t, a, b)
	}
	time.Sleep(700 * time.Millisecond)
	if got := b.msg(text.ID); got != nil {
		t.Fatalf("withdrawn text reached Bob after reconnect: %+v", got)
	}
	if got := b.msg(fileID); got != nil {
		t.Fatalf("withdrawn file reached Bob after reconnect: %+v", got)
	}

	// A normal message after reconnect still arrives.
	next, err := a.svc.SendText(b.svc.id.NodeID, "撤回后仍可正常发送")
	if err != nil {
		t.Fatalf("SendText after unsend: %v", err)
	}
	waitFor(t, 6*time.Second, "new text delivered", func() bool {
		m := b.msg(next.ID)
		return m != nil && m.Text == "撤回后仍可正常发送"
	})

	if err := a.svc.UnsendMessage(text.ID); !errors.Is(err, ErrRecallAlready) {
		t.Fatalf("UnsendMessage on tombstone = %v, want ErrRecallAlready", err)
	}
}

func TestDeleteSentMessageRemovesOnlyLocalRecord(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{"127.0.0.1:" + itoa(portB)}, true)
	waitOnline(t, a, b)

	// Delivered text: deletable locally without touching Bob's copy.
	sent, err := a.svc.SendText(b.svc.id.NodeID, "已送达、稍后仅在本地删除")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "text delivered", func() bool {
		m := a.msg(sent.ID)
		return m != nil && m.Status == model.TextDelivered
	})
	if !a.svc.CanDeleteSent(sent.ID) {
		t.Fatal("delivered text should be deletable locally")
	}
	if b.svc.CanDeleteSent(sent.ID) {
		t.Fatal("receiver's incoming message must not be deletable through the sent-message rule")
	}
	if err := a.svc.DeleteSentMessage(sent.ID); err != nil {
		t.Fatalf("DeleteSentMessage(text): %v", err)
	}
	if a.msg(sent.ID) != nil {
		t.Fatal("deleted local text still present in Alice's store")
	}
	if got := b.msg(sent.ID); got == nil || got.Text != "已送达、稍后仅在本地删除" {
		t.Fatalf("Bob's copy of deleted text must remain, got %+v", got)
	}

	// Completed outgoing file: deleting the record must keep the file on disk.
	src := filepath.Join(t.TempDir(), "已发送文件.bin")
	if err := os.WriteFile(src, []byte("sent file content"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	fileID := created[0].ID
	_, in := waitFileDone(t, a, b, fileID, 20*time.Second)
	saved := in.File.SavedPath
	if !a.svc.CanDeleteSent(fileID) {
		t.Fatal("completed outgoing file should be deletable locally")
	}
	if err := a.svc.DeleteSentMessage(fileID); err != nil {
		t.Fatalf("DeleteSentMessage(file): %v", err)
	}
	if a.msg(fileID) != nil {
		t.Fatal("deleted outgoing file record still present in Alice's store")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("sender's source file must still exist after deleting the record: %v", err)
	}
	if _, err := os.Stat(saved); err != nil {
		t.Fatalf("receiver's saved copy must still exist: %v", err)
	}
	if got := b.msg(fileID); got == nil || got.File == nil || got.File.Status != model.FileDone {
		t.Fatalf("Bob's received file message must remain, got %+v", got)
	}

	// Pending offline messages are not "sent successfully" and cannot use the
	// delete path.
	b.svc.Stop()
	waitFor(t, 5*time.Second, "Bob offline at Alice", func() bool { return !a.online(b.svc.id.NodeID) })
	pending, err := a.svc.SendText(b.svc.id.NodeID, "离线未送达不能按已发送删除")
	if err != nil {
		t.Fatalf("offline SendText: %v", err)
	}
	if a.svc.CanDeleteSent(pending.ID) {
		t.Fatal("pending offline message must not be deletable as sent")
	}
	if err := a.svc.DeleteSentMessage(pending.ID); !errors.Is(err, ErrDeleteNotSent) {
		t.Fatalf("DeleteSentMessage(pending) = %v, want ErrDeleteNotSent", err)
	}
}
