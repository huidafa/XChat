package core

import (
	"errors"

	"qingchat/internal/model"
)

// Errors for withdrawing an offline-queued message and deleting a delivered
// local record. Chinese because the UI shows them directly.
var (
	ErrUnsendNotPending = errors.New("这条消息已经发出，不能再撤回离线消息")
	ErrUnsendPeerOnline = errors.New("对方已上线，这条消息正在发送")
	ErrDeleteNotSent    = errors.New("只能删除已经发送成功的消息")
)

// isPendingOutgoing reports whether m is an outgoing message still queued for
// an offline peer: text awaiting delivery or a file not yet offered.
func isPendingOutgoing(m *model.ChatMessage) bool {
	if m == nil || m.Recalled || m.Direction != model.DirectionOut {
		return false
	}
	switch m.Kind {
	case model.KindText:
		return m.Status == model.TextPending || m.Status == "" || m.Status == "sent"
	case model.KindFile:
		return m.File != nil && (m.File.Status == model.FilePreparing || m.File.Status == model.FileWaiting)
	}
	return false
}

// CanUnsend reports whether an outgoing message queued for an offline peer can
// be withdrawn locally so it is never sent when the peer comes online.
func (s *Service) CanUnsend(msgID string) bool {
	m, ok := s.store.Message(msgID)
	if !ok || !isPendingOutgoing(m) {
		return false
	}
	return s.getConn(m.PeerID) == nil
}

// UnsendMessage withdraws a queued outgoing message for an offline peer: the
// local record becomes a recalled tombstone (so reconnect resumption skips it)
// and any queued file preparation is abandoned. Nothing is sent on the wire.
func (s *Service) UnsendMessage(msgID string) error {
	m, ok := s.store.Message(msgID)
	if !ok {
		return ErrRecallNotFound
	}
	if m.Recalled {
		return ErrRecallAlready
	}
	if m.Direction != model.DirectionOut {
		return ErrRecallNotOwn
	}
	if !isPendingOutgoing(m) {
		return ErrUnsendNotPending
	}
	if s.getConn(m.PeerID) != nil {
		return ErrUnsendPeerOnline
	}
	if _, _, err := s.store.RecallMessage(msgID); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.outStates, msgID)
	s.mu.Unlock()
	s.emit(Event{Type: EventMessages, PeerID: m.PeerID, MessageID: msgID})
	return nil
}

// isSentSuccessfully reports whether m is an outgoing message whose transfer
// completed (text delivered/read, or a fully transferred file).
func isSentSuccessfully(m *model.ChatMessage) bool {
	if m == nil || m.Recalled || m.Direction != model.DirectionOut {
		return false
	}
	switch m.Kind {
	case model.KindText:
		return m.Status == model.TextDelivered || m.Status == model.TextRead
	case model.KindFile:
		return m.File != nil && m.File.Status == model.FileDone
	}
	return false
}

// CanDeleteSent reports whether the local record of a successfully sent
// message may be deleted from history.
func (s *Service) CanDeleteSent(msgID string) bool {
	m, ok := s.store.Message(msgID)
	return ok && isSentSuccessfully(m)
}

// DeleteSentMessage removes one successfully sent outgoing message from the
// local history only. Nothing is sent to the peer and no file on disk (neither
// the source file nor any downloaded copy) is touched.
func (s *Service) DeleteSentMessage(msgID string) error {
	m, ok := s.store.Message(msgID)
	if !ok {
		return ErrRecallNotFound
	}
	if m.Direction != model.DirectionOut {
		return ErrRecallNotOwn
	}
	if !isSentSuccessfully(m) {
		return ErrDeleteNotSent
	}
	if _, err := s.store.DeleteMessage(msgID); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.recallPending, msgID)
	delete(s.outStates, msgID)
	s.mu.Unlock()
	s.emit(Event{Type: EventMessages, PeerID: m.PeerID, MessageID: msgID})
	return nil
}
