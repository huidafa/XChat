package ui

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/lxn/walk"

	"qingchat/internal/core"
	"qingchat/internal/model"
)

// confirm_dialog.go is the shared destructive-action confirmation dialog for
// 删除聊天记录 and 删除离线好友. It follows the painted dialog language used by
// About/Profile/Settings: pane background, a semantic-red danger disc, clear
// irreversible warning, 取消 on the left and the danger action on the right.
// Esc (or Enter, via the hidden default cancel button) always cancels safely.
const (
	confirmClientW = 500
	confirmClientH = 286
	confirmPad     = 36
)

type confirmDialogSpec struct {
	WindowTitle  string
	Heading      string
	Message      string
	Detail       string
	Warning      string
	ConfirmLabel string
}

// factoryResetConfirmSpec is the risk-warning prompt shown before factory
// reset. Text lengths are budgeted so the fixed 500x286 dialog never overlaps
// the footer divider (y=220) or clips horizontally.
func factoryResetConfirmSpec() confirmDialogSpec {
	return confirmDialogSpec{
		WindowTitle:  "恢复出厂设置 - XChat",
		Heading:      "确定恢复出厂设置吗？",
		Message:      "将删除所有聊天记录、历史记录、好友、配置文件与身份数据，恢复为新电脑第一次启动的状态。",
		Detail:       "已下载的文件保留；端口、主题与好友地址等设置都会重置。",
		Warning:      "风险提示：扫描数据与聊天记录将丢失，不可恢复！",
		ConfirmLabel: "确认恢复出厂",
	}
}

func confirmFooterButtons() (cancel, confirm walk.Rectangle) {
	confirm = walk.Rectangle{X: confirmClientW - confirmPad - 116, Y: confirmClientH - 50, Width: 116, Height: 34}
	cancel = walk.Rectangle{X: confirm.X - 10 - 84, Y: confirm.Y, Width: 84, Height: 34}
	return
}

// showConfirmDialog runs a modal danger confirmation. onConfirm executes only
// after the dialog has closed and the previous active-dialog state has been
// restored, so the callback can safely refresh the UI or show an error.
func (a *App) showConfirmDialog(spec confirmDialogSpec, onConfirm func()) {
	if a.mw == nil {
		return
	}
	a.closeChatMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	prevDialog, prevUI, prevAuto := a.activeDialog, a.activeDialogUI, a.settingsAuto

	var (
		dlg  *walk.Dialog
		body *walk.CustomWidget
	)
	u := &dialogUI{app: a}
	dlg, err := walk.NewDialogWithFixedSize(a.mw)
	if err != nil {
		walk.MsgBox(a.mw, "打开确认窗口失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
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

	_ = dlg.SetTitle(spec.WindowTitle)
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
		a.paintConfirmDialog(canvas, u, spec)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		walk.MsgBox(a.mw, "打开确认窗口失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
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
	confirmed := false
	closeDialog := func() {
		if closed {
			return
		}
		closed = true
		dlg.Cancel()
	}
	u.onAction = func(id string) {
		switch id {
		case "confirm-cancel":
			closeDialog()
		case "confirm-ok":
			confirmed = true
			closeDialog()
		}
	}

	// Hidden cancel button: Esc closes. Making it the default button too means
	// Enter safely cancels rather than confirming an irreversible deletion.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(closeDialog)
		}
		_ = dlg.SetDefaultButton(cancelButton)
	}

	finishDialogLayout(dlg, body)
	u.attach()
	fitDialogClientSize(dlg, confirmClientW, confirmClientH)
	restyle()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { _ = dlg.SetFocus() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "confirm-state":
			return fmt.Sprintf("confirm-state: title=%q heading=%q message=%q detail=%q warning=%q confirm=%q",
				spec.WindowTitle, spec.Heading, spec.Message, spec.Detail, spec.Warning, spec.ConfirmLabel), true
		case "confirm-ok":
			confirmed = true
			closeDialog()
			return "confirm-ok", true
		case "confirm-cancel":
			closeDialog()
			return "confirm-cancel", true
		default:
			return "", false
		}
	}

	dlg.Run()
	restore()
	if confirmed && onConfirm != nil {
		onConfirm()
	}
}

