package feiq

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"qingchat/internal/model"
)

// Tunables. The defaults are the production values; tests in this package may
// override the copies stored on an Engine before Start.
var (
	defaultSweepInterval     = 15 * time.Second
	defaultProbeBurst        = 256
	defaultPeerTTL           = 90 * time.Second
	defaultTickInterval      = 100 * time.Millisecond
	defaultTextRetryDelays   = []time.Duration{time.Second, 1500 * time.Millisecond, 2 * time.Second}
	defaultOfferTimeout      = 30 * time.Minute
	defaultDialTimeout       = 8 * time.Second
	defaultRequestTimeout    = 8 * time.Second
	defaultReadIdleTimeout   = 30 * time.Second
	defaultProgressFlush     = 300 * time.Millisecond
	defaultReceivedTTL       = 10 * time.Minute
	defaultMaxTextBytes      = 60000
	defaultBindRetryInterval = 3 * time.Second
)

type peerState struct {
	name     string
	host     string
	client   string
	lastSeen int64
	online   bool
	addr     string // ip:port currently used to reach this peer
}

type pendingText struct {
	msgID       string
	packetNo    string
	peerIP      string
	retriesSent int
	nextAt      time.Time
}

type offerKey struct {
	packetNo string // canonical decimal packet number of the offer SENDMSG
	fileID   string // canonical decimal file id ("0" for single-file offers)
}

type offer struct {
	msgID     string
	peerIP    string
	packetNo  string
	fileID    string
	path      string
	size      int64
	modTime   int64
	expiresAt time.Time
	acked     bool
}

// outPacket is one UDP datagram destined to an allowed peer IP.
type outPacket struct {
	ip   string
	data []byte
}

// Engine is the isolated FeiQ/IPMsg compatibility adapter.
//
// Locking order: opMu (lifecycle/actions) -> mu (state) -> fsMu (final
// destination naming). Network goroutines and transfer goroutines only take
// mu (and fsMu for finalising a download). mu is never held while waiting for
// goroutines, opMu is never taken blocking by a goroutine (the bind-retry loop
// only TryLocks it), and the Options.Targets provider is never called while mu
// is held.
type Engine struct {
	log *slog.Logger

	baseDir     string
	configPath  string
	historyPath string
	partsDir    string
	imagesDir   string

	events chan struct{}

	opMu sync.Mutex // serialises Start/Stop/ApplyConfig/SetNickname and user actions
	fsMu sync.Mutex // serialises unique-name reservation when saving downloads

	// Bind-retry loop state: retryStop is the stop channel of the active retry
	// goroutine (nil when none), protected by retryMu.
	retryMu   sync.Mutex
	retryStop chan struct{}
	retryWG   sync.WaitGroup

	mu sync.Mutex

	cfg      Config
	nickname string // sanitised, always non-empty; used as the User header and entry nickname
	host     string
	mac      string
	running  bool
	lastErr  string
	// promptDismissed mirrors the persisted 「不再提示」 choice for the
	// optional startup prompt; guarded by mu and kept out of Config so the
	// settings dialog stays just enabled+port.
	promptDismissed bool
	udp             *net.UDPConn
	tcp             *net.TCPListener
	targetsFn       func() []string
	autoAcceptFiles func() (bool, string)

	gen            int
	runCtx         context.Context
	cancel         context.CancelFunc
	transferCtx    context.Context
	transferCancel context.CancelFunc
	conns          map[net.Conn]struct{}
	wg             sync.WaitGroup

	peers       map[string]*peerState // keyed by canonical IPv4 literal
	targets     map[string]targetEntry
	targetOrder []string
	probeQueue  []string
	sweepStart  time.Time
	msgs        []*storedMessage
	msgIndex    map[string]*storedMessage
	pending     map[string]*pendingText
	offers      map[offerKey]*offer
	active      map[string]int // msgID -> number of byte-moving streams (download or upload-serve)
	received    map[string]time.Time
	images      map[string]*incomingImage // key: peerIP|imageID, incomplete assemblies
	imagesDone  map[string]time.Time      // completed image ids kept for duplicate suppression
	pktSeq      uint32
	idSeq       uint64

	dirtyProgress     bool
	lastProgressFlush time.Time

	// Per-engine copies of the tunables (see defaults above).
	sweepInterval     time.Duration
	probeBurst        int
	peerTTL           time.Duration
	tickInterval      time.Duration
	textRetryDelays   []time.Duration
	offerTimeout      time.Duration
	dialTimeout       time.Duration
	requestTimeout    time.Duration
	readIdleTimeout   time.Duration
	progressFlush     time.Duration
	receivedTTL       time.Duration
	maxTextBytes      int
	bindRetryInterval time.Duration
}

