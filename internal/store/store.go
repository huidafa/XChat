// Package store persists configuration, contacts and chat history under the
// local application data directory. History is an append-only snapshot log: a
// later line with the same message ID supersedes an earlier one.
package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"qingchat/internal/model"
)

const (
	configFile   = "config.json"
	contactsFile = "contacts.json"
	historyFile  = "history.jsonl"
	// MaxSeedEntries allows manual seeds plus auto-discovered intranet /24
	// ranges to be stored together without silently dropping later entries.
	MaxSeedEntries = 512
)

// Store is safe for concurrent use.
type Store struct {
	dir string
	log *slog.Logger

	mu       sync.Mutex
	cfg      model.Config
	contacts map[string]*model.Peer
	messages map[string]*model.ChatMessage
	order    []string
	histFile *os.File
}

// Open loads the store from dir and creates it if necessary.
func Open(dir string, log *slog.Logger) (*Store, error) {
	if log == nil {
		log = slog.Default()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	s := &Store{
		dir:      dir,
		log:      log,
		contacts: make(map[string]*model.Peer),
		messages: make(map[string]*model.ChatMessage),
	}
	if err := s.loadConfig(); err != nil {
		return nil, err
	}
	if err := s.loadContacts(); err != nil {
		return nil, err
	}
	if err := s.loadHistory(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, historyFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	s.histFile = f
	return s, nil
}

// Close flushes and closes the history file.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.histFile != nil {
		err := s.histFile.Close()
		s.histFile = nil
		return err
	}
	return nil
}

// Dir returns the data directory.
func (s *Store) Dir() string { return s.dir }

func defaultConfig() model.Config {
	name := ""
	if h, err := os.Hostname(); err == nil {
		name = strings.TrimSpace(h)
	}
	if name == "" {
		name = "XChat 用户"
	}
	downloads := ""
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		downloads = filepath.Join(home, "Downloads", "XChat")
	}
	return model.Config{
		Name:            name,
		AutoAcceptFiles: true,
		DownloadDir:     downloads,
		QUICPort:        model.DefaultQUICPort,
		DiscoveryPort:   model.DefaultDiscoveryPort,
		Theme:           model.ThemeDark,
	}
}

func normalizeConfig(c *model.Config, dataDir string) {
	def := defaultConfig()
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = def.Name
	}
	// Legacy configs (before NicknameSet existed) do not carry the flag. A
	// custom name that differs from the auto-generated computer name means the
	// user already set a nickname; the auto-generated placeholder means the
	// first-run nickname window should still be shown.
	if !c.NicknameSet && c.Name != def.Name {
		c.NicknameSet = true
	}
	if utf8.RuneCountInString(c.Name) > 40 {
		c.Name = string([]rune(c.Name)[:40])
	}
	if c.DownloadDir == "" {
		if def.DownloadDir != "" {
			c.DownloadDir = def.DownloadDir
		} else {
			c.DownloadDir = filepath.Join(dataDir, "downloads")
		}
	}
	if abs, err := filepath.Abs(c.DownloadDir); err == nil {
		c.DownloadDir = abs
	}
	if c.QUICPort < 1 || c.QUICPort > 65535 {
		c.QUICPort = model.DefaultQUICPort
	}
	if c.DiscoveryPort < 1 || c.DiscoveryPort > 65535 {
		c.DiscoveryPort = model.DefaultDiscoveryPort
	}
	c.Theme = model.NormalizeTheme(c.Theme)
	// Seeds: trim, drop empties, de-duplicate while preserving order.
	seen := map[string]bool{}
	seeds := make([]string, 0, len(c.Seeds))
	for _, raw := range c.Seeds {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t' }) {
			v := strings.TrimSpace(part)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			seeds = append(seeds, v)
		}
	}
	if len(seeds) > MaxSeedEntries {
		seeds = seeds[:MaxSeedEntries]
	}
	c.Seeds = seeds
}

