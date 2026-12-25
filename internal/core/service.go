// Package core implements QingChat's serverless LAN transport: signed UDP
// discovery, unicast seed dialing, authenticated peer exchange, QUIC text
// messaging and resumable file transfers.
package core

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quic-go/quic-go"

	"qingchat/internal/identity"
	"qingchat/internal/model"
	"qingchat/internal/store"
)

// Event types delivered to UI subscribers.
const (
	EventPeers    = "peers"
	EventMessages = "messages"
)

// Event is a lightweight notification. The UI reads a fresh Snapshot in
// response; events may be coalesced when the channel is full.
type Event struct {
	Type      string
	PeerID    string
	MessageID string
}

// Options configures a Service. Zero values use persisted/default settings.
type Options struct {
	DataDir          string
	QUICPort         int
	DiscoveryPort    int
	DisableDiscovery bool
	// PurgeLegacyGhostContacts enables removing legacy persisted contacts that
	// point at this machine's own loopback/interface IP addresses. It is enabled
	// for normal single-instance launches and disabled for loopback multi-instance
	// test runs. (The non-durable offline row reconciliation runs regardless.)
	PurgeLegacyGhostContacts bool
	Logger                   *slog.Logger
}

// SelfInfo describes the local node for display and diagnostics.
type SelfInfo struct {
	NodeID          string
	Name            string
	PublicKey       string
	Addresses       []string
	QUICPort        int
	DiscoveryPort   int
	DataDir         string
	DownloadDir     string
	AutoAcceptFiles bool
	Seeds           []string
	DiscoveryActive bool
	Theme           string
}

// PeerView is a contact merged with live connection state.
type PeerView struct {
	ID        string
	Name      string
	PublicKey string
	Addr      string
	LastSeen  int64
	Online    bool
}

// Snapshot is an immutable copy of everything the UI needs to render.
type Snapshot struct {
	Self     SelfInfo
	Peers    []PeerView
	Messages []*model.ChatMessage
}

type outTransfer struct {
	msgID        string
	peerID       string
	path         string
	name         string
	sha256       string
	size         int64
	modTime      int64
	phase        string // offering, sending, waiting_done
	offerAt      time.Time
	doneAt       time.Time
	acceptedOnce bool
}

type inTransfer struct {
	msgID    string
	peerID   string
	partPath string
	size     int64
	sha256   string
	offset   int64 // expected starting offset for the next data stream
	active   bool
}

type peerConn struct {
	svc           *Service
	nodeID        string
	conn          *quic.Conn
	ctrl          *quic.Stream
	sendCh        chan any
	done          chan struct{}
	closeOnce     sync.Once
	initiatedByUs bool
	// nameMu guards remoteName, which profile frames may update at runtime.
	// remotePort/remoteAddr are immutable after construction.
	nameMu     sync.RWMutex
	remoteName string
	remotePort int
	remoteAddr string
	openedAt   time.Time
	writeMu    sync.Mutex

	// verified is true only after the mutual ping/pong probe completes,
	// proving messages can travel both ways on this connection. Until then the
	// peer is not a contact and is not reported Online.
	verified    atomic.Bool
	verifyToken string // guarded by verifyMu; cleared on verification or timeout
	// verifyTimer is accessed atomically so close() can stop it from any
	// goroutine without blocking behind verifyMu.
	verifyTimer atomic.Pointer[time.Timer]
	// verifyMu serializes the timeout callback against handlePong so a late
	// pong can never re-add a connection that already timed out.
	verifyMu sync.Mutex
}

