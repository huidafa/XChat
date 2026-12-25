package core

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quic-go/quic-go"

	"qingchat/internal/identity"
	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

func makeQUICConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout:           5 * time.Second,
		MaxIdleTimeout:                 30 * time.Second,
		KeepAlivePeriod:                10 * time.Second,
		InitialStreamReceiveWindow:     1 << 20,
		MaxStreamReceiveWindow:         16 << 20,
		InitialConnectionReceiveWindow: 2 << 20,
		MaxConnectionReceiveWindow:     64 << 20,
		MaxIncomingStreams:             128,
		MaxIncomingUniStreams:          128,
	}
}

func protocolEnvelopeProfile(name string) protocol.Envelope {
	return protocol.Envelope{Type: protocol.TypeProfile, Name: name}
}

func (s *Service) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept(s.ctx)
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			s.log.Debug("accept quic connection failed", "err", err)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		s.goTracked(func() {
			if err := s.handleIncomingConn(conn); err != nil {
				s.log.Debug("incoming connection rejected", "remote", conn.RemoteAddr().String(), "err", err)
				_ = conn.CloseWithError(1, "handshake failed")
			}
		})
	}
}

func (s *Service) peerIdentity(conn *quic.Conn) (nodeID, pubEnc string, err error) {
	st := conn.ConnectionState().TLS
	if len(st.PeerCertificates) == 0 {
		return "", "", errors.New("peer did not present a certificate")
	}
	pub, err := identity.ParseSelfSigned(st.PeerCertificates[0].Raw)
	if err != nil {
		return "", "", err
	}
	return identity.DeriveNodeID(pub), identity.EncodePublicKey(pub), nil
}

func validateHello(env *protocol.Envelope, expectedNodeID string) (string, int, error) {
	if env.Type != protocol.TypeHello && env.Type != protocol.TypeHelloAck {
		return "", 0, errors.New("unexpected handshake frame")
	}
	if env.Proto != protocol.Version {
		return "", 0, fmt.Errorf("unsupported protocol version %d", env.Proto)
	}
	if expectedNodeID != "" && env.NodeID != expectedNodeID {
		return "", 0, errors.New("hello identity does not match TLS certificate")
	}
	if env.QUICPort < 1 || env.QUICPort > 65535 {
		return "", 0, errors.New("invalid quic port in hello")
	}
	name := cleanDisplayName(env.Name, expectedNodeID)
	return name, env.QUICPort, nil
}