// New loads config and history and prepares the data directory. It never
// opens sockets or sends packets. A corrupt config falls back to defaults with
// a log warning rather than failing; only an unusable data directory is
// returned as an error.
func New(opts Options) (*Engine, error) {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = "."
	}
	baseDir := filepath.Join(dataDir, "feiq-compat")
	e := &Engine{
		log:               log,
		baseDir:           baseDir,
		configPath:        filepath.Join(baseDir, "config.json"),
		historyPath:       filepath.Join(baseDir, "history.jsonl"),
		partsDir:          filepath.Join(baseDir, "parts"),
		imagesDir:         filepath.Join(baseDir, "images"),
		events:            make(chan struct{}, 1),
		host:              localHostname(),
		targetsFn:         opts.Targets,
		autoAcceptFiles:   opts.AutoAcceptFiles,
		peers:             make(map[string]*peerState),
		targets:           make(map[string]targetEntry),
		msgIndex:          make(map[string]*storedMessage),
		pending:           make(map[string]*pendingText),
		offers:            make(map[offerKey]*offer),
		active:            make(map[string]int),
		received:          make(map[string]time.Time),
		images:            make(map[string]*incomingImage),
		imagesDone:        make(map[string]time.Time),
		conns:             make(map[net.Conn]struct{}),
		pktSeq:            uint32(time.Now().Unix()) & 0x7fffffff,
		sweepInterval:     defaultSweepInterval,
		probeBurst:        defaultProbeBurst,
		peerTTL:           defaultPeerTTL,
		tickInterval:      defaultTickInterval,
		textRetryDelays:   append([]time.Duration(nil), defaultTextRetryDelays...),
		offerTimeout:      defaultOfferTimeout,
		dialTimeout:       defaultDialTimeout,
		requestTimeout:    defaultRequestTimeout,
		readIdleTimeout:   defaultReadIdleTimeout,
		progressFlush:     defaultProgressFlush,
		receivedTTL:       defaultReceivedTTL,
		maxTextBytes:      defaultMaxTextBytes,
		bindRetryInterval: defaultBindRetryInterval,
	}
	if err := os.MkdirAll(e.partsDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建飞秋兼容数据目录失败：%w", err)
	}

	cfg, storedNick, promptDismissed := loadConfigDetails(e.configPath, log)
	e.cfg = cfg
	e.promptDismissed = promptDismissed

	if mac, ok := normalizeMAC(opts.MAC); ok {
		e.mac = mac
	} else {
		if strings.TrimSpace(opts.MAC) != "" {
			log.Warn("feiq compat: invalid MAC option, deriving one", "mac", opts.MAC)
		}
		e.mac = detectMAC()
	}

	nickname := storedNick
	explicitNick := sanitizeIdentity(opts.Nickname)
	if explicitNick != "" {
		nickname = explicitNick
	}
	if nickname == "" {
		nickname = defaultNickname()
	}
	e.nickname = nickname
	if explicitNick != "" && explicitNick != storedNick {
		// Remember the XChat nickname in the adapter's own config only.
		if err := writeConfigFileWithPrompt(e.configPath, cfg, nickname, promptDismissed); err != nil {
			log.Warn("feiq compat: persist nickname failed", "err", err)
		}
	}

	// Seed the allowed target map from the shared 好友与网段 provider. No
	// sockets are opened here.
	e.refreshTargets()

	loaded := loadHistory(e.historyPath, log)
	for _, sm := range loaded {
		e.msgs = append(e.msgs, sm)
		e.msgIndex[sm.ID] = sm
		if ip, ok := peerIPFromID(sm.PeerID); ok {
			e.peerLocked(ip)
		}
	}
	if len(e.msgs) > 0 {
		// Persist the recovered state (pending -> failed, normalised peer ids).
		e.saveHistoryLocked()
	}
	// Keep everything received in one folder: move legacy completed images
	// from the adapter's private images dir into XChat's download dir.
	e.migrateLegacyImages()
	// Upgrade completed LZW! images saved raw by older builds into PNG.
	e.migrateLegacyLZWImages()
	return e, nil
}

// Events returns a coalesced, size-one wake-up channel. It is never closed;
// sends are non-blocking so state updates never wait for the UI.
func (e *Engine) Events() <-chan struct{} { return e.events }

func (e *Engine) signal() {
	select {
	case e.events <- struct{}{}:
	default:
	}
}

// configSaveError logs the technical cause and returns a short Chinese message
// suitable for the settings dialog / LastError.
func (e *Engine) configSaveError(werr error) error {
	e.log.Warn("feiq compat: save config failed", "path", e.configPath, "err", werr)
	return errors.New("保存飞秋配置失败，请检查数据目录是否可写。")
}

// Config returns the active configuration.
func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// peerLocked returns the state for ip, creating an offline entry (history or
// first sighting) when absent. Caller holds e.mu.
func (e *Engine) peerLocked(ip string) *peerState {
	ps := e.peers[ip]
	if ps == nil {
		ps = &peerState{}
		e.peers[ip] = ps
	}
	if ent, ok := e.targets[ip]; ok {
		ps.addr = ent.addr
	}
	if ps.addr == "" {
		ps.addr = net.JoinHostPort(ip, strconv.Itoa(e.cfg.Port))
	}
	return ps
}

func (e *Engine) statusLocked() Status {
	st := Status{
		Enabled:   e.cfg.Enabled,
		Running:   e.running,
		Port:      e.cfg.Port,
		LastError: e.lastErr,
	}
	if e.cfg.Enabled {
		st.PeerCount = len(e.peers)
		if e.running {
			for _, ps := range e.peers {
				if ps.online {
					st.OnlineCount++
				}
			}
		}
	}
	return st
}

// Status returns a point-in-time status snapshot.
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.statusLocked()
}

// peerViewForLocked builds the public view for one peer IP. A peer without a
// learned nickname is shown as its IP address so multiple discovered peers
// stay distinguishable. Caller holds e.mu.
func (e *Engine) peerViewForLocked(ip string) Peer {
	ps := e.peers[ip]
	name, host, client := ip, ip, ""
	var lastSeen int64
	online := false
	addr := ""
	if ps != nil {
		if ps.name != "" {
			name = ps.name
		}
		if ps.host != "" {
			host = ps.host
		}
		client = ps.client
		lastSeen = ps.lastSeen
		online = e.running && ps.online
		addr = ps.addr
	}
	if ent, ok := e.targets[ip]; ok {
		addr = ent.addr
	}
	if addr == "" {
		addr = net.JoinHostPort(ip, strconv.Itoa(e.cfg.Port))
	}
	if name == "" {
		name = DefaultPeerName
	}
	return Peer{
		ID:       peerIDForIP(ip),
		Name:     name,
		Host:     host,
		Addr:     addr,
		LastSeen: lastSeen,
		Online:   online,
		Client:   client,
	}
}

