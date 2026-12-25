package core

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"qingchat/internal/model"
)

// contacts.go keeps the contact book consistent when a network endpoint is
// reused by a different node identity. Contacts are keyed by NodeID, so a
// normal rename (same key) simply updates the existing row. If the same
// ip:port later authenticates with a different NodeID — for example after the
// peer reinstalled or recreated its data directory — the old identity would
// otherwise remain as an offline ghost row beside the current online one.

func peerEndpointKey(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return strings.ToLower(addr)
	}
	host = strings.TrimSpace(host)
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else {
		host = strings.ToLower(host)
	}
	return net.JoinHostPort(host, port)
}

func samePeerEndpoint(a, b string) bool {
	ka, kb := peerEndpointKey(a), peerEndpointKey(b)
	return ka != "" && ka == kb
}

func shortNodeID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// preferContactAtEndpoint picks which contact to show when old and new
// identities share one endpoint: a live peer always wins, otherwise the most
// recently seen identity. Ties keep the earlier contact (store order is by name).
func preferContactAtEndpoint(candidate, current model.Peer, online map[string]bool) bool {
	cOn, curOn := online[candidate.ID], online[current.ID]
	if cOn != curOn {
		return cOn
	}
	return candidate.LastSeen > current.LastSeen
}

// dedupeContactsByEndpoint collapses legacy duplicate rows for the same
// normalized endpoint without touching storage. Direct evidence (a live
// connection or a signed LAN announcement) performs the durable cleanup via
// supersedeStaleContacts; this read-side guard makes the UI/PEX view clean as
// soon as the new build starts, even while the old peer is offline.
func dedupeContactsByEndpoint(contacts []model.Peer, online map[string]bool) []model.Peer {
	chosen := make(map[string]model.Peer, len(contacts))
	order := make([]string, 0, len(contacts))
	for _, c := range contacts {
		key := peerEndpointKey(c.Addr)
		if key == "" {
			key = "id:" + c.ID
		}
		prev, ok := chosen[key]
		if !ok {
			chosen[key] = c
			order = append(order, key)
			continue
		}
		if preferContactAtEndpoint(c, prev, online) {
			chosen[key] = c
		}
	}
	out := make([]model.Peer, 0, len(order))
	for _, key := range order {
		out = append(out, chosen[key])
	}
	return out
}

func (s *Service) onlineSet() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	online := make(map[string]bool, len(s.conns))
	for id, pc := range s.conns {
		if pc != nil && pc.verified.Load() {
			online[id] = true
		}
	}
	return online
}

func (s *Service) dedupedContacts() []model.Peer {
	return dedupeContactsByEndpoint(s.store.Contacts(), s.onlineSet())
}

// supersedeStaleContacts removes offline contacts that point at the same
// endpoint as the identity just authenticated directly (QUIC handshake or
// signed LAN announcement). Online contacts are never removed; history is not
// rewritten or merged across identities. Returns how many stale rows went away.
func (s *Service) supersedeStaleContacts(nodeID, addr string) int {
	if nodeID == "" || strings.TrimSpace(addr) == "" || s.store == nil {
		return 0
	}
	online := s.onlineSet()
	removed := 0
	for _, c := range s.store.Contacts() {
		if c.ID == nodeID || c.ID == s.id.NodeID || online[c.ID] {
			continue
		}
		if !samePeerEndpoint(c.Addr, addr) {
			continue
		}
		ok, err := s.store.RemoveContact(c.ID)
		if err != nil {
			s.log.Warn("remove stale contact at reused endpoint", "stale_id", shortNodeID(c.ID), "current_id", shortNodeID(nodeID), "err", err)
			continue
		}
		if ok {
			removed++
			s.log.Info("removed stale contact at reused endpoint",
				"stale_id", shortNodeID(c.ID), "stale_name", c.Name,
				"current_id", shortNodeID(nodeID), "endpoint", addr)
		}
	}
	return removed
}

// isOwnEndpoint reports whether addr points at this node's own QUIC listener
// (same port and a loopback/local-interface address or localhost). PEX records
// for such an address can only be a stale identity of ourselves; accepting
// them would resurrect the old-identity ghost row on us and on other peers.
func (s *Service) isOwnEndpoint(addr string) bool {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port != s.quicPort {
		return false
	}
	return isLocalHost(host)
}