func (s *Service) handleIncomingConn(conn *quic.Conn) error {
	nodeID, _, err := s.peerIdentity(conn)
	if err != nil {
		return err
	}
	if nodeID == s.id.NodeID {
		return errors.New("connected to self")
	}
	hctx, cancel := context.WithTimeout(conn.Context(), 8*time.Second)
	defer cancel()
	stream, err := conn.AcceptStream(hctx)
	if err != nil {
		return fmt.Errorf("accept control stream: %w", err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(8 * time.Second))
	var hello protocol.Envelope
	if err := protocol.ReadFrame(stream, &hello); err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	_ = stream.SetReadDeadline(time.Time{})
	name, port, err := validateHello(&hello, nodeID)
	if err != nil {
		return err
	}
	cfg := s.store.Config()
	ack := protocol.Envelope{Type: protocol.TypeHelloAck, Proto: protocol.Version, NodeID: s.id.NodeID, Name: cfg.Name, QUICPort: s.quicPort}
	_ = stream.SetWriteDeadline(time.Now().Add(8 * time.Second))
	if err := protocol.WriteFrame(stream, &ack); err != nil {
		return fmt.Errorf("write hello_ack: %w", err)
	}
	_ = stream.SetWriteDeadline(time.Time{})
	pc := s.newPeerConn(conn, stream, nodeID, false, name, port)
	if !s.registerConn(pc) {
		return nil
	}
	return nil
}

func (s *Service) newPeerConn(conn *quic.Conn, stream *quic.Stream, nodeID string, initiatedByUs bool, name string, port int) *peerConn {
	ip := ""
	if ua, ok := conn.RemoteAddr().(*net.UDPAddr); ok && ua.IP != nil {
		ip = ua.IP.To4().String()
		if ip == "" {
			ip = ua.IP.String()
		}
	}
	addr := ""
	if ip != "" {
		addr = net.JoinHostPort(ip, itoa(port))
	}
	return &peerConn{
		svc:           s,
		nodeID:        nodeID,
		conn:          conn,
		ctrl:          stream,
		sendCh:        make(chan any, 512),
		done:          make(chan struct{}),
		initiatedByUs: initiatedByUs,
		remoteName:    name,
		remotePort:    port,
		remoteAddr:    addr,
		openedAt:      time.Now(),
	}
}

func (s *Service) dialAndHandshake(addr string) (string, error) {
	return s.dialAndHandshakeWithTimeout(addr, 6*time.Second)
}

// dialAndHandshakeWithTimeout is dialAndHandshake with a caller-supplied
// overall budget. Subnet probes use a much shorter budget (and a bounded
// worker pool) than individually configured friends.
func (s *Service) dialAndHandshakeWithTimeout(addr string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	dctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	conn, err := quic.DialAddr(dctx, addr, s.id.ClientTLSConfig(), makeQUICConfig())
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			_ = conn.CloseWithError(1, "dial abandoned")
		}
	}()
	nodeID, _, err := s.peerIdentity(conn)
	if err != nil {
		return "", err
	}
	if nodeID == s.id.NodeID {
		return "", errors.New("dialed self")
	}
	hctx, hcancel := context.WithTimeout(conn.Context(), timeout)
	defer hcancel()
	stream, err := conn.OpenStreamSync(hctx)
	if err != nil {
		return "", fmt.Errorf("open control stream: %w", err)
	}
	cfg := s.store.Config()
	hello := protocol.Envelope{Type: protocol.TypeHello, Proto: protocol.Version, NodeID: s.id.NodeID, Name: cfg.Name, QUICPort: s.quicPort}
	_ = stream.SetWriteDeadline(time.Now().Add(timeout))
	if err := protocol.WriteFrame(stream, &hello); err != nil {
		return "", fmt.Errorf("write hello: %w", err)
	}
	_ = stream.SetWriteDeadline(time.Time{})
	_ = stream.SetReadDeadline(time.Now().Add(timeout))
	var ack protocol.Envelope
	if err := protocol.ReadFrame(stream, &ack); err != nil {
		return "", fmt.Errorf("read hello_ack: %w", err)
	}
	_ = stream.SetReadDeadline(time.Time{})
	name, port, err := validateHello(&ack, nodeID)
	if err != nil {
		return "", err
	}
	pc := s.newPeerConn(conn, stream, nodeID, true, name, port)
	if !s.registerConn(pc) {
		// A preferred duplicate connection is already in place. The new
		// connection was closed by registerConn.
		ok = true
		return nodeID, nil
	}
	ok = true
	return nodeID, nil
}

// registerConn installs a fully handshaken peer connection, resolves
// simultaneous-dial duplicates deterministically and starts its loops.
func (s *Service) registerConn(pc *peerConn) bool {
	var replaced *peerConn
	s.mu.Lock()
	if s.conns == nil {
		s.conns = make(map[string]*peerConn)
	}
	existing := s.conns[pc.nodeID]
	if existing != nil {
		preferredInitiatorIsSelf := s.id.NodeID < pc.nodeID
		newPreferred := pc.initiatedByUs == preferredInitiatorIsSelf
		// Keep at most one connection per peer. The connection initiated by
		// the lexicographically smaller NodeID wins. A fresh preferred
		// connection replaces an existing one even if it has the same
		// direction: this is essential after a peer restarts, when the old
		// connection may not have been reaped yet and would otherwise block
		// every reconnect attempt.
		if !newPreferred {
			s.log.Debug("register rejected duplicate", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "incoming", !pc.initiatedByUs, "existingIncoming", !existing.initiatedByUs)
			s.mu.Unlock()
			pc.close()
			return false
		}
		s.conns[pc.nodeID] = pc
		replaced = existing
	} else {
		s.conns[pc.nodeID] = pc
	}
	delete(s.dialNext, pc.remoteAddr)
	s.dialFails[pc.remoteAddr] = 0
	delete(s.pexHints, pc.remoteAddr)
	s.mu.Unlock()

	if replaced != nil {
		s.log.Debug("register replaced existing", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "incoming", !pc.initiatedByUs, "existingIncoming", !replaced.initiatedByUs)
		replaced.close()
	}
	// Register the connection loops under the shutdown gate so their
	// WaitGroup.Add can never race with Stop's Wait.
	s.wgMu.Lock()
	if s.wgClosed {
		s.wgMu.Unlock()
		s.mu.Lock()
		if s.conns[pc.nodeID] == pc {
			delete(s.conns, pc.nodeID)
		}
		s.mu.Unlock()
		pc.close()
		return false
	}
	s.wg.Add(3)
	s.wgMu.Unlock()
	// Queue our verification Ping before starting the read loop so the control
	// stream order is always Ping -> Pong -> post-verification frames. If the
	// read loop answered the peer's Ping first, the peer could verify and send
	// business frames ahead of its own Pong, and our verification gate would
	// still drop them as unverified.
	s.startPeerVerification(pc)
	go s.peerWriteLoop(pc)
	go s.peerAcceptUniLoop(pc)
	go s.peerReadLoop(pc)
	s.log.Debug("register accepted, verifying message path", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "incoming", !pc.initiatedByUs)
	return true
}