// Snapshot returns the consistent UI view. While the adapter is disabled no
// peers or messages are exposed; when enabled every discovered/historical
// peer (online first, then most recently seen) and all history is returned.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	snap := Snapshot{Status: e.statusLocked()}
	if !e.cfg.Enabled {
		return snap
	}
	if len(e.peers) > 0 {
		snap.Peers = make([]Peer, 0, len(e.peers))
		for ip := range e.peers {
			snap.Peers = append(snap.Peers, e.peerViewForLocked(ip))
		}
		sort.Slice(snap.Peers, func(i, j int) bool {
			a, b := snap.Peers[i], snap.Peers[j]
			if a.Online != b.Online {
				return a.Online
			}
			if a.LastSeen != b.LastSeen {
				return a.LastSeen > b.LastSeen
			}
			return a.ID < b.ID
		})
	}
	snap.Messages = make([]*model.ChatMessage, 0, len(e.msgs))
	for _, sm := range e.msgs {
		snap.Messages = append(snap.Messages, sm.public())
	}
	return snap
}

func (e *Engine) newMsgIDLocked() string {
	for {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			e.idSeq++
			return fmt.Sprintf("%s%x-%x", MsgIDPrefix, time.Now().UnixNano(), e.idSeq)
		}
		id := MsgIDPrefix + hex.EncodeToString(b[:])
		if _, exists := e.msgIndex[id]; !exists {
			return id
		}
	}
}

func (e *Engine) nextPacketNoLocked() string {
	e.pktSeq++
	if e.pktSeq == 0 || e.pktSeq > 0x7fffffff {
		e.pktSeq = 1
	}
	return strconv.FormatUint(uint64(e.pktSeq), 10)
}

// buildPacketLocked allocates a new packet number and assembles a packet with
// the adapter's current identity.
func (e *Engine) buildPacketLocked(cmd uint32, extra []byte) []byte {
	return buildPacket(BuildVersionField(e.mac), e.nextPacketNoLocked(), e.nickname, e.host, cmd, extra)
}

func writeUDP(conn *net.UDPConn, addr *net.UDPAddr, data []byte) error {
	if conn == nil || addr == nil || addr.IP == nil {
		return errors.New("网络未就绪")
	}
	_, err := conn.WriteToUDP(data, addr)
	return err
}

// bindError carries a short, user-facing Chinese message while keeping the
// technical OS error available (via Unwrap) for the adapter log only. UI
// surfaces (LastError, ApplyConfig/Start return values) show Error(), never
// the raw "listen udp4 ... bind: ..." text.
type bindError struct {
	msg   string
	cause error
}

func (b *bindError) Error() string { return b.msg }
func (b *bindError) Unwrap() error { return b.cause }

func logCause(err error) error {
	if b, ok := err.(*bindError); ok && b.cause != nil {
		return b.cause
	}
	return err
}

// bindFailureMessage builds the user-facing bind error. The default FeiQ port
// is shared with the local FeiQ client, so the guidance is to fully exit FeiQ
// instead of suggesting a different port; other ports point at whichever
// program occupies them.
func bindFailureMessage(proto string, port int) string {
	if port == DefaultPort {
		return fmt.Sprintf("%s 端口 %d 无法绑定，可能本机飞秋正在运行；请先完全退出飞秋程序（包括托盘图标）后再试。", proto, port)
	}
	return fmt.Sprintf("%s 端口 %d 无法绑定，可能已被其他程序占用；请先关闭占用该端口的程序后再试。", proto, port)
}

// bindSockets binds both UDP and TCP on 0.0.0.0:port. If either fails, the
// other is closed and no goroutine is started, so a half-started adapter is
// never exposed. The returned error text is short Chinese suitable for the
// settings dialog; the underlying OS error is logged by the caller.
func bindSockets(port int) (*net.UDPConn, *net.TCPListener, error) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		return nil, nil, &bindError{
			msg:   bindFailureMessage("UDP", port),
			cause: err,
		}
	}
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		_ = udp.Close()
		return nil, nil, &bindError{
			msg:   bindFailureMessage("TCP", port),
			cause: err,
		}
	}
	_ = udp.SetReadBuffer(1 << 20)
	_ = udp.SetWriteBuffer(1 << 20)
	return udp, tcp, nil
}

// startNetworkLocked wires already-bound sockets into a new network session
// and launches its goroutines. e.mu must be held; the caller holds opMu.
func (e *Engine) startNetworkLocked(udp *net.UDPConn, tcp *net.TCPListener) {
	e.udp = udp
	e.tcp = tcp
	e.gen++
	e.running = true
	e.runCtx, e.cancel = context.WithCancel(context.Background())
	e.transferCtx, e.transferCancel = context.WithCancel(context.Background())
	e.conns = make(map[net.Conn]struct{})
	e.offers = make(map[offerKey]*offer)
	e.pending = make(map[string]*pendingText)
	e.active = make(map[string]int)
	e.received = make(map[string]time.Time)
	e.images = make(map[string]*incomingImage)
	e.imagesDone = make(map[string]time.Time)
	e.dirtyProgress = false
	e.lastProgressFlush = time.Time{}
	e.probeQueue = nil
	e.sweepStart = time.Time{}
	e.wg.Add(3)
	go e.udpLoop(e.runCtx, udp)
	go e.tcpLoop(e.runCtx, tcp)
	go e.housekeepingLoop(e.runCtx)
}

// detachNetworkLocked stops accepting/sending, cancels every loop, closes all
// sockets and tracked connections, and invalidates transfer generations. It
// does not wait; callers must release e.mu and call e.wg.Wait().
func (e *Engine) detachNetworkLocked() {
	e.gen++
	e.running = false
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	if e.transferCancel != nil {
		e.transferCancel()
		e.transferCancel = nil
	}
	if e.udp != nil {
		_ = e.udp.Close()
		e.udp = nil
	}
	if e.tcp != nil {
		_ = e.tcp.Close()
		e.tcp = nil
	}
	for c := range e.conns {
		_ = c.Close()
	}
	e.conns = make(map[net.Conn]struct{})
	e.runCtx = nil
	e.transferCtx = nil
}

