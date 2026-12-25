package feiq

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func TestBindRetryRecoversWhenFeiQPortIsFreed(t *testing.T) {
	mock := newMockPeer(t, "127.0.0.1")
	// Mimic the FeiQ client owning the port (TCP occupied) while XChat starts.
	blocker, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("blocker: %v", err)
	}
	port := blocker.Addr().(*net.TCPAddr).Port
	dir := t.TempDir()
	if werr := writeConfigFile(testConfigPath(dir), Config{Enabled: true, Port: port}, "启动者"); werr != nil {
		t.Fatalf("seed config: %v", werr)
	}
	e, err := New(Options{
		DataDir:  dir,
		Logger:   testLogger(),
		MAC:      testMAC,
		Targets:  func() []string { return []string{mock.target()} },
		Nickname: testNickname,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	e.bindRetryInterval = 50 * time.Millisecond
	t.Cleanup(e.Stop)

	startErr := e.Start()
	if startErr == nil {
		t.Fatalf("Start succeeded on occupied port %d", port)
	}
	assertFriendlyBindError(t, startErr.Error(), "TCP", port)
	st := e.Status()
	if st.Running || !st.Enabled || st.LastError != startErr.Error() {
		t.Fatalf("status after failed Start = %+v", st)
	}
	// While the blocker is still held, retries must fail quietly without
	// sending any probe.
	mock.expectNoUDP(t, 120*time.Millisecond)
	if st := e.Status(); st.Running {
		t.Fatalf("engine started while port was still occupied: %+v", st)
	}

	// Closing the port owner lets the retry loop start the engine without any
	// restart or manual toggle, and discovery probes are sent immediately.
	_ = blocker.Close()
	waitFor(t, 3*time.Second, "engine auto-started after port released", func() bool {
		st := e.Status()
		return st.Running && st.LastError == ""
	})
	entry := mock.expectUDP(t, 2*time.Second)
	if entry.pkt.base() != CmdBrEntry || entry.pkt.Command != CmdBrEntry|OptFileAttach {
		t.Fatalf("auto-recovered probe = %s", describePacket(entry.pkt, entry.raw))
	}
	if entry.src.Port != port {
		t.Fatalf("probe came from port %d, want %d", entry.src.Port, port)
	}
	mock.sendAnsEntry(t, port, "9501", "飞秋同事", mockHost, mockVersion())
	waitPeer(t, e, "127.0.0.1", 2*time.Second, "peer discovered after recovery", func(p Peer) bool {
		return p.Online && p.Name == "飞秋同事"
	})
}

func TestStopCancelsPendingBindRetry(t *testing.T) {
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
	e, err := New(Options{
		DataDir: dir,
		Logger:  testLogger(),
		MAC:     testMAC,
		Targets: func() []string { return []string{mock.target()} },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	e.bindRetryInterval = 40 * time.Millisecond
	t.Cleanup(e.Stop)
	if err := e.Start(); err == nil {
		t.Fatalf("Start succeeded on occupied port %d", port)
	}
	time.Sleep(90 * time.Millisecond) // allow at least one failed retry attempt
	e.Stop()
	_ = blocker.Close()
	time.Sleep(180 * time.Millisecond)
	if st := e.Status(); st.Running {
		t.Fatalf("engine restarted after Stop: %+v", st)
	}
	mock.expectNoUDP(t, 100*time.Millisecond)
	// No retry may leave sockets behind after Stop.
	l, lerr := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
	if lerr != nil {
		t.Fatalf("port %d still bound after Stop: %v", port, lerr)
	}
	_ = l.Close()
}

func TestDisableCancelsPendingBindRetry(t *testing.T) {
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
	e, err := New(Options{
		DataDir: dir,
		Logger:  testLogger(),
		MAC:     testMAC,
		Targets: func() []string { return []string{mock.target()} },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tuneEngine(e)
	e.bindRetryInterval = 40 * time.Millisecond
	t.Cleanup(e.Stop)
	if err := e.Start(); err == nil {
		t.Fatalf("Start succeeded on occupied port %d", port)
	}
	if err := e.ApplyConfig(Config{Enabled: false, Port: port}); err != nil {
		t.Fatalf("disable while retry pending: %v", err)
	}
	_ = blocker.Close()
	time.Sleep(180 * time.Millisecond)
	st := e.Status()
	if st.Running || st.Enabled || st.LastError != "" {
		t.Fatalf("status after disable with pending retry = %+v", st)
	}
	cfgOnDisk, _ := loadConfig(testConfigPath(dir), testLogger())
	if cfgOnDisk != (Config{Enabled: false, Port: port}) {
		t.Fatalf("persisted config after disable = %+v", cfgOnDisk)
	}
	mock.expectNoUDP(t, 100*time.Millisecond)
}
