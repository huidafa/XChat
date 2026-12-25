package feiq

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestDisabledByDefaultAndDefaults(t *testing.T) {
	dir := t.TempDir()
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer e.Stop()

	wantCfg := Config{Enabled: false, Port: 1425}
	if cfg := e.Config(); cfg != wantCfg {
		t.Fatalf("Config() = %+v, want %+v", cfg, wantCfg)
	}
	st := e.Status()
	if st.Enabled || st.Running || st.Port != 1425 || st.PeerCount != 0 || st.OnlineCount != 0 {
		t.Fatalf("Status() = %+v", st)
	}
	snap := e.Snapshot()
	if len(snap.Peers) != 0 || len(snap.Messages) != 0 {
		t.Fatalf("disabled snapshot exposes peers/messages: %+v", snap)
	}
	if snap.Status.Enabled {
		t.Fatalf("snapshot status enabled while disabled")
	}
	// Start while disabled is a no-op and must not bind or touch the network.
	if err := e.Start(); err != nil {
		t.Fatalf("Start while disabled: %v", err)
	}
	if st := e.Status(); st.Running {
		t.Fatalf("Start while disabled started the adapter: %+v", st)
	}
	e.Stop()
	e.Stop()
	// Events must not be closed by Stop.
	select {
	case <-e.Events():
		t.Fatal("unexpected event or closed channel after disabled Stop")
	case <-time.After(30 * time.Millisecond):
	}
	// No config file should have been written for a purely default engine.
	if _, err := os.Stat(testConfigPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("default New wrote config.json (err=%v)", err)
	}
}

