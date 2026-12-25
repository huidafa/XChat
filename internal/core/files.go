package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/quic-go/quic-go"

	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

const fileCopyBufferSize = 256 << 10

// ---------- Public file API ----------

// SendFiles creates persistent outgoing file messages and starts preparing,
// hashing and offering them to the peer.
func (s *Service) SendFiles(peerID string, paths []string) ([]*model.ChatMessage, error) {
	if err := s.ensureContactForMessaging(peerID); err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, errors.New("未选择文件")
	}
	type prepared struct {
		path string
		name string
		size int64
		mod  int64
	}
	items := make([]prepared, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("无效的文件路径: %w", err)
		}
		st, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("无法读取 %s: %w", filepath.Base(abs), err)
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s 不是普通文件，暂不支持文件夹传输", filepath.Base(abs))
		}
		items = append(items, prepared{path: abs, name: sanitizeFileName(filepath.Base(abs)), size: st.Size(), mod: st.ModTime().UnixMilli()})
	}
	if len(items) == 0 {
		return nil, errors.New("未选择文件")
	}
	now := time.Now().UnixMilli()
	out := make([]*model.ChatMessage, 0, len(items))
	for _, it := range items {
		msg := &model.ChatMessage{
			ID:        newID(),
			PeerID:    peerID,
			SenderID:  s.id.NodeID,
			Direction: model.DirectionOut,
			Kind:      model.KindFile,
			Timestamp: now,
			File: &model.FileInfo{
				Name:       it.name,
				Size:       it.size,
				SourcePath: it.path,
				ModTime:    it.mod,
				Status:     model.FilePreparing,
			},
		}
		now++
		if err := s.store.PutMessage(msg, true); err != nil {
			return out, err
		}
		out = append(out, msg.Clone())
	}
	s.emit(Event{Type: EventMessages, PeerID: peerID})
	for _, m := range out {
		id := m.ID
		s.goTracked(func() { s.prepareOutgoingFile(id) })
	}
	if s.getConn(peerID) == nil {
		s.triggerDialContact(peerID)
	}
	return out, nil
}

// AcceptFile accepts a pending incoming file offer (manual accept mode).
func (s *Service) AcceptFile(msgID string) error {
	s.fileMu.Lock()
	m, ok := s.store.Message(msgID)
	if !ok || m.Kind != model.KindFile || m.Direction != model.DirectionIn || m.File == nil {
		s.fileMu.Unlock()
		return errors.New("文件不存在")
	}
	switch m.File.Status {
	case model.FilePendingAccept, model.FileFailed:
		m.File.Status = model.FileAccepted
		m.File.Error = ""
		if err := s.store.PutMessage(m, true); err != nil {
			s.fileMu.Unlock()
			return err
		}
		s.fileMu.Unlock()
		s.emit(Event{Type: EventMessages, PeerID: m.PeerID, MessageID: msgID})
		if pc := s.getConn(m.PeerID); pc != nil {
			s.sendFileAccept(pc, m)
		}
		return nil
	case model.FileAccepted, model.FileWaitingData, model.FileReceiving:
		s.fileMu.Unlock()
		if pc := s.getConn(m.PeerID); pc != nil {
			s.sendFileAccept(pc, m)
		}
		return nil
	case model.FileDone:
		s.fileMu.Unlock()
		return nil
	default:
		s.fileMu.Unlock()
		return errors.New("当前状态不能接收文件")
	}
}

// RetryFile retries a failed or interrupted outgoing file transfer.
func (s *Service) RetryFile(msgID string) error {
	s.fileMu.Lock()
	m, ok := s.store.Message(msgID)
	if !ok || m.Kind != model.KindFile || m.Direction != model.DirectionOut || m.File == nil {
		s.fileMu.Unlock()
		return errors.New("文件不存在")
	}
	if m.File.Status == model.FileDone {
		s.fileMu.Unlock()
		return nil
	}
	if _, err := os.Stat(m.File.SourcePath); err != nil {
		s.fileMu.Unlock()
		return errors.New("源文件已不存在")
	}
	m.File.Status = model.FileWaiting
	m.File.Error = ""
	m.File.Bytes = 0
	sha := m.File.SHA256
	if err := s.store.PutMessage(m, true); err != nil {
		s.fileMu.Unlock()
		return err
	}
	s.fileMu.Unlock()
	s.mu.Lock()
	delete(s.outStates, msgID)
	s.mu.Unlock()
	s.emit(Event{Type: EventMessages, PeerID: m.PeerID, MessageID: msgID})
	if s.getConn(m.PeerID) == nil {
		s.triggerDialContact(m.PeerID)
	}
	if sha == "" {
		s.goTracked(func() { s.prepareOutgoingFile(msgID) })
	} else {
		s.goTracked(func() { s.maybeOfferFile(msgID) })
	}
	return nil
}

