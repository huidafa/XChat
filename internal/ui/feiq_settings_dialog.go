package ui

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/lxn/walk"
	"github.com/lxn/win"

	"qingchat/internal/feiq"
	"qingchat/internal/model"
)

// feiq_settings_dialog.go owns the optional 飞秋/IPMsg compatibility surface:
// a compact card at the bottom of 设置 → 通用 and the independent modal that
// edits its enabled flag and local port. Everything goes through the narrow
// FeiqCompat seam; when the engine is absent (a.feiq == nil) the card is not
// painted and Settings → 通用 stays exactly as it was before.
//
// The modal is intentionally NOT part of XChat's settings draft / save /
// restart flow. Its draft lives only for the lifetime of this window:
// 保存并应用 calls ApplyConfig, while 取消, Esc and the title-bar close never
// touch the engine. Only the enabled switch and the local port are edited;
// peers come from XChat's shared 「好友与网段」 entries via Options.Targets.

const (
	feiqSettingsCardY = 342
	feiqSettingsCardH = 86
)

// feiqSettingsCardRect is the same 500px column as the 默认端口 card, placed
// below its inline error row (y = 314..336) and above the footer (y = 536).
func feiqSettingsCardRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX, Y: feiqSettingsCardY, Width: settingsContentW, Height: feiqSettingsCardH}
}

// feiqSettingsConfigRect is the 配置… button on the right of the card.
func feiqSettingsConfigRect() walk.Rectangle {
	card := feiqSettingsCardRect()
	return walk.Rectangle{X: card.X + card.Width - 22 - 72, Y: card.Y + (card.Height-30)/2, Width: 72, Height: 30}
}

// feiqTone selects the palette token for a 飞秋 status line.
type feiqTone int

const (
	feiqToneMute feiqTone = iota
	feiqToneOn
	feiqToneError
)

// feiqSingleLine folds newlines, tabs and repeated whitespace so an engine
// error can be drawn in a fixed-height status row without disturbing layout.
// The untruncated text is still exposed by the feiq-state automation hook.
func feiqSingleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// feiqDigits filters text down to at most max decimal digits. It is the
// fallback behind the native ES_NUMBER style on the port edit.
func feiqDigits(s string, max int) string {
	if max <= 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' && b.Len() < max {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// feiqCardStatus is the one-line summary under “飞秋兼容”.
func feiqCardStatus(st feiq.Status) (string, feiqTone) {
	if !st.Enabled {
		return "未启用 · 共用好友与网段的 IP 段", feiqToneMute
	}
	if st.Running {
		return fmt.Sprintf("运行中 · 本机端口 %d · 在线 %d/%d", st.Port, st.OnlineCount, st.PeerCount), feiqToneOn
	}
	if msg := feiqSingleLine(st.LastError); msg != "" {
		return displayWidthTruncate(msg, 46), feiqToneError
	}
	return "已启用 · 尚未运行", feiqToneMute
}

// paintFeiqCompatSettingsCard paints the optional card below the default-port
// card and registers its 配置… button. a.feiq == nil means the optional engine
// is not wired, so nothing is drawn and no hit target is added.
func (a *App) paintFeiqCompatSettingsCard(canvas *walk.Canvas, u *dialogUI) {
	if a == nil || a.feiq == nil || a.fonts == nil || canvas == nil || u == nil {
		return
	}
	st := a.feiq.Status()
	card := feiqSettingsCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)

	drawText(canvas, "飞秋兼容", a.fonts.bodyBold, colTitle,
		a.rect(card.X+22, card.Y+15, 320, 22), tfLeftVC)

	status, tone := feiqCardStatus(st)
	statusColor := colTextMute
	switch tone {
	case feiqToneOn:
		statusColor = colAccentText
	case feiqToneError:
		statusColor = colDanger
	}
	btn := feiqSettingsConfigRect()
	statusW := btn.X - 12 - (card.X + 22)
	if statusW < 60 {
		statusW = 60
	}
	drawText(canvas, status, a.fonts.small, statusColor,
		a.rect(card.X+22, card.Y+42, statusW, 20), tfLeftVC|tfEllipsis)

	u.addButtons(uiButton{id: "feiq-settings", rect: btn, label: "配置…", kind: btnOutline})
}

