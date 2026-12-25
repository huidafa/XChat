package ui

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"

	"qingchat/internal/model"
	"qingchat/internal/store"
)

// Windows "start at sign-in" support for the current user.
//
// The setting is stored in the standard per-user Run key, so it needs no
// administrator rights and never touches other users' startup entries. The
// command quotes the executable and passes -autostart so sign-in starts XChat
// quietly in the notification area instead of popping the main window.
const (
	startupRunKeyPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
	startupValueName   = "XChat"
	startupFlag        = "-autostart"
	testStartupKeyEnv  = "QINGCHAT_TEST_STARTUP_KEY"
	testStartupKeyRoot = `Software\XChatTest\`
)

// startupKeyPath is the real per-user Run key, except for the hidden test-only
// override that redirects automation to an isolated key under HKCU\Software\XChatTest.
func startupKeyPath() string {
	if p := strings.TrimSpace(os.Getenv(testStartupKeyEnv)); strings.HasPrefix(p, testStartupKeyRoot) {
		return p
	}
	return startupRunKeyPath
}

// startupCommand builds the Run value executable command. Always quoting the
// path handles installations under directories with spaces.
func startupCommand(exePath string) string {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return ""
	}
	return `"` + exePath + `" ` + startupFlag
}

func currentExecutablePath() string {
	p, err := os.Executable()
	if err != nil || strings.TrimSpace(p) == "" {
		return ""
	}
	if abs, absErr := filepath.Abs(p); absErr == nil {
		p = abs
	}
	return p
}

// launchAtStartupEnabled reports whether the current user's Run key contains
// the XChat value. A missing key/value is simply "off", not an error.
func launchAtStartupEnabled() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, startupKeyPath(), registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()
	val, _, err := k.GetStringValue(startupValueName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(val) != "", nil
}

// setLaunchAtStartup writes or removes the current user's XChat Run value.
// Removing an absent key/value is a successful no-op; other Run entries are
// never touched.
func setLaunchAtStartup(enabled bool) error {
	if !enabled {
		k, err := registry.OpenKey(registry.CURRENT_USER, startupKeyPath(), registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return err
		}
		defer k.Close()
		if err := k.DeleteValue(startupValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	exe := currentExecutablePath()
	if exe == "" {
		return errors.New("无法确定 XChat 程序位置")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, startupKeyPath(), registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(startupValueName, startupCommand(exe))
}

// EnsureDefaultLaunchAtStartup enables sign-in startup once for configs that
// have neither applied the first-run default nor saved an explicit startup
// choice in Settings. After the flag is persisted, later launches leave the
// Run entry untouched so turning 开机启动 off is never undone by a restart.
func EnsureDefaultLaunchAtStartup(st *store.Store) (bool, error) {
	if st == nil || st.Config().StartupDefaultApplied {
		return false, nil
	}
	if err := setLaunchAtStartup(true); err != nil {
		return false, err
	}
	if _, err := st.UpdateConfig(func(c *model.Config) error {
		c.StartupDefaultApplied = true
		return nil
	}); err != nil {
		return false, err
	}
	return true, nil
}

// MarkStartupChoiceSaved records that the user explicitly saved Settings, so
// later launches must respect that choice even if the default write had failed.
func MarkStartupChoiceSaved(st *store.Store) {
	if st == nil || st.Config().StartupDefaultApplied {
		return
	}
	if _, err := st.UpdateConfig(func(c *model.Config) error {
		c.StartupDefaultApplied = true
		return nil
	}); err != nil {
		slog.Warn("persist startup choice flag failed", "err", err)
	}
}
