package ui

import (
	"fmt"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// unsaved_dialog.go is the painted three-choice dialog shown when leaving a
// settings page with unsaved changes. It follows the same dialog language as
// the shared confirmation dialog (pane background, accent disc, footer divider,
// tonal/primary buttons, 取消 on the left, primary action on the right) but
// stays compact and uses a single short sentence.
const (
	unsavedClientW = 500
	unsavedClientH = 212
)

func unsavedFooterButtons() (save, discard walk.Rectangle) {
	save = walk.Rectangle{X: unsavedClientW - confirmPad - 92, Y: unsavedClientH - 50, Width: 92, Height: 34}
	discard = walk.Rectangle{X: save.X - 10 - 88, Y: save.Y, Width: 88, Height: 34}
	return
}

// showUnsavedDialog runs the modal prompt and returns walk.DlgCmdYes (保存)
// or walk.DlgCmdNo (不保存). Esc or closing the dialog returns walk.DlgCmdCancel,
// which keeps the current page open for further editing.
func (a *App) showUnsavedDialog() int {
	result := walk.DlgCmdCancel
	if a.mw == nil {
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

	_ = dlg.SetTitle("未保存的更改 - XChat")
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
		a.paintUnsavedDialog(canvas, u)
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
		case "unsaved-discard":
			result = walk.DlgCmdNo
			closeDialog()
		case "unsaved-save":
			result = walk.DlgCmdYes
			closeDialog()
		}
	}

	// Hidden cancel button: Esc (and Enter, safe default) keeps editing.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(func() {
				result = walk.DlgCmdCancel
				closeDialog()
			})
		}
		_ = dlg.SetDefaultButton(cancelButton)
	}

	finishDialogLayout(dlg, body)
	u.attach()
	fitDialogClientSize(dlg, unsavedClientW, unsavedClientH)
	restyle()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { _ = dlg.SetFocus() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "unsaved-state":
			return fmt.Sprintf("unsaved-state: heading=%q message=%q buttons=%q",
				"未保存的更改", "要保存当前修改吗？", "不保存,保存"), true
		case "unsaved-save":
			result = walk.DlgCmdYes
			closeDialog()
			return "unsaved-save", true
		case "unsaved-discard":
			result = walk.DlgCmdNo
			closeDialog()
			return "unsaved-discard", true
		case "unsaved-cancel":
			result = walk.DlgCmdCancel
			closeDialog()
			return "unsaved-cancel", true
		default:
			return "", false
		}
	}

	dlg.Run()
	restore()
	return result
}

func (a *App) paintUnsavedDialog(canvas *walk.Canvas, u *dialogUI) {
	w, h := unsavedClientW, unsavedClientH
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Accent info disc + title, same painted language as the shared confirm dialog.
	fillEllipse(canvas, a.brush(colAccent), confirmPad, 26, 44, 44)
	drawText(canvas, glyphInfo, a.fonts.iconMd, walk.RGB(255, 255, 255), a.rect(confirmPad, 26, 44, 44), tfCenter)
	drawText(canvas, "未保存的更改", a.fonts.dialogTitle, colTitle,
		a.rect(confirmPad+58, 28, w-confirmPad-58-confirmPad, 40), tfLeftVC)

	drawText(canvas, "要保存当前修改吗？", a.fonts.body, colTitle,
		a.rect(confirmPad, 96, w-2*confirmPad, 24), tfLeftVC)

	fillRect(canvas, a.brush(colHairline), confirmPad, h-66, w-2*confirmPad, 1)
	saveBtn, discardBtn := unsavedFooterButtons()
	u.addButtons(
		uiButton{id: "unsaved-discard", rect: discardBtn, label: "不保存", kind: btnTonal},
		uiButton{id: "unsaved-save", rect: saveBtn, label: "保存", kind: btnPrimary},
	)
	u.paintButtons(canvas)
}
