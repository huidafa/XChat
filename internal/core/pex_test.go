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

// ghostContact starts a throw-away node, captures its authenticated identity,
// then stops it. The returned record looks exactly like an offline contact that
// an old build would have broadcast through PEX and a recipient would have
// imported as an "offline friend".
func ghostContact(t *testing.T, name, addr string) protocol.PeerRecord {
	t.Helper()
	port := freeUDPPort(t)
	n := newTestNode(t, name, port, nil, true)
	if addr == "" {
		addr = net.JoinHostPort("127.0.0.1", itoa(port))
	}
	rec := protocol.PeerRecord{
		NodeID:    n.svc.id.NodeID,
		Name:      name,
		PublicKey: n.svc.Self().PublicKey,
		Addr:      addr,
		LastSeen:  time.Now().UnixMilli(),
	}
	n.svc.Stop()
	return rec
}

func TestPEXIntroducesOnlyAuthenticatedOnlinePeers(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)

	ghost := ghostContact(t, "Ghost", "")
	pc := &peerConn{nodeID: b.svc.id.NodeID, remoteAddr: net.JoinHostPort("127.0.0.1", itoa(portB))}
	a.svc.handlePeers(pc, []protocol.PeerRecord{ghost})

	if _, ok := a.svc.store.Contact(ghost.NodeID); ok {
		t.Fatal("PEX immediately wrote an offline/unreachable peer into contacts")
	}
	a.svc.mu.Lock()
	_, hinted := a.svc.pexHints[ghost.Addr]
	a.svc.mu.Unlock()
	if !hinted {
		t.Fatal("PEX record did not produce a short-lived dial hint")
	}
	// Give the failed dial a moment; an unreachable peer must never become a
	// contact row (that was the "offline test ghost" symptom).
	time.Sleep(400 * time.Millisecond)
	if _, ok := a.svc.store.Contact(ghost.NodeID); ok {
		t.Fatal("failed PEX dial created an offline contact row")
	}
	if _, online := a.svc.store.Contact(ghost.NodeID); online {
		t.Fatal("unreachable ghost became a contact")
	}

	// An actually online peer introduced only through PEX must connect and then
	// appear with its authenticated identity.
	portC := freeUDPPort(t)
	c := newTestNode(t, "Carol", portC, nil, true)
	cRec := protocol.PeerRecord{
		NodeID:    c.svc.id.NodeID,
		Name:      "Carol",
		PublicKey: c.svc.Self().PublicKey,
		Addr:      net.JoinHostPort("127.0.0.1", itoa(portC)),
		LastSeen:  time.Now().UnixMilli(),
	}
	a.svc.handlePeers(pc, []protocol.PeerRecord{cRec})
	waitFor(t, 10*time.Second, "Alice connects to PEX-introduced Carol", func() bool {
		return a.online(c.svc.id.NodeID)
	})
	if p := a.peer(c.svc.id.NodeID); p.ID != c.svc.id.NodeID || p.Name != "Carol" || !p.Online {
		t.Fatalf("PEX-introduced online peer view = %+v", p)
	}
	if _, ok := a.svc.store.Contact(ghost.NodeID); ok {
		t.Fatal("offline ghost appeared alongside the authenticated PEX peer")
	}
}

