package feiq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"qingchat/internal/model"
)

// Compile-time pin of the UI-facing API contract plus the SetNickname
// extension.
type engineAPI interface {
	Start() error
	Stop()
	Events() <-chan struct{}
	Config() Config
	Status() Status
	Snapshot() Snapshot
	ApplyConfig(Config) error
	SendText(string, string) (*model.ChatMessage, error)
	SendFiles(string, []string) ([]*model.ChatMessage, error)
	AcceptFile(string, string) error
	RetryFile(string) error
	MarkRead(string)
	DeleteConversation(string) (int, error)
	SetNickname(string) error
}

var _ engineAPI = (*Engine)(nil)

func TestAPIContractFieldNames(t *testing.T) {
	// Keyed composite literals pin the exported field names/types.
	_ = Config{Enabled: false, Port: DefaultPort}
	_ = Peer{ID: "feiq:127.0.0.1", Name: "n", Host: "h", Addr: "127.0.0.1:1425", LastSeen: 1, Online: false, Client: "feiq"}
	_ = Status{Enabled: false, Running: false, Port: DefaultPort, LastError: "", PeerCount: 0, OnlineCount: 0}
	_ = Snapshot{Status: Status{}, Peers: nil, Messages: nil}
	_ = Options{DataDir: "", Logger: nil, MAC: "", Nickname: "", Targets: nil}
	snap := Snapshot{Status: Status{Port: 1}, Peers: []Peer{{ID: "x"}}, Messages: []*model.ChatMessage{{ID: "m"}}}
	if snap.Status.Port != 1 || len(snap.Peers) != 1 || len(snap.Messages) != 1 {
		t.Fatal("snapshot literal mismatch")
	}
	if DefaultPort != 1425 || PeerIDPrefix != "feiq:" || MsgIDPrefix != "feiqm-" {
		t.Fatalf("constants changed: %d %q %q", DefaultPort, PeerIDPrefix, MsgIDPrefix)
	}
}

func assertFriendlyBindError(t *testing.T, msg, proto string, port int) {
	t.Helper()
	wantPrefix := proto + " 端口 " + strconv.Itoa(port) + " 无法绑定"
	if !strings.Contains(msg, wantPrefix) {
		t.Fatalf("bind error %q is not the short Chinese message starting %q", msg, wantPrefix)
	}
	if port == DefaultPort {
		if !strings.Contains(msg, "飞秋") || !strings.Contains(msg, "完全退出飞秋程序") || !strings.Contains(msg, "托盘") {
			t.Fatalf("default-port bind error %q should tell the user to fully exit FeiQ", msg)
		}
	} else if !strings.Contains(msg, "占用") || !strings.Contains(msg, "关闭占用该端口的程序") {
		t.Fatalf("bind error %q should tell the user to close the program owning the port", msg)
	}
	for _, bad := range []string{"请换一个端口", "换一个端口", "更换端口"} {
		if strings.Contains(msg, bad) {
			t.Fatalf("bind error %q must not suggest changing the port", msg)
		}
	}
	lower := strings.ToLower(msg)
	for _, raw := range []string{"listen ", "bind:", "only one usage", "wsa", "socket address", "bindem", "access is denied"} {
		if strings.Contains(lower, raw) {
			t.Fatalf("bind error %q leaks raw OS error text %q", msg, raw)
		}
	}
}

func TestBindFailureMessageCopy(t *testing.T) {
	defaultMsg := bindFailureMessage("UDP", DefaultPort)
	if !strings.Contains(defaultMsg, "可能本机飞秋正在运行") || !strings.Contains(defaultMsg, "完全退出飞秋程序") {
		t.Fatalf("default port copy = %q", defaultMsg)
	}
	other := bindFailureMessage("TCP", 2400)
	if !strings.Contains(other, "关闭占用该端口的程序") {
		t.Fatalf("other port copy = %q", other)
	}
	for _, msg := range []string{defaultMsg, other} {
		for _, bad := range []string{"请换一个端口", "换一个端口", "更换端口"} {
			if strings.Contains(msg, bad) {
				t.Fatalf("bind copy %q must not suggest changing port", msg)
			}
		}
	}
}

