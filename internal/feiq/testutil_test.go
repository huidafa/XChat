package feiq

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"qingchat/internal/model"
)

const (
	testNickname = "测试员XChat"
	testMAC      = "02:11:22:33:44:55"
	testMACPlain = "021122334455"
	mockMAC      = "AABBCCDDEEFF"
	mockUser     = "13652"
	mockHost     = "HOST-FEIQ"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testVersion(mac string) string { return BuildVersionField(mac) }

func mockVersion() string { return BuildVersionField(mockMAC) }

// freePort finds a port currently free for both TCP and UDP on all interfaces.
func freePort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 100; i++ {
		ln, err := net.Listen("tcp4", "0.0.0.0:0")
		if err != nil {
			continue
		}
		port := ln.Addr().(*net.TCPAddr).Port
		pc, perr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", port))
		_ = ln.Close()
		if perr != nil {
			continue
		}
		_ = pc.Close()
		return port
	}
	t.Fatal("feiq test: could not find a free TCP+UDP port")
	return 0
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", timeout, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func tuneEngine(e *Engine) {
	e.tickInterval = 5 * time.Millisecond
	e.progressFlush = 10 * time.Millisecond
	e.textRetryDelays = []time.Duration{400 * time.Millisecond, 400 * time.Millisecond, 400 * time.Millisecond}
	e.offerTimeout = 3 * time.Second
	e.dialTimeout = 2 * time.Second
	e.requestTimeout = 2 * time.Second
	e.readIdleTimeout = 3 * time.Second
	// Periodic sweeps would emit extra BR_ENTRY probes and break expectUDP
	// ordering; tests that exercise rediscovey override this explicitly.
	e.sweepInterval = time.Hour
}

// newTestEngine creates a disabled engine over a fresh or given data dir and
// registers Stop cleanup. It has no candidate targets until one is injected.
func newTestEngine(t *testing.T, dataDir string, tune func(*Engine)) *Engine {
	t.Helper()
	return newTestEngineWithTargets(t, dataDir, nil, tune)
}

// newTestEngineWithTargets is newTestEngine with an explicit shared-target
// provider (each entry is "IP" or "IP:port" like Options.Targets).
func newTestEngineWithTargets(t *testing.T, dataDir string, targets []string, tune func(*Engine)) *Engine {
	t.Helper()
	if dataDir == "" {
		dataDir = t.TempDir()
	}
	opts := Options{DataDir: dataDir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname}
	if targets != nil {
		opts.Targets = func() []string { return targets }
	}
	e, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	if tune != nil {
		tune(e)
	}
	t.Cleanup(e.Stop)
	return e
}

// startTestEngine creates and enables an engine that targets mock, returning
// the engine and its listening port. It does not consume the initial BR_ENTRY.
func startTestEngine(t *testing.T, dataDir string, mock *mockPeer, tune func(*Engine)) (*Engine, int) {
	t.Helper()
	e := newTestEngineWithTargets(t, dataDir, []string{mock.target()}, tune)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig enable: %v", err)
	}
	if st := e.Status(); !st.Running || st.Port != port {
		t.Fatalf("unexpected status after enable: %+v", st)
	}
	return e, port
}

// snapshotPeer returns a copy of the snapshot peer with the given id.
func snapshotPeer(e *Engine, peerID string) *Peer {
	for _, p := range e.Snapshot().Peers {
		if p.ID == peerID {
			cp := p
			return &cp
		}
	}
	return nil
}

// waitPeer waits until the peer for ip satisfies cond and returns its view.
func waitPeer(t *testing.T, e *Engine, ip string, timeout time.Duration, what string, cond func(Peer) bool) Peer {
	t.Helper()
	var got Peer
	waitFor(t, timeout, what, func() bool {
		p := snapshotPeer(e, isPeerIDFor(ip))
		if p != nil && cond(*p) {
			got = *p
			return true
		}
		return false
	})
	return got
}

// --- mock FeiQ peer ---------------------------------------------------------

type udpIn struct {
	pkt *packet
	raw []byte
	src *net.UDPAddr
}

