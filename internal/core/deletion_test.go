package core

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

func TestDeleteConversationHistoryKeepsContactAndOtherPeers(t *testing.T) {
	portA, portB, portC := freeUDPPort(t), freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	c := newTestNode(t, "Carol", portC, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)
	waitOnline(t, c, b)

	if _, err := a.svc.SendText(b.svc.id.NodeID, "来自 Alice 的消息"); err != nil {
		t.Fatalf("Alice SendText: %v", err)
	}
	fromBob, err := b.svc.SendText(a.svc.id.NodeID, "Bob 回复 Alice")
	if err != nil {
		t.Fatalf("Bob SendText to Alice: %v", err)
	}
	fromCarol, err := c.svc.SendText(b.svc.id.NodeID, "Carol 给 Bob 的消息")
	if err != nil {
		t.Fatalf("Carol SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob has all three messages", func() bool {
		return len(b.svc.store.Messages()) == 3
	})
	if m := b.msg(fromBob.ID); m == nil {
		t.Fatalf("Bob's outgoing message %s missing", fromBob.ID)
	}

	// Delete only Alice's conversation on Bob.
	n, err := b.svc.DeleteConversationHistory(a.svc.id.NodeID)
	if err != nil {
		t.Fatalf("DeleteConversationHistory: %v", err)
	}
	if n != 2 {
		t.Fatalf("removed %d messages, want 2 (Alice incoming + Bob outgoing)", n)
	}
	if got := len(b.svc.store.Messages()); got != 1 {
		t.Fatalf("Bob has %d messages after deleting Alice, want 1 (Carol's)", got)
	}
	if m := b.msg(fromBob.ID); m != nil {
		t.Fatal("Bob's outgoing message to Alice survived conversation deletion")
	}
	if m := b.msg(fromCarol.ID); m == nil {
		t.Fatal("Carol's message was removed by deleting Alice's conversation")
	}
	if _, ok := b.svc.store.Contact(a.svc.id.NodeID); !ok {
		t.Fatal("deleting chat history removed Alice contact")
	}
	if !b.online(a.svc.id.NodeID) {
		t.Fatal("deleting chat history disconnected Alice")
	}
	if got := len(a.svc.store.Messages()); got != 2 {
		t.Fatalf("Alice's own history changed: %d messages, want 2", got)
	}
	// history.jsonl on Bob must be the compacted single remaining line.
	histPath := filepath.Join(b.dir, "history.jsonl")
	st, err := os.Stat(histPath)
	if err != nil || st.Size() == 0 {
		t.Fatalf("history.jsonl after per-peer delete: %v, size=%v", err, st)
	}

	// Alice can keep chatting; only Bob's old history was deleted.
	sent, err := a.svc.SendText(b.svc.id.NodeID, "删除后还能聊天")
	if err != nil {
		t.Fatalf("Alice SendText after deletion: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives new message after deleting his history", func() bool {
		m := b.msg(sent.ID)
		return m != nil && m.Text == "删除后还能聊天"
	})
}

func TestDeleteConversationHistoryRejectsActiveTransfer(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)
	if _, err := a.svc.SendText(b.svc.id.NodeID, "保留的消息"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives message", func() bool { return len(b.svc.store.Messages()) == 1 })

	// Simulate an in-flight incoming stream for Alice; deletion must refuse and
	// keep both messages and transfer state so the stream can finish safely.
	b.svc.mu.Lock()
	b.svc.inStates["in-flight"] = &inTransfer{msgID: "in-flight", peerID: a.svc.id.NodeID, active: true}
	b.svc.mu.Unlock()
	if _, err := b.svc.DeleteConversationHistory(a.svc.id.NodeID); !errors.Is(err, ErrTransferInProgress) {
		t.Fatalf("DeleteConversationHistory during active transfer = %v, want ErrTransferInProgress", err)
	}
	if got := len(b.svc.store.Messages()); got != 1 {
		t.Fatalf("refused delete changed history: %d messages, want 1", got)
	}
	b.svc.mu.Lock()
	_, stillThere := b.svc.inStates["in-flight"]
	delete(b.svc.inStates, "in-flight")
	b.svc.mu.Unlock()
	if !stillThere {
		t.Fatal("refused delete dropped active transfer state")
	}
	if _, err := b.svc.DeleteConversationHistory(a.svc.id.NodeID); err != nil {
		t.Fatalf("DeleteConversationHistory after transfer cleared: %v", err)
	}
	if len(b.svc.store.Messages()) != 0 {
		t.Fatal("history still present after deleting with no active transfer")
	}
}

func TestDeleteOfflineContactRemovesFriendAndHistoryAndReappearsOnline(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)
	aID := a.svc.id.NodeID
	aPub := a.svc.Self().PublicKey

	if _, err := a.svc.SendText(b.svc.id.NodeID, "Alice 的聊天记录"); err != nil {
		t.Fatalf("Alice SendText: %v", err)
	}
	if _, err := b.svc.SendText(aID, "Bob 的聊天记录"); err != nil {
		t.Fatalf("Bob SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "both sides have two messages", func() bool {
		return len(a.svc.store.Messages()) == 2 && len(b.svc.store.Messages()) == 2
	})

	// Online contacts cannot be deleted.
	if _, err := b.svc.DeleteOfflineContact(aID); !errors.Is(err, ErrContactOnline) {
		t.Fatalf("DeleteOfflineContact(online) = %v, want ErrContactOnline", err)
	}
	if _, ok := b.svc.store.Contact(aID); !ok {
		t.Fatal("online delete attempt removed contact")
	}
	if len(b.svc.store.Messages()) != 2 {
		t.Fatal("online delete attempt removed history")
	}

	// Alice goes offline. Bob deletes her row; both contact and history go away.
	a.svc.Stop()
	waitFor(t, 8*time.Second, "Bob sees Alice offline", func() bool { return !b.online(aID) })
	n, err := b.svc.DeleteOfflineContact(aID)
	if err != nil {
		t.Fatalf("DeleteOfflineContact(offline): %v", err)
	}
	if n != 2 {
		t.Fatalf("removed %d messages with contact, want 2", n)
	}
	if _, ok := b.svc.store.Contact(aID); ok {
		t.Fatal("offline contact still exists after deletion")
	}
	if got := len(b.svc.store.Messages()); got != 0 {
		t.Fatalf("Bob still has %d messages after deleting offline contact", got)
	}
	if len(b.svc.Peers()) != 0 {
		t.Fatalf("deleted offline contact still visible in Peers(): %+v", b.svc.Peers())
	}
	// Alice's copy of the history is untouched (deletion is local to Bob).
	if got := len(a.svc.store.Messages()); got != 2 {
		t.Fatalf("Alice's local history changed to %d messages", got)
	}

	// A PEX record from another peer for an offline/unreachable address must
	// not write the deleted friend back into contacts or show them in Peers().
	rec := protocol.PeerRecord{
		NodeID:    aID,
		Name:      "Alice",
		PublicKey: aPub,
		Addr:      "10.99.0.5:24256",
		LastSeen:  time.Now().UnixMilli(),
	}
	b.svc.handlePeers(&peerConn{nodeID: "some-online-peer", remoteAddr: "10.99.0.9:24256"}, []protocol.PeerRecord{rec})
	time.Sleep(300 * time.Millisecond)
	if _, ok := b.svc.store.Contact(aID); ok {
		t.Fatal("PEX record resurrected deleted offline contact into store")
	}
	for _, p := range b.svc.Peers() {
		if p.ID == aID {
			t.Fatalf("PEX record made deleted offline friend visible again: %+v", p)
		}
	}

	// When Alice comes back online, direct authenticated contact adds her back
	// automatically and clears the suppression marker; Bob's old history stays gone.
	a2 := restartTestNode(t, a)
	waitFor(t, 10*time.Second, "Bob sees restarted Alice online again", func() bool {
		return b.online(aID)
	})
	if p := b.peer(aID); !p.Online || p.Name != "Alice" {
		t.Fatalf("reappearing online neighbor not shown correctly: %+v", p)
	}
	if got := len(b.svc.store.Messages()); got != 0 {
		t.Fatalf("Bob's deleted history came back with Alice: %d messages", got)
	}
	// Chatting works again after the automatic re-add.
	sent, err := a2.svc.SendText(b.svc.id.NodeID, "重新上线后的消息")
	if err != nil {
		t.Fatalf("SendText after reappearing: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives message from re-added Alice and persists contact again", func() bool {
		_, ok := b.svc.store.Contact(aID)
		return b.msg(sent.ID) != nil && ok
	})
}

func TestDeleteOfflineContactAlsoRefusesActiveTransfer(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)
	aID := a.svc.id.NodeID
	a.svc.Stop()
	waitFor(t, 8*time.Second, "Bob sees Alice offline", func() bool { return !b.online(aID) })
	// Seed an offline contact row (as if she had chatted before) so this test
	// verifies that a refused delete leaves the contact row intact.
	if _, err := b.svc.store.UpsertContact(model.Peer{ID: aID, Name: "Alice", Addr: net.JoinHostPort("127.0.0.1", itoa(portA))}); err != nil {
		t.Fatal(err)
	}
	// An incoming transfer state can linger briefly after disconnect; while it
	// is active the deletion must refuse rather than orphan a stream.
	b.svc.mu.Lock()
	b.svc.inStates["stale-active"] = &inTransfer{msgID: "stale-active", peerID: aID, active: true}
	b.svc.mu.Unlock()
	if _, err := b.svc.DeleteOfflineContact(aID); !errors.Is(err, ErrTransferInProgress) {
		t.Fatalf("DeleteOfflineContact with active transfer = %v, want ErrTransferInProgress", err)
	}
	if _, ok := b.svc.store.Contact(aID); !ok {
		t.Fatal("refused offline delete removed contact")
	}
	b.svc.mu.Lock()
	delete(b.svc.inStates, "stale-active")
	b.svc.mu.Unlock()
	if _, err := b.svc.DeleteOfflineContact(aID); err != nil {
		t.Fatalf("DeleteOfflineContact after clearing transfer: %v", err)
	}
	if _, ok := b.svc.store.Contact(aID); ok {
		t.Fatal("offline contact still exists after retry")
	}
}
