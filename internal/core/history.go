package core

import (
	"errors"
	"os"
)

// ErrTransferInProgress is returned when the user tries to wipe chat history
// while bytes are actively being sent or received. Clearing then would leave
// transfer goroutines and partial files pointing at messages that no longer
// exist; asking the user to wait until the transfer completes is both safer
// and easier to reason about.
var ErrTransferInProgress = errors.New("有文件正在传输，请等待传输完成后再清空聊天记录")

// ClearHistory wipes all local chat messages and the bookkeeping for pending
// file transfers. Contacts, identity, configuration and already-saved files
// are kept. Transfers that are only waiting/offering/paused are cancelled
// locally (the peer keeps its own copy of the conversation); an actively
// streaming transfer blocks the operation with ErrTransferInProgress.
func (s *Service) ClearHistory() error {
	// fileMu serialises against every read-modify-write of file messages and
	// against incoming/outgoing transfer state transitions that touch the
	// store. Lock order matches handleFileStream (fileMu -> mu).
	s.fileMu.Lock()
	defer s.fileMu.Unlock()

	s.mu.Lock()
	for _, st := range s.outStates {
		if st.phase == "sending" {
			s.mu.Unlock()
			return ErrTransferInProgress
		}
	}
	for _, st := range s.inStates {
		if st.active {
			s.mu.Unlock()
			return ErrTransferInProgress
		}
	}
	// None of the remaining states represent bytes in flight. Drop them all so
	// no offer/accept retries can reference messages that are about to vanish.
	s.outStates = make(map[string]*outTransfer)
	s.inStates = make(map[string]*inTransfer)
	s.mu.Unlock()

	if err := s.store.ClearHistory(); err != nil {
		return err
	}
	// Remove orphaned .part files (no active transfer exists at this point).
	// Downloaded files, outgoing source files and contacts are not touched.
	if err := os.RemoveAll(s.partDir()); err != nil {
		s.log.Warn("cannot clean partial download directory after clearing history", "err", err)
	}
	s.emit(Event{Type: EventMessages})
	s.emit(Event{Type: EventPeers})
	return nil
}