// finalizeStoppedLocked transitions everything that was in flight when the
// network stopped to failed (keeping partial progress and parts for retry),
// marks every peer offline while keeping its learned name/host/history, resets
// transient registries and saves the conversation.
func (e *Engine) finalizeStoppedLocked() {
	for _, sm := range e.msgs {
		switch sm.Kind {
		case model.KindText:
			if sm.Direction == model.DirectionOut && sm.Status == model.TextPending {
				sm.Status = model.TextFailed
			}
		case model.KindFile:
			if sm.File == nil {
				continue
			}
			switch sm.File.Status {
			case model.FileOffering, model.FileTransferring, model.FileWaiting,
				model.FileVerifying, model.FileReceiving, model.FileAccepted,
				model.FileWaitingData, model.FilePreparing:
				sm.File.Status = model.FileFailed
				if sm.File.Error == "" {
					sm.File.Error = "传输已中断，请重试"
				}
			}
		}
	}
	for _, ps := range e.peers {
		ps.online = false
	}
	e.pending = make(map[string]*pendingText)
	e.offers = make(map[offerKey]*offer)
	e.active = make(map[string]int)
	e.dirtyProgress = false
	e.probeQueue = nil
	e.sweepStart = time.Time{}
	e.saveHistoryLocked()
}

// Start binds UDP+TCP and begins unicast discovery of the shared 「好友与网段」
// targets. When the adapter is disabled Start is a no-op returning nil. A bind
// failure leaves the adapter stopped (LastError records why), returns the
// friendly error, and schedules automatic retries so releasing the port (for
// example closing the FeiQ client that owned it) recovers without restarting
// XChat.
func (e *Engine) Start() error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	return e.startLocked(true)
}

// startLocked attempts to bind and start the network for an enabled config.
// Caller holds opMu. On a bind failure it records the error and schedules the
// bind-retry loop; a successful start cancels any pending retry and queues an
// immediate probe sweep.
func (e *Engine) startLocked(logFailure bool) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}
	cfg := e.cfg
	e.mu.Unlock()
	if !cfg.Enabled {
		return nil
	}
	udp, tcp, err := bindSockets(cfg.Port)
	if err != nil {
		e.mu.Lock()
		prevErr := e.lastErr
		newErr := err.Error()
		changed := prevErr != newErr
		e.lastErr = newErr
		if changed {
			e.signal()
		}
		e.mu.Unlock()
		if logFailure || changed {
			e.log.Warn("feiq compat: bind failed", "port", cfg.Port, "err", logCause(err))
		}
		e.scheduleBindRetry()
		return err
	}
	e.mu.Lock()
	e.lastErr = ""
	e.startNetworkLocked(udp, tcp)
	e.signal()
	e.mu.Unlock()
	if !logFailure {
		e.log.Info("feiq compat auto-started after port became available", "port", cfg.Port)
	}
	e.cancelBindRetry()
	e.startSweepNow()
	return nil
}

// scheduleBindRetry starts one background retry loop after a bind failure on an
// enabled config. Calling it again while a loop is active is a no-op. Caller
// holds opMu, so retryWG.Add never races with stopBindRetry's Wait.
func (e *Engine) scheduleBindRetry() {
	e.retryMu.Lock()
	if e.retryStop != nil {
		e.retryMu.Unlock()
		return
	}
	stop := make(chan struct{})
	e.retryStop = stop
	interval := e.bindRetryInterval
	if interval <= 0 {
		interval = defaultBindRetryInterval
	}
	e.retryWG.Add(1)
	e.retryMu.Unlock()
	go e.bindRetryLoop(stop, interval)
}

func (e *Engine) bindRetryLoop(stop <-chan struct{}, interval time.Duration) {
	defer e.retryWG.Done()
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
		}
		if e.retryBindOnce(stop) {
			return
		}
		timer.Reset(interval)
	}
}

// retryBindOnce attempts one Start while a retry loop is active. It uses
// TryLock so Stop/ApplyConfig (which hold opMu while cancelling and waiting for
// the retry loop) can never deadlock with it. It reports whether the loop
// should stop.
func (e *Engine) retryBindOnce(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
	}
	if !e.opMu.TryLock() {
		return false
	}
	defer e.opMu.Unlock()
	select {
	case <-stop:
		return true
	default:
	}
	e.mu.Lock()
	enabled := e.cfg.Enabled
	running := e.running
	e.mu.Unlock()
	if !enabled || running {
		return true
	}
	return e.startLocked(false) == nil
}