func TestPEXRejectsRemoteLoopbackAndLocalInterfaceRecords(t *testing.T) {
	portB := freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	remoteSender := &peerConn{nodeID: "remote-sender", remoteAddr: "10.20.30.40:24256"}

	// Loopback record from a non-loopback (LAN) sender: this is how 127.0.0.1
	// test ghosts used to reach a fresh machine. It must be ignored completely.
	ghost := ghostContact(t, "LoopbackGhost", "")
	b.svc.handlePeers(remoteSender, []protocol.PeerRecord{ghost})
	if _, ok := b.svc.store.Contact(ghost.NodeID); ok {
		t.Fatal("remote PEX loopback record created a contact")
	}
	b.svc.mu.Lock()
	_, hinted := b.svc.pexHints[ghost.Addr]
	b.svc.mu.Unlock()
	if hinted {
		t.Fatal("remote PEX loopback record produced a dial hint")
	}

	// A record pointing at one of our own interface IPs (old local test peer on
	// a non-default port) is equally impossible as a remote peer.
	if locals := localIPv4s(); len(locals) > 0 {
		localAddr := net.JoinHostPort(locals[0], "25199")
		localGhost := ghost
		localGhost.Addr = localAddr
		b.svc.handlePeers(remoteSender, []protocol.PeerRecord{localGhost})
		if _, ok := b.svc.store.Contact(localGhost.NodeID); ok {
			t.Fatal("remote PEX local-interface record created a contact")
		}
		b.svc.mu.Lock()
		_, hinted = b.svc.pexHints[localAddr]
		b.svc.mu.Unlock()
		if hinted {
			t.Fatal("remote PEX local-interface record produced a dial hint")
		}
	}

	// Same-machine test peers legitimately exchange loopback records. A
	// loopback sender may still create a dial hint, but still not a contact
	// until a real connection succeeds.
	loopSender := &peerConn{nodeID: "loopback-sender", remoteAddr: net.JoinHostPort("127.0.0.1", itoa(portB))}
	b.svc.handlePeers(loopSender, []protocol.PeerRecord{ghost})
	if _, ok := b.svc.store.Contact(ghost.NodeID); ok {
		t.Fatal("loopback-sender PEX record immediately created a contact")
	}
	b.svc.mu.Lock()
	_, hinted = b.svc.pexHints[ghost.Addr]
	b.svc.mu.Unlock()
	if !hinted {
		t.Fatal("loopback test PEX record should produce a dial hint")
	}
}

func TestBuildPeerRecordsAdvertisesOnlyOnlineContacts(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)

	ghost := ghostContact(t, "OfflineGhost", "10.99.0.5:24256")
	if _, err := b.svc.store.UpsertContact(model.Peer{
		ID: ghost.NodeID, Name: ghost.Name, PublicKey: ghost.PublicKey, Addr: ghost.Addr, LastSeen: ghost.LastSeen,
	}); err != nil {
		t.Fatalf("seed offline ghost contact: %v", err)
	}
	before := time.Now().UnixMilli()
	recs := b.svc.buildPeerRecords("")
	foundAlice := false
	for _, r := range recs {
		if r.NodeID == ghost.NodeID {
			t.Fatal("offline contact was advertised in PEX")
		}
		if r.NodeID == a.svc.id.NodeID {
			foundAlice = true
			if r.LastSeen < before-2000 {
				t.Fatalf("online PEX record carries stale LastSeen %d (before %d)", r.LastSeen, before)
			}
		}
	}
	if !foundAlice {
		t.Fatalf("online contact Alice missing from PEX records: %+v", recs)
	}
	for _, r := range b.svc.buildPeerRecords(a.svc.id.NodeID) {
		if r.NodeID == ghost.NodeID || r.NodeID == a.svc.id.NodeID {
			t.Fatalf("buildPeerRecords excludedID leaked forbidden peer: %+v", r)
		}
	}
}

func TestPeerExchangeDoesNotImportOfflineGhostsFromPollutedPeer(t *testing.T) {
	portA, portB, portC := freeUDPPort(t), freeUDPPort(t), freeUDPPort(t)
	c := newTestNode(t, "Carol", portC, nil, true)
	b := newTestNode(t, "Bob", portB, []string{net.JoinHostPort("127.0.0.1", itoa(portC))}, true)
	waitOnline(t, b, c)

	ghost := ghostContact(t, "OldTestGhost", "10.99.0.5:24256")
	if _, err := b.svc.store.UpsertContact(model.Peer{
		ID: ghost.NodeID, Name: ghost.Name, PublicKey: ghost.PublicKey, Addr: ghost.Addr, LastSeen: ghost.LastSeen,
	}); err != nil {
		t.Fatalf("seed polluted peer contact: %v", err)
	}

	// Fresh Alice connects only to Bob. Bob knows Carol (online) and an offline
	// ghost. Alice must discover Carol through PEX, but must not import Ghost.
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)
	waitFor(t, 12*time.Second, "Alice discovers online Carol through PEX", func() bool {
		return a.online(c.svc.id.NodeID)
	})
	time.Sleep(500 * time.Millisecond)
	if _, ok := a.svc.store.Contact(ghost.NodeID); ok {
		t.Fatal("fresh install imported Bob's offline/test ghost through PEX")
	}
	a.svc.mu.Lock()
	_, hinted := a.svc.pexHints[ghost.Addr]
	a.svc.mu.Unlock()
	if hinted {
		t.Fatal("fresh install received a PEX dial hint for Bob's offline ghost")
	}
	for _, p := range a.svc.Peers() {
		if p.ID == ghost.NodeID {
			t.Fatalf("ghost peer visible in fresh install's peer list: %+v", p)
		}
		if p.ID == c.svc.id.NodeID && !p.Online {
			t.Fatalf("Carol should be online after PEX discovery: %+v", p)
		}
	}
}

