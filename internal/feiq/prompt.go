package feiq

import "errors"

// StartupPromptDismissed reports whether the user chose 「不再提示」 for the
// optional startup prompt asking whether to enable 飞秋兼容.
func (e *Engine) StartupPromptDismissed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.promptDismissed
}

// DismissStartupPrompt persists the 「不再提示」 choice in config.json while
// keeping the enabled/port/nickname settings untouched.
func (e *Engine) DismissStartupPrompt() error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.mu.Lock()
	if e.promptDismissed {
		e.mu.Unlock()
		return nil
	}
	cfg := e.cfg
	nick := e.nickname
	e.mu.Unlock()
	if err := writeConfigFileWithPrompt(e.configPath, cfg, nick, true); err != nil {
		e.log.Warn("feiq compat: save startup prompt choice failed", "path", e.configPath, "err", err)
		return errors.New("保存设置失败，请检查数据目录是否可写。")
	}
	e.mu.Lock()
	e.promptDismissed = true
	e.mu.Unlock()
	return nil
}
