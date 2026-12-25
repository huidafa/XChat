package ui

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// feiq_startup_prompt.go asks once at startup whether to enable the optional
// 飞秋/IPMsg compatibility channel, unless it is already enabled or the user
// chose 「不再提示」. 确定 opens the existing 飞秋兼容 configuration dialog;
// 取消 only dismisses this launch; 不再提示 persists the suppression choice in
// feiq-compat/config.json. The dialog follows the painted dialog language used
// by confirm/unsaved dialogs and stays removable together with the FeiQ UI.
const (
	feiqPromptClientW = 500
	feiqPromptClientH = 258

	feiqPromptHeading = "开启飞秋兼容？"
	feiqPromptMessage = "开启后可与局域网中的飞秋/IPMsg 用户互发文字与文件，并共用「好友与网段」中的 IP 地址。"
	feiqPromptDetail  = "点击「确定」将打开飞秋兼容配置页面；选择「不再提示」后，以后启动不再询问。"

	testFeiqPromptEnv = "QINGCHAT_TEST_FEIQ_PROMPT"
)

type feiqStartupPromptResult int

const (
	feiqPromptCancel feiqStartupPromptResult = iota
	feiqPromptConfirm
	feiqPromptMute
)

// feiqPromptFooterButtons lays out 取消 / 不再提示 / 确定 right-aligned above
// the footer divider.
func feiqPromptFooterButtons() (cancel, mute, confirm walk.Rectangle) {
	const y = feiqPromptClientH - 50
	confirm = walk.Rectangle{X: feiqPromptClientW - confirmPad - 84, Y: y, Width: 84, Height: 34}
	mute = walk.Rectangle{X: confirm.X - 10 - 96, Y: y, Width: 96, Height: 34}
	cancel = walk.Rectangle{X: mute.X - 10 - 72, Y: y, Width: 72, Height: 34}
	return
}

// shouldPromptFeiqStartup reports whether the startup prompt should still be
// shown: adapter present, not already enabled, and not muted by 不再提示.
func (a *App) shouldPromptFeiqStartup() bool {
	if a == nil || a.feiq == nil {
		return false
	}
	if a.feiq.StartupPromptDismissed() {
		return false
	}
	return !a.feiq.Status().Enabled
}

// feiqPromptAutomationSkip keeps normal UI automation scripts from stalling on
// a new startup modal. Tests that exercise this prompt opt in with
// QINGCHAT_TEST_FEIQ_PROMPT=1 and drive it through feiq-prompt-* commands.
func feiqPromptAutomationSkip() bool {
	if !uiAutomationScripted() {
		return false
	}
	return strings.TrimSpace(os.Getenv(testFeiqPromptEnv)) != "1"
}

