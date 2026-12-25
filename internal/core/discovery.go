package core

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"golang.org/x/sys/windows"

	"qingchat/internal/identity"
	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

const (
	announcementInterval = 8 * time.Second
	maxAnnouncementSize  = 16 << 10
)

func (s *Service) startDiscovery() error {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: s.discoveryPort})
	if err != nil {
		return fmt.Errorf("监听发现端口 UDP %d 失败: %w", s.discoveryPort, err)
	}
	raw, err := conn.SyscallConn()
	if err == nil {
		var sockErr error
		_ = raw.Control(func(fd uintptr) {
			sockErr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_BROADCAST, 1)
		})
		if sockErr != nil {
			s.log.Warn("enable UDP broadcast failed", "err", sockErr)
		}
	}
	_ = conn.SetReadBuffer(1 << 20)
	_ = conn.SetWriteBuffer(1 << 20)
	s.setDiscoveryConn(conn)

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.readDiscoveryLoop()
	}()
	go func() {
		defer s.wg.Done()
		s.announceLoop()
	}()
	return nil
}

func (s *Service) announceLoop() {
	// Initial announce immediately, then every ~8s with jitter.
	s.sendAnnounce()
	for {
		jitter := time.Duration(time.Now().UnixNano()%1500) * time.Millisecond
		timer := time.NewTimer(announcementInterval + jitter)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			s.sendAnnounce()
		}
	}
}

func (s *Service) buildAnnouncement(reply, leave bool) (*protocol.Announcement, []byte, error) {
	cfg := s.store.Config()
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	a := &protocol.Announcement{
		App:       protocol.AppID,
		NodeID:    s.id.NodeID,
		PublicKey: identity.EncodePublicKey(s.id.Public),
		Name:      cfg.Name,
		QUICPort:  s.quicPort,
		Timestamp: time.Now().UnixMilli(),
		Nonce:     hex.EncodeToString(nonce),
		Reply:     reply,
		Leave:     leave,
	}
	signing, err := a.SigningBytes()
	if err != nil {
		return nil, nil, err
	}
	a.Sig = base64.RawStdEncoding.EncodeToString(s.id.Sign(signing))
	body, err := json.Marshal(a)
	if err != nil {
		return nil, nil, err
	}
	return a, body, nil
}

func (s *Service) sendAnnounce() {
	_, body, err := s.buildAnnouncement(false, false)
	if err != nil {
		s.log.Warn("build announcement", "err", err)
		return
	}
	s.broadcastPacket(body)
}

func (s *Service) sendLeave() {
	_, body, err := s.buildAnnouncement(false, true)
	if err != nil {
		return
	}
	s.broadcastPacket(body)
}

func (s *Service) broadcastPacket(body []byte) {
	conn := s.discoveryConn()
	if conn == nil {
		return
	}
	for _, target := range s.broadcastTargets() {
		if _, err := conn.WriteToUDP(body, target); err != nil {
			s.log.Debug("broadcast announcement failed", "target", target.String(), "err", err)
		}
	}
}

func (s *Service) broadcastTargets() []*net.UDPAddr {
	seen := map[string]bool{}
	var out []*net.UDPAddr
	add := func(ip net.IP) {
		if ip == nil || ip.To4() == nil {
			return
		}
		key := ip.To4().String()
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, &net.UDPAddr{IP: ip.To4(), Port: s.discoveryPort})
	}
	add(net.IPv4bcast)

	ifs, err := net.Interfaces()
	if err == nil {
		for _, ifc := range ifs {
			if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := ifc.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ipnet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				ip4 := ipnet.IP.To4()
				if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
					continue
				}
				mask := ipnet.Mask
				if len(mask) == net.IPv6len {
					mask = mask[12:]
				}
				if len(mask) != net.IPv4len {
					continue
				}
				b := make(net.IP, net.IPv4len)
				allOnes := true
				for i := 0; i < net.IPv4len; i++ {
					b[i] = ip4[i] | ^mask[i]
					if mask[i] != 0xff {
						allOnes = false
					}
				}
				if !allOnes {
					add(b)
				}
			}
		}
	}
	return out
}