// OpenFileLocation reveals a completed file in Explorer.
func OpenFileLocation(path string) error {
	path = filepath.Clean(path)
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return revealInExplorer(path)
}

// OpenFile opens a completed file with its default Windows application.
func OpenFile(path string) error {
	path = filepath.Clean(path)
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return openFileWithDefaultApp(path)
}

// OpenURL opens an http/https link in the default browser. Other schemes are
// refused so a crafted message can only ever open a web page.
func OpenURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("链接为空")
	}
	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return errors.New("只能打开 http/https 链接")
	}
	return openURLInBrowser(rawURL)
}

// OpenDirectory opens an existing folder in Windows Explorer.
func OpenDirectory(path string) error {
	path = filepath.Clean(path)
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("不是文件夹")
	}
	return openDirectoryInExplorer(path)
}

// ---------- Helpers ----------

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (s *Service) partDir() string {
	cfg := s.store.Config()
	return filepath.Join(cfg.DownloadDir, ".qingchat", "parts")
}

func (s *Service) partPath(msgID string) string {
	return filepath.Join(s.partDir(), msgID+".part")
}

func uniqueFinalPath(dir, name string) string {
	name = sanitizeFileName(name)
	candidate := filepath.Join(dir, name)
	if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, time.Now().UnixNano(), ext))
}

// updateFileFields performs a serialized read-modify-write of a message's
// FileInfo. It reports whether any field changed.
func (s *Service) updateFileFields(msgID string, persist bool, fn func(f *model.FileInfo, m *model.ChatMessage)) bool {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	m, ok := s.store.Message(msgID)
	if !ok || m.File == nil {
		return false
	}
	before := *m.File
	fn(m.File, m)
	if before == *m.File {
		return false
	}
	if err := s.store.PutMessage(m, persist); err != nil {
		s.log.Error("save message update failed", "id", msgID, "err", err)
		return false
	}
	return true
}

func (s *Service) updateFileProgress(msgID string, bytesDone int64) {
	s.updateFileFields(msgID, false, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status == model.FileTransferring || f.Status == model.FileReceiving {
			if bytesDone >= 0 && bytesDone <= f.Size {
				f.Bytes = bytesDone
			}
		}
	})
}

func (s *Service) setFileStatus(msgID, status, errText string, persist bool) {
	if s.updateFileFields(msgID, persist, func(f *model.FileInfo, _ *model.ChatMessage) {
		f.Status = status
		f.Error = errText
	}) {
		s.emit(Event{Type: EventMessages, MessageID: msgID})
	}
}

func hashFile(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, fileCopyBufferSize)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
		n, err := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileDoneEnvelope(id string, ok bool, errText string) protocol.Envelope {
	return protocol.Envelope{Type: protocol.TypeFileDone, TransferID: id, OK: ok, Error: errText}
}

func fileOfferEnvelope(st *outTransfer) protocol.Envelope {
	return protocol.Envelope{
		Type:        protocol.TypeFileOffer,
		TransferID:  st.msgID,
		FileName:    st.name,
		FileSize:    st.size,
		FileModTime: st.modTime,
		SHA256:      st.sha256,
	}
}

// ---------- Outgoing transfer ----------

func (s *Service) prepareOutgoingFile(msgID string) {
	m, ok := s.store.Message(msgID)
	if !ok || m.Kind != model.KindFile || m.Direction != model.DirectionOut || m.File == nil {
		return
	}
	if m.File.SHA256 != "" {
		s.maybeOfferFile(msgID)
		return
	}
	path := m.File.SourcePath
	sha, err := hashFile(s.ctx, path)
	if err != nil {
		if s.ctx.Err() != nil {
			return // shutting down; recovered on next start
		}
		changed := s.updateFileFields(msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			f.Status = model.FileFailed
			f.Error = "读取文件失败: " + err.Error()
		})
		if changed {
			s.emit(Event{Type: EventMessages, MessageID: msgID, PeerID: m.PeerID})
		}
		return
	}
	changed := s.updateFileFields(msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status != model.FilePreparing && f.Status != model.FileWaiting {
			return
		}
		f.SHA256 = sha
		f.Status = model.FileWaiting
		f.Error = ""
		f.Bytes = 0
	})
	if changed {
		s.emit(Event{Type: EventMessages, MessageID: msgID, PeerID: m.PeerID})
	}
	s.maybeOfferFile(msgID)
}

