package feiq

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"

	"qingchat/internal/model"
)

// validateConfig checks and canonicalises a Config. The only network setting
// kept in the adapter's own config is the local UDP+TCP compatibility port;
// peers come from XChat's shared 「好友与网段」 targets at runtime.
func validateConfig(cfg Config) (Config, error) {
	if cfg.Port < 1 || cfg.Port > 65535 {
		return cfg, fmt.Errorf("飞秋兼容端口无效：%d（应为 1–65535）", cfg.Port)
	}
	return cfg, nil
}

// peerIDForIP returns the stable peer id for an IPv4 literal.
func peerIDForIP(ip string) string { return PeerIDPrefix + ip }

// peerIPFromID extracts the canonical IPv4 literal from a peer id such as
// "feiq:192.168.1.20". Anything that is not a plain IPv4 literal is rejected.
func peerIPFromID(peerID string) (string, bool) {
	if !strings.HasPrefix(peerID, PeerIDPrefix) {
		return "", false
	}
	host := strings.TrimPrefix(peerID, PeerIDPrefix)
	if host == "" || strings.ContainsAny(host, ":;/ \\") {
		return "", false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", false
	}
	v4 := ip.To4()
	if v4 == nil {
		return "", false
	}
	return v4.String(), true
}

// configFile is the on-disk shape of config.json. It embeds the public Config
// fields and adds the adapter-private nickname; the public Config type stays
// exactly the three UI-facing fields.
type configFile struct {
	Config
	Nickname               string `json:"nickname,omitempty"`
	StartupPromptDismissed bool   `json:"startup_prompt_dismissed,omitempty"`
}

// loadConfig reads config.json. A missing, malformed or invalid file is not
// fatal: defaults are returned and a warning is logged. The nickname stored in
// a parseable file is returned even when the network fields fall back.
func loadConfig(path string, log *slog.Logger) (Config, string) {
	cfg, nick, _ := loadConfigDetails(path, log)
	return cfg, nick
}

// loadConfigDetails is loadConfig plus the UI-private startup-prompt
// suppression flag, which is kept out of the public Config type.
func loadConfigDetails(path string, log *slog.Logger) (Config, string, bool) {
	cfg := defaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn("feiq compat: cannot read config, using defaults", "path", path, "err", err)
		}
		return cfg, "", false
	}
	var cf configFile
	if err := json.Unmarshal(data, &cf); err != nil {
		log.Warn("feiq compat: malformed config, using defaults", "path", path, "err", err)
		return cfg, "", false
	}
	nickname := sanitizeIdentity(cf.Nickname)
	dismissed := cf.StartupPromptDismissed
	norm, verr := validateConfig(cf.Config)
	if verr != nil {
		log.Warn("feiq compat: invalid config, using defaults", "path", path, "err", verr)
		return cfg, nickname, dismissed
	}
	return norm, nickname, dismissed
}

// writeConfigFile atomically writes config.json. It is only called while the
// lifecycle mutex is held so nickname and network settings never race.
func writeConfigFile(path string, cfg Config, nickname string) error {
	return writeConfigFileWithPrompt(path, cfg, nickname, false)
}