// ---------------------------------------------------------------------------
// 飞秋兼容 configuration modal
// ---------------------------------------------------------------------------

const (
	feiqDialogClientW = 560
	feiqDialogClientH = 420
	feiqDialogPad     = 36
	// feiqDialogNotesY is where the three scope-note lines start.
	feiqDialogNotesY = 232
)

// feiqDialogMainCardRect holds 启用 + 本机端口.
func feiqDialogMainCardRect() walk.Rectangle {
	return walk.Rectangle{X: feiqDialogPad, Y: 84, Width: feiqDialogClientW - 2*feiqDialogPad, Height: 134}
}

// feiqDialogStatusRect is the fixed-height row above the footer: save errors
// and live state are rendered here and never push the cards or footer around.
func feiqDialogStatusRect() walk.Rectangle {
	return walk.Rectangle{X: feiqDialogPad, Y: 296, Width: feiqDialogClientW - 2*feiqDialogPad, Height: 34}
}

func feiqDialogFooterRuleY() int { return feiqDialogClientH - 64 }

func feiqDialogFooterButtons() (cancel, save walk.Rectangle) {
	save = walk.Rectangle{X: feiqDialogClientW - feiqDialogPad - 104, Y: feiqDialogClientH - 50, Width: 104, Height: 34}
	cancel = walk.Rectangle{X: save.X - 10 - 80, Y: save.Y, Width: 80, Height: 34}
	return
}

// feiqDialogToggleRects returns the whole-row hit target and the painted
// 38x22 switch.
func feiqDialogToggleRects() (hit, sw walk.Rectangle) {
	card := feiqDialogMainCardRect()
	hit = walk.Rectangle{X: card.X + 8, Y: card.Y + 6, Width: card.Width - 16, Height: 58}
	sw = walk.Rectangle{X: card.X + card.Width - 22 - 38, Y: card.Y + 20, Width: 38, Height: 22}
	return
}

// feiqDialogPortRects returns the painted plate and the native EDIT bounds.
func feiqDialogPortRects() (field, edit walk.Rectangle) {
	card := feiqDialogMainCardRect()
	field = walk.Rectangle{X: card.X + card.Width - 22 - 100, Y: card.Y + 78, Width: 100, Height: 36}
	edit = insetRect(field, 10, 7, 10, 7)
	return
}

// validateFeiqPort validates the 飞秋兼容 local port: a real decimal port that
// does not collide with either of XChat's own UDP sockets.
func validateFeiqPort(text string, quicPort, discoveryPort int) (int, string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, "请输入本机端口（1–65535）。"
	}
	if len(text) > 5 {
		return 0, "本机端口需为 1–65535 的数字。"
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, "本机端口需为 1–65535 的数字。"
		}
	}
	p, err := strconv.Atoi(text)
	if err != nil || p < 1 || p > 65535 {
		return 0, "本机端口需为 1–65535 的数字。"
	}
	if quicPort > 0 && p == quicPort {
		return 0, fmt.Sprintf("端口不能与默认连接端口 %d 相同，请换一个。", quicPort)
	}
	if discoveryPort > 0 && p == discoveryPort {
		return 0, fmt.Sprintf("端口不能与发现端口 %d 相同，请换一个。", discoveryPort)
	}
	return p, ""
}

// feiqApplyConfig is the non-painting half of 保存并应用: it forwards an
// already-validated draft through the FeiqCompat seam. The engine's error text
// is kept verbatim (folded to one line) so the dialog can show it inline and
// stay open with the user's draft intact.
func feiqApplyConfig(f FeiqCompat, cfg feiq.Config) error {
	if f == nil {
		return errors.New("飞秋兼容引擎未启用，无法保存。")
	}
	if err := f.ApplyConfig(cfg); err != nil {
		if msg := feiqSingleLine(err.Error()); msg != "" {
			return errors.New(msg)
		}
		return errors.New("保存失败，请稍后重试。")
	}
	return nil
}