// Service is the QingChat node.
type Service struct {
	opts  Options
	log   *slog.Logger
	id    *identity.Identity
	store *store.Store

	quicPort         int
	discoveryPort    int
	disableDiscovery bool

	startMu sync.Mutex
	started bool
	stopped bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	// wgMu guards wgClosed and every WaitGroup.Add that can race with Stop's
	// Wait. Once Stop begins, goTracked/registerConn reject new work instead
	// of calling wg.Add concurrently with wg.Wait.
	wgMu     sync.Mutex
	wgClosed bool

	events chan Event

	listener   *quic.Listener
	quicSocket *net.UDPConn
	udpMu      sync.RWMutex
	udp        *net.UDPConn // discovery socket, guarded by udpMu

	// fileMu serializes read-modify-write updates of message FileInfo so
	// progress goroutines and control handlers cannot lose each other's changes.
	fileMu sync.Mutex

	mu        sync.Mutex
	conns     map[string]*peerConn
	outStates map[string]*outTransfer
	inStates  map[string]*inTransfer
	dialing   map[string]bool
	dialFails map[string]int
	dialNext  map[string]time.Time
	dialNodes map[string]string // dial target address -> connected node ID
	// pexHints are short-lived dial targets introduced by PEX or signed LAN
	// announcements. They are not contacts: only a connection that completes
	// mutual ping/pong verification (onPeerConnected) becomes a contact row.
	pexHints        map[string]time.Time
	dialWake        chan struct{}
	rangeWake       chan struct{} // wake the IPv4 range scanner
	rangeScanCursor int           // rotating start offset for large range target sets
	// autoRemovedSubnets tracks /24 prefixes the user manually removed in
	// Settings during this run, so periodic auto-discovery never re-adds them.
	autoRemovedSubnets map[uint32]bool // guarded by mu

	scanStatusMu   sync.Mutex
	scanStatusData scanStatusFields

	priorityProbe chan string // immediate friend probes for newly added subnets
	// recallPending tracks outgoing recall requests awaiting recall_ack so an
	// unsolicited/forged ack can never erase a local message. Guarded by mu.
	recallPending map[string]recallPending
	repliedTo     map[string]time.Time
	lastDialAt    map[string]time.Time

	// testChunkDelay is only set by package tests to slow outgoing file
	// streams deterministically so interruption/resume can be exercised.
	testChunkDelay time.Duration
	// testVerifyTimeout overrides peerVerifyTimeout in package tests so
	// verification-timeout scenarios run fast. Zero uses peerVerifyTimeout.
	testVerifyTimeout time.Duration
}

// NewService opens the data directory and identity but does not open network
// listeners until Start is called.
func NewService(opts Options) (*Service, error) {
	if opts.DataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil || base == "" {
			base = "."
		}
		opts.DataDir = filepath.Join(base, "XChat")
	}
	abs, err := filepath.Abs(opts.DataDir)
	if err == nil {
		opts.DataDir = abs
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return nil, err
	}
	st, err := store.Open(opts.DataDir, log)
	if err != nil {
		return nil, err
	}
	id, err := identity.LoadOrCreate(opts.DataDir)
	if err != nil {
		st.Close()
		return nil, err
	}
	cfg := st.Config()
	s := &Service{
		opts:               opts,
		log:                log,
		id:                 id,
		store:              st,
		quicPort:           cfg.QUICPort,
		discoveryPort:      cfg.DiscoveryPort,
		disableDiscovery:   opts.DisableDiscovery,
		events:             make(chan Event, 1024),
		conns:              make(map[string]*peerConn),
		outStates:          make(map[string]*outTransfer),
		inStates:           make(map[string]*inTransfer),
		dialing:            make(map[string]bool),
		dialFails:          make(map[string]int),
		dialNext:           make(map[string]time.Time),
		dialNodes:          make(map[string]string),
		pexHints:           make(map[string]time.Time),
		autoRemovedSubnets: make(map[uint32]bool),
		dialWake:           make(chan struct{}, 1),
		rangeWake:          make(chan struct{}, 1),
		priorityProbe:      make(chan string, 16384),
		recallPending:      make(map[string]recallPending),
		repliedTo:          make(map[string]time.Time),
		lastDialAt:         make(map[string]time.Time),
	}
	if opts.QUICPort > 0 {
		s.quicPort = opts.QUICPort
	}
	if opts.DiscoveryPort > 0 {
		s.discoveryPort = opts.DiscoveryPort
	}
	return s, nil
}

// Store exposes the underlying store for tests and the UI layer.
func (s *Service) Store() *store.Store { return s.store }

// Identity returns the local node identity (read-only use).
func (s *Service) Identity() *identity.Identity { return s.id }

// Events returns the notification channel consumed by the UI.
func (s *Service) Events() <-chan Event { return s.events }

func (s *Service) emit(ev Event) {
	select {
	case s.events <- ev:
	default:
		// UI events are hints; the UI also refreshes periodically, so dropping
		// under extreme backpressure is safe.
	}
}