func (s *Service) maybeOfferFile(msgID string) {
	m, ok := s.store.Message(msgID)
	if !ok || m.Kind != model.KindFile || m.Direction != model.DirectionOut || m.File == nil {
		return
	}
	if m.File.SHA256 == "" {
		return
	}
	switch m.File.Status {
	case model.FileWaiting:
	default:
		return
	}
	pc := s.getConn(m.PeerID)
	if pc == nil {
		return
	}
	if _, err := os.Stat(m.File.SourcePath); err != nil {
		if s.updateFileFields(msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			f.Status = model.FileFailed
			f.Error = "源文件已不存在"
		}) {
			s.emit(Event{Type: EventMessages, MessageID: msgID, PeerID: m.PeerID})
		}
		return
	}
	st := &outTransfer{
		msgID:   msgID,
		peerID:  m.PeerID,
		path:    m.File.SourcePath,
		name:    m.File.Name,
		sha256:  strings.ToLower(m.File.SHA256),
		size:    m.File.Size,
		modTime: m.File.ModTime,
		phase:   "offering",
		offerAt: time.Now(),
	}
	s.mu.Lock()
	if s.outStates == nil {
		s.outStates = make(map[string]*outTransfer)
	}
	if _, exists := s.outStates[msgID]; exists {
		s.mu.Unlock()
		return
	}
	s.outStates[msgID] = st
	s.mu.Unlock()

	if s.updateFileFields(msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		f.Status = model.FileOffering
		f.Error = ""
		f.Bytes = 0
	}) {
		s.emit(Event{Type: EventMessages, MessageID: msgID, PeerID: m.PeerID})
	}
	if !pc.send(fileOfferEnvelope(st)) {
		s.mu.Lock()
		if s.outStates[msgID] == st {
			delete(s.outStates, msgID)
		}
		s.mu.Unlock()
		s.updateFileFields(msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			if f.Status == model.FileOffering {
				f.Status = model.FileWaiting
			}
		})
	}
}

func (s *Service) handleFileAccept(pc *peerConn, env *protocol.Envelope) {
	id := env.TransferID
	if !validWireID(id) {
		return
	}
	s.mu.Lock()
	st := s.outStates[id]
	if st == nil || st.peerID != pc.nodeID || st.phase == "sending" {
		s.mu.Unlock()
		return
	}
	if env.Offset < 0 || env.Offset > st.size {
		s.mu.Unlock()
		return
	}
	st.phase = "sending"
	st.acceptedOnce = true
	offset := env.Offset
	s.mu.Unlock()

	s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		f.Status = model.FileTransferring
		f.Bytes = offset
		f.Error = ""
	})
	s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
	s.goTracked(func() { s.streamOutgoing(st, pc, offset) })
}

func (s *Service) streamOutgoing(st *outTransfer, pc *peerConn, offset int64) {
	if offset == st.size {
		s.mu.Lock()
		if s.outStates[st.msgID] == st {
			st.phase = "waiting_done"
			st.doneAt = time.Now()
		}
		s.mu.Unlock()
		return
	}
	f, err := os.Open(st.path)
	if err != nil {
		s.failOutgoing(st, "无法读取本地文件: "+err.Error(), true)
		return
	}
	defer f.Close()

	openCtx, cancel := context.WithTimeout(pc.conn.Context(), 15*time.Second)
	stream, err := pc.conn.OpenUniStreamSync(openCtx)
	cancel()
	if err != nil {
		s.resetOutgoingTransient(st, offset)
		return
	}
	_ = stream.SetWriteDeadline(time.Now().Add(10 * time.Second))
	hdr := protocol.Envelope{Type: protocol.TypeFileData, TransferID: st.msgID, Offset: offset}
	if err := protocol.WriteFrame(stream, &hdr); err != nil {
		stream.CancelWrite(1)
		s.resetOutgoingTransient(st, offset)
		return
	}
	_ = stream.SetWriteDeadline(time.Time{})

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		stream.CancelWrite(2)
		s.failOutgoing(st, "无法定位本地文件: "+err.Error(), true)
		return
	}
	buf := make([]byte, fileCopyBufferSize)
	remaining := st.size - offset
	sent := offset
	lastNotify := time.Now()
	for remaining > 0 {
		nr := len(buf)
		if int64(nr) > remaining {
			nr = int(remaining)
		}
		n, rerr := f.Read(buf[:nr])
		if n > 0 {
			if _, werr := stream.Write(buf[:n]); werr != nil {
				stream.CancelWrite(3)
				s.resetOutgoingTransient(st, sent)
				return
			}
			sent += int64(n)
			remaining -= int64(n)
			if time.Since(lastNotify) >= 120*time.Millisecond {
				s.updateFileProgress(st.msgID, sent)
				s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: st.peerID})
				lastNotify = time.Now()
			}
			if s.testChunkDelay > 0 {
				time.Sleep(s.testChunkDelay)
			}
		}
		if rerr != nil {
			if rerr == io.EOF && remaining == 0 {
				break
			}
			if rerr == io.EOF {
				rerr = errors.New("源文件在传输过程中被截断")
			}
			stream.CancelWrite(4)
			s.failOutgoing(st, "读取源文件失败: "+rerr.Error(), true)
			return
		}
	}
	if err := stream.Close(); err != nil {
		s.resetOutgoingTransient(st, sent)
		return
	}
	s.mu.Lock()
	if s.outStates[st.msgID] != st {
		s.mu.Unlock()
		return
	}
	st.phase = "waiting_done"
	st.doneAt = time.Now()
	s.mu.Unlock()
	s.updateFileFields(st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status == model.FileTransferring || f.Status == model.FileOffering {
			f.Status = model.FileVerifying
			f.Bytes = st.size
			f.Error = ""
		}
	})
	s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: st.peerID})
}

