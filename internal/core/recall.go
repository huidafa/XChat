package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

// Recall errors are user-facing Chinese messages because the UI shows them
// directly in its warning dialog.
var (
	ErrRecallNotFound     = errors.New("消息不存在")
	ErrRecallAlready      = errors.New("这条消息已经撤回")
	ErrRecallNotOwn       = errors.New("只能撤回自己发送的消息")
	ErrRecallPeerOffline  = errors.New("对方当前不在线，暂时无法撤回")
	ErrRecallNotDelivered = errors.New("消息尚未送达，暂时无法撤回")
	ErrRecallSendFailed   = errors.New("撤回请求发送失败，请稍后重试")
)

type recallPending struct {
	peerID string
	at     time.Time
}

// recallBlockReason checks whether an outgoing message may be recalled right
// now. Only messages that were actually delivered while the peer was online
// qualify: text in delivered/read state, or a fully transferred outgoing file.
// Offline-queued messages, pending/active file transfers and incoming messages
// cannot be recalled.
func (s *Service) recallBlockReason(m *model.ChatMessage) error {
	if m == nil {
		return ErrRecallNotFound
	}
	if m.Recalled {
		return ErrRecallAlready
	}
	if m.Direction != model.DirectionOut {
		return ErrRecallNotOwn
	}
	if s.getConn(m.PeerID) == nil {
		return ErrRecallPeerOffline
	}
	switch m.Kind {
	case model.KindText:
		if m.Status != model.TextDelivered && m.Status != model.TextRead {
			return ErrRecallNotDelivered
		}
	case model.KindFile:
		if m.File == nil || m.File.Status != model.FileDone {
			return ErrRecallNotDelivered
		}
	default:
		return ErrRecallNotDelivered
	}
	return nil
}

// CanRecall reports whether msgID can be withdrawn from the UI right now.
func (s *Service) CanRecall(msgID string) bool {
	m, ok := s.store.Message(msgID)
	return ok && s.recallBlockReason(m) == nil
}

// RecallMessage asks the currently connected peer to withdraw an outgoing
// message that has already been delivered. The local copy is replaced with a
// tombstone only after the peer acknowledges the recall, so a lost request
// never silently erases one side only. The caller may retry (the operation is
// idempotent on the peer).
func (s *Service) RecallMessage(msgID string) error {
	m, ok := s.store.Message(msgID)
	if !ok {
		return ErrRecallNotFound
	}
	if err := s.recallBlockReason(m); err != nil {
		return err
	}
	pc := s.getConn(m.PeerID)
	if pc == nil {
		return ErrRecallPeerOffline
	}
	s.mu.Lock()
	if s.recallPending == nil {
		s.recallPending = make(map[string]recallPending)
	}
	s.recallPending[msgID] = recallPending{peerID: m.PeerID, at: time.Now()}
	s.mu.Unlock()
	if !pc.send(protocol.Envelope{Type: protocol.TypeRecall, MsgID: msgID}) {
		s.mu.Lock()
		if p, ok := s.recallPending[msgID]; ok && p.peerID == m.PeerID {
			delete(s.recallPending, msgID)
		}
		s.mu.Unlock()
		return ErrRecallSendFailed
	}
	return nil
}

// handleRecall runs on the original receiver: it verifies the message belongs
// to this peer and replaces it with a content-free tombstone. Incoming files
// are only accepted for recall after the transfer has fully completed; their
// auto-saved local copy is then removed (best effort). The sender's original
// file is never touched here.
func (s *Service) handleRecall(pc *peerConn, env *protocol.Envelope) {
	id := env.MsgID
	if !validWireID(id) {
		return
	}
	ack := func(ok bool) {
		pc.send(protocol.Envelope{Type: protocol.TypeRecallAck, MsgID: id, OK: ok})
	}
	m, ok := s.store.Message(id)
	if !ok {
		// Already gone locally (for example the user cleared history). The
		// sender's goal is satisfied, and a retry after a lost ack succeeds.
		ack(true)
		return
	}
	if m.Direction != model.DirectionIn || m.PeerID != pc.nodeID {
		ack(false)
		return
	}
	if !m.Recalled {
		saved := ""
		switch m.Kind {
		case model.KindText:
			// Text is delivered as soon as it is stored; unread messages may
			// also be recalled.
		case model.KindFile:
			if m.File == nil || m.File.Status != model.FileDone {
				ack(false)
				return
			}
			saved = m.File.SavedPath
		default:
			ack(false)
			return
		}
		if _, _, err := s.store.RecallMessage(id); err != nil {
			s.log.Warn("recall incoming message failed", "peer", pc.nodeID[:6], "mid", id[:8], "err", err)
			ack(false)
			return
		}
		if saved != "" && s.managedSavedPath(saved) {
			if err := os.Remove(saved); err != nil && !os.IsNotExist(err) {
				s.log.Warn("remove recalled incoming file failed", "path", saved, "err", err)
			}
		}
		s.emit(Event{Type: EventMessages, PeerID: pc.nodeID, MessageID: id})
	}
	ack(true)
}

// handleRecallAck runs on the original sender. Only an acknowledgement that
// matches our outstanding request from this exact peer can tombstone the local
// copy; unsolicited or forged acks are ignored.
func (s *Service) handleRecallAck(pc *peerConn, env *protocol.Envelope) {
	id := env.MsgID
	if !validWireID(id) {
		return
	}
	s.mu.Lock()
	p, pending := s.recallPending[id]
	if pending && p.peerID == pc.nodeID {
		delete(s.recallPending, id)
	} else {
		pending = false
	}
	s.mu.Unlock()
	if !pending {
		return
	}
	if !env.OK {
		s.log.Warn("peer refused recall", "peer", pc.nodeID[:6], "mid", id[:8], "err", env.Error)
		return
	}
	m, ok := s.store.Message(id)
	if !ok || m.Recalled || m.Direction != model.DirectionOut || m.PeerID != pc.nodeID {
		return
	}
	if _, changed, err := s.store.RecallMessage(id); err != nil {
		s.log.Warn("persist recalled outgoing message failed", "peer", pc.nodeID[:6], "mid", id[:8], "err", err)
		return
	} else if changed {
		s.emit(Event{Type: EventMessages, PeerID: pc.nodeID, MessageID: id})
	}
}

func (s *Service) dropPendingRecalls(peerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.recallPending {
		if p.peerID == peerID {
			delete(s.recallPending, id)
		}
	}
}

// managedSavedPath reports whether path lies inside the configured download
// directory, so a tampered history entry can never make recall delete an
// arbitrary local file.
func (s *Service) managedSavedPath(path string) bool {
	cfg := s.store.Config()
	if cfg.DownloadDir == "" {
		return false
	}
	dir, err := filepath.Abs(cfg.DownloadDir)
	if err != nil {
		return false
	}
	target, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
