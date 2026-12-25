package feiq

import (
	"bytes"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestParseTargetsSharedSeedRules(t *testing.T) {
	entries, order := parseTargets([]string{
		"10.22.104.5",
		"10.22.104.6:1426",
		"10.22.104.5",       // duplicate IP: the first entry wins
		"feiq.local",        // host names are never resolved
		"10.22.104.7:70000", // invalid port
		"fe80::1",
		"",
		" 10.22.104.8 ",
	}, DefaultPort)
	if len(order) != 3 {
		t.Fatalf("order = %v, want 3 IPv4 targets", order)
	}
	if ent := entries["10.22.104.5"]; ent.port != DefaultPort || ent.addr != "10.22.104.5:1425" || ent.tcp != "10.22.104.5:1425" {
		t.Fatalf("default-port entry = %+v", ent)
	}
	if ent := entries["10.22.104.6"]; ent.port != 1426 || ent.addr != "10.22.104.6:1426" {
		t.Fatalf("explicit-port entry = %+v", ent)
	}
	if ent, ok := entries["10.22.104.8"]; !ok || ent.port != DefaultPort {
		t.Fatalf("trimmed entry = %+v (ok=%v)", ent, ok)
	}
	for _, bad := range []string{"feiq.local", "10.22.104.7", "fe80::1"} {
		if _, ok := entries[bad]; ok {
			t.Fatalf("rejected target %q was accepted", bad)
		}
	}
}

// TestMultiplePeersRoutingAndIsolation drives one engine against two shared
// 「好友与网段」 peers and verifies per-peer routing of text, ACKs, dedup and
// read state.
func TestMultiplePeersRoutingAndIsolation(t *testing.T) {
	mockA := newMockPeer(t, "127.0.0.1")
	mockB := newMockPeer(t, "127.0.0.2")
	dir := t.TempDir()
	e := newTestEngineWithTargets(t, dir, []string{mockA.target(), mockB.target()}, nil)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	// Both candidates are probed with a unicast BR_ENTRY from the same port.
	entryA := mockA.expectUDP(t, 2*time.Second)
	entryB := mockB.expectUDP(t, 2*time.Second)
	for name, in := range map[string]udpIn{"A": entryA, "B": entryB} {
		if in.pkt.base() != CmdBrEntry || in.pkt.Command != CmdBrEntry|OptFileAttach || in.src.Port != port {
			t.Fatalf("BR_ENTRY to %s = %s from %d", name, describePacket(in.pkt, in.raw), in.src.Port)
		}
	}
	mockA.sendAnsEntry(t, port, "1001", "甲", mockHost, mockVersion())
	mockB.sendAnsEntry(t, port, "1002", "乙", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "A online", func(p Peer) bool { return p.Online && p.Name == "甲" })
	waitPeer(t, e, "127.0.0.2", 2*time.Second, "B online", func(p Peer) bool { return p.Online && p.Name == "乙" })
	if st := e.Status(); st.PeerCount != 2 || st.OnlineCount != 2 {
		t.Fatalf("status with two peers = %+v", st)
	}

	// Text to A reaches only A.
	m, err := e.SendText("feiq:127.0.0.1", "只给甲")
	if err != nil {
		t.Fatalf("SendText to A: %v", err)
	}
	sent := mockA.expectUDP(t, 2*time.Second)
	if sent.pkt.base() != CmdSendMsg || sent.pkt.Command != CmdSendMsg|OptSendCheck || sent.pkt.ExtraMain != "只给甲" {
		t.Fatalf("send to A = %s", describePacket(sent.pkt, sent.raw))
	}
	mockB.expectNoUDP(t, 100*time.Millisecond)

	// An ACK from B carrying A's packet number must not deliver A's message.
	mockB.sendAck(t, port, sent.pkt.PacketNo)
	time.Sleep(40 * time.Millisecond)
	if got := findMessage(t, e, m.ID); got.Status != model.TextPending {
		t.Fatalf("cross-peer ACK changed status to %q", got.Status)
	}
	mockA.sendAck(t, port, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered by A", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
	if got := findMessage(t, e, m.ID); got.PeerID != "feiq:127.0.0.1" {
		t.Fatalf("outgoing message peer = %q", got.PeerID)
	}

	// Identical packet numbers from two different peers are distinct messages.
	mockA.sendText(t, port, "7001", "来自甲", 0)
	ackA := mockA.expectUDP(t, 2*time.Second)
	mockB.sendText(t, port, "7001", "来自乙", 0)
	ackB := mockB.expectUDP(t, 2*time.Second)
	if ackA.pkt.base() != CmdRecvMsg || ackA.pkt.ExtraMain != "7001" || ackB.pkt.base() != CmdRecvMsg || ackB.pkt.ExtraMain != "7001" {
		t.Fatalf("inbound ACKs = %s / %s", describePacket(ackA.pkt, ackA.raw), describePacket(ackB.pkt, ackB.raw))
	}
	waitFor(t, 2*time.Second, "two inbound messages", func() bool { return len(e.Snapshot().Messages) == 3 })
	byPeer := map[string]string{}
	for _, msg := range e.Snapshot().Messages {
		if msg.Direction == model.DirectionIn {
			byPeer[msg.PeerID] = msg.Text
		}
	}
	if byPeer["feiq:127.0.0.1"] != "来自甲" || byPeer["feiq:127.0.0.2"] != "来自乙" {
		t.Fatalf("inbound messages per peer = %v", byPeer)
	}

	// MarkRead is scoped to one peer.
	e.MarkRead("feiq:127.0.0.2")
	for _, msg := range e.Snapshot().Messages {
		if msg.Direction != model.DirectionIn {
			continue
		}
		wantRead := msg.PeerID == "feiq:127.0.0.2"
		if msg.Read != wantRead {
			t.Fatalf("message %s read=%v, want %v", msg.ID, msg.Read, wantRead)
		}
	}

	// Not configured target: sending to an arbitrary IP is refused.
	if _, err := e.SendText("feiq:127.0.0.3", "不在好友与网段中"); err == nil {
		t.Fatal("SendText to an unconfigured IP succeeded")
	}
}

func TestOutgoingFileRoutingAndPerPeerDelete(t *testing.T) {
	mockA := newMockPeer(t, "127.0.0.1")
	mockB := newMockPeer(t, "127.0.0.2")
	dir := t.TempDir()
	e := newTestEngineWithTargets(t, dir, []string{mockA.target(), mockB.target()}, nil)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	_ = mockA.expectUDP(t, 2*time.Second) // initial probes
	_ = mockB.expectUDP(t, 2*time.Second)
	mockA.sendAnsEntry(t, port, "1101", "甲", mockHost, mockVersion())
	mockB.sendAnsEntry(t, port, "1102", "乙", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "A online", func(p Peer) bool { return p.Online })
	waitPeer(t, e, "127.0.0.2", 2*time.Second, "B online", func(p Peer) bool { return p.Online })

	// One inbound message per peer so both conversations have content.
	mockA.sendText(t, port, "8101", "甲的消息", 0)
	_ = mockA.expectUDP(t, 2*time.Second)
	mockB.sendText(t, port, "8102", "乙的消息", 0)
	_ = mockB.expectUDP(t, 2*time.Second)
	waitFor(t, 2*time.Second, "inbound messages", func() bool { return len(e.Snapshot().Messages) == 2 })

	// An outgoing file offer to B is sent only to B.
	content := patternBytes(9_000, 17)
	local := filepath.Join(t.TempDir(), "只发给乙.bin")
	writeTestFile(t, local, content)
	msgs, err := e.SendFiles("feiq:127.0.0.2", []string{local})
	if err != nil {
		t.Fatalf("SendFiles to B: %v", err)
	}
	offer := mockB.expectUDP(t, 2*time.Second)
	if offer.pkt.base() != CmdSendMsg || offer.pkt.Command != CmdSendMsg|OptSendCheck|OptFileAttach {
		t.Fatalf("offer to B = %s", describePacket(offer.pkt, offer.raw))
	}
	mockA.expectNoUDP(t, 100*time.Millisecond)

	// A may not pull B's offer even though A is an allowed peer.
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("8201", offer.pkt.PacketNo, "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("peer A pulled B's offer (%d bytes)", len(data))
	}
	if data := requestEngineFile(t, "127.0.0.2", port, getFileDataPacket("8202", offer.pkt.PacketNo, "0", 0), 5*time.Second); !bytes.Equal(data, content) {
		t.Fatalf("peer B pull mismatch: got %d bytes, want %d", len(data), len(content))
	}
	waitMessage(t, e, msgs[0].ID, 3*time.Second, "B file done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })

	// Deleting A's conversation removes only A's message; B stays intact.
	count, err := e.DeleteConversation("feiq:127.0.0.1")
	if err != nil || count != 1 {
		t.Fatalf("DeleteConversation(A) = (%d, %v), want (1, nil)", count, err)
	}
	left := e.Snapshot().Messages
	if len(left) != 2 {
		t.Fatalf("messages after deleting A = %d, want 2", len(left))
	}
	for _, m := range left {
		if m.PeerID != "feiq:127.0.0.2" {
			t.Fatalf("message from another peer survived/was removed wrongly: %+v", m)
		}
	}
	// B is still online and usable after A's conversation delete.
	waitPeer(t, e, "127.0.0.2", time.Second, "B still online", func(p Peer) bool { return p.Online })
}

// TestSweepFindsNewlyAddedSharedTarget verifies that adding an address to
// 「好友与网段」 makes the next sweep probe and discover that peer without
// disturbing the already discovered one.
func TestSweepFindsNewlyAddedSharedTarget(t *testing.T) {
	mockA := newMockPeer(t, "127.0.0.1")
	mockB := newMockPeer(t, "127.0.0.2")
	dir := t.TempDir()
	var mu sync.Mutex
	list := []string{mockA.target()}
	e, err := New(Options{
		DataDir:  dir,
		Logger:   testLogger(),
		MAC:      testMAC,
		Nickname: testNickname,
		Targets: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), list...)
		},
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
	mockA.handshake(t, e, port, "甲", mockHost)

	// Add B to the shared targets and trigger the next sweep immediately.
	mu.Lock()
	list = []string{mockA.target(), mockB.target()}
	mu.Unlock()
	e.startSweepNow()
	entryA := mockA.expectUDP(t, 2*time.Second)
	entryB := mockB.expectUDP(t, 2*time.Second)
	if entryA.pkt.base() != CmdBrEntry || entryB.pkt.base() != CmdBrEntry {
		t.Fatalf("sweep probes = %s / %s", describePacket(entryA.pkt, entryA.raw), describePacket(entryB.pkt, entryB.raw))
	}
	if _, err := net.ResolveUDPAddr("udp4", entryB.src.String()); err != nil || entryB.src.Port != port {
		t.Fatalf("probe source = %v, want port %d", entryB.src, port)
	}
	mockB.sendAnsEntry(t, port, "1201", "乙", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.2", 2*time.Second, "B discovered by sweep", func(p Peer) bool { return p.Online && p.Name == "乙" })
	// A stayed online through the sweep (still probed, no offline flicker).
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || !p.Online || p.Name != "甲" {
		t.Fatalf("A state after sweep = %+v", p)
	}
}
