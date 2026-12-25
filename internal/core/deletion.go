package core

import (
	"errors"
	"os"

	"qingchat/internal/model"
)

// ErrContactOnline is returned when a caller tries to delete a friend who is
// currently connected. Only offline contacts can be removed; an online friend
// must go offline first.
var ErrContactOnline = errors.New("只能删除离线好友")

// DeleteConversationHistory removes every chat message belonging to peerID,
// including text, file cards, pending outgoing messages and recalled
// tombstones. The contact itself, its seed configuration, identity and
// already-saved files are kept. Abandoned .part files for this peer are removed;
// an actively streaming transfer blocks the operation with ErrTransferInProgress.
func (s *Service) DeleteConversationHistory(peerID string) (int, error) {
	if peerID == "" {
		return 0, errors.New("无效的联系人")
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	n, err := s.deletePeerHistoryLocked(peerID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		s.emit(Event{Type: EventMessages, PeerID: peerID})
		s.emit(Event{Type: EventPeers, PeerID: peerID})
	}
	return n, nil
}

// DeleteOfflineContact removes an offline friend together with all of their
// chat history. It rejects an online friend with ErrContactOnline so a peer
// that just reconnected is not deleted by a stale confirmation dialog.
//
// Only persisted contacts (chat history or configured seed) can be offline
// friends in the list. Once deleted, neither PEX nor a broadcast writes them
// back; they only reappear in the contact list when actually online and
// mutually verified.
func (s *Service) DeleteOfflineContact(peerID string) (int, error) {
	if peerID == "" {
		return 0, errors.New("无效的联系人")
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if s.getConn(peerID) != nil {
		return 0, ErrContactOnline
	}
	// Narrow the race with a connection that finishes handshaking while the
	// confirmation dialog was open.
	if s.getConn(peerID) != nil {
		return 0, ErrContactOnline
	}
	if err := s.detachPeerTransfersLocked(peerID); err != nil {
		return 0, err
	}
	contact, ok := s.store.Contact(peerID)
	if ok {
		if _, err := s.store.RemoveContact(peerID); err != nil {
			return 0, err
		}
	}
	n, err := s.deletePeerHistoryAfterDetachLocked(peerID)
	if err != nil {
		// Restore the friend when the history rewrite failed, so the contact
		// and its messages are not left in an inconsistent half-deleted state.
		if ok {
			_, _ = s.store.UpsertContact(contact)
		}
		return 0, err
	}
	s.log.Info("offline contact deleted", "peer", shortNodeID(peerID), "messages", n)
	s.emit(Event{Type: EventMessages, PeerID: peerID})
	s.emit(Event{Type: EventPeers, PeerID: peerID})
	return n, nil
}

func (s *Service) deletePeerHistoryLocked(peerID string) (int, error) {
	if err := s.detachPeerTransfersLocked(peerID); err != nil {
		return 0, err
	}
	return s.deletePeerHistoryAfterDetachLocked(peerID)
}

// detachPeerTransfersLocked blocks actively streaming transfers and drops any
// not-yet-streaming transfer bookkeeping for this peer. Caller holds fileMu.
func (s *Service) detachPeerTransfersLocked(peerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.outStates {
		if st.peerID == peerID && st.phase == "sending" {
			return ErrTransferInProgress
		}
	}
	for _, st := range s.inStates {
		if st.peerID == peerID && st.active {
			return ErrTransferInProgress
		}
	}
	for id, st := range s.outStates {
		if st.peerID == peerID {
			delete(s.outStates, id)
		}
	}
	for id, st := range s.inStates {
		if st.peerID == peerID {
			delete(s.inStates, id)
		}
	}
	for id, p := range s.recallPending {
		if p.peerID == peerID {
			delete(s.recallPending, id)
		}
	}
	return nil
}

// deletePeerHistoryAfterDetachLocked removes the messages and their abandoned
// incoming .part files. Caller holds fileMu and has already detached transfer
// state for the peer.
func (s *Service) deletePeerHistoryAfterDetachLocked(peerID string) (int, error) {
	var parts []string
	for _, m := range s.store.Messages() {
		if m.PeerID == peerID && m.Kind == model.KindFile && m.Direction == model.DirectionIn {
			if p := s.partPath(m.ID); p != "" {
				parts = append(parts, p)
			}
		}
	}
	n, err := s.store.DeletePeerMessages(peerID)
	if err != nil {
		return 0, err
	}
	for _, p := range parts {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("cannot remove partial file after deleting chat history", "err", err)
		}
	}
	return n, nil
}