// resetOutgoingTransient returns a transfer to the waiting state after a
// network-level interruption. The receiver keeps its .part file and will be
// offered the file again.
func (s *Service) resetOutgoingTransient(st *outTransfer, sent int64) {
	s.mu.Lock()
	if s.outStates[st.msgID] != st {
		s.mu.Unlock()
		return
	}
	delete(s.outStates, st.msgID)
	s.mu.Unlock()
	changed := s.updateFileFields(st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status == model.FileDone || f.Status == model.FileFailed || f.Status == model.FileCancelled {
			return
		}
		f.Status = model.FileWaiting
		f.Error = ""
		f.Bytes = 0
	})
	if changed {
		s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: st.peerID})
	}
	// If the connection is still alive, retry after a short delay; if it went
	// away, resumePendingForPeer on reconnect will trigger the offer.
	s.goTracked(func() {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
		}
		s.maybeOfferFile(st.msgID)
	})
}

// failOutgoing permanently fails a sender-side transfer and notifies the peer.
func (s *Service) failOutgoing(st *outTransfer, errText string, notifyPeer bool) {
	s.mu.Lock()
	if s.outStates[st.msgID] != st {
		s.mu.Unlock()
		return
	}
	delete(s.outStates, st.msgID)
	pc := s.conns[st.peerID]
	s.mu.Unlock()
	changed := s.updateFileFields(st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status == model.FileDone {
			return
		}
		f.Status = model.FileFailed
		f.Error = errText
	})
	if changed {
		s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: st.peerID})
	}
	if notifyPeer && pc != nil && pc.verified.Load() {
		pc.send(protocol.Envelope{Type: protocol.TypeFileCancel, TransferID: st.msgID, Error: errText})
	}
}

func (s *Service) handleFileDone(pc *peerConn, env *protocol.Envelope) {
	id := env.TransferID
	if !validWireID(id) {
		return
	}
	s.mu.Lock()
	st := s.outStates[id]
	if st != nil && st.peerID == pc.nodeID {
		delete(s.outStates, id)
	}
	s.mu.Unlock()
	if st == nil {
		return
	}
	if env.OK {
		changed := s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			f.Status = model.FileDone
			f.Bytes = f.Size
			f.Error = ""
		})
		if changed {
			s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
		}
	} else {
		errText := strings.TrimSpace(env.Error)
		if errText == "" {
			errText = "对方接收文件失败"
		}
		if len(errText) > 300 {
			errText = errText[:300]
		}
		changed := s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			f.Status = model.FileFailed
			f.Error = errText
		})
		if changed {
			s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
		}
	}
}

func (s *Service) handleFileReject(pc *peerConn, env *protocol.Envelope) {
	id := env.TransferID
	s.mu.Lock()
	st := s.outStates[id]
	if st != nil && st.peerID == pc.nodeID {
		delete(s.outStates, id)
	}
	s.mu.Unlock()
	if st == nil {
		return
	}
	errText := strings.TrimSpace(env.Error)
	if errText == "" {
		errText = "对方拒绝接收文件"
	}
	if s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		f.Status = model.FileFailed
		f.Error = errText
	}) {
		s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
	}
}