// Start binds the QUIC listener and UDP discovery socket and starts all
// background loops.
func (s *Service) Start() error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.started {
		return nil
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())

	cfg := s.store.Config()
	if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
		s.log.Warn("cannot create download dir", "dir", cfg.DownloadDir, "err", err)
	}

	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: s.quicPort})
	if err != nil {
		return fmt.Errorf("监听 QUIC UDP 端口 %d 失败: %w", s.quicPort, err)
	}
	_ = sock.SetReadBuffer(4 << 20)
	_ = sock.SetWriteBuffer(4 << 20)
	ln, err := quic.Listen(sock, s.id.ServerTLSConfig(), makeQUICConfig())
	if err != nil {
		_ = sock.Close()
		return fmt.Errorf("启动 QUIC 监听失败: %w", err)
	}
	s.quicSocket = sock
	s.listener = ln
	s.wg.Add(1)
	go s.acceptLoop()

	if !s.disableDiscovery {
		if err := s.startDiscovery(); err != nil {
			_ = ln.Close()
			_ = sock.Close()
			s.cancel()
			return err
		}
	}

	s.wg.Add(1)
	go s.maintenanceLoop()
	s.wg.Add(1)
	go s.rangeScannerLoop()
	for i := 0; i < priorityProbeWorkers; i++ {
		s.wg.Add(1)
		go s.priorityProbeLoop()
	}
	s.wg.Add(1)
	go s.intranetAutoScanLoop()

	s.recoverPending()
	if removed := s.reconcilePersistedContacts(); removed > 0 {
		s.emit(Event{Type: EventPeers})
	}
	s.started = true
	return nil
}

// Stop shuts down listeners, connections and background goroutines.
func (s *Service) Stop() {
	s.startMu.Lock()
	if s.stopped {
		s.startMu.Unlock()
		return
	}
	s.stopped = true
	wasStarted := s.started
	s.startMu.Unlock()
	if !wasStarted {
		s.wgMu.Lock()
		s.wgClosed = true
		s.wgMu.Unlock()
		_ = s.store.Close()
		return
	}

	// Stop accepting new tracked work before cancel/Wait so WaitGroup.Add can
	// never race with Wait (and panic) under heavy reconnect/shutdown load.
	s.wgMu.Lock()
	s.wgClosed = true
	s.wgMu.Unlock()

	// Best-effort goodbye beacon while the socket is still usable.
	if s.discoveryConn() != nil {
		s.sendLeave()
	}
	s.cancel()
	// Close peer connections before the UDP socket so QUIC can actually emit
	// CONNECTION_CLOSE frames. Peers then notice our shutdown immediately
	// instead of waiting for the idle timeout.
	s.mu.Lock()
	conns := make([]*peerConn, 0, len(s.conns))
	for _, pc := range s.conns {
		conns = append(conns, pc)
	}
	s.mu.Unlock()
	for _, pc := range conns {
		pc.close()
	}
	if s.listener != nil {
		_ = s.listener.Close()
	}
	if s.quicSocket != nil {
		_ = s.quicSocket.Close()
	}
	if conn := s.discoveryConn(); conn != nil {
		_ = conn.Close()
		s.setDiscoveryConn(nil)
	}
	doneWg := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(doneWg)
	}()
	select {
	case <-doneWg:
	case <-time.After(5 * time.Second):
		s.log.Warn("service background goroutines did not finish within 5s; proceeding with shutdown")
	}
	_ = s.store.Close()
}

// Self returns local node details.
func (s *Service) Self() SelfInfo {
	cfg := s.store.Config()
	addrs := localIPv4s()
	for i, a := range addrs {
		addrs[i] = net.JoinHostPort(a, itoa(s.quicPort))
	}
	return SelfInfo{
		NodeID:          s.id.NodeID,
		Name:            cfg.Name,
		PublicKey:       identity.EncodePublicKey(s.id.Public),
		Addresses:       addrs,
		QUICPort:        s.quicPort,
		DiscoveryPort:   s.discoveryPort,
		DataDir:         s.store.Dir(),
		DownloadDir:     cfg.DownloadDir,
		AutoAcceptFiles: cfg.AutoAcceptFiles,
		Seeds:           append([]string(nil), cfg.Seeds...),
		DiscoveryActive: s.discoveryConn() != nil,
		Theme:           model.NormalizeTheme(cfg.Theme),
	}
}