// cancelBindRetry stops a pending bind-retry loop without waiting. Caller holds
// opMu; safe to call from the retry goroutine itself (successful start).
func (e *Engine) cancelBindRetry() {
	e.retryMu.Lock()
	stop := e.retryStop
	e.retryStop = nil
	e.retryMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

// stopBindRetry cancels the retry loop and waits for its goroutine to exit.
// Caller holds opMu; safe because retry attempts only TryLock opMu.
func (e *Engine) stopBindRetry() {
	e.cancelBindRetry()
	e.retryWG.Wait()
}

// Stop is idempotent. On the first call it sends a unicast BR_EXIT to every
// online peer, stops every goroutine, closes sockets and connections, fails
// in-flight transfers while keeping partial progress, and persists history.
// Data is never deleted. Later calls do nothing.
func (e *Engine) Stop() {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.stopBindRetry()
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	bye := e.buildPacketLocked(CmdBrExit, buildEntryExtra(e.nickname))
	dsts := e.onlineTargetUDPLocked()
	conn := e.udp
	e.mu.Unlock()
	// Best effort, unicast to online peers only.
	for _, dst := range dsts {
		_ = writeUDP(conn, dst, bye)
	}
	e.mu.Lock()
	e.detachNetworkLocked()
	e.mu.Unlock()
	e.wg.Wait()
	e.mu.Lock()
	e.finalizeStoppedLocked()
	e.lastErr = ""
	e.signal()
	e.mu.Unlock()
}

// SetNickname updates the local nickname (used in the User header field and
// the BR_ENTRY/ANSENTRY extra). It is persisted to the adapter's own
// config.json and, when the adapter is running, announced to every online peer
// with one unicast BR_ENTRY each. Empty names are rejected.
func (e *Engine) SetNickname(name string) error {
	clean := sanitizeIdentity(name)
	if clean == "" {
		return errors.New("昵称不能为空")
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.mu.Lock()
	old := e.nickname
	if clean == old {
		e.mu.Unlock()
		return nil
	}
	cfg := e.cfg
	dismissed := e.promptDismissed
	e.nickname = clean
	e.mu.Unlock()
	if err := writeConfigFileWithPrompt(e.configPath, cfg, clean, dismissed); err != nil {
		e.log.Warn("feiq compat: persist nickname failed", "path", e.configPath, "err", err)
		e.mu.Lock()
		e.nickname = old
		e.mu.Unlock()
		return errors.New("保存昵称失败，请检查数据目录是否可写。")
	}
	var sendErr error
	e.mu.Lock()
	var pkt []byte
	var conn *net.UDPConn
	var dsts []*net.UDPAddr
	if e.running {
		pkt = e.buildPacketLocked(CmdBrEntry|OptFileAttach, buildEntryExtra(e.nickname))
		conn = e.udp
		dsts = e.onlineTargetUDPLocked()
	}
	e.signal()
	e.mu.Unlock()
	for _, dst := range dsts {
		if err := writeUDP(conn, dst, pkt); err != nil && sendErr == nil {
			sendErr = err
		}
	}
	if sendErr != nil {
		e.log.Warn("feiq compat: announce nickname failed", "err", sendErr)
		return errors.New("昵称已保存，但通知对端失败，请确认网络状态后重试。")
	}
	return nil
}

// ApplyConfig validates cfg and applies it atomically. On any failure the old
// configuration and running state are left in place and config.json is not
// written; on success the new config is persisted. Peers always come from the
// shared 「好友与网段」 provider, so only enabled/port live here. Disabling
// sends a unicast BR_EXIT to every online peer and stops the network; changing
// the port pre-binds the new sockets before touching the running session.
func (e *Engine) ApplyConfig(cfg Config) error {
	norm, err := validateConfig(cfg)
	if err != nil {
		e.mu.Lock()
		e.lastErr = err.Error()
		e.signal()
		e.mu.Unlock()
		return err
	}
	cfg = norm
	e.opMu.Lock()
	defer e.opMu.Unlock()

	e.mu.Lock()
	old := e.cfg
	nickname := e.nickname
	running := e.running
	dismissed := e.promptDismissed
	e.mu.Unlock()

	fail := func(err error) error {
		e.mu.Lock()
		e.lastErr = err.Error()
		e.signal()
		e.mu.Unlock()
		return err
	}

	// --- Disabled: persist first, then stop a running network. ------------
	if !cfg.Enabled {
		if werr := writeConfigFileWithPrompt(e.configPath, cfg, nickname, dismissed); werr != nil {
			return fail(e.configSaveError(werr))
		}
		if running {
			// Tell online peers (unicast only) that we are leaving before
			// the sockets are torn down.
			e.mu.Lock()
			bye := e.buildPacketLocked(CmdBrExit, buildEntryExtra(e.nickname))
			dsts := e.onlineTargetUDPLocked()
			conn := e.udp
			e.mu.Unlock()
			for _, dst := range dsts {
				_ = writeUDP(conn, dst, bye)
			}
			e.mu.Lock()
			e.detachNetworkLocked()
			e.mu.Unlock()
			e.wg.Wait()
			e.mu.Lock()
			e.finalizeStoppedLocked()
			e.mu.Unlock()
		}
		e.mu.Lock()
		e.cfg = cfg
		e.lastErr = ""
		e.signal()
		e.mu.Unlock()
		e.stopBindRetry()
		return nil
	}

	// --- Enabled on the same port while running: only persist. ------------
	if running && cfg.Port == old.Port {
		if werr := writeConfigFileWithPrompt(e.configPath, cfg, nickname, dismissed); werr != nil {
			return fail(e.configSaveError(werr))
		}
		e.mu.Lock()
		e.cfg = cfg
		e.lastErr = ""
		e.signal()
		e.mu.Unlock()
		e.stopBindRetry()
		return nil
	}

	// --- Need fresh sockets: pre-bind first so a failure leaves the old ----
	// --- configuration and running state untouched. -----------------------
	udp, tcp, berr := bindSockets(cfg.Port)
	if berr != nil {
		e.log.Warn("feiq compat: bind failed", "port", cfg.Port, "err", logCause(berr))
		return fail(berr)
	}
	if werr := writeConfigFileWithPrompt(e.configPath, cfg, nickname, dismissed); werr != nil {
		_ = udp.Close()
		_ = tcp.Close()
		return fail(e.configSaveError(werr))
	}
	if running {
		// Stop the old network and let its goroutines drain; the old listener
		// is released before the new session is wired in.
		e.mu.Lock()
		bye := e.buildPacketLocked(CmdBrExit, buildEntryExtra(e.nickname))
		dsts := e.onlineTargetUDPLocked()
		oldConn := e.udp
		e.mu.Unlock()
		for _, dst := range dsts {
			_ = writeUDP(oldConn, dst, bye)
		}
		e.mu.Lock()
		e.detachNetworkLocked()
		e.mu.Unlock()
		e.wg.Wait()
		e.mu.Lock()
		e.finalizeStoppedLocked()
		e.mu.Unlock()
	}
	e.mu.Lock()
	e.cfg = cfg
	e.lastErr = ""
	e.startNetworkLocked(udp, tcp)
	e.signal()
	e.mu.Unlock()
	e.stopBindRetry()
	e.startSweepNow()
	return nil
}

// --- inbound UDP -----------------------------------------------------------

func (e *Engine) udpLoop(ctx context.Context, conn *net.UDPConn) {
	defer e.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
			continue
		}
		if n <= 0 || src == nil {
			continue
		}
		e.handleUDPPacket(append([]byte(nil), buf[:n]...), src)
	}
}

