package ui

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/lxn/walk"
	"github.com/lxn/win"

	"qingchat/internal/feiq"
	"qingchat/internal/model"
)

// feiq_startup_notice.go surfaces a visible notice when the optional FeiQ
// compatibility adapter is enabled in config but could not bind its port at
// startup (most commonly the local FeiQ client still owns 1425). The engine
// keeps retrying in the background, so closing the port owner recovers
// automatically; this notice explains that to the user instead of failing
// silently. It can be removed together with the rest of the FeiQ UI hooks.
const (
	feiqNoticeClientW = 500
	feiqNoticeClientH = 258

	feiqNoticeHeading = "飞秋兼容未能启动"
	testFeiqNoticeEnv = "QINGCHAT_TEST_FEIQ_NOTICE"
)

// feiqStartupBroken reports whether the enabled adapter failed to start.
func feiqStartupBroken(st feiq.Status) bool {
	return st.Enabled && !st.Running && strings.TrimSpace(st.LastError) != ""
}

// feiqStartupNoticeParts splits the notice into the failure reason and the
// recovery hint so the painted dialog can style them as message + detail.
func feiqStartupNoticeParts(st feiq.Status) (title, reason, hint string) {
	title = feiqNoticeHeading
	reason = feiqSingleLine(st.LastError)
	if reason == "" {
		reason = fmt.Sprintf("本机端口 %d 无法监听", st.Port)
	}
	hint = fmt.Sprintf("请先完全退出占用端口 %d 的程序（本机飞秋客户端需从托盘右键退出）；关闭后会自动重试，无需重启 XChat。飞秋兼容需使用与飞秋客户端相同的端口。", st.Port)
	return title, reason, hint
}

// feiqStartupNoticeText builds the title/body shown once at startup (used for
// diagnostics and the hidden-window tray balloon).
func feiqStartupNoticeText(st feiq.Status) (title, body string) {
	title, reason, hint := feiqStartupNoticeParts(st)
	return title, reason + "\r\n\r\n" + hint
}

