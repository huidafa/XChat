package core

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"qingchat/internal/identity"
	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

// probeMockPeer is a minimal QUIC peer that completes TLS + hello handshake
// correctly (so the connection registers) but can selectively drop pong or
// text-ack replies. It lets tests simulate asymmetric/broken message paths
// deterministically on loopback without external network setups.
type probeMockPeer struct {
	t          *testing.T
	id         *identity.Identity
	ln         *quic.Listener
	port       int
	replyPong  atomic.Bool
	replyAck   atomic.Bool
	pingCount  atomic.Int32
	textCount  atomic.Int32
	mu         sync.Mutex
	writeMu    sync.Mutex
	ctrl       *quic.Stream
	lastTexts  []string
	activeConn *quic.Conn
}

func newProbeMockPeer(t *testing.T) *probeMockPeer {
	t.Helper()
	id, err := identity.LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatalf("mock identity: %v", err)
	}
	ln, err := quic.ListenAddr("127.0.0.1:0", id.ServerTLSConfig(), makeQUICConfig())
	if err != nil {
		t.Fatalf("mock listen: %v", err)
	}
	m := &probeMockPeer{t: t, id: id, ln: ln, port: ln.Addr().(*net.UDPAddr).Port}
	m.replyPong.Store(true)
	m.replyAck.Store(true)
	t.Cleanup(func() { _ = ln.Close() })
	go m.acceptLoop()
	return m
}

func (m *probeMockPeer) addr() string {
	return net.JoinHostPort("127.0.0.1", itoa(m.port))
}

func (m *probeMockPeer) acceptLoop() {
	for {
		conn, err := m.ln.Accept(context.Background())
		if err != nil {
			return
		}
		m.mu.Lock()
		if m.activeConn != nil {
			_ = m.activeConn.CloseWithError(0, "replaced")
		}
		m.activeConn = conn
		m.mu.Unlock()
		go m.serveConn(conn)
	}
}

func (m *probeMockPeer) closeActiveConn() {
	m.mu.Lock()
	conn := m.activeConn
	m.mu.Unlock()
	if conn != nil {
		_ = conn.CloseWithError(0, "simulate link drop")
	}
}

func (m *probeMockPeer) writeControl(stream *quic.Stream, env protocol.Envelope) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return protocol.WriteFrame(stream, env)
}

// sendControl writes an arbitrary control frame on the current connection's
// control stream, letting tests inject frames at a chosen lifecycle point.
func (m *probeMockPeer) sendControl(env protocol.Envelope) error {
	m.mu.Lock()
	stream := m.ctrl
	m.mu.Unlock()
	if stream == nil {
		return errors.New("mock control stream not ready")
	}
	return m.writeControl(stream, env)
}

func (m *probeMockPeer) serveConn(conn *quic.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		return
	}
	cancel()
	m.mu.Lock()
	m.ctrl = stream
	m.mu.Unlock()
	_ = stream.SetDeadline(time.Now().Add(15 * time.Second))
	var hello protocol.Envelope
	if err := protocol.ReadFrame(stream, &hello); err != nil || hello.Type != protocol.TypeHello {
		return
	}
	ack := protocol.Envelope{
		Type:     protocol.TypeHelloAck,
		Proto:    protocol.Version,
		NodeID:   m.id.NodeID,
		Name:     "MockPeer",
		QUICPort: m.port,
	}
	if err := m.writeControl(stream, ack); err != nil {
		return
	}
	for {
		var env protocol.Envelope
		if err := protocol.ReadFrame(stream, &env); err != nil {
			return
		}
		switch env.Type {
		case protocol.TypePing:
			m.pingCount.Add(1)
			if m.replyPong.Load() {
				_ = m.writeControl(stream, protocol.Envelope{Type: protocol.TypePong, MsgID: env.MsgID})
			}
		case protocol.TypeText:
			m.textCount.Add(1)
			m.mu.Lock()
			m.lastTexts = append(m.lastTexts, env.Text)
			m.mu.Unlock()
			if m.replyAck.Load() {
				_ = m.writeControl(stream, protocol.Envelope{Type: protocol.TypeAck, IDs: []string{env.MsgID}})
			}
		}
	}
}