// peerVerifyTimeout bounds how long a handshaken connection may prove that
// chat messages can travel both ways. Handshake alone only proves reachability
// at one instant; this probe fails closed on one-way/broken message paths.
const peerVerifyTimeout = 5 * time.Second

func (s *Service) startPeerVerification(pc *peerConn) {
	token := newID()
	timeout := peerVerifyTimeout
	if s.testVerifyTimeout > 0 {
		timeout = s.testVerifyTimeout
	}
	pc.verifyMu.Lock()
	pc.verifyToken = token
	pc.verifyMu.Unlock()
	timer := time.AfterFunc(timeout, func() {
		pc.verifyMu.Lock()
		if pc.verified.Load() || pc.verifyToken == "" {
			pc.verifyMu.Unlock()
			return
		}
		// Invalidate the token under verifyMu so a late pong arriving after
		// the timeout can never verify this connection.
		pc.verifyToken = ""
		pc.verifyMu.Unlock()
		// Ignore a timer that fires for a connection that was already replaced,
		// closed or removed: it must not poison dialFails/dialNext for the same
		// endpoint or trigger a redundant removal.
		s.mu.Lock()
		if s.conns[pc.nodeID] != pc {
			s.mu.Unlock()
			return
		}
		// Back off redials just like a failed dial so a peer that completes
		// hello but never answers probes does not cause a 5s reconnect storm.
		s.dialFails[pc.remoteAddr]++
		fails := s.dialFails[pc.remoteAddr]
		if fails > 6 {
			fails = 6
		}
		backoff := time.Duration(1<<uint(fails)) * time.Second
		if backoff > 60*time.Second {
			backoff = 60 * time.Second
		}
		s.dialNext[pc.remoteAddr] = time.Now().Add(backoff)
		s.mu.Unlock()
		s.log.Debug("peer verification timed out, dropping unverified connection", "peer", pc.nodeID, "addr", pc.remoteAddr)
		s.removeConn(pc)
	})
	pc.verifyTimer.Store(timer)
	// Close the gap between AfterFunc starting and the pointer becoming
	// visible: if verification completed or the connection was closed before
	// Store, stop the timer now so it cannot fire later.
	if pc.verified.Load() {
		timer.Stop()
	}
	select {
	case <-pc.done:
		timer.Stop()
	default:
	}
	if !pc.send(protocol.Envelope{Type: protocol.TypePing, MsgID: token}) {
		s.removeConn(pc)
	}
}

func (s *Service) handlePing(pc *peerConn, env *protocol.Envelope) {
	if validWireID(env.MsgID) {
		pc.send(protocol.Envelope{Type: protocol.TypePong, MsgID: env.MsgID})
	}
}

func (s *Service) handlePong(pc *peerConn, env *protocol.Envelope) {
	pc.verifyMu.Lock()
	if pc.verified.Load() || pc.verifyToken == "" || env.MsgID != pc.verifyToken {
		pc.verifyMu.Unlock()
		return
	}
	s.mu.Lock()
	current := s.conns[pc.nodeID] == pc
	s.mu.Unlock()
	if !current {
		pc.verifyMu.Unlock()
		return
	}
	pc.verified.Store(true)
	pc.verifyToken = ""
	if timer := pc.verifyTimer.Load(); timer != nil {
		timer.Stop()
	}
	pc.verifyMu.Unlock()
	s.log.Debug("peer bidirectional verification passed", "peer", pc.nodeID)
	s.onPeerConnected(pc)
}

func (s *Service) onPeerConnected(pc *peerConn) {
	s.log.Debug("peer connected (verified)", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "incoming", !pc.initiatedByUs)
	// A verified connection at this endpoint supersedes any old offline
	// persisted identity that used to live at the same ip:port.
	_ = s.supersedeStaleContacts(pc.nodeID, pc.remoteAddr)
	// Persist only durable contacts (already saved, chat history, or explicit
	// single-address seed). Ephemeral auto-discovered peers live in memory via
	// s.conns and appear in Peers() without ever touching contacts.json.
	if _, exists := s.store.Contact(pc.nodeID); exists || s.hasChatHistory(pc.nodeID) || s.isSeedAddress(pc.remoteAddr) {
		if _, err := s.persistContactFromConn(pc); err != nil {
			s.log.Warn("save connected contact", "id", pc.nodeID, "err", err)
		}
	}
	s.emit(Event{Type: EventPeers, PeerID: pc.nodeID})
	if peers := s.buildPeerRecords(pc.nodeID); len(peers) > 0 {
		pc.send(protocol.Envelope{Type: protocol.TypePeers, Peers: peers})
	}
	s.goTracked(func() { s.resumePendingForPeer(pc) })
	s.goTracked(func() { s.broadcastPeerList(pc.nodeID) })
}