func TestStartBindFailuresAreUserFacingAndReleasePorts(t *testing.T) {
	t.Run("TCP occupied", func(t *testing.T) {
		mock := newMockPeer(t, "127.0.0.1")
		blocker, err := net.Listen("tcp4", "0.0.0.0:0")
		if err != nil {
			t.Fatalf("blocker: %v", err)
		}
		port := blocker.Addr().(*net.TCPAddr).Port
		dir := t.TempDir()
		e := newTestEngineWithTargets(t, dir, []string{mock.target()}, nil)
		cfg := Config{Enabled: true, Port: port}

		err = e.ApplyConfig(cfg)
		if err == nil {
			t.Fatalf("ApplyConfig succeeded on occupied TCP port %d", port)
		}
		assertFriendlyBindError(t, err.Error(), "TCP", port)
		st := e.Status()
		if st.Running || st.Enabled || st.Port != DefaultPort || st.LastError != err.Error() {
			t.Fatalf("status after failed enable = %+v", st)
		}
		if got := e.Config(); got != (Config{Enabled: false, Port: DefaultPort}) {
			t.Fatalf("failed ApplyConfig changed Config(): %+v", got)
		}
		if gotCfg, _ := loadConfig(testConfigPath(dir), testLogger()); gotCfg != (Config{Enabled: false, Port: DefaultPort}) {
			t.Fatalf("failed ApplyConfig persisted a new config: %+v", gotCfg)
		}
		// The UDP socket bound before TCP failed must have been closed.
		u, uerr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", port))
		if uerr != nil {
			t.Fatalf("UDP port %d leaked after TCP bind failure: %v", port, uerr)
		}
		_ = u.Close()
		mock.expectNoUDP(t, 80*time.Millisecond)

		// After the blocker goes away the same config applies cleanly.
		_ = blocker.Close()
		if err := e.ApplyConfig(cfg); err != nil {
			t.Fatalf("ApplyConfig after release: %v", err)
		}
		st = e.Status()
		if !st.Running || st.LastError != "" {
			t.Fatalf("status after successful enable = %+v", st)
		}
		entry := mock.expectUDP(t, 2*time.Second)
		if entry.pkt.base() != CmdBrEntry || entry.pkt.Command != CmdBrEntry|OptFileAttach {
			t.Fatalf("BR_ENTRY after enable = %s", describePacket(entry.pkt, entry.raw))
		}
		if entry.src.Port != port {
			t.Fatalf("BR_ENTRY source port = %d, want %d", entry.src.Port, port)
		}
		if _, serr := os.Stat(testConfigPath(dir)); serr != nil {
			t.Fatalf("successful enable did not persist config.json: %v", serr)
		}
	})

	t.Run("UDP occupied", func(t *testing.T) {
		mock := newMockPeer(t, "127.0.0.1")
		blocker, err := net.ListenPacket("udp4", "0.0.0.0:0")
		if err != nil {
			t.Fatalf("blocker: %v", err)
		}
		port := blocker.LocalAddr().(*net.UDPAddr).Port
		dir := t.TempDir()
		e := newTestEngineWithTargets(t, dir, []string{mock.target()}, nil)
		cfg := Config{Enabled: true, Port: port}

		err = e.ApplyConfig(cfg)
		if err == nil {
			t.Fatalf("ApplyConfig succeeded on occupied UDP port %d", port)
		}
		assertFriendlyBindError(t, err.Error(), "UDP", port)
		st := e.Status()
		if st.Running || st.Enabled || st.Port != DefaultPort || st.LastError != err.Error() {
			t.Fatalf("status after failed enable = %+v", st)
		}
		// TCP must not have been left bound either (bind order is UDP first, so
		// this also proves no partial state was installed).
		l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
		if lerr != nil {
			t.Fatalf("TCP port %d leaked after UDP bind failure: %v", port, lerr)
		}
		_ = l.Close()
		if gotCfg, _ := loadConfig(testConfigPath(dir), testLogger()); gotCfg != (Config{Enabled: false, Port: DefaultPort}) {
			t.Fatalf("failed ApplyConfig persisted a new config: %+v", gotCfg)
		}
		mock.expectNoUDP(t, 80*time.Millisecond)

		_ = blocker.Close()
		if err := e.ApplyConfig(cfg); err != nil {
			t.Fatalf("ApplyConfig after release: %v", err)
		}
		entry := mock.expectUDP(t, 2*time.Second)
		if entry.pkt.base() != CmdBrEntry {
			t.Fatalf("expected BR_ENTRY, got %s", describePacket(entry.pkt, entry.raw))
		}
		if st := e.Status(); !st.Running || st.LastError != "" {
			t.Fatalf("status after successful enable = %+v", st)
		}
	})

	t.Run("Start with persisted enabled config", func(t *testing.T) {
		mock := newMockPeer(t, "127.0.0.1")
		blocker, err := net.Listen("tcp4", "0.0.0.0:0")
		if err != nil {
			t.Fatalf("blocker: %v", err)
		}
		port := blocker.Addr().(*net.TCPAddr).Port
		dir := t.TempDir()
		if werr := writeConfigFile(testConfigPath(dir), Config{Enabled: true, Port: port}, "启动者"); werr != nil {
			t.Fatalf("seed config: %v", werr)
		}
		e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Targets: func() []string { return []string{mock.target()} }})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		tuneEngine(e)
		t.Cleanup(e.Stop)
		if cfg := e.Config(); !cfg.Enabled || cfg.Port != port {
			t.Fatalf("loaded config = %+v", cfg)
		}
		startErr := e.Start()
		if startErr == nil {
			t.Fatalf("Start succeeded on occupied port %d", port)
		}
		assertFriendlyBindError(t, startErr.Error(), "TCP", port)
		st := e.Status()
		if st.Running || !st.Enabled || st.LastError != startErr.Error() {
			t.Fatalf("status after failed Start = %+v", st)
		}
		// A disabled-looking bind failure must not have sent BR_ENTRY.
		mock.expectNoUDP(t, 80*time.Millisecond)
		_ = blocker.Close()
		if err := e.Start(); err != nil {
			t.Fatalf("Start after release: %v", err)
		}
		st = e.Status()
		if !st.Running || st.LastError != "" {
			t.Fatalf("status after successful Start = %+v", st)
		}
		entry := mock.expectUDP(t, 2*time.Second)
		if entry.pkt.base() != CmdBrEntry || entry.pkt.User != "启动者" {
			t.Fatalf("BR_ENTRY after Start = %s", describePacket(entry.pkt, entry.raw))
		}
		if entry.src.Port != port {
			t.Fatalf("BR_ENTRY source port = %d, want %d", entry.src.Port, port)
		}
	})
}