// markPeerSeenLocked records that a valid packet from an allowed peer arrived.
// Any valid packet proves the peer is online and reveals its client flavour
// via the version field; entry-like packets also carry the nickname.
func (e *Engine) markPeerSeenLocked(pkt *packet, srcIP string, nowMs int64) bool {
	ps := e.peerLocked(srcIP)
	changed := false
	if !ps.online {
		ps.online = true
		changed = true
	}
	client := "ipmsg"
	if strings.Contains(pkt.Version, "_lbt") {
		client = "feiq"
	}
	if ps.client != client {
		ps.client = client
		changed = true
	}
	ps.lastSeen = nowMs

	base := pkt.base()
	entryLike := base == CmdAnsEntry || base == CmdBrEntry || base == CmdBrAbsence || base == CmdBrExit
	if entryLike {
		nick := strings.TrimSpace(strings.Trim(pkt.ExtraMain, "\x00"))
		if nick == "" {
			// Standard IPMsg clients may omit the nickname field and only put
			// the login name in the header; FeiQ's auxiliary packets carry
			// unrelated User values (e.g. "admin"), so only entry-like packets
			// are allowed to name the peer from the header.
			nick = strings.TrimSpace(pkt.User)
		}
		if nick != "" && ps.name != nick {
			ps.name = nick
			changed = true
		}
	}
	if host := strings.TrimSpace(pkt.Host); host != "" {
		if entryLike || ps.host == "" {
			if ps.host != host {
				ps.host = host
				changed = true
			}
		}
	}
	return changed
}

// handleUDPPacket processes one datagram. Only packets whose source IP is in
// the shared 「好友与网段」 target set and whose source port matches that
// target are considered; everything else is dropped silently, without any
// reply. Every reply is written to the matching allowed target address, never
// to an arbitrary source.
func (e *Engine) handleUDPPacket(data []byte, src *net.UDPAddr) {
	if src == nil || len(data) == 0 {
		return
	}
	srcV4 := src.IP.To4()
	if srcV4 == nil {
		return
	}
	srcIP := srcV4.String()
	e.mu.Lock()
	if !e.running || e.udp == nil {
		e.mu.Unlock()
		return
	}
	target, ok := e.targets[srcIP]
	if !ok || src.Port != target.port {
		e.mu.Unlock()
		return
	}
	pkt, err := parsePacket(data)
	if err != nil {
		e.mu.Unlock()
		return
	}
	now := time.Now()
	peerChanged := e.markPeerSeenLocked(pkt, srcIP, now.UnixMilli())
	msgChanged := false
	var completedImg *completedImage
	var autoFileIDs []string
	var sends []outPacket
	sendTo := func(ip string, b []byte) {
		if b != nil {
			sends = append(sends, outPacket{ip: ip, data: b})
		}
	}
	switch pkt.base() {
	case CmdBrEntry:
		// The peer announced itself: answer with a unicast ANSENTRY.
		sendTo(srcIP, e.buildPacketLocked(CmdAnsEntry|OptFileAttach, buildEntryExtra(e.nickname)))
	case CmdBrExit:
		if ps := e.peers[srcIP]; ps != nil && ps.online {
			ps.online = false
			peerChanged = true
		}
	case CmdGetInfo:
		// Version information reply; unicast to the requesting peer only.
		sendTo(srcIP, e.buildPacketLocked(CmdSendInfo, []byte(BuildVersionField(e.mac))))
	case CmdSendMsg:
		ack := false
		if pkt.has(OptFileAttach) {
			msgChanged, ack, autoFileIDs = e.handleIncomingFilesLocked(pkt, srcIP, now)
		} else {
			msgChanged, ack = e.handleIncomingTextLocked(pkt, srcIP, now)
		}
		if ack {
			sendTo(srcIP, e.buildRecvAckLocked(pkt.PacketNo))
		}
	case CmdRecvMsg:
		msgChanged = e.handleAckLocked(pkt, srcIP, now)
	case CmdReleaseFiles:
		msgChanged = e.handleReleaseLocked(pkt, srcIP, now)
	case CmdSendImage:
		completed, imgAck := e.handleImageFragmentLocked(pkt, srcIP, now)
		if completed != nil {
			completedImg = completed
		}
		if imgAck.ok {
			sendTo(srcIP, e.buildImageAckLocked(imgAck.id, imgAck.index))
		}
	default:
		// Any other valid packet from an allowed peer only refreshes presence.
	}
	if msgChanged {
		e.saveHistoryLocked()
	}
	if msgChanged || peerChanged || len(sends) > 0 {
		e.signal()
	}
	gen := e.gen
	e.mu.Unlock()
	if completedImg != nil {
		e.finishIncomingImage(completedImg)
	}
	for _, p := range sends {
		_ = e.writeUDPForPeerGen(gen, p.ip, p.data)
	}
	if len(autoFileIDs) > 0 {
		e.autoAcceptIncomingFiles(autoFileIDs)
	}
}