// feiqDialogStatus renders the fixed-height status row above the footer: an
// explicit save error wins, otherwise the live engine state is shown.
func feiqDialogStatus(st feiq.Status, saveErr string) (string, feiqTone) {
	if msg := feiqSingleLine(saveErr); msg != "" {
		return msg, feiqToneError
	}
	if !st.Enabled {
		return "未启用 · 不会监听端口；保存后按上方设置启动", feiqToneMute
	}
	if st.Running {
		return fmt.Sprintf("运行中 · 监听端口 %d · 在线 %d/%d", st.Port, st.OnlineCount, st.PeerCount), feiqToneOn
	}
	if msg := feiqSingleLine(st.LastError); msg != "" {
		return msg, feiqToneError
	}
	return "已启用 · 尚未运行", feiqToneMute
}

// feiqDialogState is the draft held by the modal while it is open.
type feiqDialogState struct {
	enabled bool
	saveErr string
}

// paintFeiqCompatDialog draws the whole modal: header, the two cards, the
// scope notes, one fixed-height status row and the footer actions.
func (a *App) paintFeiqCompatDialog(canvas *walk.Canvas, u *dialogUI, w, h int, state *feiqDialogState, portEdit *walk.LineEdit) {
	if a == nil || a.fonts == nil || canvas == nil || u == nil || state == nil {
		return
	}
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Header: title and one sentence on the shared target scope.
	drawText(canvas, "飞秋兼容", a.fonts.dialogTitle, colTitle, a.rect(feiqDialogPad, 18, 300, 36), tfLeftVC)
	drawText(canvas, "与『好友与网段』中的飞秋/IPMsg 用户单播互通，独立于 XChat 的 QUIC 网络。", a.fonts.small, colTextSub,
		a.rect(feiqDialogPad, 56, w-2*feiqDialogPad, 22), tfLeftVC|tfEllipsis)

	// Main card: enable toggle + native port input.
	card := feiqDialogMainCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)
	drawText(canvas, "启用飞秋兼容", a.fonts.bodyBold, colTitle,
		a.rect(card.X+22, card.Y+14, 300, 22), tfLeftVC)
	drawText(canvas, "关闭后不监听端口；兼容通道失败不影响 XChat", a.fonts.small, colTextMute,
		a.rect(card.X+22, card.Y+38, card.Width-120, 20), tfLeftVC|tfEllipsis)
	hit, sw := feiqDialogToggleRects()
	hot := u.hover == "feiq-toggle" || u.pressed == "feiq-toggle"
	a.drawToggleSwitch(canvas, sw.X, sw.Y, state.enabled, hot)
	u.addButtons(uiButton{id: "feiq-toggle", rect: hit, kind: btnHitOnly})
	fillRect(canvas, a.brush(colHairline), card.X+22, card.Y+68, card.Width-44, 1)

	drawText(canvas, "本机端口", a.fonts.bodyBold, colTitle,
		a.rect(card.X+22, card.Y+76, 200, 22), tfLeftVC)
	drawText(canvas, "1–65535，不能与 XChat 当前端口相同", a.fonts.tiny, colTextMute,
		a.rect(card.X+22, card.Y+99, card.Width-150, 18), tfLeftVC|tfEllipsis)
	field, _ := feiqDialogPortRects()
	a.drawInputPlate(canvas, field, controlFocused(portEdit))

	// Scope notes: deliberately compact and fixed at three lines.
	notes := []string{
		"对端来自『设置 → 好友与网段』中的 IP 地址与网段，只做单播。",
		"不广播；文件遵循 XChat 的自动接收开关，不提供撤回、已读回执或离线补发。",
		"飞秋记录独立保存，不随 XChat 清空/重置删除；兼容失败不影响 XChat。",
	}
	for i, line := range notes {
		drawText(canvas, line, a.fonts.tiny, colTextMute,
			a.rect(feiqDialogPad, feiqDialogNotesY+i*18, w-2*feiqDialogPad, 18), tfLeftVC|tfEllipsis)
	}

	// Fixed-height status row: errors wrap inside this box and never move the
	// cards above or the footer below.
	live := feiq.Status{}
	if a.feiq != nil {
		live = a.feiq.Status()
	}
	statusText, tone := feiqDialogStatus(live, state.saveErr)
	statusColor := colTextSub
	switch tone {
	case feiqToneOn:
		statusColor = colAccentText
	case feiqToneError:
		statusColor = colDanger
	}
	if tone == feiqToneError {
		drawText(canvas, statusText, a.fonts.small, statusColor, feiqDialogStatusRect(), tfWrap)
	} else {
		drawText(canvas, statusText, a.fonts.small, statusColor, feiqDialogStatusRect(), tfLeftVC|tfEllipsis)
	}

	// Footer.
	fillRect(canvas, a.brush(colHairline), feiqDialogPad, feiqDialogFooterRuleY(), w-2*feiqDialogPad, 1)
	cancelBtn, saveBtn := feiqDialogFooterButtons()
	u.addButtons(
		uiButton{id: "feiq-cancel", rect: cancelBtn, label: "取消", kind: btnTonal},
		uiButton{id: "feiq-save", rect: saveBtn, label: "保存并应用", kind: btnPrimary},
	)
	u.paintButtons(canvas)
	drawText(canvas, "Esc 取消 · Enter 保存", a.fonts.tiny, colTextMute,
		a.rect(feiqDialogPad, cancelBtn.Y, cancelBtn.X-feiqDialogPad-12, cancelBtn.Height), tfLeftVC|tfEllipsis)
}