func (s *Service) readDiscoveryLoop() {
	conn := s.discoveryConn()
	if conn == nil {
		return
	}
	buf := make([]byte, maxAnnouncementSize)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Debug("discovery read error", "err", err)
			continue
		}
		if src == nil || n <= 0 || n >= len(buf) {
			continue
		}
		raw := append([]byte(nil), buf[:n]...)
		s.handleAnnouncement(raw, src)
	}
}

func (s *Service) handleAnnouncement(raw []byte, src *net.UDPAddr) {
	now := time.Now()
	var a protocol.Announcement
	if err := json.Unmarshal(raw, &a); err != nil {
		return
	}
	if a.App != protocol.AppID || a.NodeID == "" || a.NodeID == s.id.NodeID {
		return
	}
	if !protocol.WithinTimestampWindow(a.Timestamp, now.UnixMilli(), 24*time.Hour) {
		return
	}
	if a.QUICPort < 1 || a.QUICPort > 65535 || len(a.Nonce) < 8 || len(a.Nonce) > 128 {
		return
	}
	src4 := src.IP.To4()
	if src4 == nil {
		return
	}
	pub, err := identity.DecodePublicKey(a.PublicKey)
	if err != nil || identity.DeriveNodeID(pub) != a.NodeID {
		return
	}
	sig, err := base64.RawStdEncoding.DecodeString(a.Sig)
	if err != nil || len(sig) != 64 {
		return
	}
	signing, err := a.SigningBytes()
	if err != nil || !identity.Verify(pub, signing, sig) {
		return
	}
	if a.Leave {
		return
	}

	name := cleanDisplayName(a.Name, a.NodeID)
	addr := net.JoinHostPort(src4.String(), itoa(a.QUICPort))
	if _, existed := s.store.Contact(a.NodeID); existed {
		// Already a contact (proven by earlier mutual verification): refresh
		// its last-known endpoint, nickname and LastSeen from the beacon.
		removedStale := s.supersedeStaleContacts(a.NodeID, addr) > 0
		changed, err := s.store.UpsertContact(model.Peer{
			ID:        a.NodeID,
			Name:      name,
			PublicKey: a.PublicKey,
			Addr:      addr,
			LastSeen:  now.UnixMilli(),
		})
		if err != nil {
			s.log.Warn("upsert discovered contact failed", "err", err)
			if removedStale {
				s.emit(Event{Type: EventPeers, PeerID: a.NodeID})
			}
			return
		}
		if changed || removedStale {
			s.emit(Event{Type: EventPeers, PeerID: a.NodeID})
		}
	} else {
		// A signed beacon alone never creates a new contact row: a one-way
		// broadcast could otherwise add a node we can never message. Keep it
		// only as a short-lived dial hint (also honors suppressed friends:
		// they reappear only after an actual bidirectional connection).
		s.addPexHint(addr)
	}
	s.triggerDialNow(addr)

	if !a.Reply && s.shouldReply(a.NodeID) {
		delay := time.Duration(15+(time.Now().UnixNano()%60)) * time.Millisecond
		target := &net.UDPAddr{IP: src4, Port: src.Port}
		s.goTracked(func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
			}
			_, body, err := s.buildAnnouncement(true, false)
			if err != nil {
				return
			}
			if conn := s.discoveryConn(); conn != nil {
				_, _ = conn.WriteToUDP(body, target)
			}
		})
	}
}

func (s *Service) shouldReply(nodeID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns[nodeID] != nil {
		return false
	}
	now := time.Now()
	if last, ok := s.repliedTo[nodeID]; ok && now.Sub(last) < 30*time.Second {
		return false
	}
	s.repliedTo[nodeID] = now
	if len(s.repliedTo) > 256 {
		for id, t := range s.repliedTo {
			if now.Sub(t) > 2*time.Minute {
				delete(s.repliedTo, id)
			}
		}
	}
	return true
}