func writeConfigFileWithPrompt(path string, cfg Config, nickname string, promptDismissed bool) error {
	data, err := json.MarshalIndent(configFile{Config: cfg, Nickname: nickname, StartupPromptDismissed: promptDismissed}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteFile(path, data)
}

// atomicWriteFile writes data to a temporary file in the destination directory
// and renames it over path, so readers never observe a half-written file.
func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".feiq-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// storedMessage is the JSONL record for one chat message. It embeds
// model.ChatMessage (so every line is also a plain ChatMessage object) and
// adds the protocol metadata the adapter needs to resume file downloads and
// match ACKs after a restart.
type storedMessage struct {
	model.ChatMessage
	PacketNo string `json:"feiq_packet_no,omitempty"`
	FileID   string `json:"feiq_file_id,omitempty"`
}

func (s *storedMessage) public() *model.ChatMessage {
	if s == nil {
		return nil
	}
	return s.ChatMessage.Clone()
}

// recoverLoadedMessage applies the restart recovery rules:
//   - text pending -> failed;
//   - file offering/transferring/waiting/verifying/receiving/... -> failed,
//     keeping Bytes so the UI can show partial progress and offer a retry;
//   - pending_accept, done, failed and cancelled are preserved.
func recoverLoadedMessage(sm *storedMessage) bool {
	m := &sm.ChatMessage
	changed := false
	switch m.Kind {
	case model.KindText:
		if m.Status == model.TextPending {
			m.Status = model.TextFailed
			changed = true
		}
	case model.KindFile:
		if m.File == nil {
			return changed
		}
		switch m.File.Status {
		case model.FilePendingAccept, model.FileDone, model.FileFailed, model.FileCancelled:
			// Terminal, or waiting for an explicit user action after restart.
		default:
			m.File.Status = model.FileFailed
			if m.File.Error == "" {
				m.File.Error = "上次传输未完成，请重试"
			}
			changed = true
		}
	}
	return changed
}

// normalizeLoadedMessage repairs fields that older/partial history lines may
// lack and keeps each message associated with its own peer id.
func normalizeLoadedMessage(sm *storedMessage) bool {
	m := &sm.ChatMessage
	changed := false
	if m.Kind == "" {
		switch {
		case m.File != nil:
			m.Kind = model.KindFile
			changed = true
		case m.Text != "":
			m.Kind = model.KindText
			changed = true
		}
	}
	ip, ok := peerIPFromID(m.PeerID)
	if !ok {
		return changed // validLoadedMessage already rejected such a line
	}
	if want := PeerIDPrefix + ip; m.PeerID != want {
		m.PeerID = want
		changed = true
	}
	wantSender := m.PeerID
	if m.Direction == model.DirectionOut {
		wantSender = selfID
	}
	if m.SenderID != wantSender {
		m.SenderID = wantSender
		changed = true
	}
	if m.Kind == model.KindFile && m.File != nil {
		safe := sanitizeFileName(m.File.Name)
		if safe != m.File.Name {
			m.File.Name = safe
			changed = true
		}
	}
	return changed
}

func validLoadedMessage(sm *storedMessage) bool {
	m := &sm.ChatMessage
	if m.ID == "" {
		return false
	}
	if _, ok := peerIPFromID(m.PeerID); !ok {
		return false
	}
	if m.Kind == "" {
		switch {
		case m.File != nil:
			m.Kind = model.KindFile
		case m.Text != "":
			m.Kind = model.KindText
		}
	}
	if m.Direction != model.DirectionIn && m.Direction != model.DirectionOut {
		return false
	}
	switch m.Kind {
	case model.KindText:
		return true
	case model.KindFile:
		return m.File != nil
	default:
		return false
	}
}

// loadHistory reads history.jsonl, skipping blank and corrupt lines. It is
// tolerant of plain model.ChatMessage lines (written by fixtures or older
// builds) as well as the adapter's extended records.
func loadHistory(path string, log *slog.Logger) []*storedMessage {
	f, err := os.Open(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn("feiq compat: cannot read history", "path", path, "err", err)
		}
		return nil
	}
	defer f.Close()

	var out []*storedMessage
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	corrupt := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var sm storedMessage
		if err := json.Unmarshal(line, &sm); err != nil {
			corrupt++
			continue
		}
		if !validLoadedMessage(&sm) || seen[sm.ID] {
			corrupt++
			continue
		}
		seen[sm.ID] = true
		normalizeLoadedMessage(&sm)
		recoverLoadedMessage(&sm)
		out = append(out, &sm)
	}
	if err := scanner.Err(); err != nil {
		log.Warn("feiq compat: history read stopped early", "path", path, "err", err)
	}
	if corrupt > 0 {
		log.Warn("feiq compat: skipped corrupt history lines", "path", path, "count", corrupt)
	}
	return out
}

// encodeHistory serialises the whole conversation as JSON Lines.
func encodeHistory(msgs []*storedMessage) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, m := range msgs {
		if err := enc.Encode(m); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// saveHistory atomically rewrites history.jsonl. Callers hold e.mu.
func (e *Engine) saveHistoryLocked() {
	data, err := encodeHistory(e.msgs)
	if err != nil {
		e.log.Warn("feiq compat: encode history failed", "err", err)
		return
	}
	if err := atomicWriteFile(e.historyPath, data); err != nil {
		e.log.Warn("feiq compat: save history failed", "path", e.historyPath, "err", err)
	}
}