func TestHandshakeAndPeerDiscovery(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
	})

	// Before any answer no peer has been discovered yet (peers only appear
	// after a valid packet from a shared 「好友与网段」 target).
	snap := e.Snapshot()
	if len(snap.Peers) != 0 {
		t.Fatalf("Peers = %+v, want none before discovery", snap.Peers)
	}

	// Initial BR_ENTRY: unicast to target, lbt6 version, FILEATTACH, nick\0group\0.
	in := mock.expectUDP(t, 2*time.Second)
	if in.pkt.Command != CmdBrEntry|OptFileAttach {
		t.Fatalf("BR_ENTRY command = 0x%X, want 0x%X", in.pkt.Command, CmdBrEntry|OptFileAttach)
	}
	if in.pkt.Version != BuildVersionField(testMACPlain) {
		t.Fatalf("BR_ENTRY version = %q, want %q", in.pkt.Version, BuildVersionField(testMACPlain))
	}
	if in.pkt.User != testNickname {
		t.Fatalf("BR_ENTRY user = %q, want %q", in.pkt.User, testNickname)
	}
	if in.pkt.Host == "" || in.pkt.Host == testNickname {
		t.Fatalf("BR_ENTRY host = %q, want local hostname", in.pkt.Host)
	}
	wantExtra := append(encodeOutbound(testNickname), 0, 0)
	if !bytes.HasSuffix(in.raw, append([]byte(":"), wantExtra...)) {
		t.Fatalf("BR_ENTRY raw %q does not end with GBK(nick)\\0\\0", in.raw)
	}
	if in.src.Port != port || in.src.IP.String() != "127.0.0.1" {
		t.Fatalf("BR_ENTRY source = %v, want 127.0.0.1:%d", in.src, port)
	}
	if _, err := fmt.Sscanf(in.pkt.PacketNo, "%d", new(uint64)); err != nil {
		t.Fatalf("BR_ENTRY packet no %q is not decimal", in.pkt.PacketNo)
	}

	// ANSENTRY from the FeiQ target: nickname parsed, online, client "feiq".
	mock.sendAnsEntry(t, port, "1001", "飞秋同事", "HOST-ABC", mockVersion())
	waitPeer(t, e, "127.0.0.1", 3*time.Second, "peer online", func(p Peer) bool {
		return p.Online && p.Name == "飞秋同事" && p.Client == "feiq"
	})
	st := e.Status()
	if !st.Enabled || !st.Running || st.Port != port || st.PeerCount != 1 || st.OnlineCount != 1 {
		t.Fatalf("status after ANSENTRY = %+v", st)
	}
	p := e.Snapshot().Peers[0]
	if p.Name != "飞秋同事" || p.Host != "HOST-ABC" || p.Client != "feiq" || !p.Online || p.LastSeen <= 0 || p.Addr != mock.target() || p.ID != "feiq:127.0.0.1" {
		t.Fatalf("peer after ANSENTRY = %+v", p)
	}

	// Responding to the target's BR_ENTRY with a unicast ANSENTRY.
	mock.send(t, port, "2001", CmdBrEntry|OptFileAttach, buildEntryExtra("飞秋同事"))
	reply := mock.expectUDP(t, 2*time.Second)
	if reply.pkt.base() != CmdAnsEntry || reply.pkt.Command != CmdAnsEntry|OptFileAttach {
		t.Fatalf("ANSENTRY reply = %s", describePacket(reply.pkt, reply.raw))
	}
	if reply.pkt.User != testNickname || reply.pkt.ExtraMain != testNickname || reply.pkt.Version != BuildVersionField(testMACPlain) {
		t.Fatalf("ANSENTRY identity = %s", describePacket(reply.pkt, reply.raw))
	}
	if !bytes.HasSuffix(reply.raw, append([]byte(":"), append(encodeOutbound(testNickname), 0, 0)...)) {
		t.Fatalf("ANSENTRY extra is not nick\\0\\0: %q", reply.raw)
	}
	if reply.src.Port != port {
		t.Fatalf("ANSENTRY source port = %d, want %d", reply.src.Port, port)
	}

	// GETINFO -> SENDINFO, unicast.
	mock.send(t, port, "2002", CmdGetInfo, nil)
	info := mock.expectUDP(t, 2*time.Second)
	if info.pkt.base() != CmdSendInfo || info.pkt.Command != CmdSendInfo {
		t.Fatalf("GETINFO reply = %s, want SENDINFO", describePacket(info.pkt, info.raw))
	}
	if info.pkt.ExtraMain == "" || !strings.Contains(info.pkt.ExtraMain, "1_lbt6_0") {
		t.Fatalf("SENDINFO extra = %q, want version info", info.pkt.ExtraMain)
	}

	// BR_EXIT marks the peer offline; name is kept.
	mock.send(t, port, "2003", CmdBrExit, buildEntryExtra("飞秋同事"))
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "peer offline after BR_EXIT", func(p Peer) bool { return !p.Online })
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || p.Name != "飞秋同事" || p.Client != "feiq" {
		t.Fatalf("peer after BR_EXIT = %+v", p)
	}
	// Any later valid packet (here an unknown ACK) proves the peer is online.
	mock.send(t, port, "2004", CmdRecvMsg, []byte("999999"))
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "peer online after any valid packet", func(p Peer) bool { return p.Online })

	// A standard IPMsg ANSENTRY (version "1") is classified as "ipmsg".
	mock.sendVersion(t, port, "1", "alice", "ipmsg-host", "2005", CmdAnsEntry, buildEntryExtra("Alice"))
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "ipmsg ANSENTRY", func(p Peer) bool {
		return p.Online && p.Client == "ipmsg" && p.Name == "Alice"
	})
	if p := e.Snapshot().Peers[0]; p.Host != "ipmsg-host" || p.Client != "ipmsg" {
		t.Fatalf("ipmsg peer = %+v", p)
	}
}

