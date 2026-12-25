package ui

import (
	"fmt"
	"strings"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// onboarding_dialog.go implements the first-run nickname window. A fresh data
// directory starts with the computer name as a placeholder; cfg.NicknameSet is
// false until the user explicitly saves a nickname here or in 个人资料. The
// window is shown once shortly after the main window appears, and on later
// launches it is skipped as soon as NicknameSet is true. Closing it with
// 「稍后再说」、Esc/X leaves the flag false, so the next launch asks again.
const (
	onboardClientW = 500
	onboardClientH = 356
	onboardPad     = 34
)

func onboardCardRect() walk.Rectangle {
	return walk.Rectangle{X: onboardPad, Y: 100, Width: onboardClientW - 2*onboardPad, Height: 130}
}

func onboardNameFieldRect() (field, edit walk.Rectangle) {
	card := onboardCardRect()
	field = walk.Rectangle{X: card.X + 94, Y: card.Y + 42, Width: card.Right() - 24 - (card.X + 94), Height: 44}
	edit = insetRect(field, 14, 10, 14, 10)
	return
}

func onboardFooterButtons() (skip, save walk.Rectangle) {
	save = walk.Rectangle{X: onboardClientW - onboardPad - 108, Y: onboardClientH - 50, Width: 108, Height: 34}
	skip = walk.Rectangle{X: save.X - 10 - 88, Y: save.Y, Width: 88, Height: 34}
	return
}

// showOnboardingDialog runs the first-run nickname editor. The caller is
// responsible for checking NeedsNicknameSetup and that no other modal is open.
func (a *App) showOnboardingDialog() {
	if a.mw == nil || a.activeDialog != nil {
		return
	}
	a.closeRecallMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	prevDialog, prevUI, prevAuto := a.activeDialog, a.activeDialogUI, a.settingsAuto

	nameErr := ""
	confirmed := false
	var (
		dlg      *walk.Dialog
		body     *walk.CustomWidget
		nameEdit *walk.LineEdit
	)
	u := &dialogUI{app: a}
	dlg, err := walk.NewDialogWithFixedSize(a.mw)
	if err != nil {
		walk.MsgBox(a.mw, "打开昵称设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	defer dlg.Dispose()
	a.activeDialog = dlg
	a.activeDialogUI = u
	a.settingsAuto = nil
	a.onboardingOpen = true
	restore := func() {
		a.onboardingOpen = false
		a.activeDialog = prevDialog
		a.activeDialogUI = prevUI
		a.settingsAuto = prevAuto
	}
	defer restore()

	_ = dlg.SetTitle("设置昵称 - XChat")
	_ = dlg.SetIcon(a.icon)
	setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
	dlg.SetSuspended(true)

	nameEdit, err = walk.NewLineEdit(dlg)
	if err != nil {
		walk.MsgBox(a.mw, "打开昵称设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	nameEdit.SetFont(a.fonts.body)
	nameEdit.SetTextColor(colText)
	nameEdit.SetBackground(newBgBrush(colField))
	nameEdit.SetMaxLength(40)
	setCueAlways(nameEdit, "输入昵称，最多 40 个字")
	flattenEdit(nameEdit.Handle())

	paint := func(canvas *walk.Canvas, update walk.Rectangle) error {
		if body == nil {
			return nil
		}
		b := body.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return nil
		}
		a.paintOnboardingDialog(canvas, u, nameEdit, nameErr)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		walk.MsgBox(a.mw, "打开昵称设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	body.SetPaintMode(walk.PaintBuffered)
	body.SetInvalidatesOnResize(true)
	u.body = body

	layoutEdit := func() {
		if nameEdit == nil {
			return
		}
		_, edit := onboardNameFieldRect()
		_ = nameEdit.SetBounds(edit)
	}
	restyleDialog := func() {
		dlg.SetBackground(newBgBrush(colPane))
		if nameEdit != nil {
			nameEdit.SetBackground(newBgBrush(colField))
			nameEdit.SetTextColor(colText)
		}
		setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
		if body != nil {
			_ = body.Invalidate()
		}
	}
	u.restyle = restyleDialog

	skip := func() {
		dlg.Cancel()
	}
	save := func() {
		name := strings.TrimSpace(nameEdit.Text())
		if name == "" {
			nameErr = "请输入昵称，或点「稍后再说」暂时跳过。"
			_ = nameEdit.SetFocus()
			_ = body.Invalidate()
			return
		}
		if err := a.setNicknameCompat(name); err != nil {
			walk.MsgBox(dlg, "保存昵称失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return
		}
		confirmed = true
		dlg.Accept()
	}

	u.onAction = func(id string) {
		switch id {
		case "onboard-skip":
			skip()
		case "onboard-save":
			save()
		}
	}

	nameEdit.KeyDown().Attach(func(key walk.Key) {
		switch key {
		case walk.KeyReturn:
			save()
			return
		case walk.KeyEscape:
			skip()
			return
		}
		if nameErr != "" {
			nameErr = ""
		}
		_ = body.Invalidate()
	})
	nameEdit.TextChanged().Attach(func() {
		if nameErr != "" {
			nameErr = ""
		}
		if body != nil {
			_ = body.Invalidate()
		}
	})

	// Esc closes via the hidden cancel button; title-bar X also cancels
	// without changing the nickname-configured flag.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(skip)
		}
	}
	dlg.KeyDown().Attach(func(key walk.Key) {
		if key == walk.KeyEscape {
			skip()
		}
	})

	// Keep Tab/Shift+Tab on the single edit instead of letting IsDialogMessage
	// move focus to the painted body.
	refocusName := func() {
		_ = nameEdit.SetFocus()
		nameEdit.SetTextSelection(0, len(nameEdit.Text()))
	}
	tabAction := walk.NewAction()
	_ = tabAction.SetShortcut(walk.Shortcut{Key: walk.KeyTab})
	tabAction.Triggered().Attach(refocusName)
	_ = dlg.ShortcutActions().Add(tabAction)
	shiftTabAction := walk.NewAction()
	_ = shiftTabAction.SetShortcut(walk.Shortcut{Modifiers: walk.ModShift, Key: walk.KeyTab})
	shiftTabAction.Triggered().Attach(refocusName)
	_ = dlg.ShortcutActions().Add(shiftTabAction)
	defer func() {
		_ = tabAction.SetShortcut(walk.Shortcut{})
		_ = shiftTabAction.SetShortcut(walk.Shortcut{})
		_ = dlg.ShortcutActions().Clear()
	}()

	relayout := func() {
		layoutEdit()
		_ = body.Invalidate()
	}
	finishDialogLayout(dlg, body, nameEdit)
	dlg.SizeChanged().Attach(relayout)
	body.SizeChanged().Attach(relayout)
	u.attach()
	fitDialogClientSize(dlg, onboardClientW, onboardClientH)
	layoutEdit()
	restyleDialog()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { refocusName() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "onboard-state":
			return fmt.Sprintf("onboard-state: open=true name=%q err=%q nicknameSet=%v needed=%v",
				nameEdit.Text(), nameErr, a.svc.Store().Config().NicknameSet, a.svc.NeedsNicknameSetup()), true
		case "onboard-field":
			_ = nameEdit.SetText(arg)
			nameErr = ""
			_ = body.Invalidate()
			return "onboard-field: name", true
		case "onboard-save":
			save()
			return "onboard-save", true
		case "onboard-skip":
			skip()
			return "onboard-skip", true
		default:
			return "", false
		}
	}

	dlg.Run()
	restore()
	if confirmed {
		a.refreshData(false)
		a.invalidateAll()
		a.scheduleIdleFocus()
	}
}

func (a *App) paintOnboardingDialog(canvas *walk.Canvas, u *dialogUI, nameEdit *walk.LineEdit, nameErr string) {
	w, h := onboardClientW, onboardClientH
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Brand tile + welcome heading.
	a.drawBrandTile(canvas, onboardPad, 24, 52, 13)
	drawText(canvas, "欢迎使用 XChat", a.fonts.dialogTitle, colTitle,
		a.rect(onboardPad+68, 22, w-onboardPad-68-onboardPad, 38), tfLeftVC)
	drawText(canvas, "先告诉身边的好友怎么称呼你。", a.fonts.small, colTextSub,
		a.rect(onboardPad+68, 60, w-onboardPad-68-onboardPad, 20), tfLeftVC)

	card := onboardCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)

	// Avatar preview follows the edit text; empty shows a neutral placeholder.
	display := strings.TrimSpace(nameEdit.Text())
	if display == "" {
		display = "我"
	}
	a.drawAvatar(canvas, card.X+24, card.Y+24, 56, display, a.brush(colCanvas), 0)

	field, _ := onboardNameFieldRect()
	drawText(canvas, "昵称", a.fonts.smallBold, colTextSub, a.rect(field.X, card.Y+20, 180, 18), tfLeftVC)
	a.drawInputPlate(canvas, field, controlFocused(nameEdit))

	helper := "最多 40 个字符；保存后会通知在线好友并更新对方联系人。"
	helperColor := colTextMute
	if nameErr != "" {
		helper = nameErr
		helperColor = colDanger
	}
	drawText(canvas, helper, a.fonts.tiny, helperColor,
		a.rect(field.X, field.Y+field.Height+8, field.Width, 18), tfLeftVC|tfEllipsis)

	noteY := card.Y + card.Height + 20
	fillEllipse(canvas, a.brush(colAccentSofter), onboardPad, noteY+1, 30, 30)
	drawText(canvas, glyphLock, a.fonts.iconSm, colAccentText, a.rect(onboardPad, noteY+1, 30, 30), tfCenter)
	drawText(canvas, "昵称与聊天记录只保存在这台电脑上，不会上传到服务器。", a.fonts.small, colTextSub,
		a.rect(onboardPad+42, noteY, w-2*onboardPad-42, 22), tfLeftVC)
	drawText(canvas, "点「稍后再说」或按 Esc 可暂时跳过；设置成功后下次启动不再弹出。", a.fonts.tiny, colTextMute,
		a.rect(onboardPad+42, noteY+23, w-2*onboardPad-42, 18), tfLeftVC|tfEllipsis)

	fillRect(canvas, a.brush(colHairline), onboardPad, h-64, w-2*onboardPad, 1)
	skipRect, saveRect := onboardFooterButtons()
	u.addButtons(
		uiButton{id: "onboard-skip", rect: skipRect, label: "稍后再说", kind: btnTonal},
		uiButton{id: "onboard-save", rect: saveRect, label: "开始使用", kind: btnPrimary},
	)
	u.paintButtons(canvas)
	drawText(canvas, "按 Enter 开始使用", a.fonts.tiny, colTextMute,
		a.rect(onboardPad, saveRect.Y, skipRect.X-onboardPad-10, saveRect.Height), tfLeftVC)
}