// showFeiqCompatDialog opens the independent modal 飞秋兼容 - XChat. It is
// normally launched from the settings card; the settings dialog stays alive
// underneath, so its activeDialog/activeDialogUI/settingsAuto state is saved
// and restored exactly like the About dialog does.
func (a *App) showFeiqCompatDialog(owner walk.Form) {
	if a == nil || a.mw == nil || a.feiq == nil || a.fonts == nil {
		return
	}
	if owner == nil {
		owner = a.mw
	}
	a.closeRecallMenu()
	a.closeAvatarMenu()

	// Settings (or another modal) may be the active dialog. Remember its
	// interaction state so closing 飞秋兼容 restores it unchanged.
	prevDialog, prevUI, prevAuto := a.activeDialog, a.activeDialogUI, a.settingsAuto
	// native_edit_host.go keeps one active paint host (body + overlay edits).
	// Settings owns it while open and has several themed native edits; the
	// port edit below temporarily becomes the host, so remember Settings'
	// host state and put it back when this modal closes. Otherwise the
	// Settings port/dir fields would fall back to the system white brush.
	prevHostBody, prevHostOldProc, prevHostEdits := nativeHostBody, nativeHostOldProc, nativeHostEdits

	cfg := a.feiq.Config()
	state := feiqDialogState{enabled: cfg.Enabled}

	var (
		dlg      *walk.Dialog
		body     *walk.CustomWidget
		portEdit *walk.LineEdit
	)
	u := &dialogUI{app: a}

	dlg, err := walk.NewDialogWithFixedSize(owner)
	if err != nil {
		walk.MsgBox(a.mw, "打开飞秋兼容设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	// Restore the paint host after the dialog (and its subclassed body) has
	// been destroyed, so disposal still reaches the original WndProc.
	defer func() {
		nativeHostBody, nativeHostOldProc, nativeHostEdits = prevHostBody, prevHostOldProc, prevHostEdits
	}()
	defer dlg.Dispose()
	a.activeDialog = dlg
	a.activeDialogUI = u
	a.settingsAuto = nil
	defer func() {
		a.activeDialog = prevDialog
		a.activeDialogUI = prevUI
		a.settingsAuto = prevAuto
	}()
	_ = dlg.SetTitle("飞秋兼容 - XChat")
	_ = dlg.SetIcon(a.icon)
	setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
	dlg.SetSuspended(true)

	// Native overlay edit for the port: IME-safe, digits only (ES_NUMBER), at
	// most five characters; the initial value is always the saved config.
	portEdit, err = walk.NewLineEdit(dlg)
	if err != nil {
		walk.MsgBox(a.mw, "打开飞秋兼容设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	portEdit.SetFont(a.fonts.body)
	portEdit.SetTextColor(colText)
	portEdit.SetBackground(newBgBrush(colField))
	portEdit.SetMaxLength(5)
	_ = portEdit.SetTextAlignment(walk.AlignCenter)
	setCueAlways(portEdit, "端口")
	flattenEdit(portEdit.Handle())
	if cfg.Port > 0 {
		_ = portEdit.SetText(strconv.Itoa(cfg.Port))
	}
	portHwnd := portEdit.Handle()
	portStyle := uint32(win.GetWindowLong(portHwnd, win.GWL_STYLE))
	win.SetWindowLong(portHwnd, win.GWL_STYLE, int32(portStyle|uint32(win.ES_NUMBER)))

	paint := func(canvas *walk.Canvas, update walk.Rectangle) error {
		if body == nil {
			return nil
		}
		b := body.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return nil
		}
		a.paintFeiqCompatDialog(canvas, u, b.Width, b.Height, &state, portEdit)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		walk.MsgBox(a.mw, "打开飞秋兼容设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	body.SetPaintMode(walk.PaintBuffered)
	body.SetInvalidatesOnResize(true)
	u.body = body

	restyle := func() {
		if dlg == nil || dlg.Handle() == 0 {
			return
		}
		dlg.SetBackground(newBgBrush(colPane))
		if portEdit != nil {
			portEdit.SetBackground(newBgBrush(colField))
			portEdit.SetTextColor(colText)
		}
		setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
		if body != nil {
			_ = body.Invalidate()
		}
	}
	u.restyle = restyle

	portGuard := false
	portEdit.TextChanged().Attach(func() {
		if portGuard {
			return
		}
		txt := portEdit.Text()
		if clean := feiqDigits(txt, 5); clean != txt {
			portGuard = true
			_ = portEdit.SetText(clean)
			portGuard = false
			portEdit.SetTextSelection(len(clean), len(clean))
		}
		if state.saveErr != "" {
			state.saveErr = ""
			if body != nil {
				_ = body.Invalidate()
			}
		}
	})

	closed := false
	closeDialog := func() {
		if closed {
			return
		}
		closed = true
		dlg.Cancel()
	}

	save := func() {
		if closed || dlg == nil || dlg.Handle() == 0 {
			return
		}
		quicPort, discoveryPort := 0, 0
		if a.svc != nil {
			self := a.svc.Self()
			quicPort, discoveryPort = self.QUICPort, self.DiscoveryPort
		}
		port, msg := validateFeiqPort(portEdit.Text(), quicPort, discoveryPort)
		if msg != "" {
			state.saveErr = msg
			_ = portEdit.SetFocus()
			portEdit.SetTextSelection(0, len(portEdit.Text()))
			if body != nil {
				_ = body.Invalidate()
			}
			return
		}
		next := feiq.Config{Enabled: state.enabled, Port: port}
		if err := feiqApplyConfig(a.feiq, next); err != nil {
			state.saveErr = err.Error()
			// Keep the window open with the toggle and port draft untouched so
			// the user can pick another port or retry.
			if body != nil {
				_ = body.Invalidate()
			}
			return
		}
		state.saveErr = ""
		a.refreshData(false)
		a.invalidateAll()
		closed = true
		dlg.Accept()
	}

	u.onAction = func(id string) {
		switch id {
		case "feiq-toggle":
			state.enabled = !state.enabled
			state.saveErr = ""
			if body != nil {
				_ = body.Invalidate()
			}
		case "feiq-save":
			save()
		case "feiq-cancel":
			closeDialog()
		}
	}

	// Native Enter/Escape plus the hidden buttons (IsDialogMessage turns them
	// into IDOK/IDCANCEL before the edit sees a key-down event).
	portEdit.KeyDown().Attach(func(key walk.Key) {
		switch key {
		case walk.KeyReturn:
			save()
			return
		case walk.KeyEscape:
			closeDialog()
			return
		}
		if state.saveErr != "" {
			state.saveErr = ""
			if body != nil {
				_ = body.Invalidate()
			}
		}
	})
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(closeDialog)
		}
	}
	if defaultButton, dbErr := walk.NewPushButton(dlg); dbErr == nil {
		defaultButton.SetVisible(false)
		if err := dlg.SetDefaultButton(defaultButton); err == nil {
			defaultButton.Clicked().Attach(save)
		}
	}
	dlg.KeyDown().Attach(func(key walk.Key) {
		switch key {
		case walk.KeyEscape:
			closeDialog()
		case walk.KeyReturn:
			save()
		}
	})

	// One text field: keep Tab / Shift+Tab on the port edit instead of letting
	// IsDialogMessage move focus to the painted body.
	refocusPort := func() {
		if portEdit == nil {
			return
		}
		_ = portEdit.SetFocus()
		portEdit.SetTextSelection(0, len(portEdit.Text()))
	}
	tabAction := walk.NewAction()
	_ = tabAction.SetShortcut(walk.Shortcut{Key: walk.KeyTab})
	tabAction.Triggered().Attach(refocusPort)
	_ = dlg.ShortcutActions().Add(tabAction)
	shiftTabAction := walk.NewAction()
	_ = shiftTabAction.SetShortcut(walk.Shortcut{Modifiers: walk.ModShift, Key: walk.KeyTab})
	shiftTabAction.Triggered().Attach(refocusPort)
	_ = dlg.ShortcutActions().Add(shiftTabAction)
	defer func() {
		_ = tabAction.SetShortcut(walk.Shortcut{})
		_ = shiftTabAction.SetShortcut(walk.Shortcut{})
		_ = dlg.ShortcutActions().Clear()
	}()

	layoutPort := func() {
		if portEdit == nil {
			return
		}
		_, edit := feiqDialogPortRects()
		_ = portEdit.SetBounds(edit)
	}
	relayout := func() {
		layoutPort()
		if body != nil {
			_ = body.Invalidate()
		}
	}
	finishDialogLayout(dlg, body, portEdit)
	dlg.SizeChanged().Attach(relayout)
	body.SizeChanged().Attach(relayout)
	u.attach()
	fitDialogClientSize(dlg, feiqDialogClientW, feiqDialogClientH)
	layoutPort()
	restyle()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() {
		_ = body.SetFocus()
		dlg.Synchronize(func() {
			if dlg.Handle() != 0 && !closed && body != nil {
				_ = body.SetFocus()
			}
		})
	})

	// ---- Developer automation (only via the env-gated UI script) -------------
	// debug.go already owns a top-level "feiq-state" command (engine dump), so
	// the dialog draft state is also exposed as "feiq-dialog-state"; the short
	// names match the rest of the settings/profile hooks.
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "feiq-state", "feiq-dialog-state":
			live := a.feiq.Status()
			status, _ := feiqDialogStatus(live, state.saveErr)
			focus := "other"
			f := win.GetFocus()
			switch {
			case portEdit != nil && f == portEdit.Handle():
				focus = "port"
			case body != nil && f == body.Handle():
				focus = "body"
			case dlg != nil && f == dlg.Handle():
				focus = "dialog"
			}
			return fmt.Sprintf("feiq-state: enabled=%v port=%q err=%q running=%v appliedEnabled=%v appliedPort=%d peers=%d online=%d status=%q focus=%s open=%v",
				state.enabled, portEdit.Text(), state.saveErr, live.Running,
				live.Enabled, live.Port, live.PeerCount, live.OnlineCount, status, focus, !closed), true
		case "feiq-toggle", "feiq-dialog-toggle":
			state.enabled = !state.enabled
			state.saveErr = ""
			if body != nil {
				_ = body.Invalidate()
			}
			return fmt.Sprintf("feiq-toggle: enabled=%v", state.enabled), true
		case "feiq-port", "feiq-dialog-port":
			txt := feiqDigits(strings.TrimSpace(arg), 5)
			portGuard = true
			_ = portEdit.SetText(txt)
			portGuard = false
			state.saveErr = ""
			portEdit.SetTextSelection(len(txt), len(txt))
			if body != nil {
				_ = body.Invalidate()
			}
			return fmt.Sprintf("feiq-port: port=%q", portEdit.Text()), true
		case "feiq-save", "feiq-dialog-save":
			save()
			return fmt.Sprintf("feiq-save: err=%q closed=%v enabled=%v port=%q", state.saveErr, closed, state.enabled, portEdit.Text()), true
		case "feiq-cancel", "feiq-dialog-cancel":
			closeDialog()
			return "feiq-cancel", true
		default:
			return "", false
		}
	}

	dlg.Run()

	// Settings stays open underneath: repaint its body so the 飞秋兼容 card
	// immediately reflects a newly applied configuration (or the unchanged
	// one after cancel). The active-dialog state itself is restored by the
	// deferred closure above.
	if prevUI != nil && prevUI.body != nil && prevUI.body.Handle() != 0 {
		_ = prevUI.body.Invalidate()
	}
}
