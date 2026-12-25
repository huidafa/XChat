package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qingchat/internal/model"
)

func TestSetNicknameCompletesFirstRunAndPersists(t *testing.T) {
	dir := t.TempDir()
	port := freeUDPPort(t)
	svc, err := NewService(Options{DataDir: dir, QUICPort: port, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Stop()
	if !svc.NeedsNicknameSetup() {
		t.Fatal("fresh service should need the first-run nickname dialog")
	}
	// Point downloads at a temp directory without changing the placeholder name
	// or the nickname flag.
	if _, err := svc.store.UpdateConfig(func(c *model.Config) error {
		c.DownloadDir = filepath.Join(dir, "downloads")
		return nil
	}); err != nil {
		t.Fatalf("UpdateConfig(download dir): %v", err)
	}
	if !svc.NeedsNicknameSetup() {
		t.Fatal("changing only the download directory must not mark nickname as set")
	}

	for _, bad := range []string{"", "   ", strings.Repeat("长", 41)} {
		if err := svc.SetNickname(bad); err == nil {
			t.Fatalf("SetNickname(%q) succeeded, want validation error", bad)
		}
	}
	if cfg := svc.Store().Config(); cfg.NicknameSet || cfg.Name == "阿岚" {
		t.Fatalf("invalid SetNickname calls changed config: %+v", cfg)
	}

	if err := svc.SetNickname("  阿岚  "); err != nil {
		t.Fatalf("SetNickname: %v", err)
	}
	cfg := svc.Store().Config()
	if !cfg.NicknameSet || cfg.Name != "阿岚" {
		t.Fatalf("config after SetNickname = %+v, want NicknameSet=true Name=阿岚", cfg)
	}
	if svc.NeedsNicknameSetup() {
		t.Fatal("NeedsNicknameSetup is still true after setting a nickname")
	}
	if got := svc.Self().Name; got != "阿岚" {
		t.Fatalf("Self().Name = %q, want 阿岚", got)
	}

	// Saving the other settings later (or changing the nickname) must not clear
	// the configured flag.
	if err := svc.UpdateSettings("阿岚二号", cfg.AutoAcceptFiles, cfg.DownloadDir, cfg.Seeds); err != nil {
		t.Fatalf("UpdateSettings after nickname: %v", err)
	}
	if cfg2 := svc.Store().Config(); !cfg2.NicknameSet || cfg2.Name != "阿岚二号" {
		t.Fatalf("UpdateSettings cleared nickname flag: %+v", cfg2)
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"nickname_set": true`) {
		t.Fatalf("config.json missing nickname_set=true: %s", b)
	}

	svc.Stop()
	relaunched, err := NewService(Options{DataDir: dir, QUICPort: port, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("relaunch NewService: %v", err)
	}
	defer relaunched.Stop()
	if relaunched.NeedsNicknameSetup() {
		t.Fatal("relaunched service would prompt for nickname again")
	}
	if got := relaunched.Self().Name; got != "阿岚二号" {
		t.Fatalf("relaunched name = %q, want 阿岚二号", got)
	}
}

func TestSetNicknameMarksConfiguredEvenWhenChoosingHostname(t *testing.T) {
	dir := t.TempDir()
	port := freeUDPPort(t)
	svc, err := NewService(Options{DataDir: dir, QUICPort: port, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Stop()
	if _, err := svc.store.UpdateConfig(func(c *model.Config) error {
		c.DownloadDir = filepath.Join(dir, "downloads")
		return nil
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	placeholder := svc.Self().Name
	if placeholder == "" || !svc.NeedsNicknameSetup() {
		t.Fatalf("unexpected fresh state name=%q needs=%v", placeholder, svc.NeedsNicknameSetup())
	}
	if err := svc.SetNickname(placeholder); err != nil {
		t.Fatalf("SetNickname(hostname): %v", err)
	}
	if svc.NeedsNicknameSetup() || !svc.Store().Config().NicknameSet {
		t.Fatal("explicitly choosing the hostname as nickname must still complete first-run setup")
	}
}