// publicKeyFor returns the pinned encoded public key of a contact or the
// connected peer's certificate key if unknown.
func (s *Service) publicKeyFor(nodeID string) string {
	if c, ok := s.store.Contact(nodeID); ok && c.PublicKey != "" {
		return c.PublicKey
	}
	s.mu.Lock()
	pc := s.conns[nodeID]
	s.mu.Unlock()
	if pc != nil {
		if st := pc.conn.ConnectionState().TLS; len(st.PeerCertificates) > 0 {
			if pub, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey); ok {
				return identity.EncodePublicKey(pub)
			}
		}
	}
	if pub, err := s.publicKeyFromAnnouncementCache(nodeID); err == nil && pub != "" {
		return pub
	}
	return ""
}

func (s *Service) publicKeyFromAnnouncementCache(nodeID string) (string, error) {
	// Store may have the key even if Contact() returned none (not expected),
	// so this is just a defensive fallback.
	for _, c := range s.dedupedContacts() {
		if c.ID == nodeID && c.PublicKey != "" {
			return c.PublicKey, nil
		}
	}
	return "", errors.New("public key not found")
}

func (s *Service) removeConn(pc *peerConn) {
	s.mu.Lock()
	wasCurrent := false
	if s.conns[pc.nodeID] == pc {
		delete(s.conns, pc.nodeID)
		wasCurrent = true
	}
	delete(s.dialing, pc.remoteAddr)
	s.mu.Unlock()
	pc.close()
	if wasCurrent {
		s.log.Debug("connection removed", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6])
		s.emit(Event{Type: EventPeers, PeerID: pc.nodeID})
		s.handlePeerDisconnected(pc.nodeID)
	}
}

func (pc *peerConn) name() string {
	pc.nameMu.RLock()
	defer pc.nameMu.RUnlock()
	return pc.remoteName
}

func (pc *peerConn) setName(name string) {
	pc.nameMu.Lock()
	pc.remoteName = name
	pc.nameMu.Unlock()
}

func (pc *peerConn) close() {
	pc.closeOnce.Do(func() {
		if timer := pc.verifyTimer.Load(); timer != nil {
			timer.Stop()
		}
		close(pc.done)
		_ = pc.conn.CloseWithError(0, "bye")
	})
}

func (pc *peerConn) send(v any) bool {
	select {
	case <-pc.done:
		return false
	default:
	}
	select {
	case pc.sendCh <- v:
		return true
	case <-pc.done:
		return false
	default:
		// The peer is not draining its control stream. Drop the connection so
		// the persistence/resume layer can recover instead of blocking.
		go pc.close()
		return false
	}
}

func (s *Service) peerWriteLoop(pc *peerConn) {
	defer s.wg.Done()
	for {
		select {
		case <-pc.done:
			return
		case msg := <-pc.sendCh:
			_ = pc.ctrl.SetWriteDeadline(time.Now().Add(20 * time.Second))
			if err := protocol.WriteFrame(pc.ctrl, msg); err != nil {
				pc.close()
				return
			}
			_ = pc.ctrl.SetWriteDeadline(time.Time{})
		}
	}
}

func (s *Service) peerReadLoop(pc *peerConn) {
	defer s.wg.Done()
	defer s.removeConn(pc)
	for {
		var env protocol.Envelope
		if err := protocol.ReadFrame(pc.ctrl, &env); err != nil {
			return
		}
		s.handleControl(pc, &env)
	}
}

func (s *Service) peerAcceptUniLoop(pc *peerConn) {
	defer s.wg.Done()
	for {
		stream, err := pc.conn.AcceptUniStream(pc.conn.Context())
		if err != nil {
			return
		}
		st := stream
		s.goTracked(func() { s.handleFileStream(pc, st) })
	}
}