func (a *App) paintConfirmDialog(canvas *walk.Canvas, u *dialogUI, spec confirmDialogSpec) {
	w, h := confirmClientW, confirmClientH
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Semantic-red danger disc with trash glyph + title.
	fillEllipse(canvas, a.brush(colDanger), confirmPad, 26, 44, 44)
	drawText(canvas, glyphDelete, a.fonts.iconMd, walk.RGB(255, 255, 255), a.rect(confirmPad, 26, 44, 44), tfCenter)
	drawText(canvas, spec.Heading, a.fonts.dialogTitle, colTitle,
		a.rect(confirmPad+58, 28, w-confirmPad-58-confirmPad, 40), tfLeftVC)

	contentW := w - 2*confirmPad
	msgY := 92
	_, msgH := wrapRectForWidth(canvas, spec.Message, a.fonts.body, contentW)
	drawText(canvas, spec.Message, a.fonts.body, colTitle, a.rect(confirmPad, msgY, contentW, msgH), tfWrap)
	detailY := msgY + msgH + 10
	_, detailH := wrapRectForWidth(canvas, spec.Detail, a.fonts.small, contentW)
	drawText(canvas, spec.Detail, a.fonts.small, colTextSub, a.rect(confirmPad, detailY, contentW, detailH), tfWrap)
	warnY := detailY + detailH + 12
	if spec.Warning != "" {
		drawText(canvas, glyphWarning, a.fonts.iconSm, colDanger, a.rect(confirmPad, warnY, 18, 20), tfCenter)
		drawText(canvas, spec.Warning, a.fonts.smallBold, colDanger,
			a.rect(confirmPad+24, warnY, contentW-24, 20), tfLeftVC)
	}

	// Footer: quiet hint on the left, 取消 + destructive action on the right.
	fillRect(canvas, a.brush(colHairline), confirmPad, h-66, contentW, 1)
	cancelBtn, confirmBtn := confirmFooterButtons()
	u.addButtons(
		uiButton{id: "confirm-cancel", rect: cancelBtn, label: "取消", kind: btnTonal},
		uiButton{id: "confirm-ok", rect: confirmBtn, label: spec.ConfirmLabel, kind: btnDanger},
	)
	u.paintButtons(canvas)
	drawText(canvas, "Esc 取消", a.fonts.tiny, colTextMute,
		a.rect(confirmPad, confirmBtn.Y, cancelBtn.X-confirmPad-10, confirmBtn.Height), tfLeftVC)
}

// clearReceivedFilesSpec builds the confirmation copy for emptying the
// received-files download directory from Settings → 文件接收.
func clearReceivedFilesSpec(files int, bytes int64) confirmDialogSpec {
	return confirmDialogSpec{
		WindowTitle:  "清空接收文件 - XChat",
		Heading:      "清空接收文件目录？",
		Message:      fmt.Sprintf("将删除保存位置中的 %d 个文件，共 %s。", files, formatBytes(bytes)),
		Detail:       "聊天记录、好友和设置会保留；清空后已接收的文件将无法再打开。",
		Warning:      "文件删除后无法恢复。",
		ConfirmLabel: "清空文件",
	}
}

// conversationDeleteSpec builds the confirmation copy for deleting one chat.
func conversationDeleteSpec(peerName string, messageCount int) confirmDialogSpec {
	return confirmDialogSpec{
		WindowTitle:  "删除聊天记录 - XChat",
		Heading:      "删除聊天记录",
		Message:      fmt.Sprintf("删除与「%s」的全部聊天记录。", peerName),
		Detail:       fmt.Sprintf("共 %d 条消息。好友会保留，之后仍可继续聊天。", messageCount),
		Warning:      "聊天记录删除后无法恢复。",
		ConfirmLabel: "删除聊天记录",
	}
}

// offlineContactDeleteSpec builds the confirmation copy for deleting an offline
// friend. It always states that any chat history is removed as well, and that
// the friend automatically reappears the next time they come online.
func offlineContactDeleteSpec(peerName string, messageCount int) confirmDialogSpec {
	detail := "如果当前还有聊天记录，也会一并删除。"
	if messageCount > 0 {
		detail = fmt.Sprintf("与对方的 %d 条聊天记录也会一并删除。", messageCount)
	}
	return confirmDialogSpec{
		WindowTitle:  "删除好友 - XChat",
		Heading:      "删除好友",
		Message:      fmt.Sprintf("删除离线好友「%s」？", peerName),
		Detail:       detail + "\n对方下次上线时，会自动重新出现在通讯录中。",
		Warning:      "好友和聊天记录删除后无法恢复。",
		ConfirmLabel: "删除好友",
	}
}

