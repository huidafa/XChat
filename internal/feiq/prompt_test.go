package feiq

import (
	"encoding/json"
	"os"
	"testing"
)

func readConfigFileForTest(t *testing.T, dir string) configFile {
	t.Helper()
	raw, err := os.ReadFile(testConfigPath(dir))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var cf configFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		t.Fatalf("unmarshal config.json: %v", err)
	}
	return cf
}

func TestStartupPromptDismissPersistsAcrossConfigWrites(t *testing.T) {
	dir := t.TempDir()
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if e.StartupPromptDismissed() {
		t.Fatal("fresh engine must not be prompt-dismissed")
	}
	if err := e.DismissStartupPrompt(); err != nil {
		t.Fatalf("DismissStartupPrompt: %v", err)
	}
	if !e.StartupPromptDismissed() {
		t.Fatal("DismissStartupPrompt did not update state")
	}
	cf := readConfigFileForTest(t, dir)
	if !cf.StartupPromptDismissed || cf.Enabled || cf.Port != DefaultPort {
		t.Fatalf("persisted config after dismiss = %+v", cf)
	}
	// Idempotent repeat does not fail or change the flag.
	if err := e.DismissStartupPrompt(); err != nil || !e.StartupPromptDismissed() {
		t.Fatalf("second DismissStartupPrompt: err=%v", err)
	}

	// Reload sees the persisted suppression.
	e2, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname})
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	tuneEngine(e2)
	t.Cleanup(e2.Stop)
	if !e2.StartupPromptDismissed() {
		t.Fatal("reloaded engine lost startup_prompt_dismissed")
	}
	// Enabling / renaming / disabling through normal config writes preserves it.
	port := freePort(t)
	if err := e2.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig enable: %v", err)
	}
	if err := e2.SetNickname("新昵称"); err != nil {
		t.Fatalf("SetNickname: %v", err)
	}
	if err := e2.ApplyConfig(Config{Enabled: false, Port: port}); err != nil {
		t.Fatalf("ApplyConfig disable: %v", err)
	}
	cf = readConfigFileForTest(t, dir)
	if !cf.StartupPromptDismissed || cf.Enabled || cf.Port != port || cf.Nickname != "新昵称" {
		t.Fatalf("config after normal writes = %+v, want dismissed flag and settings preserved", cf)
	}
	e3, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname})
	if err != nil {
		t.Fatalf("New second reload: %v", err)
	}
	if !e3.StartupPromptDismissed() {
		t.Fatal("startup_prompt_dismissed lost after subsequent writes")
	}
}