// isLocalHost reports whether host is this machine: localhost, loopback,
// unspecified, or an address assigned to one of our network interfaces.
func isLocalHost(host string) bool {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		switch v := a.(type) {
		case *net.IPNet:
			if v.IP != nil && v.IP.Equal(ip) {
				return true
			}
		case *net.IPAddr:
			if v.IP != nil && v.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// isLocalAddress is isOwnEndpoint without the port restriction. In normal
// single-instance mode, any contact pointing at a local address (regardless of
// port) is an unreachable ghost left by earlier local test peers or a stale PEX
// import: a remote computer cannot share one of our local IPs.
func isLocalAddress(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	return isLocalHost(host)
}

func isLoopbackAddress(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// pexRecordAddressUsable filters PEX records that cannot describe a remote
// peer for this recipient:
//   - a remote (non-loopback) sender can never legitimately advertise our
//     loopback or one of our own interface IPs as another peer;
//   - loopback records from a loopback sender are allowed because multiple
//     isolated XChat test instances on one machine use 127.0.0.1.
func pexRecordAddressUsable(recordAddr, senderAddr string) bool {
	if !isLocalAddress(recordAddr) {
		return true
	}
	return isLoopbackAddress(senderAddr)
}

// reconcilePersistedContacts cleans persisted contacts on every startup
// (idempotent, no marker files): only removes self rows or, in single-instance
// mode, rows pointing at this machine's own loopback/interface IP addresses.
// Existing user contacts are never removed merely because they have no chat
// history — users who deleted chat history keep their friends. New ephemeral
// neighbors are never written to contacts.json in the first place.
func (s *Service) reconcilePersistedContacts() int {
	online := s.onlineSet()
	removed := 0
	for _, c := range s.store.Contacts() {
		if online[c.ID] {
			continue
		}
		var reason string
		switch {
		case c.ID == s.id.NodeID || s.isOwnEndpoint(c.Addr):
			// Own listener endpoint is unambiguously us even in multi-instance
			// runs (other instances bind different ports), so always drop it.
			reason = "self record or own endpoint"
		case s.opts.PurgeLegacyGhostContacts && isLocalAddress(c.Addr):
			reason = "unreachable local address"
		default:
			continue
		}
		ok, err := s.store.RemoveContact(c.ID)
		if err != nil {
			s.log.Warn("reconcile persisted contact failed", "id", shortNodeID(c.ID), "reason", reason, "err", err)
			continue
		}
		if ok {
			removed++
			s.log.Info("removed non-durable contact", "id", shortNodeID(c.ID), "name", c.Name, "reason", reason)
		}
	}
	return removed
}

func (s *Service) hasChatHistory(peerID string) bool {
	return s.store.HasPeerMessages(peerID)
}

// isSeedAddress reports whether addr matches a non-range entry in config.seeds
// (a friend address explicitly added by the user). Range entries are scan
// scopes, not explicit friends.
func (s *Service) isSeedAddress(addr string) bool {
	if addr == "" {
		return false
	}
	for _, raw := range s.store.Config().Seeds {
		if _, isRange := parseRangeSeed(raw, s.quicPort); isRange {
			continue
		}
		seedAddr := normalizeDialAddr(raw, s.quicPort)
		if seedAddr != "" && samePeerEndpoint(seedAddr, addr) {
			return true
		}
	}
	return false
}

// persistContactFromConn writes the verified peer into contacts.json.
func (s *Service) persistContactFromConn(pc *peerConn) (bool, error) {
	return s.store.UpsertContact(model.Peer{
		ID:        pc.nodeID,
		Name:      pc.name(),
		PublicKey: s.publicKeyFor(pc.nodeID),
		Addr:      pc.remoteAddr,
		LastSeen:  time.Now().UnixMilli(),
	})
}

// ensureContactForMessaging allows messaging a saved contact OR a currently
// verified online neighbor, promoting the latter to a persisted contact so
// the conversation belongs to a durable friend.
func (s *Service) ensureContactForMessaging(peerID string) error {
	if _, ok := s.store.Contact(peerID); ok {
		return nil
	}
	pc := s.getConn(peerID)
	if pc == nil {
		return errors.New("未知联系人")
	}
	if _, err := s.persistContactFromConn(pc); err != nil {
		return err
	}
	s.emit(Event{Type: EventPeers, PeerID: peerID})
	return nil
}

// otherOnlineAtEndpoint reports whether a different peer is currently
// connected from addr. A PEX record for a stale identity at that endpoint must
// not be allowed to re-create the old contact.
func (s *Service) otherOnlineAtEndpoint(nodeID, addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, pc := range s.conns {
		if id == nodeID || pc == nil || !pc.verified.Load() {
			continue
		}
		if samePeerEndpoint(pc.remoteAddr, addr) {
			return true
		}
	}
	return false
}