func (s *Service) handleFileCancel(pc *peerConn, env *protocol.Envelope) {
	id := env.TransferID
	if !validWireID(id) {
		return
	}
	errText := strings.TrimSpace(env.Error)
	if errText == "" {
		errText = "传输已取消"
	}
	if len(errText) > 300 {
		errText = errText[:300]
	}
	// Outgoing side: receiver canceled? (protocol allows it)
	s.mu.Lock()
	st := s.outStates[id]
	if st != nil && st.peerID == pc.nodeID {
		delete(s.outStates, id)
	}
	ist := s.inStates[id]
	if ist != nil && ist.peerID == pc.nodeID {
		delete(s.inStates, id)
	}
	s.mu.Unlock()
	if st != nil {
		if s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			f.Status = model.FileFailed
			f.Error = errText
		}) {
			s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
		}
	}
	if ist != nil {
		if s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			if f.Status != model.FileDone {
				f.Status = model.FileFailed
				f.Error = "发送方中止传输: " + errText
			}
		}) {
			s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
		}
	}
}

// ---------- Incoming transfer ----------

func (s *Service) handleFileOffer(pc *peerConn, env *protocol.Envelope) {
	id := env.TransferID
	if !validWireID(id) || env.FileSize < 0 || env.FileName == "" || len(env.FileName) > 1024 {
		return
	}
	if !isSHA256Hex(env.SHA256) {
		return
	}
	sha := strings.ToLower(env.SHA256)
	name := sanitizeFileName(env.FileName)
	cfg := s.store.Config()
	now := time.Now().UnixMilli()

	s.fileMu.Lock()
	existing, exists := s.store.Message(id)
	var msg *model.ChatMessage
	shouldAccept := false
	notify := false
	if exists {
		if existing.Kind != model.KindFile || existing.Direction != model.DirectionIn || existing.PeerID != pc.nodeID || existing.File == nil {
			s.fileMu.Unlock()
			return
		}
		if existing.File.Size != env.FileSize || !strings.EqualFold(existing.File.SHA256, sha) {
			// Transfer IDs are immutable; reject metadata mismatch silently.
			s.fileMu.Unlock()
			return
		}
		msg = existing
		switch existing.File.Status {
		case model.FileDone:
			s.fileMu.Unlock()
			pc.send(fileDoneEnvelope(id, true, ""))
			return
		case model.FilePendingAccept:
			s.fileMu.Unlock()
			return
		case model.FileAccepted, model.FileWaitingData, model.FileReceiving:
			shouldAccept = true
		case model.FileFailed, model.FileCancelled:
			existing.File.Status = model.FilePendingAccept
			existing.File.Error = ""
			existing.File.Bytes = 0
			existing.File.SavedPath = ""
			if cfg.AutoAcceptFiles {
				existing.File.Status = model.FileAccepted
				shouldAccept = true
			}
			if err := s.store.PutMessage(existing, true); err != nil {
				s.fileMu.Unlock()
				return
			}
			notify = true
		default:
			shouldAccept = cfg.AutoAcceptFiles
		}
	} else {
		f := &model.FileInfo{Name: name, Size: env.FileSize, SHA256: sha, ModTime: env.FileModTime, Status: model.FilePendingAccept}
		if cfg.AutoAcceptFiles {
			f.Status = model.FileAccepted
			shouldAccept = true
		}
		msg = &model.ChatMessage{
			ID:        id,
			PeerID:    pc.nodeID,
			SenderID:  pc.nodeID,
			Direction: model.DirectionIn,
			Kind:      model.KindFile,
			Timestamp: now,
			Read:      false,
			File:      f,
		}
		if err := s.store.PutMessage(msg, true); err != nil {
			s.fileMu.Unlock()
			s.log.Error("persist incoming file offer", "err", err)
			return
		}
		notify = true
		msg = msg.Clone()
	}
	s.fileMu.Unlock()
	if notify {
		// Receiving a file offer promotes an ephemeral online neighbor to a
		// persisted contact, just like receiving a text message.
		if _, ok := s.store.Contact(pc.nodeID); !ok {
			if _, err := s.persistContactFromConn(pc); err != nil {
				s.log.Warn("persist contact on file offer failed", "err", err)
			}
			s.emit(Event{Type: EventPeers, PeerID: pc.nodeID})
		}
		s.emit(Event{Type: EventMessages, PeerID: pc.nodeID, MessageID: id})
	}
	if shouldAccept {
		s.sendFileAccept(pc, msg)
	}
}