func (s *Service) handleControl(pc *peerConn, env *protocol.Envelope) {
	// Only the verification probes may be processed before the bidirectional
	// ping/pong probe passes. Gating every other frame prevents a half-open or
	// one-way connection from persisting messages, contacts or file offers
	// during the 5s verification window.
	if env.Type != protocol.TypePing && env.Type != protocol.TypePong && !pc.verified.Load() {
		return
	}
	switch env.Type {
	case protocol.TypeText:
		s.handleText(pc, env)
	case protocol.TypeAck:
		s.handleAck(pc, env.IDs)
	case protocol.TypeRead:
		s.handleReadReceipt(pc, env.IDs)
	case protocol.TypePeers:
		s.handlePeers(pc, env.Peers)
	case protocol.TypePing:
		s.handlePing(pc, env)
	case protocol.TypePong:
		s.handlePong(pc, env)
	case protocol.TypeProfile:
		s.handleProfile(pc, env)
	case protocol.TypeFileOffer:
		s.handleFileOffer(pc, env)
	case protocol.TypeFileAccept:
		s.handleFileAccept(pc, env)
	case protocol.TypeFileReject:
		s.handleFileReject(pc, env)
	case protocol.TypeFileDone:
		s.handleFileDone(pc, env)
	case protocol.TypeFileCancel:
		s.handleFileCancel(pc, env)
	case protocol.TypeRecall:
		s.handleRecall(pc, env)
	case protocol.TypeRecallAck:
		s.handleRecallAck(pc, env)
	}
}

func (s *Service) getConn(nodeID string) *peerConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pc := s.conns[nodeID]; pc != nil && pc.verified.Load() {
		return pc
	}
	return nil
}

// SendText creates and persists an outgoing text message, then sends it if
// the peer is online. Pending messages are retransmitted on reconnect until
// acknowledged.
func (s *Service) SendText(peerID, text string) (*model.ChatMessage, error) {
	if err := s.ensureContactForMessaging(peerID); err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("消息不能为空")
	}
	if utf8.RuneCountInString(text) > protocol.MaxTextRunes || len(text) > 256*1024 {
		return nil, errors.New("消息过长")
	}
	now := time.Now().UnixMilli()
	msg := &model.ChatMessage{
		ID:        newID(),
		PeerID:    peerID,
		SenderID:  s.id.NodeID,
		Direction: model.DirectionOut,
		Kind:      model.KindText,
		Text:      text,
		Timestamp: now,
		Status:    model.TextPending,
	}
	if err := s.store.PutMessage(msg, true); err != nil {
		return nil, err
	}
	s.emit(Event{Type: EventMessages, PeerID: peerID, MessageID: msg.ID})
	if pc := s.getConn(peerID); pc != nil {
		s.sendTextFrame(pc, msg)
	} else {
		s.triggerDialContact(peerID)
	}
	return msg.Clone(), nil
}

func (s *Service) sendTextFrame(pc *peerConn, msg *model.ChatMessage) bool {
	return pc.send(protocol.Envelope{Type: protocol.TypeText, MsgID: msg.ID, Text: msg.Text, TS: msg.Timestamp})
}

func (s *Service) handleText(pc *peerConn, env *protocol.Envelope) {
	if !validWireID(env.MsgID) || env.Text == "" || utf8.RuneCountInString(env.Text) > protocol.MaxTextRunes || len(env.Text) > 256*1024 || !utf8.ValidString(env.Text) {
		return
	}
	if existing, ok := s.store.Message(env.MsgID); ok {
		if existing.Direction == model.DirectionIn && existing.PeerID == pc.nodeID && existing.Kind == model.KindText {
			s.log.Debug("text duplicate received", "self", s.id.NodeID[:6], "mid", env.MsgID[:8])
			pc.send(protocol.Envelope{Type: protocol.TypeAck, IDs: []string{env.MsgID}})
		}
		return
	}
	now := time.Now().UnixMilli()
	msg := &model.ChatMessage{
		ID:        env.MsgID,
		PeerID:    pc.nodeID,
		SenderID:  pc.nodeID,
		Direction: model.DirectionIn,
		Kind:      model.KindText,
		Text:      env.Text,
		Timestamp: now,
		Read:      false,
	}
	if err := s.store.PutMessage(msg, true); err != nil {
		s.log.Error("persist incoming text", "err", err)
		return
	}
	// Receiving a real message promotes an ephemeral online neighbor to a
	// durable contact so the conversation stays reachable when they go offline.
	if _, ok := s.store.Contact(pc.nodeID); !ok {
		if _, err := s.persistContactFromConn(pc); err != nil {
			s.log.Warn("persist contact on incoming text failed", "err", err)
		}
		s.emit(Event{Type: EventPeers, PeerID: pc.nodeID})
	}
	s.log.Debug("text received", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "mid", msg.ID[:8])
	s.emit(Event{Type: EventMessages, PeerID: pc.nodeID, MessageID: msg.ID})
	pc.send(protocol.Envelope{Type: protocol.TypeAck, IDs: []string{msg.ID}})
}