func TestApplyConfigRollbackPortOccupied(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, portA := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, portA, "飞秋同事", mockHost)

	// Some state that must survive a failed ApplyConfig.
	first, err := e.SendText("feiq:127.0.0.1", "回滚前的消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	mock.sendAck(t, portA, sent.pkt.PacketNo)
	waitMessage(t, e, first.ID, 2*time.Second, "delivered before rollback", func(m *model.ChatMessage) bool { return m.Status == model.TextDelivered })
	mock.sendText(t, portA, "8301", "回滚前的入站消息", 0)
	_ = mock.expectUDP(t, 2*time.Second)
	waitFor(t, 2*time.Second, "incoming stored", func() bool { return len(e.Snapshot().Messages) == 2 })

	oldCfg := e.Config()
	oldCfgBytes, rerr := os.ReadFile(testConfigPath(dir))
	if rerr != nil {
		t.Fatalf("read config before: %v", rerr)
	}
	oldStatus := e.Status()
	if !oldStatus.Running || oldStatus.OnlineCount != 1 {
		t.Fatalf("precondition status = %+v", oldStatus)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || !p.Online || p.Name != "飞秋同事" {
		t.Fatalf("precondition peer = %+v", p)
	}

	// Occupy a second port for TCP (UDP stays free, so the rollback must also
	// close the UDP socket the engine managed to bind first).
	portB := freePort(t)
	blocker, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portB))
	if err != nil {
		t.Fatalf("blocker on %d: %v", portB, err)
	}
	defer blocker.Close()

	applyErr := e.ApplyConfig(Config{Enabled: true, Port: portB})
	if applyErr == nil {
		t.Fatalf("ApplyConfig to occupied port %d succeeded", portB)
	}
	assertFriendlyBindError(t, applyErr.Error(), "TCP", portB)

	if got := e.Config(); got != oldCfg {
		t.Fatalf("Config changed after failed ApplyConfig: %+v, want %+v", got, oldCfg)
	}
	st := e.Status()
	if !st.Running || !st.Enabled || st.Port != portA || st.LastError != applyErr.Error() {
		t.Fatalf("status after failed ApplyConfig = %+v", st)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || !p.Online || p.Name != "飞秋同事" || p.Client != "feiq" {
		t.Fatalf("peer state lost on failed ApplyConfig: %+v", p)
	}
	newCfgBytes, rerr := os.ReadFile(testConfigPath(dir))
	if rerr != nil || !bytes.Equal(newCfgBytes, oldCfgBytes) {
		t.Fatalf("config.json changed on failed ApplyConfig: %q (err %v)", newCfgBytes, rerr)
	}
	// Failed attempt may not leak the pre-bound UDP socket on portB.
	u, uerr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", portB))
	if uerr != nil {
		t.Fatalf("UDP port %d leaked by failed ApplyConfig: %v", portB, uerr)
	}
	_ = u.Close()
	// The old session is fully alive on portA.
	uA, uAerr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", portA))
	if uAerr == nil {
		_ = uA.Close()
		t.Fatalf("old UDP port %d was released by failed ApplyConfig", portA)
	}
	if got := len(e.Snapshot().Messages); got != 2 {
		t.Fatalf("messages changed on failed ApplyConfig: %d", got)
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	second, err := e.SendText("feiq:127.0.0.1", "回滚后仍经旧端口发送")
	if err != nil {
		t.Fatalf("SendText after rollback: %v", err)
	}
	sent2 := mock.expectUDP(t, 2*time.Second)
	if sent2.pkt.base() != CmdSendMsg || sent2.src.Port != portA {
		t.Fatalf("post-rollback send = %s from port %d, want SENDMSG from %d", describePacket(sent2.pkt, sent2.raw), sent2.src.Port, portA)
	}
	mock.sendAck(t, portA, sent2.pkt.PacketNo)
	waitMessage(t, e, second.ID, 2*time.Second, "post-rollback delivery", func(m *model.ChatMessage) bool { return m.Status == model.TextDelivered })
	mock.sendText(t, portA, "8302", "回滚后仍经旧端口接收", 0)
	ack := mock.expectUDP(t, 2*time.Second)
	if ack.pkt.ExtraMain != "8302" {
		t.Fatalf("post-rollback ACK = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "post-rollback incoming", func() bool { return len(e.Snapshot().Messages) == 4 })

	// Release the blocker: the same change now commits via a port restart,
	// sending BR_EXIT from the old socket and BR_ENTRY from the new one.
	_ = blocker.Close()
	if err := e.ApplyConfig(Config{Enabled: true, Port: portB}); err != nil {
		t.Fatalf("ApplyConfig after release: %v", err)
	}
	st = e.Status()
	if !st.Running || !st.Enabled || st.Port != portB || st.LastError != "" {
		t.Fatalf("status after committed port change = %+v", st)
	}
	// After a port restart the peer is offline again until it answers; its
	// learned name stays.
	if st.OnlineCount != 0 || st.PeerCount != 1 {
		t.Fatalf("status after port restart = %+v", st)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || p.Online || p.Name != "飞秋同事" || p.Client != "feiq" {
		t.Fatalf("peer state after port restart = %+v", p)
	}
	var sawBye, sawEntry bool
	for i := 0; i < 2; i++ {
		in := mock.expectUDP(t, 2*time.Second)
		switch in.pkt.base() {
		case CmdBrExit:
			sawBye = true
			if in.src.Port != portA {
				t.Fatalf("BR_EXIT came from port %d, want old port %d", in.src.Port, portA)
			}
		case CmdBrEntry:
			sawEntry = true
			if in.src.Port != portB || in.pkt.Command != CmdBrEntry|OptFileAttach {
				t.Fatalf("BR_ENTRY = %s from port %d, want port %d", describePacket(in.pkt, in.raw), in.src.Port, portB)
			}
		default:
			t.Fatalf("unexpected packet during port change: %s", describePacket(in.pkt, in.raw))
		}
	}
	if !sawBye || !sawEntry {
		t.Fatalf("port change packets: bye=%v entry=%v", sawBye, sawEntry)
	}
	if got := e.Config(); got != (Config{Enabled: true, Port: portB}) {
		t.Fatalf("Config after commit = %+v", got)
	}
	// Old port released, new port bound, config.json reflects the new port.
	if l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portA)); lerr != nil {
		t.Fatalf("old TCP port %d still bound after port change: %v", portA, lerr)
	} else {
		_ = l.Close()
	}
	if l, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portB)); err == nil {
		_ = l.Close()
		t.Fatalf("new TCP port %d not bound after port change", portB)
	}
	loadedCfg, _ := loadConfig(testConfigPath(dir), testLogger())
	if loadedCfg != (Config{Enabled: true, Port: portB}) {
		t.Fatalf("persisted config after commit = %+v", loadedCfg)
	}
	// History survived the restart with failed/recovered in-flight states.
	msgs := e.Snapshot().Messages
	if len(msgs) != 4 {
		t.Fatalf("messages after port change = %d, want 4", len(msgs))
	}
	if msgs[0].Status != model.TextDelivered || msgs[2].Status != model.TextDelivered || msgs[3].Text != "回滚后仍经旧端口接收" || msgs[1].Text != "回滚前的入站消息" {
		t.Fatalf("history not preserved across port change: %+v", msgs)
	}
	// New session works.
	mock.sendAnsEntry(t, portB, "8401", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "online on new port", func(p Peer) bool { return p.Online })
	third, err := e.SendText("feiq:127.0.0.1", "新端口发送")
	if err != nil {
		t.Fatalf("SendText on new port: %v", err)
	}
	sent3 := mock.expectUDP(t, 2*time.Second)
	if sent3.src.Port != portB || sent3.pkt.base() != CmdSendMsg {
		t.Fatalf("send on new port = %s from %d", describePacket(sent3.pkt, sent3.raw), sent3.src.Port)
	}
	mock.sendAck(t, portB, sent3.pkt.PacketNo)
	waitMessage(t, e, third.ID, 2*time.Second, "delivered on new port", func(m *model.ChatMessage) bool { return m.Status == model.TextDelivered })

	// A failed port change must leave the running session untouched.
	portC := freePort(t)
	blockerC, berr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portC))
	if berr != nil {
		t.Fatalf("blocker C: %v", berr)
	}
	defer blockerC.Close()
	cfgBefore := e.Config()
	statusBefore := e.Status()
	cfgBytesBefore, _ := os.ReadFile(testConfigPath(dir))
	cErr := e.ApplyConfig(Config{Enabled: true, Port: portC})
	if cErr == nil {
		t.Fatal("ApplyConfig(occupied port C) succeeded")
	}
	assertFriendlyBindError(t, cErr.Error(), "TCP", portC)
	if got := e.Config(); got != cfgBefore {
		t.Fatalf("Config changed by failed port change: %+v", got)
	}
	st = e.Status()
	if !st.Running || st.Port != portB || st.OnlineCount != statusBefore.OnlineCount {
		t.Fatalf("status after failed port change = %+v (before %+v)", st, statusBefore)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || p.Name != "飞秋同事" || p.Online != (statusBefore.OnlineCount > 0) {
		t.Fatalf("peer after failed port change = %+v", p)
	}
	if cfgBytesAfter, _ := os.ReadFile(testConfigPath(dir)); !bytes.Equal(cfgBytesAfter, cfgBytesBefore) {
		t.Fatalf("config.json changed by failed port change")
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
}

func TestApplyConfigConfigWriteFailureRollsBack(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, portA := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, portA, "飞秋同事", mockHost)

	// Make config.json un-writable by pointing the adapter at a directory as
	// its destination: the atomic rename must fail.
	blockedDir := filepath.Join(t.TempDir(), "not-a-file")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	e.configPath = blockedDir
	portB := freePort(t)
	err := e.ApplyConfig(Config{Enabled: true, Port: portB})
	if err == nil {
		t.Fatal("ApplyConfig succeeded although config.json cannot be written")
	}
	if !strings.Contains(err.Error(), "保存飞秋配置失败") {
		t.Fatalf("config write error is not the short Chinese message: %q", err)
	}
	lower := strings.ToLower(err.Error())
	for _, raw := range []string{"rename", "access is denied", "the system cannot", "permission denied", "directory", "not-a-file", "\\"} {
		if strings.Contains(lower, raw) {
			t.Fatalf("config write error leaks technical detail %q: %q", raw, err)
		}
	}
	if got := e.Config(); got.Port != portA || !got.Enabled {
		t.Fatalf("Config changed by failed write: %+v", got)
	}
	st := e.Status()
	if !st.Running || st.Port != portA || st.LastError != err.Error() || st.OnlineCount != 1 {
		t.Fatalf("status after failed config write = %+v", st)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || !p.Online || p.Name != "飞秋同事" {
		t.Fatalf("peer after failed config write = %+v", p)
	}
	// Pre-bound new sockets were released; old session still works.
	if l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portB)); lerr != nil {
		t.Fatalf("new TCP port %d leaked after config write failure: %v", portB, lerr)
	} else {
		_ = l.Close()
	}
	u, uerr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", portB))
	if uerr != nil {
		t.Fatalf("new UDP port %d leaked after config write failure: %v", portB, uerr)
	}
	_ = u.Close()
	mock.expectNoUDP(t, 80*time.Millisecond)
	m, serr := e.SendText("feiq:127.0.0.1", "写配置失败后旧会话仍可用")
	if serr != nil {
		t.Fatalf("SendText after failed config write: %v", serr)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	if sent.src.Port != portA {
		t.Fatalf("post-failure send came from port %d, want %d", sent.src.Port, portA)
	}
	mock.sendAck(t, portA, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered after failed config write", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
	// Restore a writable path: the same change now succeeds.
	e.configPath = testConfigPath(dir)
	if err := e.ApplyConfig(Config{Enabled: true, Port: portB}); err != nil {
		t.Fatalf("ApplyConfig after restoring config path: %v", err)
	}
	if st := e.Status(); !st.Running || st.Port != portB || st.LastError != "" {
		t.Fatalf("status after successful retry = %+v", st)
	}
}

func TestApplyConfigValidation(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Targets: func() []string { return []string{mock.target()} }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	t.Cleanup(e.Stop)
	port := freePort(t)
	bad := []Config{
		{Enabled: true, Port: 0},
		{Enabled: true, Port: -1},
		{Enabled: true, Port: 65536},
		{Enabled: false, Port: 0},
		{Enabled: false, Port: -1},
	}
	for i, cfg := range bad {
		if err := e.ApplyConfig(cfg); err == nil {
			t.Errorf("case %d: ApplyConfig(%+v) succeeded", i, cfg)
			continue
		}
		if got := e.Config(); got != (Config{Enabled: false, Port: DefaultPort}) {
			t.Fatalf("case %d: invalid ApplyConfig changed Config: %+v", i, got)
		}
		st := e.Status()
		if st.Running || st.Enabled {
			t.Fatalf("case %d: invalid ApplyConfig changed running state: %+v", i, st)
		}
	}
	if _, serr := os.Stat(testConfigPath(dir)); !os.IsNotExist(serr) {
		t.Fatalf("invalid ApplyConfig wrote config.json (err=%v)", serr)
	}
	mock.expectNoUDP(t, 80*time.Millisecond)

	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("valid ApplyConfig: %v", err)
	}
	if got := e.Config(); got != (Config{Enabled: true, Port: port}) {
		t.Fatalf("normalised config = %+v", got)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.src.Port != port {
		t.Fatalf("BR_ENTRY after valid apply = %s", describePacket(entry.pkt, entry.raw))
	}
	mock.sendAnsEntry(t, port, "8501", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "online", func(p Peer) bool { return p.Online })

	// Invalid updates while running leave the session untouched.
	before := e.Status()
	cfgBefore := e.Config()
	cfgBytesBefore, _ := os.ReadFile(testConfigPath(dir))
	if err := e.ApplyConfig(Config{Enabled: true, Port: 70000}); err == nil {
		t.Fatal("ApplyConfig with invalid port while running succeeded")
	}
	if got := e.Config(); got != cfgBefore {
		t.Fatalf("Config changed by invalid running update: %+v", got)
	}
	after := e.Status()
	if !after.Running || after.Port != port || after.LastError == "" || after.OnlineCount != before.OnlineCount {
		t.Fatalf("status changed by invalid running update: %+v (before %+v)", after, before)
	}
	if p := snapshotPeer(e, "feiq:127.0.0.1"); p == nil || !p.Online || p.Name != "飞秋同事" {
		t.Fatalf("peer changed by invalid running update: %+v", p)
	}
	if cfgBytesAfter, _ := os.ReadFile(testConfigPath(dir)); !bytes.Equal(cfgBytesAfter, cfgBytesBefore) {
		t.Fatalf("config.json changed by invalid running update")
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	// The running session still works.
	m, serr := e.SendText("feiq:127.0.0.1", "无效更新后发送")
	if serr != nil {
		t.Fatalf("SendText after invalid update: %v", serr)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	mock.sendAck(t, port, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
}

func TestDisableHidesAndReenableRestores(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)
	mock.sendText(t, port, "8601", "保留的历史消息", 0)
	_ = mock.expectUDP(t, 2*time.Second)
	waitFor(t, 2*time.Second, "history message", func() bool { return len(e.Snapshot().Messages) == 1 })
	originalID := e.Snapshot().Messages[0].ID

	// Disable: unicast BR_EXIT to online peers only, snapshot becomes empty, config persisted.
	if err := e.ApplyConfig(Config{Enabled: false, Port: port}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit || bye.pkt.Command != CmdBrExit {
		t.Fatalf("disable bye = %s", describePacket(bye.pkt, bye.raw))
	}
	if bye.src.Port != port {
		t.Fatalf("disable bye from port %d, want %d", bye.src.Port, port)
	}
	st := e.Status()
	if st.Enabled || st.Running || st.Port != port || st.OnlineCount != 0 || st.LastError != "" {
		t.Fatalf("status after disable = %+v", st)
	}
	snap := e.Snapshot()
	if len(snap.Peers) != 0 || len(snap.Messages) != 0 || snap.Status.Enabled || snap.Status.Running {
		t.Fatalf("disabled snapshot not empty: %+v", snap)
	}
	mock.expectNoUDP(t, 100*time.Millisecond)
	// Stop is a no-op after disable; nothing else is sent.
	e.Stop()
	mock.expectNoUDP(t, 80*time.Millisecond)
	// Start is a no-op while disabled.
	if err := e.Start(); err != nil {
		t.Fatalf("Start while disabled after disable: %v", err)
	}
	mock.expectNoUDP(t, 80*time.Millisecond)
	// Sockets are released.
	if l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port)); lerr != nil {
		t.Fatalf("port not released by disable: %v", lerr)
	} else {
		_ = l.Close()
	}
	// Persisted config says disabled; history is kept on disk.
	cfgOnDisk, _ := loadConfig(testConfigPath(dir), testLogger())
	if cfgOnDisk != (Config{Enabled: false, Port: port}) {
		t.Fatalf("persisted disabled config = %+v", cfgOnDisk)
	}
	if lines := parsedHistory(t, dir); len(lines) != 1 || lines[0].ID != originalID {
		t.Fatalf("history lost on disable: %+v", lines)
	}
	// While disabled, send/accept/retry are refused.
	if _, err := e.SendText("feiq:127.0.0.1", "禁用时发送"); err == nil {
		t.Fatal("SendText succeeded while disabled")
	}
	if err := e.RetryFile(originalID); err == nil {
		t.Fatal("RetryFile succeeded while disabled")
	}
	if err := e.AcceptFile(originalID, t.TempDir()); err == nil {
		t.Fatal("AcceptFile succeeded while disabled")
	}

	// Re-enable: BR_ENTRY, history visible again, peer offline until ANSENTRY.
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.src.Port != port {
		t.Fatalf("re-enable entry = %s", describePacket(entry.pkt, entry.raw))
	}
	st = e.Status()
	if !st.Enabled || !st.Running || st.Port != port || st.OnlineCount != 0 || st.PeerCount != 1 {
		t.Fatalf("status after re-enable = %+v", st)
	}
	snap = e.Snapshot()
	if len(snap.Peers) != 1 || snap.Peers[0].ID != "feiq:127.0.0.1" || snap.Peers[0].Name != "飞秋同事" || snap.Peers[0].Online {
		t.Fatalf("peer after re-enable = %+v", snap.Peers)
	}
	if len(snap.Messages) != 1 || snap.Messages[0].ID != originalID || snap.Messages[0].Text != "保留的历史消息" || snap.Messages[0].PeerID != "feiq:127.0.0.1" {
		t.Fatalf("history not restored after re-enable: %+v", snap.Messages)
	}
	// Full handshake and messaging work again.
	mock.sendAnsEntry(t, port, "8602", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "online after re-enable", func(p Peer) bool { return p.Online })
	m, err := e.SendText("feiq:127.0.0.1", "重新启用后的消息")
	if err != nil {
		t.Fatalf("SendText after re-enable: %v", err)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	if sent.pkt.base() != CmdSendMsg || sent.src.Port != port {
		t.Fatalf("send after re-enable = %s", describePacket(sent.pkt, sent.raw))
	}
	mock.sendAck(t, port, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered after re-enable", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
	if got := len(e.Snapshot().Messages); got != 2 {
		t.Fatalf("messages after re-enable = %d, want 2", got)
	}
}

func TestSharedTargetsRefreshKeepsHistoryPerPeer(t *testing.T) {
	mockA := newMockPeer(t, "127.0.0.1")
	mockB := newMockPeer(t, "127.0.0.2")
	dir := t.TempDir()
	var tmu sync.Mutex
	targetList := []string{mockA.target()}
	provider := func() []string {
		tmu.Lock()
		defer tmu.Unlock()
		return append([]string(nil), targetList...)
	}
	setTargets := func(list ...string) {
		tmu.Lock()
		targetList = list
		tmu.Unlock()
	}
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname, Targets: provider})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	t.Cleanup(e.Stop)
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	mockA.handshake(t, e, port, "旧目标", mockHost)

	// State before the shared targets change: a delivered outgoing text, an
	// incoming text and an unaccepted outgoing offer owned by peer A.
	outText, err := e.SendText("feiq:127.0.0.1", "发给旧目标")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	sent := mockA.expectUDP(t, 2*time.Second)
	mockA.sendAck(t, port, sent.pkt.PacketNo)
	waitMessage(t, e, outText.ID, 2*time.Second, "delivered to A", func(m *model.ChatMessage) bool { return m.Status == model.TextDelivered })
	mockA.sendText(t, port, "8701", "来自旧目标的问候", 0)
	_ = mockA.expectUDP(t, 2*time.Second)
	waitFor(t, 2*time.Second, "incoming from A", func() bool { return len(e.Snapshot().Messages) == 2 })
	local := filepath.Join(t.TempDir(), "发给旧目标的文件.bin")
	writeTestFile(t, local, patternBytes(25_000, 41))
	fileMsgs, err := e.SendFiles("feiq:127.0.0.1", []string{local})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	_ = mockA.expectUDP(t, 2*time.Second) // offer to A

	// 「好友与网段」 changed: only B remains. The next sweep refreshes the
	// allowed targets, marks A offline and probes B.
	setTargets(mockB.target())
	e.startSweepNow()
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "A offline after targets change", func(p Peer) bool { return !p.Online })
	entry := mockB.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.pkt.Command != CmdBrEntry|OptFileAttach || entry.src.Port != port {
		t.Fatalf("BR_ENTRY to new target = %s from %d", describePacket(entry.pkt, entry.raw), entry.src.Port)
	}
	if entry.pkt.User != testNickname || entry.pkt.ExtraMain != testNickname {
		t.Fatalf("BR_ENTRY identity to new target = %s", describePacket(entry.pkt, entry.raw))
	}
	st := e.Status()
	if !st.Running || !st.Enabled || st.Port != port || st.LastError != "" || st.OnlineCount != 0 || st.PeerCount != 1 {
		t.Fatalf("status after targets change = %+v", st)
	}

	// Old target no longer reaches the engine: no reply, no message.
	mockA.sendText(t, port, "8703", "旧目标还在发消息", 0)
	mockA.sendAnsEntry(t, port, "8704", "旧目标", mockHost, mockVersion())
	mockA.expectNoUDP(t, 120*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	if got := len(e.Snapshot().Messages); got != 3 {
		t.Fatalf("old target message was stored: %d messages", got)
	}
	if _, err := e.SendText("feiq:127.0.0.1", "旧目标不在好友与网段中"); err == nil {
		t.Fatal("SendText to peer outside shared targets succeeded")
	}
	// A's unaccepted offer can no longer be pulled: its IP is not allowed.
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("8702", storedMessageByID(t, e, fileMsgs[0].ID).PacketNo, "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("old-target offer still served %d bytes after targets change", len(data))
	}

	// B handshakes and messages flow only to B; A's history stays attached to
	// A and is never re-associated.
	mockB.sendAnsEntry(t, port, "8705", "新目标", "HOST-B", mockVersion())
	waitPeer(t, e, "127.0.0.2", 2*time.Second, "online with B", func(p Peer) bool {
		return p.Online && p.Name == "新目标" && p.Client == "feiq"
	})
	m, err := e.SendText("feiq:127.0.0.2", "发给新目标")
	if err != nil {
		t.Fatalf("SendText to B: %v", err)
	}
	toB := mockB.expectUDP(t, 2*time.Second)
	if toB.pkt.base() != CmdSendMsg || toB.src.Port != port || toB.pkt.ExtraMain != "发给新目标" {
		t.Fatalf("send to B = %s from %d", describePacket(toB.pkt, toB.raw), toB.src.Port)
	}
	mockA.expectNoUDP(t, 100*time.Millisecond)
	mockB.sendAck(t, port, toB.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered by B", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
	mockB.sendText(t, port, "8706", "来自新目标", 0)
	ack := mockB.expectUDP(t, 2*time.Second)
	if ack.pkt.ExtraMain != "8706" {
		t.Fatalf("ACK to B = %s", describePacket(ack.pkt, ack.raw))
	}
	waitFor(t, 2*time.Second, "incoming from B", func() bool { return len(e.Snapshot().Messages) == 5 })
	snap := e.Snapshot()
	if len(snap.Peers) != 2 {
		t.Fatalf("peers after B discovery = %+v", snap.Peers)
	}
	for i, msg := range snap.Messages {
		wantPeer := "feiq:127.0.0.1"
		if i >= 3 {
			wantPeer = "feiq:127.0.0.2"
		}
		if msg.PeerID != wantPeer {
			t.Fatalf("message %d peer = %q, want %q (history must not be reassigned)", i, msg.PeerID, wantPeer)
		}
	}

	// Persisted config carries only enabled/port.
	if cfg, _ := loadConfig(testConfigPath(dir), testLogger()); cfg != (Config{Enabled: true, Port: port}) {
		t.Fatalf("persisted config after targets change = %+v", cfg)
	}
	e.Stop()
	_ = mockB.expectUDP(t, 2*time.Second) // BR_EXIT to online peer B only
	reloaded, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC})
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	tuneEngine(reloaded)
	t.Cleanup(reloaded.Stop)
	if cfg := reloaded.Config(); cfg.Port != port || !cfg.Enabled {
		t.Fatalf("reloaded config = %+v", cfg)
	}
	rs := reloaded.Snapshot()
	if len(rs.Messages) != 5 || len(rs.Peers) != 2 {
		t.Fatalf("reloaded snapshot = peers %+v messages %d", rs.Peers, len(rs.Messages))
	}
}

func TestPortChangeKeepsPeersAndRebinds(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, portA := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, portA, "飞秋同事", mockHost)
	m, err := e.SendText("feiq:127.0.0.1", "换端口的测试消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	mock.sendAck(t, portA, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "delivered before port change", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })

	portB := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: portB}); err != nil {
		t.Fatalf("ApplyConfig port change: %v", err)
	}
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit || bye.src.Port != portA {
		t.Fatalf("old bye = %s from %d, want BR_EXIT from old port %d", describePacket(bye.pkt, bye.raw), bye.src.Port, portA)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.src.Port != portB {
		t.Fatalf("new entry = %s from %d, want BR_ENTRY from new port %d", describePacket(entry.pkt, entry.raw), entry.src.Port, portB)
	}
	st := e.Status()
	if !st.Running || st.Port != portB || st.OnlineCount != 0 || st.LastError != "" {
		t.Fatalf("status after port change = %+v", st)
	}
	// Old sockets released, new sockets bound.
	if l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portA)); lerr != nil {
		t.Fatalf("old TCP port still bound: %v", lerr)
	} else {
		_ = l.Close()
	}
	if u, uerr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", portA)); uerr != nil {
		t.Fatalf("old UDP port still bound: %v", uerr)
	} else {
		_ = u.Close()
	}
	if l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", portB)); lerr == nil {
		_ = l.Close()
		t.Fatalf("new TCP port not bound")
	}
	mock.sendAnsEntry(t, portB, "8802", "飞秋同事", "HOST-B", mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "online on new port", func(p Peer) bool { return p.Online && p.Name == "飞秋同事" })
	if len(e.Snapshot().Messages) != 1 || e.Snapshot().Messages[0].PeerID != "feiq:127.0.0.1" || e.Snapshot().Messages[0].Status != model.TextDelivered {
		t.Fatalf("messages after port change = %+v", e.Snapshot().Messages)
	}
	m2, err := e.SendText("feiq:127.0.0.1", "新端口发送")
	if err != nil {
		t.Fatalf("SendText on new port: %v", err)
	}
	toMock := mock.expectUDP(t, 2*time.Second)
	if toMock.pkt.base() != CmdSendMsg || toMock.src.Port != portB {
		t.Fatalf("send on new port = %s from %d", describePacket(toMock.pkt, toMock.raw), toMock.src.Port)
	}
	mock.sendAck(t, portB, toMock.pkt.PacketNo)
	waitMessage(t, e, m2.ID, 2*time.Second, "delivered via new port", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
	if cfg, _ := loadConfig(testConfigPath(dir), testLogger()); cfg != (Config{Enabled: true, Port: portB}) {
		t.Fatalf("persisted config = %+v", cfg)
	}
}