// sendFileAccept computes the resume offset from the existing .part file and
// tells the sender to start streaming from there.
func (s *Service) sendFileAccept(pc *peerConn, msg *model.ChatMessage) {
	if msg == nil || msg.File == nil || msg.Direction != model.DirectionIn {
		return
	}
	id := msg.ID
	part := s.partPath(id)
	if err := os.MkdirAll(s.partDir(), 0o700); err != nil {
		s.failIncoming(id, pc.nodeID, "无法创建接收目录: "+err.Error())
		return
	}
	var offset int64
	if st, err := os.Stat(part); err == nil {
		if st.Mode().IsRegular() {
			offset = st.Size()
		} else {
			_ = os.Remove(part)
			offset = 0
		}
	}
	if offset < 0 || offset > msg.File.Size {
		_ = os.Remove(part)
		offset = 0
	}

	s.mu.Lock()
	cur := s.inStates[id]
	if cur != nil && cur.active {
		s.mu.Unlock()
		return
	}
	if offset == msg.File.Size && msg.File.Size >= 0 {
		if cur == nil {
			cur = &inTransfer{msgID: id, peerID: pc.nodeID, partPath: part, size: msg.File.Size, sha256: strings.ToLower(msg.File.SHA256)}
			s.inStates[id] = cur
		}
		cur.offset = offset
		cur.active = true
		s.mu.Unlock()
		// Verify and finalize an already-complete partial asynchronously.
		s.goTracked(func() { s.acceptCompletePart(pc, cur) })
		return
	}
	if cur == nil {
		cur = &inTransfer{msgID: id, peerID: pc.nodeID, partPath: part, size: msg.File.Size, sha256: strings.ToLower(msg.File.SHA256)}
		s.inStates[id] = cur
	}
	cur.offset = offset
	cur.active = false
	s.mu.Unlock()

	if s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status != model.FileReceiving {
			f.Status = model.FileWaitingData
		}
		f.Error = ""
		f.Bytes = offset
	}) {
		s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
	}
	if !pc.send(protocol.Envelope{Type: protocol.TypeFileAccept, TransferID: id, Offset: offset}) {
		s.mu.Lock()
		if s.inStates[id] == cur {
			cur.active = false
		}
		s.mu.Unlock()
	}
}

// acceptCompletePart handles the case where the .part file is already the
// full size (for example all bytes arrived just before a lost confirmation).
func (s *Service) acceptCompletePart(pc *peerConn, st *inTransfer) {
	msg, ok := s.store.Message(st.msgID)
	if !ok || msg.File == nil {
		s.dropInState(st)
		return
	}
	if st.size == 0 {
		s.finishIncoming(pc, st)
		return
	}
	actual, err := hashFile(s.ctx, st.partPath)
	if err == nil && strings.EqualFold(actual, st.sha256) {
		s.finishIncoming(pc, st)
		return
	}
	// Existing complete partial is corrupt or unreadable: discard and restart.
	_ = os.Remove(st.partPath)
	s.dropInState(st)
	s.sendFileAccept(pc, msg)
}

func (s *Service) dropInState(st *inTransfer) {
	s.mu.Lock()
	if s.inStates[st.msgID] == st {
		delete(s.inStates, st.msgID)
	}
	s.mu.Unlock()
}