func (s *Store) loadConfig() error {
	cfg := defaultConfig()
	path := filepath.Join(s.dir, configFile)
	b, err := os.ReadFile(path)
	if err == nil {
		b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
		if err := json.Unmarshal(b, &cfg); err != nil {
			// Keep a backup of the broken file rather than silently losing it.
			backup := path + ".bad-" + time.Now().Format("20060102-150405")
			_ = os.WriteFile(backup, b, 0o600)
			s.log.Warn("config file is invalid, using defaults", "err", err, "backup", backup)
			cfg = defaultConfig()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read config: %w", err)
	}
	normalizeConfig(&cfg, s.dir)
	s.cfg = cfg
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return s.saveConfigLocked()
	}
	return nil
}

// Config returns a copy of the current configuration.
func (s *Store) Config() model.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.Seeds = append([]string(nil), s.cfg.Seeds...)
	return c
}

// UpdateConfig mutates the config under the lock and persists it atomically.
func (s *Store) UpdateConfig(fn func(*model.Config) error) (model.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.cfg
	cp.Seeds = append([]string(nil), s.cfg.Seeds...)
	if err := fn(&cp); err != nil {
		return s.cfg, err
	}
	normalizeConfig(&cp, s.dir)
	s.cfg = cp
	if err := s.saveConfigLocked(); err != nil {
		return cp, err
	}
	out := cp
	out.Seeds = append([]string(nil), cp.Seeds...)
	return out, nil
}

func (s *Store) saveConfigLocked() error {
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, configFile), b, 0o600)
}

func (s *Store) loadContacts() error {
	path := filepath.Join(s.dir, contactsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read contacts: %w", err)
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	var list []model.Peer
	if err := json.Unmarshal(b, &list); err != nil {
		backup := path + ".bad-" + time.Now().Format("20060102-150405")
		_ = os.WriteFile(backup, b, 0o600)
		s.log.Warn("contacts file is invalid, starting empty", "err", err, "backup", backup)
		return nil
	}
	for i := range list {
		p := list[i]
		if p.ID == "" {
			continue
		}
		cp := p
		s.contacts[p.ID] = &cp
	}
	return nil
}

func (s *Store) saveContactsLocked() error {
	list := make([]model.Peer, 0, len(s.contacts))
	for _, p := range s.contacts {
		list = append(list, *p)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, contactsFile), b, 0o600)
}

// Contacts returns copies of all remembered contacts sorted by name.
func (s *Store) Contacts() []model.Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]model.Peer, 0, len(s.contacts))
	for _, p := range s.contacts {
		list = append(list, *p)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
	return list
}

// Contact returns a copy of one contact.
func (s *Store) Contact(id string) (model.Peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.contacts[id]
	if !ok {
		return model.Peer{}, false
	}
	return *p, true
}