// autoAcceptIncomingFiles mirrors XChat's 「自动接收文件」 setting: when the
// provider says auto-accept is on and a download directory is configured, each
// newly offered FeiQ file is accepted immediately and downloaded like a manual
// click on 接收. Otherwise the messages stay pending_accept. Runs after e.mu
// is released because AcceptFile takes opMu and spawns a transfer.
func (e *Engine) autoAcceptIncomingFiles(ids []string) {
	if len(ids) == 0 || e.autoAcceptFiles == nil {
		return
	}
	auto, dir := e.autoAcceptFiles()
	dir = strings.TrimSpace(dir)
	if !auto || dir == "" {
		return
	}
	for _, id := range ids {
		if err := e.AcceptFile(id, dir); err != nil {
			e.log.Warn("feiq compat: auto-accept incoming file failed", "id", id, "err", err)
		}
	}
}

func (e *Engine) buildRecvAckLocked(origPacketNo string) []byte {
	return e.buildPacketLocked(CmdRecvMsg, []byte(origPacketNo))
}

func (e *Engine) receivedKey(srcIP, packetNo string) string {
	return srcIP + "|" + packetNo
}

// handleIncomingTextLocked stores one incoming text bubble for the source
// peer. Duplicate packet numbers from the same peer (a retransmission) are not
// stored again, but are still ACKed by the caller. Image-only messages and
// empty text are ignored.
func (e *Engine) handleIncomingTextLocked(pkt *packet, srcIP string, now time.Time) (msgChanged, ack bool) {
	ack = pkt.has(OptSendCheck)
	key := e.receivedKey(srcIP, pkt.PacketNo)
	if _, dup := e.received[key]; dup {
		return false, ack
	}
	e.received[key] = now
	text := cleanInboundText(pkt.ExtraMain)
	if text == "" {
		return false, ack
	}
	peerID := peerIDForIP(srcIP)
	sm := &storedMessage{
		ChatMessage: model.ChatMessage{
			ID:        e.newMsgIDLocked(),
			PeerID:    peerID,
			SenderID:  peerID,
			Direction: model.DirectionIn,
			Kind:      model.KindText,
			Text:      text,
			Timestamp: now.UnixMilli(),
			Read:      false,
		},
		PacketNo: pkt.PacketNo,
	}
	e.msgs = append(e.msgs, sm)
	e.msgIndex[sm.ID] = sm
	return true, ack
}

// handleIncomingFilesLocked turns one peer file offer into one incoming file
// message per regular file (directories are ignored). The initial status is
// pending_accept; nothing is downloaded until AcceptFile is called (or
// autoAcceptIncomingFiles does so when XChat's auto-accept setting is on). It
// returns the ids of the messages it created so the caller can auto-accept them
// after releasing the lock.
func (e *Engine) handleIncomingFilesLocked(pkt *packet, srcIP string, now time.Time) (msgChanged, ack bool, newIDs []string) {
	ack = pkt.has(OptSendCheck)
	key := e.receivedKey(srcIP, pkt.PacketNo)
	if _, dup := e.received[key]; dup {
		return false, ack, nil
	}
	e.received[key] = now
	entries := parseFileEntries(pkt.ExtraExtRaw, pkt.ExtraUTF8)
	if len(entries) == 0 {
		return false, ack, nil
	}
	peerID := peerIDForIP(srcIP)
	ts := now.UnixMilli()
	changed := false
	for _, ent := range entries {
		if !ent.isRegular() {
			continue
		}
		safeName := sanitizeFileName(ent.Name)
		sm := &storedMessage{
			ChatMessage: model.ChatMessage{
				ID:        e.newMsgIDLocked(),
				PeerID:    peerID,
				SenderID:  peerID,
				Direction: model.DirectionIn,
				Kind:      model.KindFile,
				Timestamp: ts,
				File: &model.FileInfo{
					Name: safeName,
					Size: ent.Size,
					// IPMsg attachment lists carry mtime in Unix seconds; the
					// shared model uses milliseconds since epoch.
					ModTime: wireMtimeToMillis(ent.MTime),
					Status:  model.FilePendingAccept,
				},
			},
			PacketNo: pkt.PacketNo,
			FileID:   ent.FileID,
		}
		e.msgs = append(e.msgs, sm)
		e.msgIndex[sm.ID] = sm
		changed = true
		newIDs = append(newIDs, sm.ID)
	}
	return changed, ack, newIDs
}

// wireMtimeToMillis converts the IPMsg wire mtime (Unix seconds) to the
// shared model's millisecond convention. Absurd values become 0.
func wireMtimeToMillis(sec int64) int64 {
	if sec <= 0 || sec > (1<<62)/1000 {
		return 0
	}
	return sec * 1000
}

// handleAckLocked marks a pending outgoing text as delivered, or refreshes the
// acceptance window of an outgoing file offer. Only ACKs from the peer the
// message was sent to count; late/unknown/foreign ACKs are ignored.
func (e *Engine) handleAckLocked(pkt *packet, srcIP string, now time.Time) bool {
	extra := strings.TrimSpace(strings.Trim(pkt.ExtraMain, "\x00"))
	if nul := strings.IndexByte(extra, 0); nul >= 0 {
		extra = strings.TrimSpace(extra[:nul])
	}
	if extra == "" {
		return false
	}
	changed := false
	for msgID, p := range e.pending {
		if p.packetNo != extra || p.peerIP != srcIP {
			continue
		}
		if sm := e.msgIndex[msgID]; sm != nil && sm.Kind == model.KindText {
			if sm.Status == model.TextPending {
				sm.Status = model.TextDelivered
				changed = true
			}
		}
		delete(e.pending, msgID)
	}
	for _, of := range e.offers {
		if of.packetNo == extra && of.peerIP == srcIP {
			// The peer confirmed receipt of the offer; a human may still take
			// a while to accept it, so restart the offer timeout from the ACK.
			of.acked = true
			of.expiresAt = now.Add(e.offerTimeout)
		}
	}
	return changed
}

