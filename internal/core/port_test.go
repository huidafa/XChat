package core

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"

	"qingchat/internal/model"
)

func TestUpdateSettingsWithPortPersistsTogetherWithOtherSettings(t *testing.T) {
	port := freeUDPPort(t)
	a := newTestNode(t, "Alice", port, nil, true)
	dir := filepath.Join(a.dir, "downloads-new")
	newPort := freeUDPPort(t)
	if newPort == a.svc.discoveryPort {
		newPort = freeUDPPort(t)
	}
	seeds := []string{"127.0.0.1:24256"}
	if err := a.svc.UpdateSettingsWithPort("Alice 新名", false, dir, seeds, newPort); err != nil {
		t.Fatalf("UpdateSettingsWithPort: %v", err)
	}
	// The new port is persisted for the next start; the current listener keeps
	// serving the old port until the application restarts.
	cfg := a.svc.Store().Config()
	if cfg.QUICPort != newPort {
		t.Fatalf("persisted QUICPort = %d, want %d", cfg.QUICPort, newPort)
	}
	if got := a.svc.Self().QUICPort; got != port {
		t.Fatalf("live Self().QUICPort = %d, want old live port %d before restart", got, port)
	}
	if cfg.Name != "Alice 新名" || cfg.AutoAcceptFiles || cfg.DownloadDir != dir {
		t.Fatalf("settings not persisted together with port: %+v", cfg)
	}
	if len(cfg.Seeds) != 1 || cfg.Seeds[0] != seeds[0] {
		t.Fatalf("seeds not persisted: %+v", cfg.Seeds)
	}
	// Verify config.json on disk carries the new port (read by the restarted process).
	b, err := os.ReadFile(filepath.Join(a.dir, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var disk model.Config
	if err := json.Unmarshal(b, &disk); err != nil {
		t.Fatalf("unmarshal config.json: %v", err)
	}
	if disk.QUICPort != newPort {
		t.Fatalf("config.json quic_port = %d, want %d", disk.QUICPort, newPort)
	}

	// A freshly started service with no -port override must read that persisted
	// port and actually bind it (this is what the restarted XChat process does).
	a.svc.Stop()
	restarted, err := NewService(Options{DataDir: a.dir, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService after saving port: %v", err)
	}
	if got := restarted.Self().QUICPort; got != newPort {
		restarted.Stop()
		t.Fatalf("restarted service Self().QUICPort = %d, want %d", got, newPort)
	}
	if err := restarted.Start(); err != nil {
		t.Fatalf("restarted service Start on saved port %d: %v", newPort, err)
	}
	if c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: newPort}); err == nil {
		_ = c.Close()
		restarted.Stop()
		t.Fatalf("restarted service did not bind saved UDP port %d", newPort)
	}
	restarted.Stop()
}

func TestUpdateSettingsPortValidationAndPlainUpdateKeepsPort(t *testing.T) {
	port := freeUDPPort(t)
	a := newTestNode(t, "Alice", port, nil, true)
	before := a.svc.Store().Config().QUICPort
	newPort := freeUDPPort(t)
	if newPort == a.svc.discoveryPort || newPort == before {
		newPort = freeUDPPort(t)
	}
	if err := a.svc.UpdateSettingsWithPort("Alice", true, filepath.Join(a.dir, "downloads"), nil, newPort); err != nil {
		t.Fatalf("valid port update: %v", err)
	}
	if got := a.svc.Store().Config().QUICPort; got != newPort {
		t.Fatalf("persisted port = %d, want %d", got, newPort)
	}
	for _, bad := range []int{65536, -5, a.svc.discoveryPort} {
		if err := a.svc.UpdateSettingsWithPort("Bad", true, filepath.Join(a.dir, "downloads"), nil, bad); err == nil {
			t.Errorf("UpdateSettingsWithPort(%d) succeeded, want validation error", bad)
		}
	}
	if got := a.svc.Store().Config().QUICPort; got != newPort {
		t.Fatalf("invalid updates changed port to %d, want %d", got, newPort)
	}
	// The legacy UpdateSettings call (profile dialog / tests) never clobbers the
	// persisted port.
	if err := a.svc.UpdateSettings("Alice Renamed", true, filepath.Join(a.dir, "downloads"), nil); err != nil {
		t.Fatalf("plain UpdateSettings: %v", err)
	}
	if got := a.svc.Store().Config().QUICPort; got != newPort {
		t.Fatalf("plain UpdateSettings changed port to %d, want %d", got, newPort)
	}
}