// Real FeiQ behaviour observed on the lab target: an auxiliary command packet
// with User=admin arrives before ANSENTRY. It may mark the peer online but must
// not become its display name; the final name/host come from ANSENTRY.
func TestRealisticAuxiliaryPacketThenAnsEntry(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.expectUDP(t, 2*time.Second) // initial BR_ENTRY

	aux := buildPacket(mockVersion(), "1780525944", "admin", "HOST-FEIQ-02", 0x1d8, []byte{0})
	mock.sendRaw(t, port, aux)
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "online from auxiliary packet", func(p Peer) bool { return p.Online })
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || p.Name != "127.0.0.1" || p.Client != "feiq" {
		t.Fatalf("auxiliary packet named the peer: %+v", p)
	}

	mock.sendAnsEntry(t, port, "1780525945", "飞秋同事", "HOST-FEIQ-02", mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "ANSENTRY name", func(p Peer) bool {
		return p.Online && p.Name == "飞秋同事" && p.Client == "feiq"
	})
	p := e.Snapshot().Peers[0]
	if p.Name != "飞秋同事" || p.Name == "admin" || p.Host != "HOST-FEIQ-02" {
		t.Fatalf("final peer = %+v, want name 飞秋同事 from ANSENTRY", p)
	}
}

func TestInboundWhitelistDropsNonTargetWithoutReply(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	// Intruder 1: different source IP (127.0.0.2).
	otherIP := listenUDP(t, "127.0.0.2:0")
	// Intruder 2: same IP as the target but a different source port.
	otherPort := listenUDP(t, "127.0.0.1:0")
	sendFrom := func(conn *net.UDPConn, text string) {
		raw := buildPacket(mockVersion(), "5001", mockUser, mockHost, CmdSendMsg|OptSendCheck, encodeOutbound(text))
		if _, err := conn.WriteToUDP(raw, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}); err != nil {
			t.Fatalf("intruder send: %v", err)
		}
	}
	sendFrom(otherIP, "来自别的IP的入侵消息")
	sendFrom(otherPort, "来自同IP别的端口的入侵消息")

	// Malformed datagram from the real target must be ignored as well.
	mock.sendRaw(t, port, []byte("this is not a feiq packet"))
	// A valid auxiliary command from the target would be handled; use garbage
	// only so online state is unchanged.
	time.Sleep(100 * time.Millisecond)

	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("non-target/malformed packets created %d messages: %+v", got, e.Snapshot().Messages)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || !p.Online || p.Name != "飞秋同事" {
		t.Fatalf("peer state changed by non-target input: %+v", p)
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	expectNoDatagram(t, otherIP, 80*time.Millisecond)
	expectNoDatagram(t, otherPort, 80*time.Millisecond)

	// The genuine target is accepted, ACKed and stored.
	mock.sendText(t, port, "5002", "正常消息", 0)
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.Command != CmdRecvMsg || ack.pkt.ExtraMain != "5002" {
		t.Fatalf("ACK = %s, want RECVMSG extra 5002", describePacket(ack.pkt, ack.raw))
	}
	if !bytes.HasSuffix(ack.raw, []byte(":5002")) {
		t.Fatalf("ACK extra should be the decimal packet number without options: %q", ack.raw)
	}
	waitFor(t, 2*time.Second, "message stored", func() bool { return len(e.Snapshot().Messages) == 1 })
	m := e.Snapshot().Messages[0]
	if m.Kind != model.KindText || m.Direction != model.DirectionIn || m.Text != "正常消息" || m.Read {
		t.Fatalf("stored message = %+v", m)
	}
	mock.expectNoUDP(t, 60*time.Millisecond)
	expectNoDatagram(t, otherIP, 60*time.Millisecond)
	expectNoDatagram(t, otherPort, 60*time.Millisecond)
}

