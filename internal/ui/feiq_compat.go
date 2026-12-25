package ui

import (
	"fmt"
	"log/slog"
	"net"
	"strings"

	"qingchat/internal/core"
	"qingchat/internal/feiq"
	"qingchat/internal/model"
)

// FeiqCompat is the narrow UI-facing seam for the optional Feiq/IPMsg
// compatibility adapter. All protocol and persistence details live in
// internal/feiq; the rest of the UI only sees snapshots, a handful of actions
// and a coalesced event signal. Keeping every Feiq-specific behaviour behind
// this seam (plus the small badge/settings helpers) is what makes the feature
// removable later in one pass.
type FeiqCompat interface {
	Events() <-chan struct{}
	Config() feiq.Config
	Status() feiq.Status
	Snapshot() feiq.Snapshot
	ApplyConfig(feiq.Config) error
	SendText(string, string) (*model.ChatMessage, error)
	SendFiles(string, []string) ([]*model.ChatMessage, error)
	AcceptFile(string, string) error
	RetryFile(string) error
	MarkRead(string)
	DeleteConversation(string) (int, error)
	SetNickname(string) error
	StartupPromptDismissed() bool
	DismissStartupPrompt() error
	ResetForFactory() error
}

func (a *App) isFeiqPeer(peerID string) bool {
	return strings.HasPrefix(peerID, feiq.PeerIDPrefix)
}

func (a *App) isFeiqMessage(msgID string) bool {
	return strings.HasPrefix(msgID, feiq.MsgIDPrefix)
}

func (a *App) feiqBadgeLabel(client string) string {
	switch client {
	case "feiq":
		return "飞秋"
	case "ipmsg":
		return "IPMsg"
	default:
		return "飞秋兼容"
	}
}

// peerAddrIP extracts the host part (normalized IP literal or lowercase host)
// from a peer's "ip:port" address. It returns "" when addr is empty.
func peerAddrIP(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.Trim(addr, "[]")
	}
	host = strings.TrimSpace(host)
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return strings.ToLower(host)
}

// onlineXChatIPs collects the IPs that currently have an online XChat peer.
func onlineXChatIPs(peers []core.PeerView) map[string]bool {
	ips := make(map[string]bool)
	for _, p := range peers {
		if !p.Online {
			continue
		}
		if ip := peerAddrIP(p.Addr); ip != "" {
			ips[ip] = true
		}
	}
	return ips
}

// applyFeiqSnapshot merges the optional compatibility channel into the regular
// XChat snapshot at the view layer only. Core contacts, PEX, QUIC endpoints and
// history files are deliberately never touched.
func (a *App) applyFeiqSnapshot(snap *core.Snapshot) {
	a.peerClient = make(map[string]string)
	if a.feiq == nil {
		return
	}
	fs := a.feiq.Snapshot()
	// Expose the compatibility peer/history only while the adapter is actually
	// running. A disabled module or a failed bind must not leave a phantom
	// contact in XChat's list; the settings card/dialog carries the error.
	if !fs.Status.Enabled || !fs.Status.Running {
		return
	}
	// One IP, one contact: while an XChat peer is online for an address, the
	// FeiQ peer for the same address stays hidden and chat goes over XChat.
	// The FeiQ peer (and its history) only shows up when XChat is offline for
	// that address — i.e. when FeiQ is the only online protocol.
	xchatOnline := onlineXChatIPs(snap.Peers)
	for _, p := range fs.Peers {
		if xchatOnline[peerAddrIP(p.Addr)] {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = "飞秋对端"
		}
		snap.Peers = append(snap.Peers, core.PeerView{
			ID:       p.ID,
			Name:     name,
			Addr:     p.Addr,
			LastSeen: p.LastSeen,
			Online:   p.Online,
		})
		a.peerClient[p.ID] = a.feiqBadgeLabel(p.Client)
	}
	snap.Messages = append(snap.Messages, fs.Messages...)
}

func (a *App) peerBadge(peerID string) string {
	if a == nil || a.peerClient == nil {
		return ""
	}
	return a.peerClient[peerID]
}

func (a *App) feiqEventChan() <-chan struct{} {
	if a == nil || a.feiq == nil {
		return nil
	}
	return a.feiq.Events()
}

func (a *App) drainFeiqEvents() {
	ch := a.feiqEventChan()
	if ch == nil {
		return
	}
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func (a *App) sendTextCompat(peerID, text string) error {
	if !a.isFeiqPeer(peerID) {
		_, err := a.svc.SendText(peerID, text)
		return err
	}
	if a.feiq == nil {
		return fmt.Errorf("飞秋兼容未启用，无法发送。")
	}
	_, err := a.feiq.SendText(peerID, text)
	return err
}

func (a *App) sendFilesCompat(peerID string, paths []string) error {
	if !a.isFeiqPeer(peerID) {
		_, err := a.svc.SendFiles(peerID, paths)
		return err
	}
	if a.feiq == nil {
		return fmt.Errorf("飞秋兼容未启用，无法发送文件。")
	}
	_, err := a.feiq.SendFiles(peerID, paths)
	return err
}

func (a *App) markReadCompat(peerID string) {
	if peerID == "" {
		return
	}
	if a.isFeiqPeer(peerID) {
		if a.feiq != nil {
			a.feiq.MarkRead(peerID)
		}
		return
	}
	if a.svc != nil {
		a.svc.MarkRead(peerID)
	}
}

func (a *App) acceptFileCompat(msgID string) error {
	if !a.isFeiqMessage(msgID) {
		return a.svc.AcceptFile(msgID)
	}
	if a.feiq == nil {
		return fmt.Errorf("飞秋兼容未启用，无法接收文件。")
	}
	saveDir := ""
	if a.svc != nil {
		saveDir = strings.TrimSpace(a.svc.Self().DownloadDir)
	}
	if saveDir == "" {
		saveDir = a.defaultDownloadDir()
	}
	return a.feiq.AcceptFile(msgID, saveDir)
}

func (a *App) retryFileCompat(msgID string) error {
	if !a.isFeiqMessage(msgID) {
		return a.svc.RetryFile(msgID)
	}
	if a.feiq == nil {
		return fmt.Errorf("飞秋兼容未启用，无法重试发送。")
	}
	return a.feiq.RetryFile(msgID)
}

func (a *App) deleteConversationCompat(peerID string) (int, error) {
	if !a.isFeiqPeer(peerID) {
		return a.svc.DeleteConversationHistory(peerID)
	}
	if a.feiq == nil {
		return 0, fmt.Errorf("飞秋兼容未启用。")
	}
	return a.feiq.DeleteConversation(peerID)
}

func (a *App) feiqSendAvailable() bool {
	return a.feiq != nil && a.feiq.Status().Running
}

func (a *App) setNicknameCompat(name string) error {
	if err := a.svc.SetNickname(name); err != nil {
		return err
	}
	if a.feiq != nil {
		if err := a.feiq.SetNickname(name); err != nil {
			// A Feiq compatibility hiccup must never fail XChat's own rename.
			slog.Warn("feiq compat nickname update failed", "err", err)
		}
	}
	return nil
}
