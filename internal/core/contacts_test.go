package core

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

func TestPeerEndpointNormalization(t *testing.T) {
	for _, pair := range [][2]string{
		{"127.0.0.1:24256", "127.0.0.1:24256"},
		{" 127.0.0.1:24256 ", "127.0.0.1:24256"},
		{"LOCALHOST:24256", "localhost:24256"},
		{"[::1]:24256", "[::1]:24256"},
	} {
		if !samePeerEndpoint(pair[0], pair[1]) {
			t.Errorf("samePeerEndpoint(%q, %q) = false, want true", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{
		{"127.0.0.1:24256", "127.0.0.1:24257"},
		{"127.0.0.1:24256", "127.0.0.2:24256"},
		{"", "127.0.0.1:24256"},
	} {
		if samePeerEndpoint(pair[0], pair[1]) {
			t.Errorf("samePeerEndpoint(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}

func TestPeersCollapseSameEndpointDuplicates(t *testing.T) {
	n := newTestNode(t, "Bob", freeUDPPort(t), nil, true)
	const addr = "127.0.0.1:40123"
	// Simulate a contact book left behind by an older build: the same endpoint
	// has an older offline identity and a newer identity.
	if _, err := n.svc.store.UpsertContact(model.Peer{ID: "old-peer", Name: "旧名字", PublicKey: "old-key", Addr: addr, LastSeen: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.svc.store.UpsertContact(model.Peer{ID: "new-peer", Name: "新名字", PublicKey: "new-key", Addr: addr, LastSeen: 2000}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.svc.store.UpsertContact(model.Peer{ID: "other-peer", Name: "另一位", PublicKey: "other-key", Addr: "127.0.0.1:40124", LastSeen: 500}); err != nil {
		t.Fatal(err)
	}
	peers := n.svc.Peers()
	if len(peers) != 2 {
		t.Fatalf("Peers() returned %d rows, want 2: %+v", len(peers), peers)
	}
	seen := map[string]string{}
	for _, p := range peers {
		seen[p.ID] = p.Name
		if p.ID == "old-peer" {
			t.Fatalf("stale same-endpoint contact should be hidden, got %+v", p)
		}
	}
	if seen["new-peer"] != "新名字" || seen["other-peer"] != "另一位" {
		t.Fatalf("unexpected collapsed peers: %+v", peers)
	}
	// Read-side dedupe must not delete stored rows: historical messages can keep
	// referring to the old identity until direct evidence allows a durable clean.
	if _, ok := n.svc.store.Contact("old-peer"); !ok {
		t.Fatalf("Peers() should not mutate the contact store")
	}
	if !preferContactAtEndpoint(model.Peer{ID: "old-peer", LastSeen: 1}, model.Peer{ID: "new-peer", LastSeen: 999}, map[string]bool{"old-peer": true}) {
		t.Fatalf("an online peer must beat a newer offline identity at the same endpoint")
	}
}

func TestRenameUpdatesOneContactWithoutDuplicate(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	seedB := net.JoinHostPort("127.0.0.1", itoa(portB))
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{seedB}, true)
	waitOnline(t, a, b)
	aID := a.svc.id.NodeID

	before := b.peer(aID)
	if before.ID != aID || before.Name != "Alice" {
		t.Fatalf("initial peer view = %+v", before)
	}
	if err := a.svc.UpdateSettings("Alice 新名字", true, filepath.Join(a.dir, "downloads"), []string{seedB}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	waitFor(t, 6*time.Second, "Bob receives Alice's new profile name", func() bool {
		return b.peer(aID).Name == "Alice 新名字"
	})
	after := b.peer(aID)
	if after.ID != aID || after.Addr != net.JoinHostPort("127.0.0.1", itoa(portA)) {
		t.Fatalf("rename changed identity or endpoint: %+v", after)
	}
	if peers := b.svc.Peers(); len(peers) != 1 || peers[0].ID != aID || peers[0].Name != "Alice 新名字" {
		t.Fatalf("after rename Bob should have exactly one row for Alice, got %+v", peers)
	}
}

func TestIdentityResetAtSameEndpointRemovesStaleContact(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	seedB := net.JoinHostPort("127.0.0.1", itoa(portB))
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{seedB}, true)
	waitOnline(t, a, b)
	oldID := a.svc.id.NodeID
	oldMsg, err := a.svc.SendText(b.svc.id.NodeID, "旧身份时的消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives old-identity message and persists Alice", func() bool {
		_, ok := b.svc.store.Contact(oldID)
		return b.msg(oldMsg.ID) != nil && ok
	})
	oldContact, _ := b.svc.store.Contact(oldID)

	// Alice reinstalls / loses her identity file at the same data directory and
	// endpoint. The new identity must not leave the old row as an offline twin.
	a.svc.Stop()
	waitFor(t, 6*time.Second, "Bob sees old Alice go offline", func() bool { return !b.online(oldID) })
	if err := os.Remove(filepath.Join(a.dir, "identity.json")); err != nil {
		t.Fatalf("remove identity: %v", err)
	}
	svc2, err := NewService(Options{DataDir: a.dir, QUICPort: a.port, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService(new identity): %v", err)
	}
	t.Cleanup(func() { svc2.Stop() })
	if err := svc2.UpdateSettings("Alice 新身份", true, filepath.Join(a.dir, "downloads"), []string{seedB}); err != nil {
		t.Fatalf("UpdateSettings(new identity): %v", err)
	}
	// Simulate a legacy contact book where A learned its own old identity via a
	// PEX record before this fix existed.
	if _, err := svc2.store.UpsertContact(oldContact); err != nil {
		t.Fatalf("seed legacy self contact: %v", err)
	}
	if err := svc2.Start(); err != nil {
		t.Fatalf("Start(new identity): %v", err)
	}
	if _, still := svc2.store.Contact(oldID); still {
		t.Fatalf("startup should remove a stale contact pointing at our own listener")
	}
	if !svc2.isOwnEndpoint(oldContact.Addr) {
		t.Fatalf("isOwnEndpoint(%q) = false, want true", oldContact.Addr)
	}
	if svc2.isOwnEndpoint(net.JoinHostPort("127.0.0.1", itoa(portB))) {
		t.Fatalf("isOwnEndpoint treated another node's port as our own listener")
	}
	newID := svc2.id.NodeID
	if newID == oldID {
		t.Fatalf("new identity unexpectedly reused old node id")
	}
	a2 := &testNode{t: t, svc: svc2, dir: a.dir, port: a.port, name: "Alice 新身份"}
	waitOnline(t, a2, b)
	waitFor(t, 6*time.Second, "Bob removes stale old-identity contact", func() bool {
		_, stillThere := b.svc.store.Contact(oldID)
		return !stillThere
	})
	p := b.peer(newID)
	if p.ID != newID || p.Name != "Alice 新身份" || p.Addr != net.JoinHostPort("127.0.0.1", itoa(portA)) || !p.Online {
		t.Fatalf("new online neighbor view = %+v", p)
	}
	peers := b.svc.Peers()
	if len(peers) != 1 || peers[0].ID != newID || !peers[0].Online {
		t.Fatalf("after identity reset Bob should show one online contact, got %+v", peers)
	}
	// A stale PEX entry for the old identity must not resurrect the duplicate
	// while the new identity is online at the same endpoint.
	b.svc.handlePeers(&peerConn{nodeID: newID}, []protocol.PeerRecord{{
		NodeID: oldID, Name: oldContact.Name, PublicKey: oldContact.PublicKey, Addr: oldContact.Addr, LastSeen: oldContact.LastSeen,
	}})
	if _, resurrected := b.svc.store.Contact(oldID); resurrected {
		t.Fatalf("stale PEX record resurrected old-identity contact while new identity is online")
	}
	// The old identity's history is deliberately not merged into the new key;
	// it remains on disk for audit/recovery rather than being misattributed.
	if m, ok := b.svc.store.Message(oldMsg.ID); !ok || m.PeerID != oldID {
		t.Fatalf("old message should be kept under its original identity: %+v, %v", m, ok)
	}
}
