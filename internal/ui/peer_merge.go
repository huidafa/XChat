package ui

import (
	"strings"

	"qingchat/internal/core"
)

// One IP, one contact.
//
// XChat and the optional FeiQ/IPMsg compatibility channel are two transports
// that may both be present for the same LAN host. The UI keeps the raw protocol
// snapshots untouched and merges them by IP address:
//
//   - exactly one display peer per IP, preferring the XChat identity (stable
//     name, address and history) whenever an XChat peer exists for that IP;
//   - online when any protocol is online; the active channel is XChat while
//     XChat is online, otherwise FeiQ when only FeiQ is online, and XChat's
//     offline queue when both are offline;
//   - the FeiQ badge is shown while FeiQ is the active online channel, and
//     stays on FeiQ-only identities when offline. An XChat-identified contact
//     shows no badge offline, so the same IP never turns into two offline rows;
//   - messages of every protocol for that IP are merged into the same
//     conversation timeline (sorted by timestamp). Each message keeps its raw
//     PeerID/message ID so recall, files and delete actions still route by the
//     message's origin protocol.

const (
	channelXChat = "xchat"
	channelFeiq  = "feiq"
)

type peerMergeResult struct {
	peers          []core.PeerView
	aliases        map[string][]string
	aliasToDisplay map[string]string
	rawByID        map[string]core.PeerView
	channel        map[string]string
	badges         map[string]string
}

// preferDisplayPeer reports whether cand should replace cur as the merged
// identity for one IP: XChat identity first, then online, then most recently
// seen.
func preferDisplayPeer(cand, cur core.PeerView) bool {
	candFeiq := isFeiqPeerID(cand.ID)
	curFeiq := isFeiqPeerID(cur.ID)
	if candFeiq != curFeiq {
		return !candFeiq
	}
	if cand.Online != cur.Online {
		return cand.Online
	}
	if cand.LastSeen != cur.LastSeen {
		return cand.LastSeen > cur.LastSeen
	}
	return false
}

// mergePeersByIP collapses XChat peers and FeiQ peer views into one display
// peer per IP. XChat peers keep their original order; FeiQ-only IPs are
// appended in the FeiQ snapshot order.
func mergePeersByIP(xchatPeers, feiqPeers []core.PeerView, feiqLabels map[string]string) peerMergeResult {
	res := peerMergeResult{
		aliases:        make(map[string][]string),
		aliasToDisplay: make(map[string]string),
		rawByID:        make(map[string]core.PeerView),
		channel:        make(map[string]string),
		badges:         make(map[string]string),
	}
	type peerGroup struct {
		key   string
		peers []core.PeerView
	}
	groups := make(map[string]*peerGroup)
	order := make([]*peerGroup, 0, len(xchatPeers)+len(feiqPeers))
	add := func(p core.PeerView) {
		if p.ID == "" {
			return
		}
		res.rawByID[p.ID] = p
		key := peerAddrIP(p.Addr)
		if key == "" {
			key = "id:" + p.ID
		}
		g := groups[key]
		if g == nil {
			g = &peerGroup{key: key}
			groups[key] = g
			order = append(order, g)
		}
		g.peers = append(g.peers, p)
	}
	for _, p := range xchatPeers {
		add(p)
	}
	for _, p := range feiqPeers {
		add(p)
	}

	res.peers = make([]core.PeerView, 0, len(order))
	for _, g := range order {
		best := 0
		for i := 1; i < len(g.peers); i++ {
			if preferDisplayPeer(g.peers[i], g.peers[best]) {
				best = i
			}
		}
		display := g.peers[best]
		aliases := make([]string, 0, len(g.peers))
		seenIDs := make(map[string]struct{}, len(g.peers))
		var xchatRaw, feiqRaw string
		xchatOnline, feiqOnline := false, false
		anyOnline := false
		maxSeen := display.LastSeen
		name := strings.TrimSpace(display.Name)
		for i := range g.peers {
			p := g.peers[i]
			if _, dup := seenIDs[p.ID]; dup {
				continue
			}
			seenIDs[p.ID] = struct{}{}
			aliases = append(aliases, p.ID)
			if p.Online {
				anyOnline = true
			}
			if p.LastSeen > maxSeen {
				maxSeen = p.LastSeen
			}
			if name == "" {
				if n := strings.TrimSpace(p.Name); n != "" {
					name = n
				}
			}
			if isFeiqPeerID(p.ID) {
				if feiqRaw == "" {
					feiqRaw = p.ID
				}
				if p.Online {
					feiqOnline = true
				}
			} else {
				if xchatRaw == "" {
					xchatRaw = p.ID
				}
				if p.Online {
					xchatOnline = true
				}
			}
		}
		display.Online = anyOnline
		display.LastSeen = maxSeen
		if name != "" {
			display.Name = name
		}
		res.peers = append(res.peers, display)
		res.aliases[display.ID] = aliases
		for _, rawID := range aliases {
			res.aliasToDisplay[rawID] = display.ID
		}
		active := ""
		switch {
		case xchatRaw != "" && xchatOnline:
			active = channelXChat
		case feiqRaw != "" && feiqOnline:
			active = channelFeiq
		}
		res.channel[display.ID] = active
		if feiqRaw != "" {
			label := feiqLabels[feiqRaw]
			if label == "" {
				label = "椋炵鍏煎"
			}
			if xchatRaw == "" || active == channelFeiq {
				res.badges[display.ID] = label
			}
		}
	}
	return res
}