func (s *Service) handleFileStream(pc *peerConn, stream *quic.ReceiveStream) {
	if !pc.verified.Load() {
		stream.CancelRead(1)
		return
	}
	_ = stream.SetReadDeadline(time.Now().Add(12 * time.Second))
	var hdr protocol.Envelope
	if err := protocol.ReadFrameWithLimit(stream, &hdr, 16<<10); err != nil {
		stream.CancelRead(1)
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	if hdr.Type != protocol.TypeFileData || !validWireID(hdr.TransferID) || hdr.Offset < 0 {
		stream.CancelRead(1)
		return
	}
	id := hdr.TransferID
	msg, ok := s.store.Message(id)
	if !ok || msg.Kind != model.KindFile || msg.Direction != model.DirectionIn || msg.PeerID != pc.nodeID || msg.File == nil {
		stream.CancelRead(1)
		return
	}
	s.mu.Lock()
	st := s.inStates[id]
	if st == nil || st.peerID != pc.nodeID || st.active || hdr.Offset != st.offset {
		s.mu.Unlock()
		stream.CancelRead(1)
		return
	}
	st.active = true
	size, offset, expectedSHA := st.size, st.offset, st.sha256
	s.mu.Unlock()

	if offset >= size {
		// Nothing left to read; verify/finalize asynchronously.
		s.goTracked(func() { s.acceptCompletePart(pc, st) })
		return
	}
	part := st.partPath
	if err := os.MkdirAll(filepath.Dir(part), 0o700); err != nil {
		s.failInState(st, pc, "无法创建接收目录: "+err.Error())
		stream.CancelRead(1)
		return
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		s.failInState(st, pc, "无法写入接收文件: "+err.Error())
		stream.CancelRead(1)
		return
	}
	if err := f.Truncate(offset); err != nil {
		f.Close()
		s.failInState(st, pc, "无法准备接收文件: "+err.Error())
		stream.CancelRead(1)
		return
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		s.failInState(st, pc, "无法定位接收文件: "+err.Error())
		stream.CancelRead(1)
		return
	}
	if s.updateFileFields(id, true, func(fi *model.FileInfo, _ *model.ChatMessage) {
		fi.Status = model.FileReceiving
		fi.Bytes = offset
		fi.Error = ""
	}) {
		s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
	}

	buf := make([]byte, fileCopyBufferSize)
	remaining := size - offset
	received := offset
	var writeErr error
	lastNotify := time.Now()
	for remaining > 0 {
		nr := len(buf)
		if int64(nr) > remaining {
			nr = int(remaining)
		}
		n, rerr := stream.Read(buf[:nr])
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				writeErr = werr
				break
			}
			remaining -= int64(n)
			received += int64(n)
			if time.Since(lastNotify) >= 120*time.Millisecond {
				s.updateFileProgress(id, received)
				s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
				lastNotify = time.Now()
			}
		}
		if rerr != nil {
			if rerr == io.EOF && remaining == 0 {
				break
			}
			if rerr == io.EOF {
				rerr = io.ErrUnexpectedEOF
			}
			if writeErr == nil {
				// Network interruption: keep the .part file for resume.
				_ = f.Sync()
				_ = f.Close()
				s.interruptIncoming(st, received)
				stream.CancelRead(2)
			}
			writeErr = nil
			_ = expectedSHA
			return
		}
	}
	if writeErr != nil {
		_ = f.Close()
		s.failInState(st, pc, "写入接收文件失败: "+writeErr.Error())
		stream.CancelRead(3)
		return
	}
	if remaining > 0 {
		_ = f.Sync()
		_ = f.Close()
		s.interruptIncoming(st, received)
		stream.CancelRead(2)
		return
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		s.failInState(st, pc, "同步接收文件失败: "+err.Error())
		stream.CancelRead(4)
		return
	}
	if err := f.Close(); err != nil {
		s.failInState(st, pc, "关闭接收文件失败: "+err.Error())
		stream.CancelRead(4)
		return
	}
	s.updateFileProgress(id, size)
	s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})

	actual, err := hashFile(s.ctx, part)
	if err != nil {
		s.failInState(st, pc, "校验接收文件失败: "+err.Error())
		return
	}
	if !strings.EqualFold(actual, expectedSHA) {
		_ = os.Remove(part)
		s.fileMu.Lock()
		s.mu.Lock()
		if s.inStates[id] == st {
			delete(s.inStates, id)
		}
		s.mu.Unlock()
		if cur, ok := s.store.Message(id); ok && cur.File != nil && cur.File.Status != model.FileDone {
			cur.File.Status = model.FileFailed
			cur.File.Error = "文件校验失败（SHA-256 不一致）"
			_ = s.store.PutMessage(cur, true)
			s.fileMu.Unlock()
			s.emit(Event{Type: EventMessages, MessageID: id, PeerID: pc.nodeID})
		} else {
			s.fileMu.Unlock()
		}
		pc.send(fileDoneEnvelope(id, false, "文件校验失败"))
		return
	}
	s.finishIncoming(pc, st)
}

func (s *Service) interruptIncoming(st *inTransfer, received int64) {
	s.mu.Lock()
	if s.inStates[st.msgID] != st {
		s.mu.Unlock()
		return
	}
	st.active = false
	s.mu.Unlock()
	if s.updateFileFields(st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status == model.FileDone || f.Status == model.FileFailed {
			return
		}
		f.Status = model.FileWaitingData
		f.Bytes = received
		f.Error = "连接中断，等待续传"
	}) {
		s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: st.peerID})
	}
}

// finishIncoming finalizes a fully received and hash-verified file.
func (s *Service) finishIncoming(pc *peerConn, st *inTransfer) {
	s.mu.Lock()
	if s.inStates[st.msgID] != st {
		s.mu.Unlock()
		return
	}
	delete(s.inStates, st.msgID)
	s.mu.Unlock()

	msg, ok := s.store.Message(st.msgID)
	if !ok || msg.File == nil {
		return
	}
	cfg := s.store.Config()
	if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
		s.failIncoming(st.msgID, pc.nodeID, "无法创建保存目录: "+err.Error())
		return
	}
	final := uniqueFinalPath(cfg.DownloadDir, msg.File.Name)
	if err := os.Rename(st.partPath, final); err != nil {
		// Cross-volume or transient lock: try copy+remove fallback.
		if cerr := copyFileThenRemove(st.partPath, final); cerr != nil {
			s.failIncoming(st.msgID, pc.nodeID, "保存文件失败: "+err.Error())
			return
		}
	}
	if s.updateFileFields(st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		f.Status = model.FileDone
		f.Bytes = f.Size
		f.SavedPath = final
		f.Error = ""
	}) {
		s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: pc.nodeID})
	}
	pc.send(fileDoneEnvelope(st.msgID, true, ""))
}