func TestStopIdempotentSocketsGoroutinesAndRestart(t *testing.T) {
	before := runtime.NumGoroutine()
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
		eng.textRetryDelays = []time.Duration{5 * time.Second, 5 * time.Second, 5 * time.Second}
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	// Leave one pending text retry and one unaccepted outgoing offer in flight.
	textMsg, err := e.SendText("feiq:127.0.0.1", "停止时仍未确认的消息")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	_ = mock.expectUDP(t, 2*time.Second) // SENDMSG, deliberately not ACKed
	local := filepath.Join(t.TempDir(), "停止时未接收的文件.bin")
	writeTestFile(t, local, patternBytes(10_000, 51))
	fileMsgs, err := e.SendFiles("feiq:127.0.0.1", []string{local})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	_ = mock.expectUDP(t, 2*time.Second) // file offer
	fileMsg := fileMsgs[0]

	// Stop: unicast BR_EXIT to target, no other packets, state saved.
	e.Stop()
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit || bye.pkt.Command != CmdBrExit || bye.src.Port != port || bye.pkt.User != testNickname {
		t.Fatalf("Stop bye = %s from %d, want BR_EXIT from %d", describePacket(bye.pkt, bye.raw), bye.src.Port, port)
	}
	st := e.Status()
	if !st.Enabled || st.Running || st.OnlineCount != 0 || st.LastError != "" {
		t.Fatalf("status after Stop = %+v", st)
	}
	snap := e.Snapshot()
	if len(snap.Peers) != 1 || snap.Peers[0].Online || snap.Peers[0].Name != "飞秋同事" || len(snap.Messages) != 2 {
		t.Fatalf("snapshot after Stop = %+v", snap)
	}
	if tm := snap.Messages[0]; tm.ID != textMsg.ID || tm.Status != model.TextFailed {
		t.Fatalf("pending text after Stop = %+v", tm)
	}
	if fm := snap.Messages[1]; fm.ID != fileMsg.ID || fm.File.Status != model.FileFailed || fm.File.Error == "" || fm.File.Bytes != 0 {
		t.Fatalf("offering file after Stop = %+v", fm.File)
	}
	// Stop is idempotent: no more packets, same state, no failure.
	e.Stop()
	e.Stop()
	mock.expectNoUDP(t, 150*time.Millisecond)
	if snap2 := e.Snapshot(); len(snap2.Peers) != 1 || snap2.Peers[0].Online || len(snap2.Messages) != 2 || snap2.Messages[0].Status != model.TextFailed || snap2.Messages[1].File.Status != model.FileFailed {
		t.Fatalf("state changed by repeated Stop: %+v", snap2)
	}
	// History persisted with terminal states (nothing left pending/offering).
	lines := parsedHistory(t, dir)
	if len(lines) != 2 || lines[0].Status != model.TextFailed || lines[1].File == nil || lines[1].File.Status != model.FileFailed || lines[1].File.Error == "" {
		t.Fatalf("persisted state after Stop = %+v / %+v", lines[0], lines[1])
	}
	// Sockets released.
	l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
	if lerr != nil {
		t.Fatalf("TCP port %d not released by Stop: %v", port, lerr)
	}
	_ = l.Close()
	u, uerr := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", port))
	if uerr != nil {
		t.Fatalf("UDP port %d not released by Stop: %v", port, uerr)
	}
	_ = u.Close()
	// Stale offer removed: nothing listens on the released port any more.
	if c, derr := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond); derr == nil {
		_ = c.Close()
		t.Fatalf("port %d still accepting connections after Stop", port)
	}
	// Start again in the same engine: Bind + BR_ENTRY, history kept, old failed states kept.
	if err := e.Start(); err != nil {
		t.Fatalf("Start after Stop: %v", err)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.src.Port != port {
		t.Fatalf("restart BR_ENTRY = %s from %d", describePacket(entry.pkt, entry.raw), entry.src.Port)
	}
	if st := e.Status(); !st.Running || st.LastError != "" || st.OnlineCount != 0 {
		t.Fatalf("status after restart = %+v", st)
	}
	if got := len(e.Snapshot().Messages); got != 2 {
		t.Fatalf("messages lost across restart: %d", got)
	}
	mock.sendAnsEntry(t, port, "9101", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "online after restart", func(p Peer) bool { return p.Online })
	nm, err := e.SendText("feiq:127.0.0.1", "重启后的新消息")
	if err != nil {
		t.Fatalf("SendText after restart: %v", err)
	}
	ns := mock.expectUDP(t, 2*time.Second)
	if ns.pkt.base() != CmdSendMsg || ns.src.Port != port {
		t.Fatalf("post-restart send = %s from %d", describePacket(ns.pkt, ns.raw), ns.src.Port)
	}
	mock.sendAck(t, port, ns.pkt.PacketNo)
	waitMessage(t, e, nm.ID, 2*time.Second, "post-restart delivered", func(m *model.ChatMessage) bool { return m.Status == model.TextDelivered })
	// Final stop for the goroutine-leak check.
	e.Stop()
	_ = mock.expectUDP(t, 2*time.Second) // BR_EXIT
	mock.close()
	waitFor(t, 3*time.Second, "goroutines to settle after Stop", func() bool {
		return runtime.NumGoroutine() <= before+3
	})
}