func (s *Service) handleAck(pc *peerConn, ids []string) {
	if len(ids) == 0 || len(ids) > 512 {
		return
	}
	changedPeer := ""
	for _, id := range ids {
		m, ok := s.store.Message(id)
		if !ok || m.Direction != model.DirectionOut || m.PeerID != pc.nodeID || m.Kind != model.KindText {
			continue
		}
		if m.Recalled {
			continue
		}
		if m.Status == model.TextPending || m.Status == "" {
			m.Status = model.TextDelivered
			if err := s.store.PutMessage(m, true); err == nil {
				s.log.Debug("text acked", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "mid", m.ID[:8])
				changedPeer = m.PeerID
				s.emit(Event{Type: EventMessages, PeerID: m.PeerID, MessageID: m.ID})
			}
		}
	}
	_ = changedPeer
}

func (s *Service) handleReadReceipt(pc *peerConn, ids []string) {
	if len(ids) == 0 || len(ids) > 1024 {
		return
	}
	for _, id := range ids {
		m, ok := s.store.Message(id)
		if !ok || m.Direction != model.DirectionOut || m.PeerID != pc.nodeID || m.Kind != model.KindText {
			continue
		}
		if m.Recalled {
			continue
		}
		if m.Status != model.TextRead {
			m.Status = model.TextRead
			if err := s.store.PutMessage(m, true); err == nil {
				s.emit(Event{Type: EventMessages, PeerID: m.PeerID, MessageID: m.ID})
			}
		}
	}
}