func startNodeWithVerifyTimeout(t *testing.T, name string, verifyTimeout time.Duration, seeds ...string) *Service {
	t.Helper()
	dir := t.TempDir()
	svc, err := NewService(Options{DataDir: dir, QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	svc.testVerifyTimeout = verifyTimeout
	if err := svc.UpdateSettings(name, true, filepath.Join(dir, "downloads"), seeds); err != nil {
		svc.Stop()
		t.Fatal(err)
	}
	if err := svc.Start(); err != nil {
		svc.Stop()
		t.Fatalf("start %s: %v", name, err)
	}
	t.Cleanup(svc.Stop)
	return svc
}

// TestNoContactWhenReplyPathBroken proves: even though A's ping reaches the peer
// (peer receives our messages), if peer->A replies do not come back, A neither
// adds the peer to contacts nor reports it Online, and keeps refusing across
// redial attempts.
func TestNoContactWhenReplyPathBroken(t *testing.T) {
	mock := newProbeMockPeer(t)
	mock.replyPong.Store(false)
	svc := startNodeWithVerifyTimeout(t, "Alice", 300*time.Millisecond, mock.addr())
	peerID := mock.id.NodeID

	// Prove our outbound packets really reached the remote application stream.
	waitFor(t, 5*time.Second, "mock peer receives Alice's ping", func() bool {
		return mock.pingCount.Load() > 0
	})

	// Allow several verify-timeout cycles to elapse (with redials in between).
	time.Sleep(1200 * time.Millisecond)
	if _, ok := svc.store.Contact(peerID); ok {
		t.Fatal("peer whose replies never arrive was written into contacts")
	}
	if len(svc.Peers()) != 0 {
		t.Fatalf("unverified peer appeared in Peers(): %+v", svc.Peers())
	}
	if svc.getConn(peerID) != nil {
		t.Fatal("unverified peer exposed via getConn as connected")
	}
}

// TestUnverifiedConnectionFramesAreIgnored proves that before the mutual
// ping/pong probe passes, a registered but unverified connection cannot
// persist text, contacts or file offers.
func TestUnverifiedConnectionFramesAreIgnored(t *testing.T) {
	mock := newProbeMockPeer(t)
	mock.replyPong.Store(false)
	svc := startNodeWithVerifyTimeout(t, "Alice", 1500*time.Millisecond, mock.addr())
	peerID := mock.id.NodeID

	waitFor(t, 5*time.Second, "mock receives Alice's ping", func() bool {
		return mock.pingCount.Load() > 0
	})
	if svc.getConn(peerID) != nil {
		t.Fatal("connection verified before pong was sent")
	}
	msgID := newID()
	if err := mock.sendControl(protocol.Envelope{Type: protocol.TypeText, MsgID: msgID, Text: "unverified text", TS: time.Now().UnixMilli()}); err != nil {
		t.Fatalf("send unverified text: %v", err)
	}
	if err := mock.sendControl(protocol.Envelope{Type: protocol.TypeProfile, Name: "Unverified"}); err != nil {
		t.Fatalf("send unverified profile: %v", err)
	}
	if err := mock.sendControl(protocol.Envelope{
		Type: protocol.TypeFileOffer, TransferID: newID(), FileName: "ghost.bin",
		FileSize: 4, FileModTime: 1, SHA256: strings.Repeat("a", 64),
	}); err != nil {
		t.Fatalf("send unverified file offer: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, ok := svc.store.Message(msgID); ok {
		t.Fatal("unverified connection persisted a text message")
	}
	if msgs := svc.store.Messages(); len(msgs) != 0 {
		t.Fatalf("unverified connection persisted messages: %+v", msgs)
	}
	if _, ok := svc.store.Contact(peerID); ok {
		t.Fatal("unverified connection persisted a contact")
	}
	if peers := svc.Peers(); len(peers) != 0 {
		t.Fatalf("unverified peer appeared in Peers(): %+v", peers)
	}

	// An unverified incoming uni stream must be rejected before it can create
	// a .part file for a waiting incoming transfer.
	fileID := newID()
	part := svc.partPath(fileID)
	sha := strings.Repeat("b", 64)
	if err := svc.store.PutMessage(&model.ChatMessage{
		ID: fileID, PeerID: peerID, SenderID: peerID, Direction: model.DirectionIn,
		Kind: model.KindFile, Timestamp: time.Now().UnixMilli(),
		File: &model.FileInfo{Name: "late.bin", Size: 4, SHA256: sha, Status: model.FileWaitingData},
	}, true); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.inStates[fileID] = &inTransfer{msgID: fileID, peerID: peerID, partPath: part, size: 4, sha256: sha}
	svc.mu.Unlock()
	mock.mu.Lock()
	conn := mock.activeConn
	mock.mu.Unlock()
	if conn == nil {
		t.Fatal("mock connection not ready")
	}
	uctx, ucancel := context.WithTimeout(context.Background(), 2*time.Second)
	uni, err := conn.OpenUniStreamSync(uctx)
	ucancel()
	if err != nil {
		t.Fatalf("open uni stream: %v", err)
	}
	if err := protocol.WriteFrame(uni, &protocol.Envelope{Type: protocol.TypeFileData, TransferID: fileID, Offset: 0}); err != nil {
		t.Fatalf("write unverified uni frame: %v", err)
	}
	_, _ = uni.Write([]byte("data"))
	_ = uni.Close()
	time.Sleep(250 * time.Millisecond)
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("unverified stream created a part file: err=%v", err)
	}
	if got, _ := svc.store.Message(fileID); got == nil || got.File == nil || got.File.Status != model.FileWaitingData {
		t.Fatalf("unverified stream changed file status: %+v", got)
	}
}

// TestVerifiedPeerMutualTextAndDegradedNetwork covers the full lifecycle:
// mutual probe passes -> mutual text delivery works -> reply path breaks ->
// contact goes offline and pending messages stay undelivered -> reply path
// recovers -> re-verified online and queued message is delivered.
func TestVerifiedPeerMutualTextAndDegradedNetwork(t *testing.T) {
	mock := newProbeMockPeer(t)
	svc := startNodeWithVerifyTimeout(t, "Alice", 400*time.Millisecond, mock.addr())
	peerID := mock.id.NodeID

	waitFor(t, 8*time.Second, "mutual verification makes peer online", func() bool {
		_, exists := svc.store.Contact(peerID)
		return exists && svc.getConn(peerID) != nil
	})
	if p := svc.Peers(); len(p) != 1 || p[0].Name != "MockPeer" || !p[0].Online {
		t.Fatalf("verified peer view = %+v", p)
	}

	// Mutual messaging works once verified (mock also answers our ack path).
	m1, err := svc.SendText(peerID, "双向消息验证通过后的第一条")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "message delivered when verified", func() bool {
		return mock.textCount.Load() >= 1
	})
	waitFor(t, 5*time.Second, "sender sees delivered", func() bool {
		got, _ := svc.store.Message(m1.ID)
		return got != nil && got.Status == model.TextDelivered
	})

	// Simulate the reply direction breaking on an established link. The peer
	// still receives our bytes but its pongs/acks never reach us.
	mock.replyPong.Store(false)
	mock.replyAck.Store(false)
	mock.closeActiveConn()

	waitFor(t, 8*time.Second, "peer no longer reported online after broken verification", func() bool {
		return svc.getConn(peerID) == nil
	})
	// Confirm it stays offline across subsequent redial+verify cycles.
	time.Sleep(900 * time.Millisecond)
	if svc.getConn(peerID) != nil {
		t.Fatal("peer with broken reply path became online again")
	}
	pendingMsg, err := svc.SendText(peerID, "单向断流期间的消息必须排队")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	if got, _ := svc.store.Message(pendingMsg.ID); got == nil || got.Status != model.TextPending {
		t.Fatalf("message over broken reply path should stay pending, got %+v", got)
	}

	// Restore replies: redial + verification must recover and flush the queue.
	mock.replyPong.Store(true)
	mock.replyAck.Store(true)
	svc.triggerDialNow(mock.addr())
	waitFor(t, 8*time.Second, "peer re-verified online after recovery", func() bool {
		return svc.getConn(peerID) != nil
	})
	waitFor(t, 8*time.Second, "queued text delivered after recovery", func() bool {
		got, _ := svc.store.Message(pendingMsg.ID)
		return got != nil && got.Status == model.TextDelivered
	})
}

// TestDeletedOfflineContactRequiresWorkingPathToReappear proves a signed beacon
// alone cannot clear suppression: a deleted friend reappears only after an
// actual verified connection.
func TestDeletedOfflineContactRequiresWorkingPathToReappear(t *testing.T) {
	portB := freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", freeUDPPort(t), nil, true)
	// Dial B directly so both sides mutually verify and become friends.
	bAddr := net.JoinHostPort("127.0.0.1", itoa(portB))
	a.svc.addPexHint(bAddr)
	a.svc.triggerDialNow(bAddr)
	waitFor(t, 8*time.Second, "A and B online", func() bool {
		return a.online(b.svc.id.NodeID) && b.online(a.svc.id.NodeID)
	})
	// Exchange a message so B becomes a durable contact on Alice before deletion.
	if _, err := a.svc.SendText(b.svc.id.NodeID, "建立持久好友记录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "B persisted in A store after chat", func() bool {
		_, okA := a.svc.store.Contact(b.svc.id.NodeID)
		return okA
	})

	b.svc.Stop()
	waitFor(t, 8*time.Second, "A sees B offline", func() bool { return !a.online(b.svc.id.NodeID) })
	if _, err := a.svc.DeleteOfflineContact(b.svc.id.NodeID); err != nil {
		t.Fatal(err)
	}

	// B is actually offline, but feed A a captured valid announcement from B
	// (pointing at B's now-closed QUIC port). A must NOT resurrect B merely from
	// the beacon; suppression stays until a real verified connection happens.
	_, raw, err := b.svc.buildAnnouncement(false, false)
	if err != nil {
		t.Fatal(err)
	}
	a.svc.handleAnnouncement(raw, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000})
	time.Sleep(600 * time.Millisecond)
	if _, ok := a.svc.store.Contact(b.svc.id.NodeID); ok {
		t.Fatal("deleted offline friend reappeared from beacon without working connection")
	}
}