// mockPeer is a UDP+TCP endpoint bound to ip:port that impersonates the
// configured FeiQ target. It records every datagram received from the engine
// and queues accepted TCP connections for the test to drive.
type mockPeer struct {
	t      *testing.T
	ip     string
	port   int
	udp    *net.UDPConn
	tcpLn  *net.TCPListener
	udpCh  chan udpIn
	tcpCh  chan *net.TCPConn
	mu     sync.Mutex
	conns  []*net.TCPConn
	closed chan struct{}
	closeO sync.Once
}

func newMockPeer(t *testing.T, ip string) *mockPeer {
	t.Helper()
	ipAddr := net.ParseIP(ip)
	if ipAddr == nil {
		t.Fatalf("bad mock ip %q", ip)
	}
	var udp *net.UDPConn
	var tcpLn *net.TCPListener
	var port int
	for i := 0; i < 100; i++ {
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ipAddr, Port: 0})
		if err != nil {
			t.Fatalf("mock listen udp %s: %v", ip, err)
		}
		p := u.LocalAddr().(*net.UDPAddr).Port
		l, lerr := net.ListenTCP("tcp4", &net.TCPAddr{IP: ipAddr, Port: p})
		if lerr != nil {
			_ = u.Close()
			continue
		}
		udp, tcpLn, port = u, l, p
		break
	}
	if udp == nil || tcpLn == nil {
		t.Fatalf("mock: could not bind both UDP and TCP on %s", ip)
	}
	m := &mockPeer{
		t:      t,
		ip:     ip,
		port:   port,
		udp:    udp,
		tcpLn:  tcpLn,
		udpCh:  make(chan udpIn, 512),
		tcpCh:  make(chan *net.TCPConn, 32),
		closed: make(chan struct{}),
	}
	go m.udpLoop()
	go m.tcpLoop()
	t.Cleanup(m.close)
	return m
}

func (m *mockPeer) target() string { return net.JoinHostPort(m.ip, strconv.Itoa(m.port)) }

func (m *mockPeer) close() {
	m.closeO.Do(func() {
		close(m.closed)
		_ = m.udp.Close()
		_ = m.tcpLn.Close()
		m.mu.Lock()
		for _, c := range m.conns {
			_ = c.Close()
		}
		m.mu.Unlock()
	})
}

func (m *mockPeer) udpLoop() {
	buf := make([]byte, 65535)
	for {
		n, src, err := m.udp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		raw := append([]byte(nil), buf[:n]...)
		pkt, _ := parsePacket(raw)
		select {
		case m.udpCh <- udpIn{pkt: pkt, raw: raw, src: src}:
		default:
		}
	}
}

func (m *mockPeer) tcpLoop() {
	for {
		c, err := m.tcpLn.AcceptTCP()
		if err != nil {
			return
		}
		m.mu.Lock()
		m.conns = append(m.conns, c)
		m.mu.Unlock()
		select {
		case m.tcpCh <- c:
		case <-m.closed:
			return
		}
	}
}

// expectUDP waits for the next datagram the engine sent to the mock target.
func (m *mockPeer) expectUDP(t *testing.T, timeout time.Duration) udpIn {
	t.Helper()
	select {
	case in := <-m.udpCh:
		if in.pkt == nil {
			t.Fatalf("mock received malformed packet from engine: %q", in.raw)
		}
		return in
	case <-time.After(timeout):
		t.Fatalf("mock %s: timed out after %v waiting for a UDP packet from engine", m.target(), timeout)
		return udpIn{}
	}
}

// expectNoUDP asserts that no datagram reaches the target socket for d.
func (m *mockPeer) expectNoUDP(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case in := <-m.udpCh:
		t.Fatalf("unexpected UDP packet to target: %s", describePacket(in.pkt, in.raw))
	case <-time.After(d):
	}
}

func describePacket(pkt *packet, raw []byte) string {
	if pkt == nil {
		return fmt.Sprintf("malformed %q", raw)
	}
	return fmt.Sprintf("cmd=0x%X pkt=%s user=%q host=%q extra=%q ext=%q", pkt.Command, pkt.PacketNo, pkt.User, pkt.Host, pkt.ExtraMain, pkt.ExtraExt)
}