func TestStopDuringIncomingDownloadResumesAfterRestart(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	saveDir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
		eng.readIdleTimeout = 2 * time.Second
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	payload := patternBytes(400_000, 61)
	msgs := incomingFileOffer(t, mock, e, port, "169300", "[文件] 中断恢复.bin", wireFileItem("3", "中断恢复.bin", int64(len(payload)), 1700000000, FileAttrRegular))
	msgID := msgs[0].ID
	ch := mock.serveFileAsync(payload, serveOpts{chunk: 8 * 1024, delay: 12 * time.Millisecond})
	if err := e.AcceptFile(msgID, saveDir); err != nil {
		t.Fatalf("AcceptFile: %v", err)
	}
	// Wait until some bytes are on disk and the transfer is still running.
	waitFor(t, 3*time.Second, "partial incoming bytes", func() bool {
		m := findMessage(t, e, msgID)
		return m.File.Status == model.FileReceiving && m.File.Bytes >= 16*1024 && m.File.Bytes < int64(len(payload))
	})

	stopStart := time.Now()
	e.Stop()
	if d := time.Since(stopStart); d > 3*time.Second {
		t.Fatalf("Stop took %v while a download was in flight", d)
	}
	bye := mock.expectUDP(t, 2*time.Second)
	if bye.pkt.base() != CmdBrExit {
		t.Fatalf("Stop during transfer did not send BR_EXIT: %s", describePacket(bye.pkt, bye.raw))
	}
	// The mock server notices the closed connection.
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("mock transfer did not end after Stop")
	}
	failed := findMessage(t, e, msgID)
	if failed.File.Status != model.FileFailed || failed.File.SavedPath != "" {
		t.Fatalf("in-flight download after Stop = %+v, want failed with no SavedPath", failed.File)
	}
	partPath := e.partPath(msgID)
	fi, err := os.Stat(partPath)
	if err != nil {
		t.Fatalf("part file lost on Stop: %v", err)
	}
	partSize := fi.Size()
	if partSize <= 0 || partSize >= int64(len(payload)) {
		t.Fatalf("part size after Stop = %d, want partial (payload %d)", partSize, len(payload))
	}
	if failed.File.Bytes <= 0 || failed.File.Bytes > partSize {
		t.Fatalf("failed Bytes = %d, want 0 < Bytes <= part size %d", failed.File.Bytes, partSize)
	}
	if _, serr := os.Stat(filepath.Join(saveDir, "中断恢复.bin")); !os.IsNotExist(serr) {
		t.Fatalf("Stop left a saved file for an incomplete download (err=%v)", serr)
	}
	if _, serr := os.Stat(testHistoryPath(dir)); serr != nil {
		t.Fatalf("history missing after Stop: %v", serr)
	}
	// A second Stop is harmless and sends nothing.
	e.Stop()
	mock.expectNoUDP(t, 100*time.Millisecond)

	// New process over the same data dir resumes from the saved part.
	e2, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Targets: func() []string { return []string{mock.target()} }})
	if err != nil {
		t.Fatalf("New after Stop: %v", err)
	}
	tuneEngine(e2)
	e2.sweepInterval = time.Hour
	t.Cleanup(e2.Stop)
	loaded := e2.Snapshot()
	if len(loaded.Messages) != 1 || loaded.Messages[0].ID != msgID || loaded.Messages[0].File.Status != model.FileFailed || loaded.Messages[0].File.Bytes != failed.File.Bytes {
		t.Fatalf("recovered message = %+v", loaded.Messages)
	}
	if err := e2.Start(); err != nil {
		t.Fatalf("Start recovered engine: %v", err)
	}
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry {
		t.Fatalf("recovered BR_ENTRY = %s", describePacket(entry.pkt, entry.raw))
	}
	mock.sendAnsEntry(t, e2.Status().Port, "9201", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e2, "127.0.0.1", 2*time.Second, "recovered engine online", func(p Peer) bool { return p.Online })

	ch2 := mock.serveFileAsync(payload, serveOpts{})
	if err := e2.AcceptFile(msgID, saveDir); err != nil {
		t.Fatalf("AcceptFile after restart: %v", err)
	}
	done := waitMessage(t, e2, msgID, 8*time.Second, "resumed download done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	res := <-ch2
	if res.err != nil {
		t.Fatalf("mock serve after restart: %v", res.err)
	}
	if res.req == nil || res.req.offset != partSize || res.req.packetID != "169300" || res.req.fileID != "3" {
		t.Fatalf("resume request = %+v, want offset %d, packetID 169300, fileID 3", res.req, partSize)
	}
	if !bytes.Equal(readTestFile(t, done.File.SavedPath), payload) || done.File.Bytes != int64(len(payload)) || done.File.Error != "" {
		t.Fatalf("resumed file state mismatch: %+v", done.File)
	}
	if _, serr := os.Stat(partPath); !os.IsNotExist(serr) {
		t.Fatalf("part not removed after resumed completion (err=%v)", serr)
	}
}

