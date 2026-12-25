package core

import (
	"net"
	"testing"
	"time"

	"qingchat/internal/model"
)

func dialDirect(t *testing.T, from, to *testNode) {
	t.Helper()
	addr := net.JoinHostPort("127.0.0.1", itoa(to.port))
	from.svc.addPexHint(addr)
	from.svc.triggerDialNow(addr)
}

// TestEphemeralNeighborMemoryOnly verifies: an auto-discovered peer with no
// chat history and not configured as a seed is shown Online in Peers() via the
// in-memory verified connection table, never written to contacts.json, and
// disappears from the contact list when it goes offline.
func TestEphemeralNeighborMemoryOnly(t *testing.T) {
	b := newTestNode(t, "Bob", freeUDPPort(t), nil, true)
	a := newTestNode(t, "Alice", freeUDPPort(t), nil, true)

	dialDirect(t, a, b)
	waitFor(t, 8*time.Second, "both see each other online", func() bool {
		return a.online(b.svc.id.NodeID) && b.online(a.svc.id.NodeID)
	})

	if _, ok := a.svc.store.Contact(b.svc.id.NodeID); ok {
		t.Fatal("chatless auto-discovered peer was persisted into contacts.json on A")
	}
	if _, ok := b.svc.store.Contact(a.svc.id.NodeID); ok {
		t.Fatal("chatless auto-discovered peer was persisted into contacts.json on B")
	}

	// Bob goes offline: Alice's verified connection drops, Bob leaves memory
	// presence and disappears from the contact list entirely (not just offline).
	b.svc.Stop()
	waitFor(t, 8*time.Second, "Bob disappears from Alice's list on offline", func() bool {
		return a.peer(b.svc.id.NodeID).ID == ""
	})

	// Restarting Alice keeps the list clean; an ephemeral neighbor never comes back from disk.
	a2 := restartTestNode(t, a)
	if len(a2.svc.Peers()) != 0 {
		t.Fatalf("ephemeral neighbor reappeared after restart without being online: %+v", a2.svc.Peers())
	}
}

// TestChatPromotesNeighborToPersistentFriend verifies: sending the first
// message to an ephemeral online neighbor works immediately (even though it
// was not in contacts.json yet), promotes it on BOTH sides to a durable
// contact, and keeps the friend visible (Offline) when they later go offline.
func TestChatPromotesNeighborToPersistentFriend(t *testing.T) {
	b := newTestNode(t, "Bob", freeUDPPort(t), nil, true)
	a := newTestNode(t, "Alice", freeUDPPort(t), nil, true)

	dialDirect(t, a, b)
	waitFor(t, 8*time.Second, "A and B online via memory presence", func() bool {
		return a.online(b.svc.id.NodeID) && b.online(a.svc.id.NodeID)
	})
	bID := b.svc.id.NodeID
	aID := a.svc.id.NodeID

	sent, err := a.svc.SendText(bID, "第一条消息，自动成为好友")
	if err != nil {
		t.Fatalf("SendText to ephemeral online neighbor failed: %v", err)
	}
	if _, ok := a.svc.store.Contact(bID); !ok {
		t.Fatal("outgoing first message did not persist contact on sender")
	}
	waitFor(t, 5*time.Second, "Bob receives first message and promotes Alice to durable contact", func() bool {
		m := b.msg(sent.ID)
		_, ok := b.svc.store.Contact(aID)
		return m != nil && m.Text == "第一条消息，自动成为好友" && ok
	})
	waitFor(t, 5*time.Second, "Alice sees message delivered", func() bool {
		m := a.msg(sent.ID)
		return m != nil && m.Status == model.TextDelivered
	})

	// Bob replies back as well.
	if _, err := b.svc.SendText(aID, "收到，现在是持久好友了"); err != nil {
		t.Fatalf("Bob SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Alice receives reply", func() bool {
		for _, m := range a.svc.store.Messages() {
			if m.Direction == model.DirectionIn && m.Text == "收到，现在是持久好友了" {
				return true
			}
		}
		return false
	})

	// Bob goes offline: persisted friend stays in list as Offline with history.
	b.svc.Stop()
	waitFor(t, 8*time.Second, "Bob shown Offline (not removed) after going offline", func() bool {
		p := a.peer(bID)
		return p.ID == bID && !p.Online
	})

	// Restart Alice: friend and chat history survive on disk.
	a2 := restartTestNode(t, a)
	if p := a2.peer(bID); p.ID != bID || p.Online {
		t.Fatalf("persisted offline friend missing after restart: %+v", p)
	}
	if len(a2.svc.store.Messages()) != 2 {
		t.Fatalf("expected 2 persisted messages after restart, got %d", len(a2.svc.store.Messages()))
	}
}

// TestManualSeedPersistedWithoutChat verifies that a peer configured in
// config.seeds is persisted on the seed-configuring side even without chat,
// while the receiving side without seeds/history does not persist the dialer.
func TestManualSeedPersistedWithoutChat(t *testing.T) {
	portB := freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	bAddr := net.JoinHostPort("127.0.0.1", itoa(portB))
	a := newTestNode(t, "Alice", freeUDPPort(t), []string{bAddr}, true)

	waitFor(t, 8*time.Second, "seed dial establishes verified online peer", func() bool {
		return a.online(b.svc.id.NodeID)
	})
	if _, ok := a.svc.store.Contact(b.svc.id.NodeID); !ok {
		t.Fatal("explicit seed peer was not persisted on seed-configuring side")
	}
	// Give Bob a brief moment to run onPeerConnected if it were going to write.
	time.Sleep(200 * time.Millisecond)
	if _, ok := b.svc.store.Contact(a.svc.id.NodeID); ok {
		t.Fatal("receiving side without seed/history persisted ephemeral dialer")
	}
}