func copyFileThenRemove(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.CopyBuffer(out, in, make([]byte, fileCopyBufferSize)); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = in.Close()
	_ = os.Remove(src)
	return nil
}

// failInState permanently fails an incoming transfer and notifies the sender.
func (s *Service) failInState(st *inTransfer, pc *peerConn, errText string) {
	s.dropInState(st)
	if s.updateFileFields(st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status == model.FileDone {
			return
		}
		f.Status = model.FileFailed
		f.Error = errText
	}) {
		s.emit(Event{Type: EventMessages, MessageID: st.msgID, PeerID: st.peerID})
	}
	if pc != nil {
		pc.send(fileDoneEnvelope(st.msgID, false, errText))
	}
}

func (s *Service) failIncoming(msgID, peerID, errText string) {
	if s.updateFileFields(msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
		if f.Status != model.FileDone {
			f.Status = model.FileFailed
			f.Error = errText
		}
	}) {
		s.emit(Event{Type: EventMessages, MessageID: msgID, PeerID: peerID})
	}
}

// ---------- Disconnect and retry housekeeping ----------

func (s *Service) handlePeerDisconnected(nodeID string) {
	s.dropPendingRecalls(nodeID)
	var outIDs []string
	s.mu.Lock()
	for id, st := range s.outStates {
		if st.peerID == nodeID {
			delete(s.outStates, id)
			outIDs = append(outIDs, id)
		}
	}
	s.mu.Unlock()
	for _, id := range outIDs {
		if s.updateFileFields(id, true, func(f *model.FileInfo, _ *model.ChatMessage) {
			if f.Status == model.FileDone || f.Status == model.FileFailed || f.Status == model.FileCancelled {
				return
			}
			f.Status = model.FileWaiting
			f.Error = ""
			f.Bytes = 0
		}) {
			s.emit(Event{Type: EventMessages, MessageID: id, PeerID: nodeID})
		}
	}
}

// retryTransfers resends offers that were not answered and probes transfers
// waiting for a final confirmation. It is called once per second by the
// maintenance loop.
func (s *Service) retryTransfers() {
	type action struct {
		st          *outTransfer
		pc          *peerConn
		reset       bool
		offer       bool
		newOffering bool
	}
	now := time.Now()
	s.mu.Lock()
	var actions []action
	for id, st := range s.outStates {
		pc := s.conns[st.peerID]
		if pc == nil || !pc.verified.Load() {
			delete(s.outStates, id)
			actions = append(actions, action{st: st, reset: true})
			continue
		}
		switch st.phase {
		case "offering":
			if now.Sub(st.offerAt) >= 5*time.Second {
				st.offerAt = now
				actions = append(actions, action{st: st, pc: pc, offer: true})
			}
		case "waiting_done":
			if now.Sub(st.doneAt) >= 8*time.Second {
				st.phase = "offering"
				st.offerAt = now
				actions = append(actions, action{st: st, pc: pc, offer: true, newOffering: true})
			}
		}
	}
	s.mu.Unlock()
	for _, a := range actions {
		if a.reset {
			if s.updateFileFields(a.st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
				if f.Status == model.FileDone || f.Status == model.FileFailed || f.Status == model.FileCancelled {
					return
				}
				f.Status = model.FileWaiting
				f.Error = ""
				f.Bytes = 0
			}) {
				s.emit(Event{Type: EventMessages, MessageID: a.st.msgID, PeerID: a.st.peerID})
			}
			continue
		}
		if a.newOffering {
			s.updateFileFields(a.st.msgID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
				if f.Status == model.FileVerifying || f.Status == model.FileTransferring {
					f.Status = model.FileOffering
					f.Error = ""
				}
			})
			s.emit(Event{Type: EventMessages, MessageID: a.st.msgID, PeerID: a.st.peerID})
		}
		if a.offer && !a.pc.send(fileOfferEnvelope(a.st)) {
			// The connection is going away; readLoop cleanup or the next tick
			// will reset the state. Avoid mutating maps here.
		}
	}
}