func TestDeleteConversationBlockedDuringIncomingTransfer(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	saveDir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	payload := patternBytes(300_000, 71)
	msgs := incomingFileOffer(t, mock, e, port, "169400", "[文件] 删除测试.bin", wireFileItem("0", "删除测试.bin", int64(len(payload)), 1700000000, FileAttrRegular))
	msgID := msgs[0].ID
	ch := mock.serveFileAsync(payload, serveOpts{chunk: 8 * 1024, delay: 12 * time.Millisecond})
	if err := e.AcceptFile(msgID, saveDir); err != nil {
		t.Fatalf("AcceptFile: %v", err)
	}
	waitFor(t, 3*time.Second, "receiving with some bytes", func() bool {
		m := findMessage(t, e, msgID)
		return m.File.Status == model.FileReceiving && m.File.Bytes >= 16*1024
	})
	count, err := e.DeleteConversation("feiq:127.0.0.1")
	if err == nil || count != 0 {
		t.Fatalf("DeleteConversation during transfer = (%d, %v), want (0, error)", count, err)
	}
	if !strings.Contains(err.Error(), "传输") || !strings.Contains(err.Error(), "删除") {
		t.Fatalf("DeleteConversation error is not a simple Chinese explanation: %q", err)
	}
	if got := len(e.Snapshot().Messages); got != 1 {
		t.Fatalf("messages were removed despite refusal: %d", got)
	}
	if _, serr := os.Stat(e.partPath(msgID)); serr != nil {
		t.Fatalf("part removed despite refusal: %v", serr)
	}
	// Let the transfer finish; deletion then succeeds and removes messages,
	// history and parts, but never the user's saved file.
	done := waitMessage(t, e, msgID, 8*time.Second, "transfer done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	if res := <-ch; res.err != nil {
		t.Fatalf("mock serve: %v", res.err)
	}
	savedPath := done.File.SavedPath
	count, err = e.DeleteConversation("feiq:127.0.0.1")
	if err != nil || count != 1 {
		t.Fatalf("DeleteConversation after completion = (%d, %v), want (1, nil)", count, err)
	}
	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("messages after delete = %d", got)
	}
	if lines := readHistoryLines(t, dir); len(lines) != 0 {
		t.Fatalf("history not cleared: %v", lines)
	}
	if entries, rerr := os.ReadDir(e.partsDir); rerr == nil && len(entries) != 0 {
		t.Fatalf("parts not cleared: %v", entries)
	}
	if !bytes.Equal(readTestFile(t, savedPath), payload) {
		t.Fatalf("user's saved file was damaged by DeleteConversation")
	}
	// Deleting an empty conversation is harmless.
	if count, err := e.DeleteConversation("feiq:127.0.0.1"); err != nil || count != 0 {
		t.Fatalf("DeleteConversation on empty = (%d, %v)", count, err)
	}
}

