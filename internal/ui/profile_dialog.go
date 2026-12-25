package ui

import (
	"fmt"
	"strings"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// profile_dialog.go is the dedicated 个人资料 editor reached from the avatar
// popover. It is intentionally not the Settings dialog: Settings only contains
// app/network preferences (appearance / files / network / history), so
// "个人资料" and "设置" are two clear destinations instead of three paths into
// the same window.

const (
	profileClientW = 540
	profileClientH = 392
	profilePad     = 36
)

func profileCardRect() walk.Rectangle {
	return walk.Rectangle{X: profilePad, Y: 102, Width: profileClientW - 2*profilePad, Height: 150}
}

func profileNameFieldRect() (field, edit walk.Rectangle) {
	card := profileCardRect()
	field = walk.Rectangle{X: card.X + 112, Y: card.Y + 46, Width: card.Right() - 26 - (card.X + 112), Height: 46}
	edit = insetRect(field, 14, 10, 14, 10)
	return
}

func (a *App) showProfileDialog() {
	if a.mw == nil {
		return
	}
	a.closeRecallMenu()
	a.closeAvatarMenu()
	self := a.svc.Self()
	nameErr := ""

	var (
		dlg      *walk.Dialog
		body     *walk.CustomWidget
		nameEdit *walk.LineEdit
	)
	u := &dialogUI{app: a}

	dlg, err := walk.NewDialogWithFixedSize(a.mw)
	if err != nil {
		walk.MsgBox(a.mw, "打开个人资料失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	defer dlg.Dispose()
	a.activeDialog = dlg
	a.activeDialogUI = u
	defer func() {
		a.activeDialog = nil
		a.activeDialogUI = nil
		a.settingsAuto = nil
	}()
	_ = dlg.SetTitle("个人资料 - XChat")
	_ = dlg.SetIcon(a.icon)
	setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
	dlg.SetSuspended(true)

	nameEdit, err = walk.NewLineEdit(dlg)
	if err != nil {
		walk.MsgBox(a.mw, "打开个人资料失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	nameEdit.SetFont(a.fonts.body)
	nameEdit.SetTextColor(colText)
	nameEdit.SetBackground(newBgBrush(colField))
	nameEdit.SetMaxLength(40)
	setCueAlways(nameEdit, "你的昵称")
	flattenEdit(nameEdit.Handle())
	_ = nameEdit.SetText(self.Name)

	paint := func(canvas *walk.Canvas, update walk.Rectangle) error {
		if body == nil {
			return nil
		}
		b := body.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return nil
		}
		a.paintProfileDialog(canvas, u, b.Width, b.Height, nameEdit, nameErr)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		walk.MsgBox(a.mw, "打开个人资料失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	body.SetPaintMode(walk.PaintBuffered)
	body.SetInvalidatesOnResize(true)
	u.body = body

	layoutEdit := func() {
		if nameEdit == nil {
			return
		}
		_, edit := profileNameFieldRect()
		_ = nameEdit.SetBounds(edit)
	}
	restyleDialog := func() {
		dlg.SetBackground(newBgBrush(colCanvas))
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

	save := func() {
		name := strings.TrimSpace(nameEdit.Text())
		if name == "" {
			nameErr = "请输入昵称，好友会在聊天和名单中看到它。"
			_ = nameEdit.SetFocus()
			_ = body.Invalidate()
			return
		}
		if err := a.setNicknameCompat(name); err != nil {
			walk.MsgBox(dlg, "保存个人资料失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return
		}
		a.refreshData(false)
		a.invalidateAll()
		dlg.Accept()
	}
	cancel := func() {
		dlg.Cancel()
	}

	u.onAction = func(id string) {
		switch id {
		case "profile-cancel":
			cancel()
		case "profile-save":
			save()
		}
	}

	// Native Enter/Escape plus the hidden cancel button (IsDialogMessage turns
	// Esc into IDCANCEL before the edit sees a key-down event).
	nameEdit.KeyDown().Attach(func(key walk.Key) {
		switch key {
		case walk.KeyReturn:
			save()
			return
		case walk.KeyEscape:
			cancel()
			return
		}
		if nameErr != "" {
			nameErr = ""
		}
		// Repaint so the avatar initials follow the text being typed.
		_ = body.Invalidate()
	})
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(cancel)
		}
	}
	dlg.KeyDown().Attach(func(key walk.Key) {
		if key == walk.KeyEscape {
			cancel()
		}
	})

	// A single edit field: keep Tab/Shift+Tab on it instead of letting
	// IsDialogMessage move focus to the painted body.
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
	fitDialogClientSize(dlg, profileClientW, profileClientH)
	layoutEdit()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { refocusName() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "profile-field":
			_ = nameEdit.SetText(arg)
			nameErr = ""
			_ = body.Invalidate()
			return "profile-field: name", true
		case "profile-state":
			return fmt.Sprintf("profile-state: name=%q err=%q", nameEdit.Text(), nameErr), true
		case "profile-save":
			save()
			return "profile-save", true
		case "profile-cancel":
			cancel()
			return "profile-cancel", true
		default:
			return "", false
		}
	}

	dlg.Run()
}

// paintProfileDialog draws the compact nickname editor with the same theme
// tokens and button language as the settings window.
func (a *App) paintProfileDialog(canvas *walk.Canvas, u *dialogUI, w, h int, nameEdit *walk.LineEdit, nameErr string) {
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	drawText(canvas, "个人资料", a.fonts.dialogTitle, colTitle, a.rect(profilePad, 22, 400, 36), tfLeftVC)
	drawText(canvas, "设置好友在聊天、会话列表和通讯录中看到的名字。", a.fonts.small, colTextSub,
		a.rect(profilePad, 60, w-2*profilePad, 22), tfLeftVC)

	card := profileCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)

	// Avatar preview follows the edit text while preserving a sensible initial
	// when the field is temporarily empty.
	display := strings.TrimSpace(nameEdit.Text())
	if display == "" {
		display = nameOr(a.self.Name, "我")
	}
	a.drawAvatar(canvas, card.X+24, card.Y+24, 64, display, a.brush(colCanvas), 0)

	field, _ := profileNameFieldRect()
	drawText(canvas, "昵称", a.fonts.smallBold, colTextSub, a.rect(field.X, card.Y+24, 180, 18), tfLeftVC)
	a.drawInputPlate(canvas, field, controlFocused(nameEdit))

	helper := "最多 40 个字符；保存后会通知在线好友并更新对方联系人。"
	helperColor := colTextMute
	if nameErr != "" {
		helper = nameErr
		helperColor = colDanger
	}
	drawText(canvas, helper, a.fonts.tiny, helperColor, a.rect(field.X, field.Y+field.Height+10, field.Width, 18), tfLeftVC)

	noteY := card.Y + card.Height + 24
	fillEllipse(canvas, a.brush(colAccentSofter), profilePad, noteY+1, 30, 30)
	drawText(canvas, glyphLock, a.fonts.iconSm, colAccentText, a.rect(profilePad, noteY+1, 30, 30), tfCenter)
	drawText(canvas, "昵称与聊天记录只保存在这台电脑上，不会上传到服务器。", a.fonts.small, colTextSub,
		a.rect(profilePad+42, noteY, w-2*profilePad-42, 30), tfLeftVC)

	fillRect(canvas, a.brush(colHairline), profilePad, h-64, w-2*profilePad, 1)
	saveRect := walk.Rectangle{X: w - profilePad - 92, Y: h - 50, Width: 92, Height: 34}
	cancelRect := walk.Rectangle{X: saveRect.X - 10 - 80, Y: saveRect.Y, Width: 80, Height: 34}
	u.addButtons(
		uiButton{id: "profile-cancel", rect: cancelRect, label: "取消", kind: btnTonal},
		uiButton{id: "profile-save", rect: saveRect, label: "保存", kind: btnPrimary},
	)
	drawText(canvas, "修改后立即生效，并会通知在线好友。", a.fonts.tiny, colTextMute,
		a.rect(profilePad, saveRect.Y, 270, saveRect.Height), tfLeftVC)
	u.paintButtons(canvas)
}