// Peers returns persisted contacts merged with currently verified online
// neighbors (in-memory presence). Verified connections win over stored rows
// for nickname/endpoint and are never required to exist in contacts.json.
func (s *Service) Peers() []PeerView {
	stored := s.store.Contacts()
	s.mu.Lock()
	onlineConns := make([]*peerConn, 0, len(s.conns))
	for _, pc := range s.conns {
		if pc != nil && pc.verified.Load() {
			onlineConns = append(onlineConns, pc)
		}
	}
	s.mu.Unlock()

	online := make(map[string]bool, len(onlineConns))
	byID := make(map[string]model.Peer, len(stored)+len(onlineConns))
	for _, c := range stored {
		byID[c.ID] = c
	}
	now := time.Now().UnixMilli()
	for _, pc := range onlineConns {
		online[pc.nodeID] = true
		byID[pc.nodeID] = model.Peer{
			ID:        pc.nodeID,
			Name:      pc.name(),
			PublicKey: s.publicKeyFor(pc.nodeID),
			Addr:      pc.remoteAddr,
			LastSeen:  now,
		}
	}
	contacts := make([]model.Peer, 0, len(byID))
	for _, c := range byID {
		contacts = append(contacts, c)
	}
	sort.Slice(contacts, func(i, j int) bool {
		if contacts[i].Name != contacts[j].Name {
			return contacts[i].Name < contacts[j].Name
		}
		return contacts[i].ID < contacts[j].ID
	})
	contacts = dedupeContactsByEndpoint(contacts, online)
	out := make([]PeerView, 0, len(contacts))
	for _, c := range contacts {
		out = append(out, PeerView{ID: c.ID, Name: c.Name, PublicKey: c.PublicKey, Addr: c.Addr, LastSeen: c.LastSeen, Online: online[c.ID]})
	}
	return out
}

// Snapshot returns a consistent-enough copy for UI rendering.
func (s *Service) Snapshot() Snapshot {
	return Snapshot{Self: s.Self(), Peers: s.Peers(), Messages: s.store.Messages()}
}

// UpdateSettings persists user-editable settings and applies them live.
func (s *Service) UpdateSettings(name string, autoAccept bool, downloadDir string, seeds []string) error {
	return s.updateSettings(name, autoAccept, downloadDir, seeds, 0, false)
}

// UpdateSettingsWithPort persists the normal settings and a new default QUIC
// listening port in one config write. The active listener keeps its old port
// until the application restarts; callers must restart XChat right away so the
// new port takes effect. Name/download/seeds are still persisted together with
// the port, so a failed save never leaves only half of the form applied.
func (s *Service) UpdateSettingsWithPort(name string, autoAccept bool, downloadDir string, seeds []string, quicPort int) error {
	return s.updateSettings(name, autoAccept, downloadDir, seeds, quicPort, false)
}

// NeedsNicknameSetup reports whether this is a first run (or a launch after the
// user skipped the nickname window): the UI should show the nickname dialog.
func (s *Service) NeedsNicknameSetup() bool {
	return !s.store.Config().NicknameSet
}

// SetNickname explicitly sets the user's nickname from the first-run window or
// the 个人资料 dialog, marks the nickname as configured, and announces it to
// peers. It leaves file/network settings untouched.
func (s *Service) SetNickname(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("请输入昵称，好友会在聊天和名单中看到它。")
	}
	if utf8.RuneCountInString(name) > 40 {
		return fmt.Errorf("昵称最多 40 个字符。")
	}
	cfg := s.store.Config()
	return s.updateSettings(name, cfg.AutoAcceptFiles, cfg.DownloadDir, cfg.Seeds, 0, true)
}

func (s *Service) updateSettings(name string, autoAccept bool, downloadDir string, seeds []string, newPort int, markNicknameSet bool) error {
	oldSeeds := s.store.Config().Seeds
	cfg, err := s.store.UpdateConfig(func(c *model.Config) error {
		if newPort != 0 {
			if newPort < 1 || newPort > 65535 {
				return fmt.Errorf("默认端口范围是 1–65535")
			}
			if newPort == s.discoveryPort {
				return fmt.Errorf("默认端口不能与局域网发现端口 %d 相同", s.discoveryPort)
			}
			c.QUICPort = newPort
		}
		c.Name = name
		if markNicknameSet {
			c.NicknameSet = true
		}
		c.AutoAcceptFiles = autoAccept
		c.DownloadDir = downloadDir
		c.Seeds = append([]string(nil), seeds...)
		return nil
	})
	if err != nil {
		return err
	}
	s.recordRemovedRangeSubnets(oldSeeds, cfg.Seeds)
	if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
		return err
	}
	if newPort != 0 && newPort != s.quicPort {
		// The listener is bound to the old port until the process restarts.
		// Don't announce the old port or dial seeds with it in the meantime;
		// the restarted process will do all of that with the new configuration.
		s.emit(Event{Type: EventPeers})
		return nil
	}
	// Tell connected peers our new name, and announce it on the LAN.
	s.mu.Lock()
	conns := make([]*peerConn, 0, len(s.conns))
	for _, pc := range s.conns {
		if pc != nil && pc.verified.Load() {
			conns = append(conns, pc)
		}
	}
	s.mu.Unlock()
	for _, pc := range conns {
		pc.send(protocolEnvelopeProfile(cfg.Name))
	}
	if s.discoveryConn() != nil {
		go s.sendAnnounce()
	}
	hasRange := false
	for _, raw := range cfg.Seeds {
		if _, isRange := parseRangeSeed(raw, s.quicPort); isRange {
			hasRange = true
			continue
		}
		if addr := normalizeDialAddr(raw, s.quicPort); addr != "" {
			s.triggerDialNow(addr)
		}
	}
	if hasRange {
		s.wakeRangeScanner()
	}
	s.wakeDialer()
	s.emit(Event{Type: EventPeers})
	return nil
}