// sendToEngine writes a raw datagram from the mock target socket (source =
// target ip:port) to the engine's 0.0.0.0 listener.
func (m *mockPeer) sendRaw(t *testing.T, engPort int, raw []byte) {
	t.Helper()
	if _, err := m.udp.WriteToUDP(raw, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: engPort}); err != nil {
		t.Fatalf("mock send: %v", err)
	}
}

func (m *mockPeer) sendVersion(t *testing.T, engPort int, version, user, host, pktNo string, cmd uint32, extra []byte) {
	t.Helper()
	raw := buildPacket(version, pktNo, user, host, cmd, extra)
	m.sendRaw(t, engPort, raw)
}

func (m *mockPeer) send(t *testing.T, engPort int, pktNo string, cmd uint32, extra []byte) {
	t.Helper()
	m.sendVersion(t, engPort, mockVersion(), mockUser, mockHost, pktNo, cmd, extra)
}

func (m *mockPeer) sendAnsEntry(t *testing.T, engPort int, pktNo, nick, host, version string) {
	t.Helper()
	extra := append(encodeOutbound(nick), 0, 0)
	m.sendVersion(t, engPort, version, mockUser, host, pktNo, CmdAnsEntry|OptFileAttach|0x400000, extra)
}

func (m *mockPeer) sendText(t *testing.T, engPort int, pktNo, text string, extraCmd uint32) {
	t.Helper()
	m.send(t, engPort, pktNo, CmdSendMsg|OptSendCheck|extraCmd, encodeOutbound(text))
}

func (m *mockPeer) sendAck(t *testing.T, engPort int, origPktNo string) {
	t.Helper()
	m.send(t, engPort, "900001", CmdRecvMsg, []byte(origPktNo))
}

// handshake consumes the initial BR_ENTRY, validates it is a unicast lbt6
// entry to the target and answers with ANSENTRY so the engine becomes online.
func (m *mockPeer) handshake(t *testing.T, e *Engine, port int, nick, host string) {
	t.Helper()
	in := m.expectUDP(t, 3*time.Second)
	if in.pkt == nil || in.pkt.base() != CmdBrEntry {
		t.Fatalf("expected BR_ENTRY, got %s", describePacket(in.pkt, in.raw))
	}
	if in.pkt.Command != CmdBrEntry|OptFileAttach {
		t.Fatalf("BR_ENTRY command = 0x%X, want 0x%X", in.pkt.Command, CmdBrEntry|OptFileAttach)
	}
	if !strings.HasPrefix(in.pkt.Version, "1_lbt6_0#128#") {
		t.Fatalf("BR_ENTRY version %q is not lbt6", in.pkt.Version)
	}
	wantExtra := string(encodeOutbound(testNickname)) + "\x00\x00"
	if in.pkt.ExtraMain != testNickname || string(in.raw[len(in.raw)-len(wantExtra):]) != wantExtra {
		t.Fatalf("BR_ENTRY extra = %q (raw %q), want nickname %q + NUL + empty group + NUL", in.pkt.ExtraMain, in.raw, testNickname)
	}
	if in.pkt.User != testNickname {
		t.Fatalf("BR_ENTRY user = %q, want nickname %q", in.pkt.User, testNickname)
	}
	if in.src.Port != port {
		t.Fatalf("BR_ENTRY source port = %d, want engine port %d", in.src.Port, port)
	}
	if in.src.IP.String() != "127.0.0.1" {
		t.Fatalf("BR_ENTRY source ip = %s, want 127.0.0.1", in.src.IP)
	}
	m.sendAnsEntry(t, port, "1001", nick, host, mockVersion())
	waitPeer(t, e, m.ip, 3*time.Second, "peer online via ANSENTRY", func(p Peer) bool {
		return p.Online && p.Name == nick
	})
}

// expectNoTCP asserts that no TCP connection is accepted for d.
func (m *mockPeer) expectNoTCP(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case c := <-m.tcpCh:
		_ = c.Close()
		t.Fatalf("unexpected TCP connection to mock target")
	case <-time.After(d):
	}
}

// acceptFileServe is the result of serveFileAsync.
type acceptFileServe struct {
	req *fileRequest
	err error
}

