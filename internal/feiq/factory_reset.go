package feiq

import (
	"errors"
	"os"
)

// ResetForFactory clears the persisted FeiQ compatibility settings (enabled,
// port, nickname and the startup prompt's 「不再提示」 choice) while keeping
// history and already saved images. It is called by XChat's factory reset so
// the next launch starts like a fresh install and asks again whether to enable
// 飞秋兼容.
func (e *Engine) ResetForFactory() error {
	// Idempotent: stop any running session before clearing its persisted state.
	e.Stop()
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.mu.Lock()
	e.cfg = defaultConfig()
	e.promptDismissed = false
	e.lastErr = ""
	e.mu.Unlock()
	if err := os.Remove(e.configPath); err != nil && !os.IsNotExist(err) {
		e.log.Warn("feiq compat: reset config failed", "path", e.configPath, "err", err)
		return errors.New("重置飞秋兼容设置失败，请检查数据目录是否可写。")
	}
	e.signal()
	return nil
}