// handleReleaseLocked handles a peer's RELEASEFILES: the matching outgoing
// offer (owned by that same peer) is cancelled (failed) unless bytes are
// flowing for it right now.
func (e *Engine) handleReleaseLocked(pkt *packet, srcIP string, now time.Time) bool {
	extra := strings.TrimSpace(strings.Trim(pkt.ExtraMain, "\x00"))
	if nul := strings.IndexByte(extra, 0); nul >= 0 {
		extra = strings.TrimSpace(extra[:nul])
	}
	if extra == "" {
		return false
	}
	fields := strings.Split(extra, ":")
	packetID := parseHexID(fields[0])
	if packetID == "" {
		return false
	}
	fileID := ""
	if len(fields) >= 2 && strings.TrimSpace(fields[1]) != "" {
		fileID = parseHexID(fields[1])
	}
	changed := false
	for key, of := range e.offers {
		if key.packetNo != packetID || of.peerIP != srcIP {
			continue
		}
		if fileID != "" && key.fileID != fileID {
			continue
		}
		if e.active[of.msgID] > 0 {
			// Never yank an offer while a TCP stream is already using it.
			continue
		}
		if sm := e.msgIndex[of.msgID]; sm != nil && sm.File != nil && sm.File.Status == model.FileOffering {
			sm.File.Status = model.FileFailed
			sm.File.Error = "对方已取消接收"
			changed = true
		}
		delete(e.offers, key)
	}
	return changed
}

// --- housekeeping: probes, text retries, offer timeouts, presence ----------

func (e *Engine) housekeepingLoop(ctx context.Context) {
	defer e.wg.Done()
	interval := e.tickInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			e.housekeepingTick(now)
		}
	}
}

func (e *Engine) housekeepingTick(now time.Time) {
	e.maybeRefreshAndScheduleSweep(now)

	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	changed := false
	if e.dirtyProgress && now.Sub(e.lastProgressFlush) >= e.progressFlush {
		e.saveHistoryLocked()
		e.lastProgressFlush = now
		e.dirtyProgress = false
	}
	var sends []outPacket

	// Text retries / expiry: resend the exact same packet number and text to
	// the same peer, up to len(textRetryDelays) retransmissions, then fail.
	for msgID, p := range e.pending {
		if now.Before(p.nextAt) {
			continue
		}
		sm := e.msgIndex[msgID]
		if sm == nil || sm.Status != model.TextPending {
			delete(e.pending, msgID)
			continue
		}
		if _, ok := e.targets[p.peerIP]; !ok {
			sm.Status = model.TextFailed
			delete(e.pending, msgID)
			changed = true
			continue
		}
		if p.retriesSent >= len(e.textRetryDelays) {
			sm.Status = model.TextFailed
			delete(e.pending, msgID)
			changed = true
			continue
		}
		sends = append(sends, outPacket{
			ip:   p.peerIP,
			data: buildPacket(BuildVersionField(e.mac), p.packetNo, e.nickname, e.host, CmdSendMsg|OptSendCheck, encodeOutbound(sm.Text)),
		})
		p.retriesSent++
		idx := p.retriesSent
		if idx >= len(e.textRetryDelays) {
			idx = len(e.textRetryDelays) - 1
		}
		p.nextAt = now.Add(e.textRetryDelays[idx])
	}

	// Outgoing file offers that were never accepted expire to failed.
	for key, of := range e.offers {
		if now.Before(of.expiresAt) {
			continue
		}
		delete(e.offers, key)
		sm := e.msgIndex[of.msgID]
		if sm != nil && sm.File != nil && sm.File.Status == model.FileOffering && e.active[of.msgID] == 0 {
			sm.File.Status = model.FileFailed
			sm.File.Error = "对方未接收文件（超时）"
			changed = true
		}
	}

	// Peers silent beyond peerTTL are shown offline (history and learned name
	// stay).
	if e.peerTTL > 0 {
		for _, ps := range e.peers {
			if ps.online && now.Sub(time.UnixMilli(ps.lastSeen)) > e.peerTTL {
				ps.online = false
				changed = true
			}
		}
	}

	// Probe burst: drain up to probeBurst queued targets with unicast BR_ENTRY
	// packets so large 「好友与网段」 ranges never flood the LAN in one burst.
	if len(e.probeQueue) > 0 {
		burst := e.probeBurst
		if burst <= 0 {
			burst = 1
		}
		probeIPs := make([]string, 0, burst)
		for len(e.probeQueue) > 0 && len(probeIPs) < burst {
			ip := e.probeQueue[0]
			e.probeQueue = e.probeQueue[1:]
			if _, ok := e.targets[ip]; ok {
				probeIPs = append(probeIPs, ip)
			}
		}
		if len(probeIPs) > 0 {
			entry := e.buildPacketLocked(CmdBrEntry|OptFileAttach, buildEntryExtra(e.nickname))
			for _, ip := range probeIPs {
				sends = append(sends, outPacket{ip: ip, data: entry})
			}
		}
	}

	for k, ts := range e.received {
		if now.Sub(ts) > e.receivedTTL {
			delete(e.received, k)
		}
	}
	e.sweepExpiredImagesLocked(now)
	if changed {
		e.saveHistoryLocked()
		e.signal()
	}
	gen := e.gen
	e.mu.Unlock()
	for _, p := range sends {
		_ = e.writeUDPForPeerGen(gen, p.ip, p.data)
	}
}

// MarkRead marks every inbound message of peerID as read and persists the
// change. It intentionally sends nothing to the FeiQ peer (no read receipts).
func (e *Engine) MarkRead(peerID string) {
	ip, ok := peerIPFromID(peerID)
	if !ok {
		return
	}
	peerID = PeerIDPrefix + ip
	e.mu.Lock()
	defer e.mu.Unlock()
	changed := false
	for _, sm := range e.msgs {
		if sm.PeerID == peerID && sm.Direction == model.DirectionIn && !sm.Read {
			sm.Read = true
			changed = true
		}
	}
	if changed {
		e.saveHistoryLocked()
		e.signal()
	}
}