// displayPeerID maps a raw protocol peer ID to the merged display peer ID.
// Unknown IDs (orphaned history, unit tests without merge metadata) pass
// through unchanged.
func (a *App) displayPeerID(peerID string) string {
	if a == nil || a.aliasToDisplay == nil {
		return peerID
	}
	if id, ok := a.aliasToDisplay[peerID]; ok {
		return id
	}
	return peerID
}

// visiblePeerID resolves a raw protocol peer ID to a display peer that exists
// in the current snapshot.
func (a *App) visiblePeerID(peerID string) (string, bool) {
	if a == nil || peerID == "" {
		return "", false
	}
	display := a.displayPeerID(peerID)
	if _, ok := a.peerByID[display]; !ok {
		return "", false
	}
	return display, true
}

// rawViewOnline reports the online state of one raw protocol peer. Falls back
// to peerByID for manually constructed test states.
func (a *App) rawViewOnline(peerID string) bool {
	if a == nil {
		return false
	}
	if p, ok := a.rawPeerByID[peerID]; ok {
		return p.Online
	}
	if p, ok := a.peerByID[peerID]; ok {
		return p.Online
	}
	return false
}

// protocolPeerOnline reports the online state of the specific protocol peer
// that owns a message, used for per-message delivery hints such as
// "瀵规柟绂荤嚎锛屼笂绾垮悗閫佽揪".
func (a *App) protocolPeerOnline(rawPeerID string) bool {
	return a.rawViewOnline(rawPeerID)
}

// peerChannelOf returns the active online channel ("xchat", "feiq", or "" when
// every protocol is offline) for a display peer.
func (a *App) peerChannelOf(displayPeerID string) string {
	if a == nil {
		return ""
	}
	return a.peerChannel[displayPeerID]
}

// resolveSendTarget picks the protocol channel and raw peer ID used to send to
// peerID. A merged contact uses XChat while XChat is online, otherwise FeiQ
// while only FeiQ is online, and falls back to XChat (its offline queue) when
// both protocols are offline. Raw peer IDs (and tests without merge metadata)
// keep the legacy prefix-based routing.
func (a *App) resolveSendTarget(peerID string) (channel, rawID string) {
	if a == nil {
		return channelXChat, peerID
	}
	aliases := a.peerAliases[peerID]
	if len(aliases) == 0 {
		if isFeiqPeerID(peerID) {
			return channelFeiq, peerID
		}
		return channelXChat, peerID
	}
	xchatRaw, feiqRaw := "", ""
	for _, raw := range aliases {
		if isFeiqPeerID(raw) {
			if feiqRaw == "" {
				feiqRaw = raw
			}
			continue
		}
		if xchatRaw == "" {
			xchatRaw = raw
		}
		if a.rawViewOnline(raw) {
			return channelXChat, raw
		}
	}
	if xchatRaw != "" && !isFeiqPeerID(peerID) {
		// Keep the display identity as the XChat offline-queue target.
		xchatRaw = peerID
	}
	if feiqRaw != "" && a.rawViewOnline(feiqRaw) {
		return channelFeiq, feiqRaw
	}
	if xchatRaw != "" {
		return channelXChat, xchatRaw
	}
	return channelFeiq, feiqRaw
}