func TestDeleteConversationBlockedDuringOutgoingTransfer(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) { eng.sweepInterval = time.Hour })
	mock.handshake(t, e, port, "飞秋同事", mockHost)

	// Large enough that it cannot be pushed into loopback socket buffers
	// without the receiver reading.
	local := filepath.Join(t.TempDir(), "大文件推送.bin")
	content := patternBytes(16<<20, 72)
	writeTestFile(t, local, content)
	msgs, err := e.SendFiles("feiq:127.0.0.1", []string{local})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	msgID := msgs[0].ID
	offer := mock.expectUDP(t, 2*time.Second)

	conn := dialEngineAsTarget(t, "127.0.0.1", port, 3*time.Second)
	raw := getFileDataPacket("9301", offer.pkt.PacketNo, "0", 0)
	if _, werr := conn.Write(raw); werr != nil {
		t.Fatalf("write GETFILEDATA: %v", werr)
	}
	// Do not read yet: the engine is busy sending bytes and must count as active.
	waitFor(t, 3*time.Second, "outgoing transfer in progress", func() bool {
		m := findMessage(t, e, msgID)
		return m.File.Status == model.FileTransferring
	})
	count, derr := e.DeleteConversation("feiq:127.0.0.1")
	if derr == nil || count != 0 {
		t.Fatalf("DeleteConversation during outgoing transfer = (%d, %v), want (0, error)", count, derr)
	}
	if got := len(e.Snapshot().Messages); got != 1 {
		t.Fatalf("messages removed during outgoing refusal: %d", got)
	}
	// Now drain the push; the transfer completes.
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	got, rerr := readAllLimited(conn, 16<<20+1024)
	if rerr != nil {
		t.Fatalf("reading pushed file: %v (got %d)", rerr, len(got))
	}
	_ = conn.Close()
	if !bytes.Equal(got, content) {
		t.Fatalf("pushed data mismatch: got %d bytes, want %d", len(got), len(content))
	}
	waitMessage(t, e, msgID, 5*time.Second, "outgoing done", func(m *model.ChatMessage) bool { return m.File.Status == model.FileDone })
	count, derr = e.DeleteConversation("feiq:127.0.0.1")
	if derr != nil || count != 1 {
		t.Fatalf("DeleteConversation after outgoing completion = (%d, %v), want (1, nil)", count, derr)
	}
	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("messages after delete = %d", got)
	}
}