// SetTheme persists the UI colour theme ("dark" or "light") and nudges
// listeners to refresh. It is separate from UpdateSettings so existing callers
// and tests keep their signature.
func (s *Service) SetTheme(theme string) error {
	theme = model.NormalizeTheme(theme)
	if _, err := s.store.UpdateConfig(func(c *model.Config) error {
		c.Theme = theme
		return nil
	}); err != nil {
		return err
	}
	s.emit(Event{Type: EventPeers})
	return nil
}

// localIPv4s lists usable local IPv4 addresses.
func localIPv4s() []string {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() || ip4.IsUnspecified() {
				continue
			}
			s := ip4.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// recoverPending normalizes unfinished messages after a restart and restarts
// hashing/offering outgoing files.
func (s *Service) recoverPending() {
	var toHash []string
	var toOffer []string
	for _, m := range s.store.Messages() {
		if m.Recalled {
			continue
		}
		switch m.Kind {
		case model.KindText:
			if m.Direction == model.DirectionOut && (m.Status == "" || m.Status == "sent") {
				m.Status = model.TextPending
				_ = s.store.PutMessage(m, true)
			}
		case model.KindFile:
			if m.File == nil {
				continue
			}
			if m.Direction == model.DirectionOut {
				switch m.File.Status {
				case model.FilePreparing, model.FileWaiting, model.FileOffering, model.FileTransferring, model.FileVerifying:
					if _, err := os.Stat(m.File.SourcePath); err != nil {
						s.updateFileFields(m.ID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
							f.Status = model.FileFailed
							f.Error = "源文件已不存在"
						})
						continue
					}
					if m.File.SHA256 == "" {
						s.updateFileFields(m.ID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
							f.Status = model.FilePreparing
							f.Error = ""
							f.Bytes = 0
						})
						toHash = append(toHash, m.ID)
					} else {
						s.updateFileFields(m.ID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
							f.Status = model.FileWaiting
							f.Error = ""
							f.Bytes = 0
						})
						toOffer = append(toOffer, m.ID)
					}
				}
			} else {
				switch m.File.Status {
				case model.FileReceiving, model.FileWaitingData, model.FileAccepted:
					s.updateFileFields(m.ID, true, func(f *model.FileInfo, _ *model.ChatMessage) {
						if f.Status == model.FileReceiving {
							f.Status = model.FileWaitingData
						}
						f.Error = ""
					})
				case model.FileVerifying:
					s.updateFileFields(m.ID, true, func(f *model.FileInfo, _ *model.ChatMessage) { f.Status = model.FileWaitingData })
				}
			}
		}
	}
	for _, id := range toHash {
		s.goTracked(func() { s.prepareOutgoingFile(id) })
	}
	for _, id := range toOffer {
		s.goTracked(func() { s.maybeOfferFile(id) })
	}
}

func (s *Service) goTracked(fn func()) {
	s.wgMu.Lock()
	if s.wgClosed {
		s.wgMu.Unlock()
		return
	}
	select {
	case <-s.ctx.Done():
		s.wgMu.Unlock()
		return
	default:
	}
	s.wg.Add(1)
	s.wgMu.Unlock()
	go func() {
		defer s.wg.Done()
		fn()
	}()
}

// discoveryConn returns the UDP discovery socket without racing discovery
// startup/shutdown.
func (s *Service) discoveryConn() *net.UDPConn {
	s.udpMu.RLock()
	defer s.udpMu.RUnlock()
	return s.udp
}

func (s *Service) setDiscoveryConn(conn *net.UDPConn) {
	s.udpMu.Lock()
	s.udp = conn
	s.udpMu.Unlock()
}

func (s *Service) wakeDialer() {
	select {
	case s.dialWake <- struct{}{}:
	default:
	}
}

// Helpers shared by core files.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

var _ = ed25519.PublicKeySize