// MarkRead marks all incoming messages in a conversation as read and sends
// read receipts for them.
func (s *Service) MarkRead(peerID string) {
	var ids []string
	for _, m := range s.store.Messages() {
		if m.PeerID != peerID || m.Direction != model.DirectionIn || m.Read || m.Recalled {
			continue
		}
		m.Read = true
		if err := s.store.PutMessage(m, true); err == nil {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	s.emit(Event{Type: EventMessages, PeerID: peerID})
	if pc := s.getConn(peerID); pc != nil {
		for start := 0; start < len(ids); start += 256 {
			end := start + 256
			if end > len(ids) {
				end = len(ids)
			}
			pc.send(protocol.Envelope{Type: protocol.TypeRead, IDs: append([]string(nil), ids[start:end]...)})
		}
	}
}

func (s *Service) handleProfile(pc *peerConn, env *protocol.Envelope) {
	name := cleanDisplayName(env.Name, pc.nodeID)
	if name == "" {
		return
	}
	pc.setName(name)
	c, ok := s.store.Contact(pc.nodeID)
	if !ok {
		// Ephemeral online neighbor: Peers() reads pc.name() live.
		s.emit(Event{Type: EventPeers, PeerID: pc.nodeID})
		return
	}
	c.Name = name
	if changed, err := s.store.UpsertContact(c); err == nil && changed {
		s.emit(Event{Type: EventPeers, PeerID: pc.nodeID})
		s.goTracked(func() { s.broadcastPeerList("") })
	}
}

func (s *Service) resumePendingForPeer(pc *peerConn) {
	var fileIDs []string
	for _, m := range s.store.Messages() {
		if m.PeerID != pc.nodeID || m.Direction != model.DirectionOut {
			continue
		}
		if m.Recalled {
			continue
		}
		switch m.Kind {
		case model.KindText:
			if m.Status == model.TextPending || m.Status == "" || m.Status == "sent" {
				s.log.Debug("resume send text", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "mid", m.ID[:8], "ok", true)
				if !s.sendTextFrame(pc, m) {
					s.log.Debug("resume send text failed", "self", s.id.NodeID[:6], "peer", pc.nodeID[:6], "mid", m.ID[:8])
					return
				}
			}
		case model.KindFile:
			if m.File == nil {
				continue
			}
			if m.File.Status == model.FileWaiting {
				fileIDs = append(fileIDs, m.ID)
			}
		}
	}
	for _, id := range fileIDs {
		id := id
		s.goTracked(func() { s.maybeOfferFile(id) })
	}
}

func (s *Service) buildPeerRecords(excludeID string) []protocol.PeerRecord {
	now := time.Now().UnixMilli()
	// PEX advertises live, mutually verified neighbors directly from active
	// connections — not contacts.json — so online peers that have not been
	// persisted (no chat yet) are still introduced to friends.
	s.mu.Lock()
	conns := make([]*peerConn, 0, len(s.conns))
	for id, pc := range s.conns {
		if id == excludeID || id == s.id.NodeID || pc == nil || !pc.verified.Load() {
			continue
		}
		conns = append(conns, pc)
	}
	s.mu.Unlock()
	out := make([]protocol.PeerRecord, 0, len(conns))
	for _, pc := range conns {
		if pc.remoteAddr == "" {
			continue
		}
		pk := s.publicKeyFor(pc.nodeID)
		if pk == "" {
			continue
		}
		out = append(out, protocol.PeerRecord{
			NodeID: pc.nodeID, Name: pc.name(), PublicKey: pk, Addr: pc.remoteAddr, LastSeen: now,
		})
		if len(out) >= 128 {
			break
		}
	}
	return out
}

func (s *Service) broadcastPeerList(excludeNodeID string) {
	peers := s.buildPeerRecords("")
	if len(peers) == 0 {
		return
	}
	s.mu.Lock()
	conns := make([]*peerConn, 0, len(s.conns))
	for id, pc := range s.conns {
		if id == excludeNodeID || pc == nil || !pc.verified.Load() {
			continue
		}
		conns = append(conns, pc)
	}
	s.mu.Unlock()
	for _, pc := range conns {
		recs := make([]protocol.PeerRecord, 0, len(peers))
		for _, r := range peers {
			if r.NodeID != pc.nodeID {
				recs = append(recs, r)
			}
		}
		if len(recs) > 0 {
			pc.send(protocol.Envelope{Type: protocol.TypePeers, Peers: recs})
		}
	}
}

func (s *Service) handlePeers(pc *peerConn, records []protocol.PeerRecord) {
	if len(records) == 0 || len(records) > 256 {
		return
	}
	removedOwnGhost := false
	for _, rec := range records {
		if rec.NodeID == "" || rec.NodeID == s.id.NodeID || rec.NodeID == pc.nodeID {
			continue
		}
		pub, err := identity.DecodePublicKey(rec.PublicKey)
		if err != nil || identity.DeriveNodeID(pub) != rec.NodeID {
			continue
		}
		addr := normalizeDialAddr(rec.Addr, s.quicPort)
		if addr == "" {
			continue
		}
		if s.isOwnEndpoint(addr) {
			// A stale identity of ourselves at our own listener address can
			// never be a remote peer. Drop any local ghost contact and ignore
			// the record so it is not propagated back through PEX.
			if s.supersedeStaleContacts(s.id.NodeID, addr) > 0 {
				removedOwnGhost = true
			}
			continue
		}
		if !pexRecordAddressUsable(addr, pc.remoteAddr) {
			// A remote peer advertising our loopback/local interface address is
			// never a reachable friend. This also rejects old PEX ghosts such as
			// 127.0.0.1:<test-port> and <our-own-LAN-IP>:<test-port>.
			continue
		}
		if s.otherOnlineAtEndpoint(rec.NodeID, addr) {
			// Another identity is already live at this endpoint; a PEX entry for
			// an old identity there must not resurrect the duplicate row.
			continue
		}
		if existing, ok := s.store.Contact(rec.NodeID); ok && existing.PublicKey != "" && existing.PublicKey != rec.PublicKey {
			continue
		}
		// PEX is only an introduction: remember a short-lived dial hint. A peer
		// becomes visible only after a verified direct connection; it is written
		// to contacts.json only once it is durable (chat history or seed).
		s.addPexHint(addr)
		s.triggerDialNow(addr)
	}
	if removedOwnGhost {
		s.emit(Event{Type: EventPeers})
	}
}

const (
	// pexHintTTL bounds how long a PEX-only dial target is retried. Repeated
	// PEX broadcasts refresh it; when an online peer later connects to a
	// shared neighbour, the refreshed record repopulates the hint.
	pexHintTTL      = 2 * time.Minute
	maxPexDialHints = 256
)

func (s *Service) addPexHint(addr string) {
	addr = normalizeDialAddr(addr, s.quicPort)
	if addr == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pexHints == nil {
		s.pexHints = make(map[string]time.Time)
	}
	now := time.Now()
	if _, exists := s.pexHints[addr]; !exists && len(s.pexHints) >= maxPexDialHints {
		for a, expires := range s.pexHints {
			if !now.Before(expires) {
				delete(s.pexHints, a)
			}
		}
		if len(s.pexHints) >= maxPexDialHints {
			return
		}
	}
	s.pexHints[addr] = now.Add(pexHintTTL)
}

func (s *Service) maintenanceLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.dialWake:
		case <-ticker.C:
		}
		s.maintenanceTick()
	}
}

func (s *Service) maintenanceTick() {
	s.retryTransfers()
	s.dialDue()
}

func (s *Service) triggerDialNow(addr string) {
	addr = normalizeDialAddr(addr, s.quicPort)
	if addr == "" {
		return
	}
	s.mu.Lock()
	delete(s.dialNext, addr)
	s.dialFails[addr] = 0
	s.mu.Unlock()
	s.wakeDialer()
}