// UpsertContact merges information about a peer. A conflicting public key for
// an existing node ID is rejected. It reports whether persisted fields changed.
func (s *Store) UpsertContact(in model.Peer) (bool, error) {
	if in.ID == "" {
		return false, errors.New("empty peer id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.contacts[in.ID]
	if !ok {
		cp := in
		s.contacts[in.ID] = &cp
		if err := s.saveContactsLocked(); err != nil {
			delete(s.contacts, in.ID)
			return false, err
		}
		return true, nil
	}
	if in.PublicKey != "" && existing.PublicKey != "" && in.PublicKey != existing.PublicKey {
		return false, errors.New("peer public key mismatch")
	}
	persist := false
	if existing.PublicKey == "" && in.PublicKey != "" {
		existing.PublicKey = in.PublicKey
		persist = true
	}
	if in.Name != "" && in.Name != existing.Name {
		existing.Name = in.Name
		persist = true
	}
	if in.Addr != "" && in.Addr != existing.Addr {
		existing.Addr = in.Addr
		persist = true
	}
	if in.LastSeen > existing.LastSeen {
		// Avoid rewriting contacts.json on every discovery beacon.
		if existing.LastSeen == 0 || in.LastSeen-existing.LastSeen > 60_000 {
			persist = true
		}
		existing.LastSeen = in.LastSeen
	}
	if persist {
		if err := s.saveContactsLocked(); err != nil {
			return false, err
		}
	}
	return persist, nil
}

// RemoveContact deletes a remembered contact by node ID and persists the
// change. History is deliberately left untouched: messages stay in
// history.jsonl but are no longer shown under a contact row. This is used when
// the same network endpoint is now authenticated as a different node identity
// (for example after a reinstall), so the old identity's offline ghost does not
// linger beside the current one.
func (s *Store) RemoveContact(id string) (bool, error) {
	if id == "" {
		return false, errors.New("empty peer id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.contacts[id]
	if !ok {
		return false, nil
	}
	delete(s.contacts, id)
	if err := s.saveContactsLocked(); err != nil {
		s.contacts[id] = old
		return false, err
	}
	return true, nil
}

func (s *Store) loadHistory() error {
	path := filepath.Join(s.dir, historyFile)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open history for reading: %w", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	line := 0
	bad := 0
	for sc.Scan() {
		line++
		raw := sc.Bytes()
		if line == 1 {
			raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		}
		if len(strings.TrimSpace(string(raw))) == 0 {
			continue
		}
		var m model.ChatMessage
		if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
			bad++
			continue
		}
		if _, exists := s.messages[m.ID]; !exists {
			s.order = append(s.order, m.ID)
		}
		s.messages[m.ID] = m.Clone()
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("scan history: %w", err)
	}
	if bad > 0 {
		s.log.Warn("ignored malformed history lines", "count", bad)
	}
	return nil
}

// Messages returns copies of all messages sorted by timestamp (stable).
func (s *Store) Messages() []*model.ChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*model.ChatMessage, 0, len(s.order))
	for _, id := range s.order {
		if m, ok := s.messages[id]; ok {
			list = append(list, m.Clone())
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Timestamp != list[j].Timestamp {
			return list[i].Timestamp < list[j].Timestamp
		}
		return list[i].ID < list[j].ID
	})
	return list
}

// HasPeerMessages reports whether any chat message exists for peerID. It is
// used to decide whether a contact is durable (chat history -> persisted) or
// an ephemeral online neighbor that lives only in memory.
func (s *Store) HasPeerMessages(peerID string) bool {
	if peerID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.messages {
		if m != nil && m.PeerID == peerID {
			return true
		}
	}
	return false
}

// Message returns a copy of a single message.
func (s *Store) Message(id string) (*model.ChatMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[id]
	if !ok {
		return nil, false
	}
	return m.Clone(), true
}

// PutMessage stores a message. If persist is true it is appended to the
// history log; otherwise only the in-memory snapshot is updated (used for
// high-frequency file progress updates).
func (s *Store) PutMessage(m *model.ChatMessage, persist bool) error {
	if m == nil || m.ID == "" {
		return errors.New("invalid message")
	}
	cp := m.Clone()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.messages[cp.ID]; !exists {
		s.order = append(s.order, cp.ID)
	}
	if persist {
		if s.histFile == nil {
			return errors.New("history file is closed")
		}
		b, err := json.Marshal(cp)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		if _, err := s.histFile.Write(b); err != nil {
			return fmt.Errorf("append history: %w", err)
		}
		if err := s.histFile.Sync(); err != nil {
			return fmt.Errorf("sync history: %w", err)
		}
	}
	s.messages[cp.ID] = cp
	return nil
}

// ClearHistory removes every chat message from memory and truncates
// history.jsonl. Contacts, identity and configuration are untouched. The
// truncation happens under the store lock before the in-memory maps are reset,
// so a failed disk operation leaves the visible history intact.
func (s *Store) ClearHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, historyFile)
	// Windows refuses to truncate a file handle opened with FILE_APPEND_DATA
	// (and renaming over an open handle is not allowed either), so close the
	// append handle, replace the log with a crash-safe empty file, then reopen
	// it for future appends. The in-memory maps are reset only after the new
	// file and handle are both in place.
	if s.histFile != nil {
		_ = s.histFile.Close()
		s.histFile = nil
	}
	if err := writeAtomic(path, []byte{}, 0o600); err != nil {
		_ = s.reopenHistoryLocked()
		return fmt.Errorf("clear history: %w", err)
	}
	if err := s.reopenHistoryLocked(); err != nil {
		return fmt.Errorf("reopen history: %w", err)
	}
	s.messages = make(map[string]*model.ChatMessage)
	s.order = nil
	return nil
}