// readAllLimited reads until EOF with an overall cap, returning bytes read.
func readAllLimited(conn net.Conn, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	tmp := make([]byte, 64*1024)
	var total int64
	for {
		n, err := conn.Read(tmp)
		if n > 0 {
			total += int64(n)
			if total > limit {
				return buf.Bytes(), fmt.Errorf("more than %d bytes", limit)
			}
			buf.Write(tmp[:n])
		}
		if err != nil {
			if err == io.EOF {
				return buf.Bytes(), nil
			}
			return buf.Bytes(), err
		}
	}
}

func TestDeleteConversationClearsPendingRetriesAndOffers(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	dir := t.TempDir()
	e, port := startTestEngine(t, dir, mock, func(eng *Engine) {
		eng.sweepInterval = time.Hour
		eng.textRetryDelays = []time.Duration{80 * time.Millisecond, 80 * time.Millisecond, 80 * time.Millisecond}
		eng.tickInterval = 5 * time.Millisecond
	})
	mock.handshake(t, e, port, "飞秋同事", mockHost)
	// Stale part from an earlier abandoned download.
	if err := os.MkdirAll(e.partsDir, 0o755); err != nil {
		t.Fatalf("mkdir parts: %v", err)
	}
	stalePart := filepath.Join(e.partsDir, "feiqm-stale.part")
	writeTestFile(t, stalePart, []byte("stale partial data"))

	// Pending text with an unacknowledged retry timer.
	if _, err := e.SendText("feiq:127.0.0.1", "将被删除的待确认消息"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	_ = mock.expectUDP(t, 2*time.Second)
	// Outgoing file offer whose registry must be dropped on delete.
	local := filepath.Join(t.TempDir(), "删除后不再提供.bin")
	writeTestFile(t, local, patternBytes(8_000, 81))
	if _, err := e.SendFiles("feiq:127.0.0.1", []string{local}); err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	offer := mock.expectUDP(t, 2*time.Second)

	count, err := e.DeleteConversation("feiq:127.0.0.1")
	if err != nil || count != 2 {
		t.Fatalf("DeleteConversation = (%d, %v), want (2, nil)", count, err)
	}
	if got := len(e.Snapshot().Messages); got != 0 {
		t.Fatalf("messages after delete = %d", got)
	}
	if lines := readHistoryLines(t, dir); len(lines) != 0 {
		t.Fatalf("history not cleared: %v", lines)
	}
	if entries, rerr := os.ReadDir(e.partsDir); rerr != nil || len(entries) != 0 {
		t.Fatalf("parts not cleared: entries=%v err=%v", entries, rerr)
	}
	// The cleared pending retry must never fire.
	mock.expectNoUDP(t, 250*time.Millisecond)
	// The cleared offer must not be served.
	if data := requestEngineFile(t, "127.0.0.1", port, getFileDataPacket("9401", offer.pkt.PacketNo, "0", 0), 3*time.Second); len(data) != 0 {
		t.Fatalf("deleted offer still served %d bytes", len(data))
	}
	// The conversation still works after deletion.
	m, err := e.SendText("feiq:127.0.0.1", "删除后的新消息")
	if err != nil {
		t.Fatalf("SendText after delete: %v", err)
	}
	sent := mock.expectUDP(t, 2*time.Second)
	if sent.pkt.base() != CmdSendMsg {
		t.Fatalf("post-delete send = %s", describePacket(sent.pkt, sent.raw))
	}
	mock.sendAck(t, port, sent.pkt.PacketNo)
	waitMessage(t, e, m.ID, 2*time.Second, "post-delete delivered", func(mm *model.ChatMessage) bool { return mm.Status == model.TextDelivered })
	if got := len(e.Snapshot().Messages); got != 1 {
		t.Fatalf("messages after new send = %d, want 1", got)
	}
}

// Silence unused import warnings for helpers used only on some build paths.
var (
	_ = context.Background
	_ = json.Marshal
)