// uiAutomationScripted reports whether a developer automation script or
// snapshot hook is driving this process. Modal message boxes would stall those
// scripts, so startup notices fall back to the non-blocking tray balloon there.
func uiAutomationScripted() bool {
	for _, key := range []string{"QINGCHAT_UI_SCRIPT", "QINGCHAT_UI_SCRIPT_FILE", "QINGCHAT_SNAPSHOT"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

// scheduleFeiqStartupNotice checks shortly after the window appears (after any
// onboarding dialog has had a chance to open) and shows the warning once if the
// adapter is still not running.
func (a *App) scheduleFeiqStartupNotice() {
	if a == nil || a.feiq == nil || a.mw == nil {
		return
	}
	if !feiqStartupBroken(a.feiq.Status()) {
		return
	}
	attempts := 0
	var try func()
	try = func() {
		if a.mw == nil {
			return
		}
		a.mw.Synchronize(func() {
			if a.quitting.Load() || a.feiqStartupWarned {
				return
			}
			st := a.feiq.Status()
			if !feiqStartupBroken(st) {
				// The retry loop recovered before the notice appeared.
				return
			}
			// Do not stack a modal warning over first-run onboarding or any
			// other dialog; try again a little later.
			if a.onboardingOpen || a.activeDialog != nil || (a.svc != nil && a.svc.NeedsNicknameSetup()) {
				if attempts < 30 {
					attempts++
					time.AfterFunc(700*time.Millisecond, try)
				}
				return
			}
			a.showFeiqStartupNotice(st)
		})
	}
	time.AfterFunc(450*time.Millisecond, try)
}

// showFeiqStartupNotice runs on the UI thread and shows the warning exactly
// once. A visible interactive window gets the painted warning dialog (same
// visual language as the FeiQ prompt / confirm dialogs); a hidden tray launch
// or scripted automation gets a non-blocking tray balloon.
func (a *App) showFeiqStartupNotice(st feiq.Status) {
	if a == nil || a.feiqStartupWarned {
		return
	}
	title, body := feiqStartupNoticeText(st)
	a.feiqStartupWarned = true
	a.notificationPeer = ""
	a.lastNotifyTitle, a.lastNotifyBody = title, body
	slog.Warn("feiq compat startup notice", "title", title, "body", body)

	hidden := a.mw == nil || !a.mw.Visible() || win.IsIconic(a.mw.Handle())
	allowModal := !hidden && (!uiAutomationScripted() || strings.TrimSpace(os.Getenv(testFeiqNoticeEnv)) == "1")
	if allowModal {
		_, reason, hint := feiqStartupNoticeParts(st)
		a.showFeiqStartupNoticeDialog(reason, hint)
		return
	}
	if a.notify != nil {
		a.notificationCount++
		if err := a.notify.ShowWarning(title, body); err != nil {
			slog.Warn("feiq compat startup notice balloon failed", "err", err)
		}
	}
}

// feiqNoticeFooterButtons lays out the single 确定 button right-aligned above
// the footer divider.
func feiqNoticeFooterButtons() walk.Rectangle {
	return walk.Rectangle{X: feiqNoticeClientW - confirmPad - 84, Y: feiqNoticeClientH - 50, Width: 84, Height: 34}
}

// showFeiqStartupNoticeDialog shows the painted startup-failure warning. It
// replaces the native MessageBox so its style matches the app and the FeiQ
// startup prompt.
func (a *App) showFeiqStartupNoticeDialog(reason, hint string) {
	if a.mw == nil {
		return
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
		slog.Warn("open feiq startup notice failed", "err", err)
		return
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

	_ = dlg.SetTitle(feiqNoticeHeading + " - XChat")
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
		a.paintFeiqStartupNotice(canvas, u, reason, hint)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		return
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
		if id == "feiq-notice-ok" {
			closeDialog()
		}
	}

	// Esc and Enter both dismiss this single-button notice.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(closeDialog)
		}
		_ = dlg.SetDefaultButton(cancelButton)
	}

	finishDialogLayout(dlg, body)
	u.attach()
	fitDialogClientSize(dlg, feiqNoticeClientW, feiqNoticeClientH)
	restyle()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { _ = dlg.SetFocus() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "feiq-notice-state":
			return fmt.Sprintf("feiq-notice-state: title=%q heading=%q message=%q detail=%q buttons=%q",
				feiqNoticeHeading+" - XChat", feiqNoticeHeading, reason, hint, "确定"), true
		case "feiq-notice-ok":
			closeDialog()
			return "feiq-notice-ok", true
		default:
			return "", false
		}
	}

	dlg.Run()
	restore()
}

func (a *App) paintFeiqStartupNotice(canvas *walk.Canvas, u *dialogUI, reason, hint string) {
	w, h := feiqNoticeClientW, feiqNoticeClientH
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Amber warning disc + heading, matching the painted dialog language.
	fillEllipse(canvas, a.brush(colWarning), confirmPad, 26, 44, 44)
	drawText(canvas, glyphWarning, a.fonts.iconMd, walk.RGB(255, 255, 255), a.rect(confirmPad, 26, 44, 44), tfCenter)
	drawText(canvas, feiqNoticeHeading, a.fonts.dialogTitle, colTitle,
		a.rect(confirmPad+58, 28, w-confirmPad-58-confirmPad, 40), tfLeftVC)

	contentW := w - 2*confirmPad
	msgY := 92
	_, msgH := wrapRectForWidth(canvas, reason, a.fonts.body, contentW)
	drawText(canvas, reason, a.fonts.body, colTitle, a.rect(confirmPad, msgY, contentW, msgH), tfWrap)
	detailY := msgY + msgH + 8
	_, detailH := wrapRectForWidth(canvas, hint, a.fonts.small, contentW)
	drawText(canvas, hint, a.fonts.small, colTextSub, a.rect(confirmPad, detailY, contentW, detailH), tfWrap)

	fillRect(canvas, a.brush(colHairline), confirmPad, h-66, contentW, 1)
	okBtn := feiqNoticeFooterButtons()
	u.addButtons(uiButton{id: "feiq-notice-ok", rect: okBtn, label: "确定", kind: btnPrimary})
	u.paintButtons(canvas)
	drawText(canvas, "Esc / Enter 确定", a.fonts.tiny, colTextMute,
		a.rect(confirmPad, okBtn.Y, okBtn.X-confirmPad-10, okBtn.Height), tfLeftVC)
}
