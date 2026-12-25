package ui

import (
	"syscall"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// Emoji picker shown above the composer. It is painted in the chat canvas
// like the other self-drawn popovers (message context menu / account menu),
// so it inherits the same theme tokens and rounded hairline language.

const (
	glyphEmoji = "\uE76E" // Segoe MDL2 Assets: Emoji

	emojiCols = 8
	emojiCell = 34
	emojiPad  = 10

	emReplaceSel = 0x00C2 // EM_REPLACESEL: replace the current selection (caret insertion)
)

// emojiPalette is a compact sheet of single-codepoint emoji that render
// reliably through Segoe UI Emoji on Windows 10/11.
var emojiPalette = []string{
	"😀", "😁", "😂", "🤣", "😊", "😉", "😍", "😘",
	"😜", "🤔", "😎", "😢", "😭", "😡", "👍", "👌",
	"👏", "🙏", "💪", "🎉", "🔥", "❤", "💯", "🌹",
	"☕", "🍺", "🎂", "🎁", "🌟", "✨", "💡", "✅",
}

// emojiPickerLayout anchors the picker sheet to the bottom-left of the chat
// canvas, just above the composer.
func (a *App) emojiPickerLayout(w, h int) (panel walk.Rectangle, cells []walk.Rectangle) {
	if w <= 0 || h <= 0 {
		return walk.Rectangle{}, nil
	}
	rows := (len(emojiPalette) + emojiCols - 1) / emojiCols
	pw := emojiCols*emojiCell + emojiPad*2
	ph := rows*emojiCell + emojiPad*2
	x := chatSidePad
	if x+pw > w-10 {
		x = w - 10 - pw
	}
	if x < 6 {
		x = 6
	}
	y := h - ph - 10
	if y < chatHeaderH+6 {
		y = chatHeaderH + 6
	}
	panel = a.rect(x, y, pw, ph)
	cells = make([]walk.Rectangle, len(emojiPalette))
	for i := range emojiPalette {
		col := i % emojiCols
		row := i / emojiCols
		cells[i] = a.rect(panel.X+emojiPad+col*emojiCell, panel.Y+emojiPad+row*emojiCell, emojiCell, emojiCell)
	}
	return panel, cells
}

func (a *App) emojiCellAt(lx, ly int) int {
	if !a.emojiOpen || a.chatView == nil {
		return -1
	}
	b := a.chatView.ClientBounds()
	_, cells := a.emojiPickerLayout(b.Width, b.Height)
	for i, c := range cells {
		if pointIn(c, lx, ly) {
			return i
		}
	}
	return -1
}

func (a *App) emojiPickerFont() *walk.Font {
	if a.fonts == nil {
		return nil
	}
	if a.fonts.emojiLg != nil {
		return a.fonts.emojiLg
	}
	if a.fonts.emoji != nil {
		return a.fonts.emoji
	}
	return a.fonts.body
}

func (a *App) paintEmojiPicker(canvas *walk.Canvas) {
	if !a.emojiOpen || a.chatView == nil {
		return
	}
	b := a.chatView.ClientBounds()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	panel, cells := a.emojiPickerLayout(b.Width, b.Height)
	if len(cells) == 0 {
		return
	}
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colPane), panel.X, panel.Y, panel.Width, panel.Height, 10)
	for i, c := range cells {
		if i == a.emojiHover {
			fillRound(canvas, a.brush(colFieldHi), c.X, c.Y, c.Width, c.Height, 7)
		}
	}
	font := a.emojiPickerFont()
	for i, c := range cells {
		drawText(canvas, emojiPalette[i], font, colText, c, tfCenter)
	}
}

func (a *App) toggleEmojiPicker() {
	if a.selectedPeer == "" || a.railTab == "contacts" {
		return
	}
	if a.emojiOpen {
		a.closeEmojiPicker()
		return
	}
	a.closeChatMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	a.emojiOpen = true
	a.emojiHover = -1
	if a.chatView != nil {
		_ = a.chatView.Invalidate()
	}
	if a.inputBar != nil {
		_ = a.inputBar.Invalidate()
	}
}

func (a *App) closeEmojiPicker() {
	if !a.emojiOpen {
		return
	}
	a.emojiOpen = false
	a.emojiHover = -1
	if a.chatView != nil {
		_ = a.chatView.Invalidate()
	}
	if a.inputBar != nil {
		_ = a.inputBar.Invalidate()
	}
}

// insertInputText inserts s at the caret of the composer edit through
// EM_REPLACESEL (undo and caret state stay correct) and keeps focus in the
// edit so typing can continue right after picking an emoji.
func (a *App) insertInputText(s string) {
	if a.inputEdit == nil || s == "" {
		return
	}
	ptr := syscall.StringToUTF16Ptr(s)
	win.SendMessage(a.inputEdit.Handle(), emReplaceSel, 1, uintptr(unsafe.Pointer(ptr)))
	_ = a.inputEdit.SetFocus()
	a.onInputChanged()
}