// DeletePeerMessages removes all messages belonging to one peer from memory
// and atomically rewrites history.jsonl with the remaining messages. Messages
// for other peers, contacts and already-saved files are untouched. It returns
// the number of removed messages. A failed rewrite restores the in-memory view.
func (s *Store) DeletePeerMessages(peerID string) (int, error) {
	if peerID == "" {
		return 0, errors.New("empty peer id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	newOrder := make([]string, 0, len(s.order))
	for _, id := range s.order {
		if m, ok := s.messages[id]; ok && m.PeerID == peerID {
			removed++
			continue
		}
		newOrder = append(newOrder, id)
	}
	if removed == 0 {
		return 0, nil
	}
	oldOrder := s.order
	oldMessages := s.messages
	newMessages := make(map[string]*model.ChatMessage, len(oldMessages)-removed)
	for _, id := range newOrder {
		if m, ok := oldMessages[id]; ok {
			newMessages[id] = m
		}
	}
	s.order = newOrder
	s.messages = newMessages
	if err := s.rewriteHistoryLocked(); err != nil {
		s.order = oldOrder
		s.messages = oldMessages
		return 0, err
	}
	return removed, nil
}

// DeleteMessage removes a single message from memory and atomically rewrites
// history.jsonl without it. It reports whether the message existed. Files on
// disk referenced by the message are never touched.
func (s *Store) DeleteMessage(id string) (bool, error) {
	if id == "" {
		return false, errors.New("empty message id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.messages[id]; !ok {
		return false, nil
	}
	oldOrder := s.order
	oldMessages := s.messages
	newOrder := make([]string, 0, len(oldOrder)-1)
	for _, oid := range oldOrder {
		if oid != id {
			newOrder = append(newOrder, oid)
		}
	}
	newMessages := make(map[string]*model.ChatMessage, len(oldMessages)-1)
	for _, oid := range newOrder {
		if m, exists := oldMessages[oid]; exists {
			newMessages[oid] = m
		}
	}
	s.order = newOrder
	s.messages = newMessages
	if err := s.rewriteHistoryLocked(); err != nil {
		s.order = oldOrder
		s.messages = oldMessages
		return false, err
	}
	return true, nil
}

// RecallMessage replaces a stored message with a content-free tombstone and
// compacts history.jsonl so the original text, file name/size and local paths
// do not linger in older log lines. It reports whether the message changed;
// recalling an already-recalled message is an idempotent no-op.
func (s *Store) RecallMessage(id string) (*model.ChatMessage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.messages[id]
	if !ok {
		return nil, false, nil
	}
	if old.Recalled {
		return old.Clone(), false, nil
	}
	cp := old.Clone()
	cp.Recalled = true
	cp.Text = ""
	cp.File = nil
	cp.Status = ""
	cp.Read = true
	// Keep the original timestamp, direction, peer and kind so the tombstone
	// stays at the same place in the conversation.
	s.messages[id] = cp
	if err := s.rewriteHistoryLocked(); err != nil {
		s.messages[id] = old
		return nil, false, err
	}
	return cp.Clone(), true, nil
}

// rewriteHistoryLocked atomically replaces history.jsonl with one current
// snapshot per message in insertion order. s.mu must be held.
func (s *Store) rewriteHistoryLocked() error {
	var buf bytes.Buffer
	for _, id := range s.order {
		m, ok := s.messages[id]
		if !ok {
			continue
		}
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	path := filepath.Join(s.dir, historyFile)
	if s.histFile != nil {
		_ = s.histFile.Close()
		s.histFile = nil
	}
	if err := writeAtomic(path, buf.Bytes(), 0o600); err != nil {
		_ = s.reopenHistoryLocked()
		return fmt.Errorf("rewrite history: %w", err)
	}
	if err := s.reopenHistoryLocked(); err != nil {
		return fmt.Errorf("reopen history: %w", err)
	}
	return nil
}

func (s *Store) reopenHistoryLocked() error {
	f, err := os.OpenFile(filepath.Join(s.dir, historyFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	s.histFile = f
	return nil
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil && !os.IsPermission(err) {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	success = true
	return nil
}
