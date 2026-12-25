package ui

import "github.com/lxn/walk"

// conv_menu.go implements the single-action context menu on conversation rows:
//   - 消息 list, a row that has chat history: 删除聊天记录…
//   - 通讯录 list, an offline friend:        删除好友…
//
// Right-clicking any other row (online friend, or a message row with no
// history) does not open the menu. The menu floats inside the conversation
// column and reuses the same rounded hairline language as the recall menu.
const (
	convRowMenuW = 164
	convRowMenuH = 36
)

func (a *App) convRowMenuLabel() string {
	switch a.convMenuAction {
	case "chat":
		return "删除聊天记录…"
	case "contact":
		return "删除好友…"
	default:
		return ""
	}
}

// convRowMenuTargetAt maps a point in the conversation list to a peer and the
// only valid destructive action for the current tab.
func (a *App) convRowMenuTargetAt(lx, ly int) (peerID, action string) {
	idx := a.convRowAt(lx, ly)
	if idx < 0 || idx >= len(a.filtered) {
		return "", ""
	}
	p := a.filtered[idx]
	if a.railTab == "contacts" {
		if p.Online || a.isFeiqPeer(p.ID) {
			return "", ""
		}
		return p.ID, "contact"
	}
	if len(a.messagesByPeer[p.ID]) == 0 {
		return "", ""
	}
	return p.ID, "chat"
}

func (a *App) openConvRowMenuAt(lx, ly int) {
	a.closeRecallMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	peerID, action := a.convRowMenuTargetAt(lx, ly)
	if peerID == "" || action == "" {
		return
	}
	b := a.convList.ClientBounds()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	menuW, menuH := convRowMenuW, convRowMenuH
	if menuW > b.Width-16 {
		menuW = b.Width - 16
	}
	if menuH > b.Height-16 {
		menuH = b.Height - 16
	}
	mx, my := lx+6, ly+2
	if mx+menuW > b.Width-8 {
		mx = lx - menuW - 6
	}
	if mx < 8 {
		mx = 8
	}
	if mx+menuW > b.Width-8 {
		mx = b.Width - 8 - menuW
	}
	if my+menuH > b.Height-8 {
		my = ly - menuH - 4
	}
	if my < 8 {
		my = 8
	}
	if my+menuH > b.Height-8 {
		my = b.Height - 8 - menuH
	}
	if mx < 0 || my < 0 {
		return
	}
	a.convMenuOpen = true
	a.convMenuPeer = peerID
	a.convMenuAction = action
	a.convMenuRect = a.rect(mx, my, menuW, menuH)
	a.convMenuHover = false
	a.hoverPeer = ""
	if a.convList != nil {
		_ = a.convList.Invalidate()
	}
}

func (a *App) closeConvRowMenu() {
	if !a.convMenuOpen && a.convMenuPeer == "" && !a.convMenuHover {
		return
	}
	a.convMenuOpen = false
	a.convMenuPeer = ""
	a.convMenuAction = ""
	a.convMenuHover = false
	if a.convList != nil {
		_ = a.convList.Invalidate()
	}
}

func (a *App) paintConvRowMenu(canvas *walk.Canvas) {
	r := a.convMenuRect
	if r.Width <= 0 || r.Height <= 0 {
		return
	}
	bg, border, fg := colPane, colDivider, colText
	if a.convMenuHover {
		bg, border, fg = colAccentSoft, colAccent, colTitle
	}
	fillRoundBorder(canvas, a.brush(border), a.brush(bg), r.X, r.Y, r.Width, r.Height, 8)
	drawText(canvas, glyphDelete, a.fonts.iconSm, colDanger, a.rect(r.X+10, r.Y, 18, r.Height), tfCenter)
	drawText(canvas, a.convRowMenuLabel(), a.fonts.small, fg, a.rect(r.X+34, r.Y, r.Width-42, r.Height), tfLeftVC)
}
