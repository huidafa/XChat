package ui

import (
	"strings"

	"github.com/lxn/walk"
)

const composerHeight = 124

// Screenshot glyph from the same Segoe MDL2 Assets icon language as the other
// composer actions: a dashed crop frame with scissors.
const glyphShot = "\uE924"

// The composer is a rounded soft plate (a real, clipped walk Composite) that
// holds a borderless native edit on top and this painted action row underneath.

// Composer action buttons are icon-only squares aligned with the send button
// row; hovering either one shows its tooltip (file picker / 截图 shortcut).
func (a *App) inputAttachRect() walk.Rectangle {
	b := a.inputBar.ClientBounds()
	return a.rect(0, inputRowY(b.Height)+2, 30, 30)
}

// inputShotRect is the icon-only screenshot action right after the attach icon.
// It is disabled until a conversation is selected.
func (a *App) inputShotRect() walk.Rectangle {
	b := a.inputBar.ClientBounds()
	return a.rect(34, inputRowY(b.Height)+2, 30, 30)
}

// inputEmojiRect is the emoji picker toggle right after the screenshot icon.
func (a *App) inputEmojiRect() walk.Rectangle {
	b := a.inputBar.ClientBounds()
	return a.rect(68, inputRowY(b.Height)+2, 30, 30)
}

func (a *App) inputSendRect() walk.Rectangle {
	b := a.inputBar.ClientBounds()
	const w, h = 58, 30
	y := inputRowY(b.Height) + (34-h)/2
	return a.rect(b.Width-w, y, w, h)
}

// inputRowY anchors the action row close to the bottom of the composer so the
// field feels like a compact WeChat-style input instead of leaving dead space
// beneath the buttons.
func inputRowY(barHeight int) int {
	y := barHeight - 34 - 2
	if y < 0 {
		y = 0
	}
	return y
}

func (a *App) inputSendEnabled() bool {
	if a.selectedPeer == "" || a.inputEdit == nil {
		return false
	}
	if len(a.pendingForSelected()) > 0 {
		return true
	}
	return strings.TrimSpace(a.inputEdit.Text()) != ""
}

func (a *App) paintInputBar(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.inputBar.ClientBounds()
	w, h := b.Width, b.Height
	if w <= 0 || h <= 0 {
		return nil
	}
	_ = canvas.FillRectangle(a.brush(colField), b)
	a.paintComposerPendingPreviews(canvas, w)

	// Attach button: icon only, ghost until hovered.
	attachEnabled := a.selectedPeer != ""
	ar := a.inputAttachRect()
	attachFg := colAccentText
	if !attachEnabled {
		attachFg = colTextFaint
	}
	if attachEnabled && a.hoverInput == 1 {
		fillRound(canvas, a.brush(colFieldHi), ar.X, ar.Y, ar.Width, ar.Height, 8)
	}
	drawText(canvas, glyphAttach, a.fonts.icon, attachFg, ar, tfCenter)

	// Screenshot button: icon only, ghost until hovered and disabled (faint)
	// until a friend is selected.
	shotEnabled := a.selectedPeer != ""
	srShot := a.inputShotRect()
	shotFg := colAccentText
	if !shotEnabled {
		shotFg = colTextFaint
	}
	if shotEnabled && a.hoverInput == 3 {
		fillRound(canvas, a.brush(colFieldHi), srShot.X, srShot.Y, srShot.Width, srShot.Height, 8)
	}
	drawText(canvas, glyphShot, a.fonts.icon, shotFg, srShot, tfCenter)

	// Emoji picker toggle: same ghost icon treatment, highlighted while the
	// picker sheet is open.
	emojiEnabled := a.selectedPeer != ""
	er := a.inputEmojiRect()
	emojiFg := colAccentText
	if !emojiEnabled {
		emojiFg = colTextFaint
	}
	if emojiEnabled && (a.hoverInput == 4 || a.emojiOpen) {
		fillRound(canvas, a.brush(colFieldHi), er.X, er.Y, er.Width, er.Height, 8)
	}
	drawText(canvas, glyphEmoji, a.fonts.icon, emojiFg, er, tfCenter)

	// Primary send button.
	sr := a.inputSendRect()
	if a.inputSendEnabled() {
		bg := colAccent
		if a.hoverInput == 2 {
			bg = colAccentHover
		}
		fillRound(canvas, a.brush(bg), sr.X, sr.Y, sr.Width, sr.Height, 8)
		drawText(canvas, "发送", a.fonts.smallBold, walk.RGB(255, 255, 255), sr, tfCenter)
	} else {
		fillRound(canvas, a.brush(colSendDisabled), sr.X, sr.Y, sr.Width, sr.Height, 8)
		drawText(canvas, "发送", a.fonts.smallBold, colTextFaint, sr, tfCenter)
	}

	// Quiet keyboard hint between the actions; offline chats show no hint.
	hint := ""
	if a.selectedPeer != "" && a.chatOnline(a.selectedPeer) {
		hint = "Enter 发送"
	}
	if hint != "" {
		hx := srShot.X + srShot.Width + 10
		drawText(canvas, hint, a.fonts.tiny, colTextFaint, a.rect(hx, inputRowY(b.Height), sr.X-hx-10, 34), tfRightVC)
	}
	return nil
}