func (s *Service) triggerDialContact(nodeID string) {
	if c, ok := s.store.Contact(nodeID); ok && c.Addr != "" {
		s.triggerDialNow(c.Addr)
	}
}

func (s *Service) hasPendingForPeer(nodeID string) bool {
	for _, m := range s.store.Messages() {
		if m.PeerID != nodeID || m.Direction != model.DirectionOut {
			continue
		}
		if m.Recalled {
			continue
		}
		switch m.Kind {
		case model.KindText:
			if m.Status == model.TextPending || m.Status == "" || m.Status == "sent" {
				return true
			}
		case model.KindFile:
			if m.File != nil && (m.File.Status == model.FileWaiting || m.File.Status == model.FileOffering) {
				return true
			}
		}
	}
	return false
}

func (s *Service) dialDue() {
	cfg := s.store.Config()
	now := time.Now()
	nowMS := now.UnixMilli()
	type candidate struct {
		addr string
	}
	cands := make(map[string]candidate)
	for _, raw := range cfg.Seeds {
		if _, isRange := parseRangeSeed(raw, s.quicPort); isRange {
			// IPv4 ranges are swept by rangeScannerLoop with their own bounded
			// concurrency and short timeouts.
			continue
		}
		addr := normalizeDialAddr(raw, s.quicPort)
		if addr != "" {
			cands[addr] = candidate{addr: addr}
		}
	}
	for _, c := range s.store.Contacts() {
		if c.Addr == "" {
			continue
		}
		recent := c.LastSeen > 0 && nowMS-c.LastSeen < 24*3600*1000
		if !recent && !s.hasPendingForPeer(c.ID) {
			continue
		}
		addr := normalizeDialAddr(c.Addr, s.quicPort)
		if addr != "" {
			cands[addr] = candidate{addr: addr}
		}
	}
	s.mu.Lock()
	for addr, expires := range s.pexHints {
		if !now.Before(expires) {
			delete(s.pexHints, addr)
			continue
		}
		cands[addr] = candidate{addr: addr}
	}
	var toDial []string
	for addr := range cands {
		if s.dialing[addr] {
			continue
		}
		if next, ok := s.dialNext[addr]; ok && now.Before(next) {
			continue
		}
		if nodeID, ok := s.dialNodes[addr]; ok {
			if _, connected := s.conns[nodeID]; connected {
				continue
			}
		}
		if conn, ok := s.connsForAddrLocked(addr); ok && conn {
			continue
		}
		s.dialing[addr] = true
		toDial = append(toDial, addr)
	}
	s.mu.Unlock()
	for _, addr := range toDial {
		addr := addr
		s.goTracked(func() {
			nodeID, err := s.dialAndHandshake(addr)
			s.mu.Lock()
			delete(s.dialing, addr)
			if err != nil {
				s.dialFails[addr]++
				fails := s.dialFails[addr]
				if fails > 6 {
					fails = 6
				}
				backoff := time.Duration(1<<uint(fails)) * time.Second // 2,4,8,...64s
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
				s.dialNext[addr] = time.Now().Add(backoff)
				s.log.Debug("dial failed", "addr", addr, "err", err, "retry_in", backoff.String())
			} else {
				s.dialFails[addr] = 0
				delete(s.dialNext, addr)
				s.dialNodes[addr] = nodeID
			}
			s.mu.Unlock()
		})
	}
}

// connsForAddrLocked reports whether any live peer connection already uses
// this remote endpoint. s.mu must be held.
func (s *Service) connsForAddrLocked(addr string) (bool, bool) {
	for _, pc := range s.conns {
		if pc.remoteAddr == addr {
			return true, true
		}
	}
	return false, false
}

func normalizeDialAddr(raw string, defaultPort int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if ip := net.ParseIP(raw); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return net.JoinHostPort(ip4.String(), itoa(defaultPort))
		}
		return net.JoinHostPort(raw, itoa(defaultPort))
	}
	if host, port, err := net.SplitHostPort(raw); err == nil {
		if host == "" || port == "" {
			return ""
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return ""
		}
		return net.JoinHostPort(host, port)
	}
	// Bare hostname without port.
	if !strings.Contains(raw, ":") {
		return net.JoinHostPort(raw, itoa(defaultPort))
	}
	return ""
}

// NormalizeSeedAddr validates and normalizes a user-entered seed address for
// the given default QUIC port. It returns "" for invalid input.
func NormalizeSeedAddr(raw string, defaultPort int) string {
	if defaultPort <= 0 {
		defaultPort = model.DefaultQUICPort
	}
	return normalizeDialAddr(raw, defaultPort)
}
