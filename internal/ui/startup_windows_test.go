package ui

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"qingchat/internal/store"
)

func TestStartupCommandQuotesPathAndPassesAutostartFlag(t *testing.T) {
	plain := startupCommand(`D:\workspace\xx\dist\XChat.exe`)
	if want := `"D:\workspace\xx\dist\XChat.exe" -autostart`; plain != want {
		t.Fatalf("startupCommand(plain) = %q, want %q", plain, want)
	}
	spaced := startupCommand(`C:\Program Files\XChat\XChat.exe`)
	if want := `"C:\Program Files\XChat\XChat.exe" -autostart`; spaced != want {
		t.Fatalf("startupCommand(spaced) = %q, want %q", spaced, want)
	}
	if got := startupCommand("   "); got != "" {
		t.Fatalf("startupCommand(blank) = %q, want empty", got)
	}
	if !strings.Contains(plain, startupFlag) {
		t.Fatalf("startup command %q does not contain %q", plain, startupFlag)
	}
}

func TestStartupTestOverrideIsLimitedToTestRoot(t *testing.T) {
	t.Setenv(testStartupKeyEnv, "")
	if got := startupKeyPath(); got != startupRunKeyPath {
		t.Fatalf("default startup key = %q, want real Run path %q", got, startupRunKeyPath)
	}
	t.Setenv(testStartupKeyEnv, `Software\Microsoft\Windows\CurrentVersion\Run`)
	if got := startupKeyPath(); got != startupRunKeyPath {
		t.Fatalf("a non test-root override must be ignored, got %q", got)
	}
	t.Setenv(testStartupKeyEnv, `Software\XChatTest\scope-a`)
	if got := startupKeyPath(); got != `Software\XChatTest\scope-a` {
		t.Fatalf("test override = %q", got)
	}
}

func TestStartupRegistryRoundTrip(t *testing.T) {
	keyPath := fmt.Sprintf(`Software\XChatTest\unit-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Setenv(testStartupKeyEnv, keyPath)
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\XChatTest`)
	})

	// A missing value means off, without error.
	if on, err := launchAtStartupEnabled(); err != nil || on {
		t.Fatalf("fresh startup state = (%v, %v), want (false, nil)", on, err)
	}
	// Disabling when nothing exists is a successful no-op.
	if err := setLaunchAtStartup(false); err != nil {
		t.Fatalf("disable on missing entry: %v", err)
	}

	// Another application's Run value must not be touched.
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("create test key: %v", err)
	}
	if err := k.SetStringValue("OtherApp", `"C:\Other\Other.exe"`); err != nil {
		k.Close()
		t.Fatalf("seed other value: %v", err)
	}
	k.Close()

	if err := setLaunchAtStartup(true); err != nil {
		t.Fatalf("enable startup: %v", err)
	}
	if on, err := launchAtStartupEnabled(); err != nil || !on {
		t.Fatalf("enabled state = (%v, %v), want (true, nil)", on, err)
	}
	k, err = registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open test key: %v", err)
	}
	val, _, err := k.GetStringValue(startupValueName)
	if err != nil {
		k.Close()
		t.Fatalf("read startup command: %v", err)
	}
	other, _, otherErr := k.GetStringValue("OtherApp")
	k.Close()
	if want := startupCommand(currentExecutablePath()); val != want {
		t.Fatalf("Run value = %q, want %q", val, want)
	}
	if otherErr != nil || other != `"C:\Other\Other.exe"` {
		t.Fatalf("unrelated Run value changed: %q, %v", other, otherErr)
	}

	if err := setLaunchAtStartup(false); err != nil {
		t.Fatalf("disable startup: %v", err)
	}
	if on, err := launchAtStartupEnabled(); err != nil || on {
		t.Fatalf("disabled state = (%v, %v), want (false, nil)", on, err)
	}
	if err := setLaunchAtStartup(false); err != nil {
		t.Fatalf("second disable: %v", err)
	}
	k, err = registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("reopen test key: %v", err)
	}
	other, _, otherErr = k.GetStringValue("OtherApp")
	k.Close()
	if otherErr != nil || other != `"C:\Other\Other.exe"` {
		t.Fatalf("unrelated Run value changed after disable: %q, %v", other, otherErr)
	}
}

func TestEnsureDefaultLaunchAtStartupRunsOnceAndRespectsDisable(t *testing.T) {
	keyPath := fmt.Sprintf(`Software\XChatTest\default-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Setenv(testStartupKeyEnv, keyPath)
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\XChatTest`)
	})

	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(dir, logger)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if st.Config().StartupDefaultApplied {
		t.Fatal("fresh config unexpectedly has StartupDefaultApplied=true")
	}

	// First run enables the Run entry and persists the one-shot marker.
	applied, err := EnsureDefaultLaunchAtStartup(st)
	if err != nil || !applied {
		t.Fatalf("first EnsureDefaultLaunchAtStartup = (%v, %v), want (true, nil)", applied, err)
	}
	if on, err := launchAtStartupEnabled(); err != nil || !on {
		t.Fatalf("startup after default = (%v, %v), want (true, nil)", on, err)
	}
	st.Close()
	st, err = store.Open(dir, logger)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	if !st.Config().StartupDefaultApplied {
		t.Fatal("reloaded config lost StartupDefaultApplied=true")
	}

	// User turns startup off afterwards: later launches must not turn it back on.
	if err := setLaunchAtStartup(false); err != nil {
		t.Fatalf("disable startup: %v", err)
	}
	applied, err = EnsureDefaultLaunchAtStartup(st)
	if err != nil || applied {
		t.Fatalf("second EnsureDefaultLaunchAtStartup = (%v, %v), want (false, nil)", applied, err)
	}
	if on, err := launchAtStartupEnabled(); err != nil || on {
		t.Fatalf("startup after user disable = (%v, %v), want (false, nil)", on, err)
	}
}

func TestMarkStartupChoiceSavedBlocksLaterDefaultEnable(t *testing.T) {
	keyPath := fmt.Sprintf(`Software\XChatTest\marked-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Setenv(testStartupKeyEnv, keyPath)
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\XChatTest`)
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(t.TempDir(), logger)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Simulate Settings saving 开机启动=off even though the first-run default
	// never ran (e.g. registry write was blocked at startup).
	MarkStartupChoiceSaved(st)
	if !st.Config().StartupDefaultApplied {
		t.Fatal("MarkStartupChoiceSaved did not set StartupDefaultApplied")
	}
	applied, err := EnsureDefaultLaunchAtStartup(st)
	if err != nil || applied {
		t.Fatalf("EnsureDefaultLaunchAtStartup after explicit save = (%v, %v), want (false, nil)", applied, err)
	}
	if on, err := launchAtStartupEnabled(); err != nil || on {
		t.Fatalf("startup state = (%v, %v), want off", on, err)
	}
	MarkStartupChoiceSaved(nil)
}