// scheduleFeiqStartupPrompt waits briefly for the window/message loop to be
// alive (and for first-run onboarding to finish) before asking.
func (a *App) scheduleFeiqStartupPrompt() {
	if a == nil || a.feiq == nil || a.mw == nil {
		return
	}
	if feiqPromptAutomationSkip() || !a.shouldPromptFeiqStartup() {
		return
	}
	var try func()
	try = func() {
		if a.mw == nil {
			return
		}
		a.mw.Synchronize(func() {
			if a.quitting.Load() || a.feiqStartupPromptShown {
				return
			}
			if feiqPromptAutomationSkip() || !a.shouldPromptFeiqStartup() {
				return
			}
			// Do not stack over first-run nickname onboarding or another modal;
			// keep waiting so factory-reset first launches still ask after the
			// user finishes onboarding (no short timeout).
			if a.onboardingOpen || a.activeDialog != nil {
				time.AfterFunc(600*time.Millisecond, try)
				return
			}
			// Hidden -autostart launches stay quiet; ask next visible launch.
			if a.mw != nil && !a.mw.Visible() {
				return
			}
			a.feiqStartupPromptShown = true
			switch a.showFeiqStartupPrompt() {
			case feiqPromptConfirm:
				a.showFeiqCompatDialog(a.mw)
			case feiqPromptMute:
				if err := a.feiq.DismissStartupPrompt(); err != nil {
					slog.Warn("feiq compat dismiss startup prompt failed", "err", err)
					if !uiAutomationScripted() && a.mw != nil {
						walk.MsgBox(a.mw, "保存设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
					}
				} else {
					slog.Info("feiq compat startup prompt muted")
				}
			default:
				slog.Info("feiq compat startup prompt canceled for now")
			}
		})
	}
	time.AfterFunc(450*time.Millisecond, try)
}

// showFeiqStartupPrompt runs the modal three-choice prompt. Esc or the
// title-bar close button cancels; Enter confirms and opens the config dialog.
func (a *App) showFeiqStartupPrompt() feiqStartupPromptResult {
	result := feiqPromptCancel
	if a.mw == nil || a.feiq == nil {
		return result
	}
	a.closeRecallMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	prevDialog, prevUI, prevAuto := a.activeDialog, a.activeDialogUI, a.settingsAuto

	var (
		dlg  *walk.Dialog
		body *walk.CustomWidget
	)
	u := &dialogUI{app: a}
	var err error
	dlg, err = walk.NewDialogWithFixedSize(a.mw)
	if err != nil {
		slog.Warn("open feiq startup prompt failed", "err", err)
		return result
	}
	defer dlg.Dispose()
	a.activeDialog = dlg
	a.activeDialogUI = u
	a.settingsAuto = nil
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		a.activeDialog = prevDialog
		a.activeDialogUI = prevUI
		a.settingsAuto = prevAuto
	}
	defer restore()

	_ = dlg.SetTitle("开启飞秋兼容 - XChat")
	_ = dlg.SetIcon(a.icon)
	setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
	dlg.SetSuspended(true)

	paint := func(canvas *walk.Canvas, update walk.Rectangle) error {
		if body == nil {
			return nil
		}
		b := body.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return nil
		}
		a.paintFeiqStartupPrompt(canvas, u)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		return result
	}
	body.SetPaintMode(walk.PaintBuffered)
	body.SetInvalidatesOnResize(true)
	u.body = body

	restyle := func() {
		dlg.SetBackground(newBgBrush(colPane))
		setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
		if body != nil {
			_ = body.Invalidate()
		}
	}
	u.restyle = restyle

	closed := false
	closeDialog := func() {
		if closed {
			return
		}
		closed = true
		dlg.Cancel()
	}
	u.onAction = func(id string) {
		switch id {
		case "feiq-prompt-cancel":
			result = feiqPromptCancel
			closeDialog()
		case "feiq-prompt-mute":
			result = feiqPromptMute
			closeDialog()
		case "feiq-prompt-confirm":
			result = feiqPromptConfirm
			closeDialog()
		}
	}

	// Esc cancels via the hidden cancel button; Enter confirms via the default
	// button, matching the primary action on the right.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(func() {
				result = feiqPromptCancel
				closeDialog()
			})
		}
	}
	if defaultButton, dbErr := walk.NewPushButton(dlg); dbErr == nil {
		defaultButton.SetVisible(false)
		if err := dlg.SetDefaultButton(defaultButton); err == nil {
			defaultButton.Clicked().Attach(func() {
				result = feiqPromptConfirm
				closeDialog()
			})
		}
	}

	finishDialogLayout(dlg, body)
	u.attach()
	fitDialogClientSize(dlg, feiqPromptClientW, feiqPromptClientH)
	restyle()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { _ = dlg.SetFocus() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "feiq-prompt-state":
			return fmt.Sprintf("feiq-prompt-state: title=%q heading=%q message=%q detail=%q buttons=%q",
				"开启飞秋兼容 - XChat", feiqPromptHeading, feiqPromptMessage, feiqPromptDetail,
				"取消,不再提示,确定"), true
		case "feiq-prompt-cancel":
			result = feiqPromptCancel
			closeDialog()
			return "feiq-prompt-cancel", true
		case "feiq-prompt-confirm":
			result = feiqPromptConfirm
			closeDialog()
			return "feiq-prompt-confirm", true
		case "feiq-prompt-mute":
			result = feiqPromptMute
			closeDialog()
			return "feiq-prompt-mute", true
		default:
			return "", false
		}
	}

	dlg.Run()
	restore()
	return result
}

func (a *App) paintFeiqStartupPrompt(canvas *walk.Canvas, u *dialogUI) {
	w, h := feiqPromptClientW, feiqPromptClientH
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Accent info disc + heading, matching confirm/unsaved dialog styling.
	fillEllipse(canvas, a.brush(colAccent), confirmPad, 26, 44, 44)
	drawText(canvas, glyphInfo, a.fonts.iconMd, walk.RGB(255, 255, 255), a.rect(confirmPad, 26, 44, 44), tfCenter)
	drawText(canvas, feiqPromptHeading, a.fonts.dialogTitle, colTitle,
		a.rect(confirmPad+58, 28, w-confirmPad-58-confirmPad, 40), tfLeftVC)

	contentW := w - 2*confirmPad
	msgY := 92
	_, msgH := wrapRectForWidth(canvas, feiqPromptMessage, a.fonts.body, contentW)
	drawText(canvas, feiqPromptMessage, a.fonts.body, colTitle, a.rect(confirmPad, msgY, contentW, msgH), tfWrap)
	detailY := msgY + msgH + 8
	_, detailH := wrapRectForWidth(canvas, feiqPromptDetail, a.fonts.small, contentW)
	drawText(canvas, feiqPromptDetail, a.fonts.small, colTextSub, a.rect(confirmPad, detailY, contentW, detailH), tfWrap)

	fillRect(canvas, a.brush(colHairline), confirmPad, h-66, contentW, 1)
	cancelBtn, muteBtn, confirmBtn := feiqPromptFooterButtons()
	u.addButtons(
		uiButton{id: "feiq-prompt-cancel", rect: cancelBtn, label: "取消", kind: btnTonal},
		uiButton{id: "feiq-prompt-mute", rect: muteBtn, label: "不再提示", kind: btnTonal},
		uiButton{id: "feiq-prompt-confirm", rect: confirmBtn, label: "确定", kind: btnPrimary},
	)
	u.paintButtons(canvas)
	drawText(canvas, "Esc 取消 · Enter 确定", a.fonts.tiny, colTextMute,
		a.rect(confirmPad, cancelBtn.Y, cancelBtn.X-confirmPad-10, cancelBtn.Height), tfLeftVC)
}
