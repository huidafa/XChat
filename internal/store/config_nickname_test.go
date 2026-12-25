package store

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qingchat/internal/model"
)

func testStoreLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func writeTestConfig(t *testing.T, dir string, cfg model.Config) {
	t.Helper()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, configFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNicknameSetFirstRunAndLegacyInference(t *testing.T) {
	defName := defaultConfig().Name

	t.Run("fresh install needs nickname", func(t *testing.T) {
		dir := t.TempDir()
		st, err := Open(dir, testStoreLogger())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		cfg := st.Config()
		if cfg.NicknameSet {
			t.Fatal("fresh config should not be marked nickname_set")
		}
		if cfg.Name != defName {
			t.Fatalf("fresh placeholder name = %q, want hostname default %q", cfg.Name, defName)
		}
		b, err := os.ReadFile(filepath.Join(dir, configFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"nickname_set": true`) {
			t.Fatalf("fresh config unexpectedly persisted nickname_set=true: %s", b)
		}
	})

	t.Run("legacy auto computer name still needs nickname", func(t *testing.T) {
		dir := t.TempDir()
		writeTestConfig(t, dir, model.Config{
			Name: defName, DownloadDir: filepath.Join(dir, "dl"), QUICPort: 24256, DiscoveryPort: 24255, Theme: "dark",
		})
		st, err := Open(dir, testStoreLogger())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		if st.Config().NicknameSet {
			t.Fatal("legacy placeholder name should not be treated as a chosen nickname")
		}
	})

	t.Run("legacy custom nickname counts as configured", func(t *testing.T) {
		dir := t.TempDir()
		writeTestConfig(t, dir, model.Config{
			Name: "阿岚", DownloadDir: filepath.Join(dir, "dl"), QUICPort: 24256, DiscoveryPort: 24255, Theme: "dark",
		})
		st, err := Open(dir, testStoreLogger())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		cfg := st.Config()
		if !cfg.NicknameSet || cfg.Name != "阿岚" {
			t.Fatalf("legacy custom name = %+v, want NicknameSet=true and Name=阿岚", cfg)
		}
	})

	t.Run("explicit true survives even when nickname equals hostname", func(t *testing.T) {
		dir := t.TempDir()
		writeTestConfig(t, dir, model.Config{
			Name: defName, NicknameSet: true, DownloadDir: filepath.Join(dir, "dl"), QUICPort: 24256, DiscoveryPort: 24255, Theme: "dark",
		})
		st, err := Open(dir, testStoreLogger())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		if !st.Config().NicknameSet {
			t.Fatal("explicit nickname_set=true was lost on load")
		}
	})
}

func TestNicknameSetPersistsToDisk(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, testStoreLogger())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := st.UpdateConfig(func(c *model.Config) error {
		c.Name = "林小满"
		c.NicknameSet = true
		return nil
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		t.Fatal(err)
	}
	var disk model.Config
	if err := json.Unmarshal(b, &disk); err != nil {
		t.Fatal(err)
	}
	if !disk.NicknameSet || disk.Name != "林小满" {
		t.Fatalf("persisted config = %+v, want NicknameSet=true Name=林小满", disk)
	}
	st2, err := Open(dir, testStoreLogger())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()
	if got := st2.Config(); !got.NicknameSet || got.Name != "林小满" {
		t.Fatalf("reloaded config = %+v, want NicknameSet=true Name=林小满", got)
	}
}