func TestIncomingTextHandling(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	// 1) GBK rich-text message: tags stripped, Chinese preserved.
	rich := "你好，世界！ hello {/font;-16 0 0 0 400 0 0 0 134 0 0 2 32 微软雅黑 8404992;}"
	mock.sendText(t, port, "6001", rich, 0)
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.base() != CmdRecvMsg || ack.pkt.ExtraMain != "6001" {
		t.Fatalf("ACK for text = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "first message", func() bool { return len(e.Snapshot().Messages) == 1 })
	m := e.Snapshot().Messages[0]
	if !strings.HasPrefix(m.ID, MsgIDPrefix) || len(m.ID) <= len(MsgIDPrefix) {
		t.Fatalf("message ID %q lacks prefix", m.ID)
	}
	if m.PeerID != "feiq:127.0.0.1" || m.SenderID != "feiq:127.0.0.1" || m.Direction != model.DirectionIn || m.Kind != model.KindText {
		t.Fatalf("incoming message fields = %+v", m)
	}
	if m.Text != "你好，世界！ hello" {
		t.Fatalf("cleaned text = %q", m.Text)
	}
	if m.Read || m.Timestamp <= 0 || m.Status != "" || m.Recalled || m.File != nil {
		t.Fatalf("incoming text metadata = %+v", m)
	}
	firstID := m.ID

	// 2) Retransmission with the same packet number: ACK again, no duplicate.
	mock.sendText(t, port, "6001", rich, 0)
	ack = mock.expectUDP(t, 2*time.Second)
	if ack.pkt.ExtraMain != "6001" {
		t.Fatalf("duplicate ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	time.Sleep(40 * time.Millisecond)
	if got := len(e.Snapshot().Messages); got != 1 {
		t.Fatalf("duplicate packet stored twice: %d messages", got)
	}

	// 3) Pure inline-image marker: ACKed but not shown.
	mock.sendText(t, port, "6002", "/~#>64ea4edd<B~{/font;-16 0 0 0 400 0 0 0 134 0 0 2 32 微软雅黑 8404992;}", 0)
	ack = mock.expectUDP(t, 2*time.Second)
	if ack.pkt.ExtraMain != "6002" {
		t.Fatalf("image ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	// 4) Mixed text + image marker: marker removed, text kept.
	mock.sendText(t, port, "6003", "看图 /~#>abcd<B~ 这里", 0)
	ack = mock.expectUDP(t, 2*time.Second)
	if ack.pkt.ExtraMain != "6003" {
		t.Fatalf("mixed image ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "mixed image text stored", func() bool { return len(e.Snapshot().Messages) == 2 })
	if got := e.Snapshot().Messages[1].Text; got != "看图 这里" {
		t.Fatalf("mixed image text = %q, want 看图 这里", got)
	}

	// 5) UTF-8 text when the UTF8 option bit is set.
	mock.sendVersion(t, port, mockVersion(), mockUser, mockHost, "6004", CmdSendMsg|OptSendCheck|OptUTF8, []byte("UTF8 中文 😀"))
	ack = mock.expectUDP(t, 2*time.Second)
	if ack.pkt.ExtraMain != "6004" {
		t.Fatalf("UTF-8 ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "UTF-8 message stored", func() bool { return len(e.Snapshot().Messages) == 3 })
	if got := e.Snapshot().Messages[2].Text; got != "UTF8 中文 😀" {
		t.Fatalf("UTF-8 text = %q", got)
	}

	// 6) No SENDCHECKOPT: stored without any ACK.
	mock.send(t, port, "6005", CmdSendMsg, encodeOutbound("无需回执"))
	waitFor(t, 2*time.Second, "message without ack option", func() bool { return len(e.Snapshot().Messages) == 4 })
	mock.expectNoUDP(t, 80*time.Millisecond)
	if got := e.Snapshot().Messages[3].Text; got != "无需回执" {
		t.Fatalf("no-ack text = %q", got)
	}

	// 7) History was persisted for every message; metadata is on the JSONL lines.
	lines := parsedHistory(t, dir)
	if len(lines) != 4 {
		t.Fatalf("history has %d lines, want 4", len(lines))
	}
	if lines[0].ID != firstID || lines[0].PacketNo != "6001" || lines[0].Direction != model.DirectionIn {
		t.Fatalf("history first line = %+v", lines[0].ChatMessage)
	}
	rawJSON := strings.Join(readHistoryLines(t, dir), "\n")
	if !strings.Contains(rawJSON, `"feiq_packet_no":"6001"`) {
		t.Fatalf("history lacks protocol metadata: %s", rawJSON)
	}

	// 8) MarkRead marks inbound messages read and persists; nothing is sent.
	e.MarkRead("feiq:127.0.0.1")
	for _, msg := range e.Snapshot().Messages {
		if msg.Direction == model.DirectionIn && !msg.Read {
			t.Fatalf("message %s not marked read: %+v", msg.ID, msg)
		}
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	for _, line := range parsedHistory(t, dir) {
		if !line.Read {
			t.Fatalf("history line for %s not persisted as read", line.ID)
		}
	}

	// 9) A fresh engine over the same directory restores everything, read state included.
	e.Stop()
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit || bye.pkt.Command != CmdBrExit {
		t.Fatalf("Stop bye = %s, want BR_EXIT", describePacket(bye.pkt, bye.raw))
	}
	e2, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname})
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	tuneEngine(e2)
	t.Cleanup(e2.Stop)
	if got := e2.Snapshot(); len(got.Messages) != 4 {
		t.Fatalf("reloaded engine has %d messages, want 4", len(got.Messages))
	}
	for i, msg := range e2.Snapshot().Messages {
		orig := e.Snapshot().Messages[i]
		if msg.ID != orig.ID || msg.Text != orig.Text || msg.Read != orig.Read || msg.PeerID != "feiq:127.0.0.1" {
			t.Fatalf("reloaded message %d = %+v", i, msg)
		}
	}
	if cfg := e2.Config(); !cfg.Enabled || cfg.Port != port {
		t.Fatalf("reloaded config = %+v", cfg)
	}
}

func TestOutgoingTextDeliveredOnAck(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) {
		eng.textRetryDelays = []time.Duration{5 * time.Second, 5 * time.Second, 5 * time.Second}
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	text := "你好 hello，飞秋！"
	m, err := e.SendText("feiq:127.0.0.1", text)
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if !strings.HasPrefix(m.ID, MsgIDPrefix) || m.Status != model.TextPending || m.Direction != model.DirectionOut || m.Kind != model.KindText {
		t.Fatalf("returned message = %+v", m)
	}
	if m.Text != text || m.PeerID != "feiq:127.0.0.1" || m.SenderID != selfID || m.Timestamp <= 0 || m.Read {
		t.Fatalf("returned message fields = %+v", m)
	}
	// Persisted as pending before/at send time.
	lines := parsedHistory(t, dir)
	if len(lines) != 1 || lines[0].ID != m.ID || lines[0].Status != model.TextPending || lines[0].PacketNo == "" {
		t.Fatalf("history after SendText = %+v", lines)
	}

	in := mock.expectUDP(t, 2*time.Second)
	if in.pkt.base() != CmdSendMsg || in.pkt.Command != CmdSendMsg|OptSendCheck {
		t.Fatalf("text packet = %s, want SENDMSG|SENDCHECKOPT (0x%X)", describePacket(in.pkt, in.raw), CmdSendMsg|OptSendCheck)
	}
	if in.pkt.Version != BuildVersionField(testMACPlain) || in.pkt.User != testNickname || in.pkt.Host == "" {
		t.Fatalf("text identity = %s", describePacket(in.pkt, in.raw))
	}
	if in.pkt.ExtraMain != text || !bytes.HasSuffix(in.raw, encodeOutbound(text)) {
		t.Fatalf("text extra = %q / raw %q, want GBK %q", in.pkt.ExtraMain, in.raw, text)
	}
	if in.src.Port != port {
		t.Fatalf("text source port = %d, want %d", in.src.Port, port)
	}
	if lines[0].PacketNo != in.pkt.PacketNo {
		t.Fatalf("history packet no %q != sent packet no %q", lines[0].PacketNo, in.pkt.PacketNo)
	}

	// ACK with a trailing NUL is accepted (extra may carry NUL).
	mock.send(t, port, "7001", CmdRecvMsg, []byte(in.pkt.PacketNo+"\x00"))
	delivered := waitMessage(t, e, m.ID, 2*time.Second, "delivered after ACK", func(msg *model.ChatMessage) bool {
		return msg.Status == model.TextDelivered
	})
	if delivered.Status != model.TextDelivered || delivered.Text != text {
		t.Fatalf("delivered message = %+v", delivered)
	}
	if lines := parsedHistory(t, dir); len(lines) != 1 || lines[0].Status != model.TextDelivered {
		t.Fatalf("history after ACK = %+v", lines)
	}
	// No retransmission after the ACK.
	mock.expectNoUDP(t, 120*time.Millisecond)
	// A duplicate/late ACK is harmless.
	mock.send(t, port, "7002", CmdRecvMsg, []byte(in.pkt.PacketNo))
	time.Sleep(40 * time.Millisecond)
	if got := findMessage(t, e, m.ID); got.Status != model.TextDelivered {
		t.Fatalf("status after duplicate ACK = %q", got.Status)
	}
}

func TestOutgoingTextRetriesThenFails(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) {
		eng.textRetryDelays = []time.Duration{30 * time.Millisecond, 40 * time.Millisecond, 50 * time.Millisecond}
		eng.tickInterval = 5 * time.Millisecond
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	m, err := e.SendText("feiq:127.0.0.1", "重试消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	first := mock.expectUDP(t, 2*time.Second)
	if first.pkt.base() != CmdSendMsg || first.pkt.ExtraMain != "重试消息" {
		t.Fatalf("initial send = %s", describePacket(first.pkt, first.raw))
	}
	pktNo := first.pkt.PacketNo
	// 3 retransmissions, all with the identical packet number and text.
	for i := 0; i < 3; i++ {
		in := mock.expectUDP(t, 1*time.Second)
		if in.pkt.base() != CmdSendMsg || in.pkt.Command != CmdSendMsg|OptSendCheck {
			t.Fatalf("retry %d = %s", i+1, describePacket(in.pkt, in.raw))
		}
		if in.pkt.PacketNo != pktNo {
			t.Fatalf("retry %d packet no = %q, want original %q", i+1, in.pkt.PacketNo, pktNo)
		}
		if in.pkt.ExtraMain != "重试消息" {
			t.Fatalf("retry %d text = %q", i+1, in.pkt.ExtraMain)
		}
	}
	failed := waitMessage(t, e, m.ID, 2*time.Second, "failed after retries", func(msg *model.ChatMessage) bool {
		return msg.Status == model.TextFailed
	})
	if failed.Status != model.TextFailed || failed.Text != "重试消息" {
		t.Fatalf("failed message = %+v", failed)
	}
	// No further retransmissions after failure.
	mock.expectNoUDP(t, 180*time.Millisecond)
	if lines := parsedHistory(t, dir); len(lines) != 1 || lines[0].Status != model.TextFailed {
		t.Fatalf("history after failure = %+v", lines)
	}
}

func TestOutgoingTextRetryThenAck(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) {
		eng.textRetryDelays = []time.Duration{70 * time.Millisecond, 70 * time.Millisecond, 70 * time.Millisecond}
		eng.tickInterval = 5 * time.Millisecond
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	m, err := e.SendText("feiq:127.0.0.1", "需要重发的消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	first := mock.expectUDP(t, 2*time.Second)
	retry := mock.expectUDP(t, 1*time.Second)
	if retry.pkt.PacketNo != first.pkt.PacketNo || retry.pkt.ExtraMain != first.pkt.ExtraMain {
		t.Fatalf("retry differs from original: first=%s retry=%s", describePacket(first.pkt, first.raw), describePacket(retry.pkt, retry.raw))
	}
	// ACK the retransmission (with NUL); delivered and no further retries.
	mock.send(t, port, "7101", CmdRecvMsg, []byte(first.pkt.PacketNo+"\x00"))
	waitMessage(t, e, m.ID, 2*time.Second, "delivered after retry ACK", func(msg *model.ChatMessage) bool {
		return msg.Status == model.TextDelivered
	})
	mock.expectNoUDP(t, 220*time.Millisecond)
}

func TestEventsCoalescedAndNeverClosed(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	e, port := startTestEngine(t, "", mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)
	drainEvents(e)

	for i := 0; i < 3; i++ {
		mock.sendText(t, port, fmt.Sprintf("720%d", i), fmt.Sprintf("事件消息 %d", i), 0)
		ack := mock.expectUDP(t, 2*time.Second)
		if ack.pkt.base() != CmdRecvMsg {
			t.Fatalf("ACK %d = %s", i, describePacket(ack.pkt, ack.raw))
		}
		waitFor(t, 2*time.Second, "message stored", func() bool { return len(e.Snapshot().Messages) == i+1 })
	}
	// Many state changes collapse into a single buffered wake-up.
	select {
	case <-e.Events():
	default:
		t.Fatal("expected a coalesced event token")
	}
	select {
	case <-e.Events():
		t.Fatal("events channel should hold at most one coalesced token")
	case <-time.After(40 * time.Millisecond):
	}
	// Events are non-blocking for state changes even when nobody reads them:
	// generate many more changes, then verify one token suffices.
	for i := 0; i < 20; i++ {
		mock.sendText(t, port, fmt.Sprintf("73%02d", i), fmt.Sprintf("批量消息 %d", i), 0)
	}
	waitFor(t, 3*time.Second, "batch messages stored", func() bool { return len(e.Snapshot().Messages) == 23 })
	select {
	case <-e.Events():
	default:
		t.Fatal("expected an event token after peer updates")
	}

	e.Stop()
	drainEvents(e)
	// Stop must not close the events channel.
	select {
	case <-e.Events():
		t.Fatal("Events channel was closed by Stop")
	case <-time.After(40 * time.Millisecond):
	}
}

func TestSetNicknameOptionsAndPersistence(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	clean := sanitizeIdentity("新的:昵称\n甲")
	if clean != "新的;昵称 甲" {
		t.Fatalf("sanitizeIdentity = %q", clean)
	}
	if err := e.SetNickname("新的:昵称\n甲"); err != nil {
		t.Fatalf("SetNickname: %v", err)
	}
	// A single unicast BR_ENTRY carries the new nickname in User and extra.
	announce := mock.expectUDP(t, 2*time.Second)
	if announce.pkt.base() != CmdBrEntry || announce.pkt.Command != CmdBrEntry|OptFileAttach {
		t.Fatalf("nickname announce = %s, want BR_ENTRY|FILEATTACH", describePacket(announce.pkt, announce.raw))
	}
	if announce.pkt.User != clean || announce.pkt.ExtraMain != clean {
		t.Fatalf("nickname announce identity: user=%q extra=%q, want %q", announce.pkt.User, announce.pkt.ExtraMain, clean)
	}
	if !bytes.HasSuffix(announce.raw, append([]byte(":"), append(encodeOutbound(clean), 0, 0)...)) {
		t.Fatalf("nickname announce raw = %q", announce.raw)
	}
	if announce.src.Port != port {
		t.Fatalf("nickname announce source port = %d, want %d", announce.src.Port, port)
	}
	// config.json (the adapter's own file) keeps enabled/port and the nickname.
	var cf configFile
	data, err := os.ReadFile(testConfigPath(dir))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if err := json.Unmarshal(data, &cf); err != nil {
		t.Fatalf("config.json: %v", err)
	}
	if cf.Nickname != clean || !cf.Enabled || cf.Port != port {
		t.Fatalf("config.json = %+v (raw %s)", cf, data)
	}
	// User-facing Config stays exactly the public fields and is unchanged.
	if cfg := e.Config(); cfg != (Config{Enabled: true, Port: port}) {
		t.Fatalf("Config() after SetNickname = %+v", cfg)
	}
	// Subsequent text uses the new nickname in the header.
	m, err := e.SendText("feiq:127.0.0.1", "改名后的消息")
	if err != nil {
		t.Fatalf("SendText after rename: %v", err)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	if sent.pkt.User != clean || sent.pkt.ExtraMain != "改名后的消息" {
		t.Fatalf("text after rename = %s", describePacket(sent.pkt, sent.raw))
	}
	mock.sendAck(t, port, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered", func(msg *model.ChatMessage) bool { return msg.Status == model.TextDelivered })

	// Invalid/empty nicknames are rejected without network traffic or config changes.
	if err := e.SetNickname(""); err == nil {
		t.Fatal("SetNickname(empty) succeeded")
	}
	if err := e.SetNickname(" \n\t "); err == nil {
		t.Fatal("SetNickname(blank) succeeded")
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	if err := e.SetNickname(clean); err != nil {
		t.Fatalf("SetNickname(same): %v", err)
	}
	mock.expectNoUDP(t, 80*time.Millisecond)

	// Restart without Options.Nickname: the stored nickname survives and is
	// used for the handshake User field and extra.
	e.Stop()
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit || bye.pkt.User != clean {
		t.Fatalf("BR_EXIT after rename = %s", describePacket(bye.pkt, bye.raw))
	}
	e2, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Targets: func() []string { return []string{mock.target()} }})
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	tuneEngine(e2)
	t.Cleanup(e2.Stop)
	if err := e2.Start(); err != nil {
		t.Fatalf("Start reload: %v", err)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.pkt.User != clean || entry.pkt.ExtraMain != clean {
		t.Fatalf("reloaded BR_ENTRY identity = %s, want %q", describePacket(entry.pkt, entry.raw), clean)
	}
	e2.Stop()
	// No BR_EXIT: the reloaded engine had not discovered any online peer.
	mock.expectNoUDP(t, 80*time.Millisecond)

	// Options.Nickname is an explicit override and is persisted for next time.
	e3, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: "覆盖:昵称", Targets: func() []string { return []string{mock.target()} }})
	if err != nil {
		t.Fatalf("New override: %v", err)
	}
	tuneEngine(e3)
	t.Cleanup(e3.Stop)
	if err := e3.Start(); err != nil {
		t.Fatalf("Start override: %v", err)
	}
	entry = mock.expectUDP(t, 2*time.Second)
	if entry.pkt.User != "覆盖;昵称" || entry.pkt.ExtraMain != "覆盖;昵称" {
		t.Fatalf("override BR_ENTRY = %s", describePacket(entry.pkt, entry.raw))
	}
	data, _ = os.ReadFile(testConfigPath(dir))
	cf = configFile{}
	if err := json.Unmarshal(data, &cf); err != nil || cf.Nickname != "覆盖;昵称" {
		t.Fatalf("config after override = %+v (err %v)", cf, err)
	}
}

func TestDefaultNicknameFallback(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Targets: func() []string { return []string{mock.target()} }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	t.Cleanup(e.Stop)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	want := defaultNickname()
	if entry.pkt.User != want || entry.pkt.ExtraMain != want {
		t.Fatalf("default nickname entry: user=%q extra=%q, want %q", entry.pkt.User, entry.pkt.ExtraMain, want)
	}
	if want == "" || len([]rune(want)) > 64 {
		t.Fatalf("defaultNickname = %q", want)
	}
	// SetNickname before Start persists without sending anything.
	e.Stop()
	// No BR_EXIT: no peer answered the initial probe.
	mock.expectNoUDP(t, 80*time.Millisecond)
	if err := e.SetNickname("预置昵称"); err != nil {
		t.Fatalf("SetNickname while stopped: %v", err)
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	data, err := os.ReadFile(testConfigPath(dir))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cf configFile
	if err := json.Unmarshal(data, &cf); err != nil || cf.Nickname != "预置昵称" {
		t.Fatalf("config after stopped SetNickname = %+v (err %v)", cf, err)
	}
}
