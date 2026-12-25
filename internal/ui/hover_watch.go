package ui

import (
	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// cursorInside reports whether the real mouse pointer is over the client area
// of w. ScreenToClient and GetClientRect work in physical pixels, so this is
// correct at any DPI without converting to logical units.
func cursorInside(w walk.Window) bool {
	if w == nil || w.Handle() == 0 {
		return false
	}
	var pt win.POINT
	if !win.GetCursorPos(&pt) {
		return false
	}
	var rc win.RECT
	if !win.GetClientRect(w.Handle(), &rc) {
		return false
	}
	if !win.ScreenToClient(w.Handle(), &pt) {
		return false
	}
	return int(pt.X) >= 0 && int(pt.Y) >= 0 && int(pt.X) < int(rc.Right) && int(pt.Y) < int(rc.Bottom)
}

// clearStaleHovers runs on the UI thread from focusPump. walk's custom widgets
// receive MouseMove only while the pointer is inside them, so a highlight set
// on the last move would otherwise stick after the cursor leaves (the plus
// button, a conversation row, a file card, a composer action, the rail …).
// Polling the real pointer position clears those transient states promptly.
func (a *App) clearStaleHovers() {
	if a.hoverSidebar >= 0 && !cursorInside(a.sidebar) {
		a.hoverSidebar = -1
		_ = a.sidebar.SetToolTipText("")
		_ = a.sidebar.Invalidate()
	}
	if a.hoverAddSeed && !cursorInside(a.addSeedBtn) {
		a.hoverAddSeed = false
		_ = a.addSeedBtn.Invalidate()
	}
	if a.hoverPeer != "" && !cursorInside(a.convList) {
		a.hoverPeer = ""
		_ = a.convList.Invalidate()
	}
	if a.hoverInput != 0 && !cursorInside(a.inputBar) {
		a.hoverInput = 0
		_ = a.inputBar.Invalidate()
	}
	if a.hoverFileMsg != "" && !cursorInside(a.chatView) {
		a.hoverFileMsg = ""
		_ = a.chatView.Invalidate()
	}
	if u := a.activeDialogUI; u != nil && u.hover != "" && u.body != nil && !cursorInside(u.body) {
		u.hover = ""
		_ = u.body.Invalidate()
	}
}