type serveOpts struct {
	chunk        int
	delay        time.Duration
	failAfter    int // if > 0: only this many bytes are written, then the connection closes
	acceptWindow time.Duration
	// beforeWrite, when set, is called once after the request was read and
	// before the first byte is written.
	beforeWrite func()
}

// serveFileAsync accepts one TCP connection from the engine, reads its
// GETFILEDATA request and writes payload[offset:] (optionally slowly or only
// partially). The returned channel receives exactly one result.
func (m *mockPeer) serveFileAsync(payload []byte, opts serveOpts) <-chan acceptFileServe {
	ch := make(chan acceptFileServe, 1)
	window := opts.acceptWindow
	if window <= 0 {
		window = 3 * time.Second
	}
	go func() {
		var res acceptFileServe
		defer func() { ch <- res }()
		var conn *net.TCPConn
		select {
		case conn = <-m.tcpCh:
		case <-time.After(window):
			res.err = errors.New("timed out waiting for engine TCP connection")
			return
		case <-m.closed:
			res.err = errors.New("mock closed")
			return
		}
		defer conn.Close()
		req, err := readRequestFromEngine(conn, 3*time.Second)
		res.req = req
		if err != nil {
			res.err = err
			return
		}
		if req.offset < 0 || req.offset > int64(len(payload)) {
			res.err = fmt.Errorf("engine requested offset %d outside payload (%d)", req.offset, len(payload))
			return
		}
		data := payload[req.offset:]
		if opts.failAfter > 0 && opts.failAfter < len(data) {
			data = data[:opts.failAfter]
		}
		if opts.beforeWrite != nil {
			opts.beforeWrite()
		}
		chunk := opts.chunk
		if chunk <= 0 {
			chunk = 64 * 1024
		}
		for len(data) > 0 {
			n := chunk
			if n > len(data) {
				n = len(data)
			}
			if opts.delay > 0 {
				time.Sleep(opts.delay)
			}
			if err := writeAll(conn, data[:n]); err != nil {
				res.err = err
				return
			}
			data = data[n:]
		}
	}()
	return ch
}

// readRequestFromEngine reads one GETFILEDATA request from an engine-initiated
// TCP connection without requiring a newline or EOF.
func readRequestFromEngine(conn net.Conn, timeout time.Duration) (*fileRequest, error) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 1024)
	for {
		if req, st := parseFileRequest(buf, false); st == reqOK {
			return req, nil
		} else if st == reqInvalid {
			return nil, fmt.Errorf("invalid GETFILEDATA request: %q", buf)
		}
		n, err := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if len(buf) > 8192 {
				return nil, fmt.Errorf("request too large: %q", buf)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("reading request: %w (got %q)", err, buf)
		}
	}
}

// dialEngineAsTarget opens a TCP connection to the engine listener with the
// mock target's IP as the local address, as the FeiQ peer would.
func dialEngineAsTarget(t *testing.T, ip string, engPort int, timeout time.Duration) *net.TCPConn {
	t.Helper()
	d := net.Dialer{Timeout: timeout, LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
	c, err := d.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(engPort)))
	if err != nil {
		t.Fatalf("dial engine as %s: %v", ip, err)
	}
	tc := c.(*net.TCPConn)
	t.Cleanup(func() { _ = tc.Close() })
	return tc
}

// dialEngineFrom opens a TCP connection to the engine listener with an
// arbitrary source IP (used for non-target whitelist tests).
func dialEngineFrom(ip string, engPort int, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout, LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
	return d.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(engPort)))
}

// readUntilEOF reads everything from conn until the peer closes, with a deadline.
func readUntilEOF(t *testing.T, conn net.Conn, timeout time.Duration) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	data, err := io.ReadAll(conn)
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatalf("timed out reading from engine (got %d bytes)", len(data))
		}
		// Connection reset after close is expected on some platforms when the
		// server closes; the bytes read so far are still the result.
		if len(data) == 0 {
			return nil
		}
	}
	return data
}

// --- message helpers --------------------------------------------------------

func snapshotMessages(e *Engine) []*model.ChatMessage { return e.Snapshot().Messages }

