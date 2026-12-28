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
	ForgetOfflinePeer(string) (int, error)
	SetNickname(string) error
	StartupPromptDismissed() bool
	DismissStartupPrompt() error
	ResetForFactory() error
}

// isFeiqPeerID reports whether peerID belongs to the FeiQ compatibility
// channel namespace.
func isFeiqPeerID(peerID string) bool {
	return strings.HasPrefix(peerID, feiq.PeerIDPrefix)
}

func (a *App) isFeiqPeer(peerID string) bool {
	return isFeiqPeerID(peerID)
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

// applyFeiqSnapshot merges the optional compatibility channel into the regular
// XChat snapshot at the view layer only. Core contacts, PEX, QUIC endpoints and
// history files are deliberately never touched. Peers and messages are folded
// into one display contact per IP (see peer_merge.go) so an address with both
// protocols never shows duplicate contacts, online or offline.
func (a *App) applyFeiqSnapshot(snap *core.Snapshot) {
	xchatPeers := append([]core.PeerView(nil), snap.Peers...)
	feiqPeers := make([]core.PeerView, 0)
	feiqLabels := make(map[string]string)
	if a.feiq != nil {
		fs := a.feiq.Snapshot()
		// Expose the compatibility peer/history only while the adapter is
		// actually running. A disabled module or a failed bind must not leave a
		// phantom contact in XChat's list; the settings card/dialog carries
		// the error.
		if fs.Status.Enabled && fs.Status.Running {
			for _, p := range fs.Peers {
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = "飞秋对端"
				}
				feiqPeers = append(feiqPeers, core.PeerView{
					ID:       p.ID,
					Name:     name,
					Addr:     p.Addr,
					LastSeen: p.LastSeen,
					Online:   p.Online,
				})
				feiqLabels[p.ID] = a.feiqBadgeLabel(p.Client)
			}
			if len(fs.Messages) > 0 {
				snap.Messages = append(snap.Messages, fs.Messages...)
			}
		}
	}
	merged := mergePeersByIP(xchatPeers, feiqPeers, feiqLabels)
	snap.Peers = merged.peers
	a.peerClient = merged.badges
	a.peerAliases = merged.aliases
	a.aliasToDisplay = merged.aliasToDisplay
	a.rawPeerByID = merged.rawByID
	a.peerChannel = merged.channel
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
	channel, rawID := a.resolveSendTarget(peerID)
	if channel == channelFeiq {
		if a.feiq == nil {
			return fmt.Errorf("飞秋兼容未启用，无法发送。")
		}
		_, err := a.feiq.SendText(rawID, text)
		return err
	}
	if a.svc == nil {
		return fmt.Errorf("发送失败：服务未就绪。")
	}
	_, err := a.svc.SendText(rawID, text)
	return err
}

func (a *App) sendFilesCompat(peerID string, paths []string) error {
	channel, rawID := a.resolveSendTarget(peerID)
	if channel == channelFeiq {
		if a.feiq == nil {
			return fmt.Errorf("飞秋兼容未启用，无法发送文件。")
		}
		_, err := a.feiq.SendFiles(rawID, paths)
		return err
	}
	if a.svc == nil {
		return fmt.Errorf("发送失败：服务未就绪。")
	}
	_, err := a.svc.SendFiles(rawID, paths)
	return err
}

func (a *App) markReadCompat(peerID string) {
	if peerID == "" {
		return
	}
	// A merged contact marks every protocol alias read so both XChat and FeiQ
	// unread counters clear together.
	if aliases := a.peerAliases[peerID]; len(aliases) > 0 {
		for _, rawID := range aliases {
			a.markReadRaw(rawID)
		}
		return
	}
	a.markReadRaw(peerID)
}

func (a *App) markReadRaw(rawPeerID string) {
	if a.isFeiqPeer(rawPeerID) {
		if a.feiq != nil {
			a.feiq.MarkRead(rawPeerID)
		}
		return
	}
	if a.svc != nil {
		a.svc.MarkRead(rawPeerID)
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
	aliases := a.peerAliases[peerID]
	if len(aliases) == 0 {
		aliases = []string{peerID}
	}
	xchatIDs := make([]string, 0, len(aliases))
	feiqIDs := make([]string, 0, len(aliases))
	for _, rawID := range aliases {
		if a.isFeiqPeer(rawID) {
			feiqIDs = append(feiqIDs, rawID)
		} else {
			xchatIDs = append(xchatIDs, rawID)
		}
	}
	// XChat first: a running XChat transfer aborts before FeiQ history is
	// touched, keeping a single merged conversation deletion atomic enough.
	total := 0
	for _, rawID := range xchatIDs {
		if a.svc == nil {
			continue
		}
		n, err := a.svc.DeleteConversationHistory(rawID)
		if err != nil {
			return total, err
		}
		total += n
	}
	for _, rawID := range feiqIDs {
		if a.feiq == nil {
			if len(xchatIDs) == 0 {
				return total, fmt.Errorf("飞秋兼容未启用。")
			}
			continue
		}
		n, err := a.feiq.DeleteConversation(rawID)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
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
