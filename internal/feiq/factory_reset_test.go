package feiq

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestResetForFactoryClearsFeiqSettingsKeepsHistory(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "feiq-compat"), 0o755); err != nil {
		t.Fatalf("mkdir feiq-compat: %v", err)
	}
	history := []byte(`{"id":"m1","peer_id":"feiq:10.22.111.26","sender_id":"feiq:10.22.111.26","direction":"in","kind":"text","text":"保留"}` + "\n")
	if err := os.WriteFile(testHistoryPath(dir), history, 0o644); err != nil {
		t.Fatalf("write history: %v", err)
	}
	e, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: testNickname})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Stop)
	if err := e.DismissStartupPrompt(); err != nil {
		t.Fatalf("DismissStartupPrompt: %v", err)
	}
	port := freePort(t)
	if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if err := e.SetNickname("旧昵称"); err != nil {
		t.Fatalf("SetNickname: %v", err)
	}

	if err := e.ResetForFactory(); err != nil {
		t.Fatalf("ResetForFactory: %v", err)
	}
	if e.StartupPromptDismissed() {
		t.Fatal("ResetForFactory must clear startup_prompt_dismissed")
	}
	st := e.Status()
	if st.Enabled || st.Running || st.Port != DefaultPort || st.LastError != "" {
		t.Fatalf("status after ResetForFactory = %+v, want disabled defaults", st)
	}
	if cfg := e.Config(); cfg != DefaultConfig() {
		t.Fatalf("config after ResetForFactory = %+v, want %+v", cfg, DefaultConfig())
	}
	if _, err := os.Stat(testConfigPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("feiq config.json still exists after reset (err=%v)", err)
	}
	got, err := os.ReadFile(testHistoryPath(dir))
	if err != nil || !bytes.Contains(got, []byte("保留")) {
		t.Fatalf("history was modified or deleted by reset: err=%v got=%q", err, got)
	}
	// A fresh engine over the same directory behaves like first launch.
	e2, err := New(Options{DataDir: dir, Logger: testLogger(), MAC: testMAC, Nickname: "新用户"})
	if err != nil {
		t.Fatalf("New after reset: %v", err)
	}
	t.Cleanup(e2.Stop)
	if e2.StartupPromptDismissed() || e2.Config() != DefaultConfig() {
		t.Fatalf("fresh engine after reset: dismissed=%v cfg=%+v", e2.StartupPromptDismissed(), e2.Config())
	}
	if msgs := e2.Snapshot().Messages; len(msgs) != 0 {
		// Configuration defaults leave the adapter disabled, which hides the
		// preserved history from Snapshot while the file remains on disk.
		t.Fatalf("disabled fresh engine exposed messages: %d", len(msgs))
	}
}