// startConvMenuAction opens the matching confirmation after a row-menu click.
func (a *App) startConvMenuAction(peerID, action string) {
	name := a.peerName(peerID)
	count := len(a.messagesByPeer[peerID])
	switch action {
	case "chat":
		if count == 0 {
			return
		}
		a.showConfirmDialog(conversationDeleteSpec(name, count), func() {
			a.performDeleteConversation(peerID)
		})
	case "contact":
		if p, ok := a.peerByID[peerID]; ok && p.Online {
			a.refreshData(false)
			a.invalidateAll()
			walk.MsgBox(a.mw, "无法删除好友", "对方当前在线，只能删除离线好友。请等对方离线后再试。", walk.MsgBoxOK|walk.MsgBoxIconInformation)
			return
		}
		a.showConfirmDialog(offlineContactDeleteSpec(name, count), func() {
			a.performDeleteOfflineContact(peerID)
		})
	}
}

func (a *App) clearSelectedPeerAfterDelete(peerID string) {
	if a.contactSelected == peerID {
		a.contactSelected = ""
		a.contactProfileActionHover = false
	}
	a.dropPendingAttachmentsFor(peerID)
	if a.selectedPeer != peerID {
		return
	}
	a.selectedPeer = ""
	a.chatStick = true
	a.chatScrollTop = 0
	if a.inputEdit != nil {
		_ = a.inputEdit.SetText("")
		_ = a.inputEdit.SetReadOnly(true)
		_ = a.inputEdit.SetCueBanner("选择好友后开始聊天")
	}
}

func (a *App) performDeleteConversation(peerID string) {
	name := a.peerName(peerID)
	n, err := a.deleteConversationCompat(peerID)
	if err != nil {
		msg := "删除失败，请稍后重试。"
		if errors.Is(err, core.ErrTransferInProgress) {
			msg = "有文件正在传输，请等待传输完成后再删除聊天记录。"
		}
		walk.MsgBox(a.mw, "无法删除聊天记录", msg, walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	a.closeChatMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	a.clearSelectedPeerAfterDelete(peerID)
	a.refreshData(false)
	a.invalidateAll()
	slog.Info("chat history deleted", "peer", peerID, "messages", n, "name", name)
}

func (a *App) performDeleteOfflineContact(peerID string) {
	name := a.peerName(peerID)
	// A merged contact is offline only while every protocol alias is offline.
	for _, rawID := range a.peerAliases[peerID] {
		if a.rawViewOnline(rawID) {
			a.refreshData(false)
			a.invalidateAll()
			walk.MsgBox(a.mw, "无法删除好友", "对方当前在线，只能删除离线好友。请等对方离线后再试。", walk.MsgBoxOK|walk.MsgBoxIconInformation)
			return
		}
	}
	n, err := a.svc.DeleteOfflineContact(peerID)
	if err != nil {
		var msg string
		switch {
		case errors.Is(err, core.ErrContactOnline):
			a.refreshData(false)
			a.invalidateAll()
			msg = "对方当前在线，只能删除离线好友。请等对方离线后再试。"
		case errors.Is(err, core.ErrTransferInProgress):
			msg = "有文件正在传输，请等待传输完成后再删除好友。"
		default:
			msg = "删除失败，请稍后重试。"
		}
		walk.MsgBox(a.mw, "无法删除好友", msg, walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	// Remove hidden FeiQ aliases (history + peer entry) so the deleted friend
	// does not immediately reappear as a FeiQ-only contact.
	for _, rawID := range a.peerAliases[peerID] {
		if !a.isFeiqPeer(rawID) || a.feiq == nil {
			continue
		}
		if fn, ferr := a.feiq.ForgetOfflinePeer(rawID); ferr != nil {
			slog.Warn("feiq forgot offline peer failed", "peer", rawID, "err", ferr)
		} else {
			n += fn
		}
	}
	a.closeChatMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	a.clearSelectedPeerAfterDelete(peerID)
	a.refreshData(false)
	a.invalidateAll()
	slog.Info("offline friend deleted", "peer", peerID, "name", name, "messages", n)
}