// storedMessageByID returns a race-free copy of the adapter's internal record
// (including protocol metadata not exposed on model.ChatMessage).
func storedMessageByID(t *testing.T, e *Engine, id string) storedMessage {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	sm := e.msgIndex[id]
	if sm == nil {
		t.Fatalf("stored message %q not found", id)
	}
	cp := *sm
	if sm.File != nil {
		f := *sm.File
		cp.File = &f
	}
	return cp
}

func findMessage(t *testing.T, e *Engine, msgID string) *model.ChatMessage {
	t.Helper()
	for _, m := range e.Snapshot().Messages {
		if m != nil && m.ID == msgID {
			return m
		}
	}
	t.Fatalf("message %q not found in snapshot", msgID)
	return nil
}

func waitMessage(t *testing.T, e *Engine, msgID string, timeout time.Duration, what string, cond func(*model.ChatMessage) bool) *model.ChatMessage {
	t.Helper()
	var got *model.ChatMessage
	waitFor(t, timeout, what, func() bool {
		for _, m := range e.Snapshot().Messages {
			if m != nil && m.ID == msgID {
				if cond(m) {
					got = m
					return true
				}
				return false
			}
		}
		return false
	})
	return got
}

func isPeerIDFor(ip string) string { return PeerIDPrefix + ip }

// wireFileItem renders one attachment item without a trailing 0x07.
func wireFileItem(id, name string, size, mtime int64, attr uint32) string {
	return fmt.Sprintf("%s:%s:%x:%x:%x:", id, escapeFileName(name), size, mtime, attr)
}

// incomingFileExtra builds "label\0item\x07item\x07..." as the target would.
func incomingFileExtra(label string, items ...string) []byte {
	out := encodeOutbound(label)
	out = append(out, 0)
	for _, it := range items {
		out = append(out, encodeOutbound(it)...)
		out = append(out, 0x07)
	}
	return out
}

func readHistoryLines(t *testing.T, dataDir string) []string {
	t.Helper()
	data, err := os.ReadFile(testHistoryPath(dataDir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func testBaseDir(dataDir string) string { return filepath.Join(dataDir, "feiq-compat") }
func testHistoryPath(dataDir string) string {
	return filepath.Join(dataDir, "feiq-compat", "history.jsonl")
}
func testConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "feiq-compat", "config.json")
}
func testPartsDir(dataDir string) string {
	return filepath.Join(dataDir, "feiq-compat", "parts")
}

// listenUDP binds a raw UDP socket for whitelist tests.
func listenUDP(t *testing.T, addr string) *net.UDPConn {
	t.Helper()
	u, err := net.ListenUDP("udp4", mustResolveUDP(t, addr))
	if err != nil {
		t.Fatalf("listen udp %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = u.Close() })
	return u
}

func mustResolveUDP(t *testing.T, addr string) *net.UDPAddr {
	t.Helper()
	a, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		t.Fatalf("resolve udp %s: %v", addr, err)
	}
	return a
}

func sendRawFrom(t *testing.T, conn *net.UDPConn, dst string, raw []byte) {
	t.Helper()
	if _, err := conn.WriteToUDP(raw, mustResolveUDP(t, dst)); err != nil {
		t.Fatalf("send raw: %v", err)
	}
}

// expectNoDatagram asserts that conn receives nothing for d.
func expectNoDatagram(t *testing.T, conn *net.UDPConn, d time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(d))
	buf := make([]byte, 2048)
	n, src, err := conn.ReadFromUDP(buf)
	if err == nil {
		t.Fatalf("unexpected datagram to non-target socket from %v: %q", src, buf[:n])
	}
	if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("unexpected read error on non-target socket: %v", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
}

func drainEvents(e *Engine) {
	for {
		select {
		case <-e.Events():
		default:
			return
		}
	}
}

// parsedHistory decodes every line currently stored in history.jsonl.
func parsedHistory(t *testing.T, dataDir string) []*storedMessage {
	t.Helper()
	var out []*storedMessage
	for _, line := range readHistoryLines(t, dataDir) {
		var sm storedMessage
		if err := json.Unmarshal([]byte(line), &sm); err != nil {
			t.Fatalf("history line is not valid JSON: %v: %q", err, line)
		}
		out = append(out, &sm)
	}
	return out
}