func TestReconcilePersistedContactsOnStartup(t *testing.T) {
	dir := t.TempDir()
	port := freeUDPPort(t)
	newSvc := func() *Service {
		svc, err := NewService(Options{
			DataDir:                  dir,
			QUICPort:                 port,
			DisableDiscovery:         true,
			PurgeLegacyGhostContacts: true,
			Logger:                   quietLogger(),
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		return svc
	}
	svc1 := newSvc()
	defer svc1.Stop()

	contacts := []model.Peer{
		{ID: "ghost-lo", Name: "LoopbackGhost", Addr: "127.0.0.1:25091", LastSeen: time.Now().Add(-time.Hour).UnixMilli()},
		{ID: "remote-chat-friend", Name: "RealRemote", Addr: "203.0.113.10:24256", LastSeen: time.Now().Add(-time.Hour).UnixMilli()},
		{ID: "remote-legacy-chatless", Name: "LegacyPexGhost", Addr: "203.0.113.11:24256", LastSeen: time.Now().Add(-time.Hour).UnixMilli()},
	}
	if locals := localIPv4s(); len(locals) > 0 {
		contacts = append(contacts, model.Peer{
			ID: "ghost-lan", Name: "OwnLanTestGhost",
			Addr: net.JoinHostPort(locals[0], "25150"), LastSeen: time.Now().Add(-time.Hour).UnixMilli(),
		})
	}
	for _, c := range contacts {
		if _, err := svc1.store.UpsertContact(c); err != nil {
			t.Fatalf("seed contact %s: %v", c.Name, err)
		}
	}
	// One real offline friend has chat history with us; they must survive the
	// one-time legacy cleanup. The remote chatless contact is the classic old
	// PEX ghost and must be removed.
	if err := svc1.store.PutMessage(&model.ChatMessage{
		ID: "msg-remote", PeerID: "remote-chat-friend", SenderID: "me",
		Direction: model.DirectionIn, Kind: model.KindText, Text: "之前的聊天",
		Timestamp: time.Now().Add(-time.Hour).UnixMilli(), Status: model.TextDelivered,
	}, true); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	if err := svc1.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, ok := svc1.store.Contact("ghost-lo"); ok {
		t.Fatal("loopback ghost contact survived startup cleanup")
	}
	if len(localIPv4s()) > 0 {
		if _, ok := svc1.store.Contact("ghost-lan"); ok {
			t.Fatal("local-interface ghost contact survived startup cleanup")
		}
	}
	if _, ok := svc1.store.Contact("remote-legacy-chatless"); !ok {
		t.Fatal("existing persisted contact must be kept (only self/local ghosts are removed at startup)")
	}
	if p, ok := svc1.store.Contact("remote-chat-friend"); !ok || p.Addr != "203.0.113.10:24256" {
		t.Fatalf("remote contact changed: %+v, ok=%v", p, ok)
	}
	if _, err := os.Stat(filepath.Join(dir, "legacy_pex_cleanup_v1.done")); !os.IsNotExist(err) {
		t.Fatalf("legacy cleanup marker file should no longer be written, stat err=%v", err)
	}

	// Existing persisted contacts are kept on restart (users can delete them
	// manually once and new ephemeral peers are never auto-written to disk).
	svc1.Stop()
	svc2 := newSvc()
	defer svc2.Stop()
	if _, err := svc2.store.UpsertContact(model.Peer{
		ID: "existing-offline-friend", Name: "ExistingOfflineFriend",
		Addr: "203.0.113.12:24256", LastSeen: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc2.Start(); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if _, ok := svc2.store.Contact("existing-offline-friend"); !ok {
		t.Fatal("existing offline contact was removed on restart")
	}
	if _, ok := svc2.store.Contact("remote-chat-friend"); !ok {
		t.Fatal("chat-history friend disappeared on restart")
	}
}