func (a *App) onInputBarMouseMove(x, y int, _ walk.MouseButton) {
	lx, ly := toLogical(a.inputBar, x, y)
	barW := a.inputBar.ClientBounds().Width
	removePath := ""
	if a.selectedPeer != "" {
		if p, ok := a.pendingRemoveAt(barW, lx, ly); ok {
			removePath = p.path
		}
	}
	if removePath != a.pendingHoverRemove {
		a.pendingHoverRemove = removePath
		_ = a.inputBar.Invalidate()
	}
	hover := 0
	if removePath == "" {
		if a.selectedPeer != "" && pointIn(a.inputAttachRect(), lx, ly) {
			hover = 1
		} else if a.selectedPeer != "" && pointIn(a.inputShotRect(), lx, ly) {
			hover = 3
		} else if a.selectedPeer != "" && pointIn(a.inputEmojiRect(), lx, ly) {
			hover = 4
		} else if a.inputSendEnabled() && pointIn(a.inputSendRect(), lx, ly) {
			hover = 2
		}
	}
	if hover != a.hoverInput {
		a.hoverInput = hover
		_ = a.inputBar.Invalidate()
	}
	if hover != 0 || removePath != "" {
		a.inputBar.SetCursor(walk.CursorHand())
	} else {
		a.inputBar.SetCursor(walk.CursorArrow())
	}
	// Icon-only composer actions explain themselves through a tooltip on
	// hover: the action name for files and the shortcut-aware label for 截图.
	tip := ""
	if removePath != "" {
		tip = "移除"
	} else if pointIn(a.inputAttachRect(), lx, ly) {
		tip = "添加文件"
	} else if pointIn(a.inputShotRect(), lx, ly) {
		tip = a.shotHotkeyTooltip()
	} else if pointIn(a.inputEmojiRect(), lx, ly) {
		tip = "表情"
	}
	if tip != a.inputTooltip {
		a.inputTooltip = tip
		_ = a.inputBar.SetToolTipText(tip)
	}
}

func (a *App) onInputBarMouseDown(x, y int, button walk.MouseButton) {
	a.closeChatMenu()
	if a.avatarMenuOpen {
		a.closeAvatarMenu()
		return
	}
	if button != walk.LeftButton || a.selectedPeer == "" {
		return
	}
	lx, ly := toLogical(a.inputBar, x, y)
	if p, ok := a.pendingRemoveAt(a.inputBar.ClientBounds().Width, lx, ly); ok {
		a.removePendingAttachment(p)
		return
	}
	if pointIn(a.inputAttachRect(), lx, ly) {
		a.attachFiles()
		return
	}
	if pointIn(a.inputShotRect(), lx, ly) {
		a.startScreenshotShot("button")
		return
	}
	if pointIn(a.inputEmojiRect(), lx, ly) {
		a.toggleEmojiPicker()
		return
	}
	if pointIn(a.inputSendRect(), lx, ly) && a.inputSendEnabled() {
		a.sendCurrentText()
	}
}
