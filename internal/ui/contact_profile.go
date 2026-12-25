package ui

import (
	"strings"

	"github.com/lxn/walk"
	"github.com/lxn/win"

	"qingchat/internal/core"
)

// contact_profile.go paints the right-hand pane while the contact book is
// active. Following the WeChat desktop layout, switching to 通讯录 replaces
// the conversation on the right with the selected contact's profile card (or
// a quiet placeholder when nobody is selected), and the composer is hidden
// until 发消息 opens the chat.
//
// The contact-book selection is tracked separately from selectedPeer so
// browsing contacts never disturbs the open conversation, its unsent draft or
// read state; 发消息 explicitly switches to the messages view and opens the
// chosen conversation.

type contactProfileRects struct {
	avatar walk.Rectangle
	name   walk.Rectangle
	status walk.Rectangle
	card   walk.Rectangle
	rows   [3]walk.Rectangle
	action walk.Rectangle
}

// contactProfileLayout computes the profile-card geometry for a right chat
// canvas of w×h: an 80px avatar, the name and presence line, a three-row info
// card and the 发消息 action. The composer row below the canvas is hidden in
// the contact book, so the card is centred against the full right-pane height
// (h + composerHeight) and clamped to stay inside the visible canvas.
func contactProfileLayout(w, h int) contactProfileRects {
	const (
		avatarSize = 80
		nameH      = 28
		statusH    = 20
		rowH       = 44
		actionW    = 132
		actionH    = 34
	)
	cardW := w - 64
	if cardW > 420 {
		cardW = 420
	}
	if cardW < 240 {
		cardW = 240
	}
	cardH := rowH * 3
	blockH := avatarSize + 14 + nameH + 2 + statusH + 22 + cardH + 24 + actionH
	top := (h + composerHeight - blockH) / 2
	if top < 24 {
		top = 24
	}
	if limit := h - blockH - 12; limit > 24 && top > limit {
		top = limit
	}
	cx := w / 2

	var r contactProfileRects
	r.avatar = walk.Rectangle{X: cx - avatarSize/2, Y: top, Width: avatarSize, Height: avatarSize}
	r.name = walk.Rectangle{X: 24, Y: r.avatar.Y + avatarSize + 14, Width: w - 48, Height: nameH}
	r.status = walk.Rectangle{X: 24, Y: r.name.Y + nameH + 2, Width: w - 48, Height: statusH}
	r.card = walk.Rectangle{X: cx - cardW/2, Y: r.status.Y + statusH + 22, Width: cardW, Height: cardH}
	for i := range r.rows {
		r.rows[i] = walk.Rectangle{X: r.card.X, Y: r.card.Y + i*rowH, Width: cardW, Height: rowH}
	}
	r.action = walk.Rectangle{X: cx - actionW/2, Y: r.card.Y + cardH + 24, Width: actionW, Height: actionH}
	return r
}

// shortNodeID abbreviates the 64-hex node id for the profile card. Short ids
// (e.g. test fixtures) are shown unchanged.
func shortNodeID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "未知"
	}
	if len(id) <= 20 {
		return id
	}
	return id[:12] + "…" + id[len(id)-8:]
}

// contactLastSeenText renders the 最后在线 row: online peers are 当前在线,
// offline peers show the last seen time, and missing data is 未知.
func contactLastSeenText(peer core.PeerView) string {
	if peer.Online {
		return "当前在线"
	}
	if peer.LastSeen <= 0 {
		return "未知"
	}
	return formatChatTime(peer.LastSeen)
}

func orUnknown(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return "未知"
	}
	return s
}

// paintContactPane draws the whole right pane in the contact book: the
// selected contact's profile, or a quiet placeholder when none is selected.
func (a *App) paintContactPane(canvas *walk.Canvas, w, h int) {
	peer, ok := a.peerByID[a.contactSelected]
	if a.contactSelected == "" || !ok {
		a.contactProfileActionRect = walk.Rectangle{}
		a.paintContactBookEmpty(canvas, w, h)
		return
	}
	a.paintContactProfile(canvas, peer, w, h)
}

func (a *App) paintContactProfile(canvas *walk.Canvas, peer core.PeerView, w, h int) {
	r := contactProfileLayout(w, h)
	a.contactProfileActionRect = r.action

	a.drawAvatar(canvas, r.avatar.X, r.avatar.Y, r.avatar.Width, peer.Name, a.brush(colCanvas), 0)

	name := strings.TrimSpace(peer.Name)
	if name == "" {
		name = "未命名好友"
	}
	drawText(canvas, name, a.fonts.title, colTitle, r.name, tfCenter)

	// Presence dot + label, centred as one unit under the name.
	status, dotColor := "离线", colOffline
	if peer.Online {
		status, dotColor = "在线", colOnline
	}
	const dotD, dotGap = 7, 6
	labelW := textWidth(canvas, status, a.fonts.small)
	startX := w/2 - (dotD+dotGap+labelW)/2
	dotY := r.status.Y + (r.status.Height-dotD)/2
	fillEllipse(canvas, a.brush(dotColor), startX, dotY, dotD, dotD)
	drawText(canvas, status, a.fonts.small, colTextSub,
		a.rect(startX+dotD+dotGap, r.status.Y, w-startX-dotD-dotGap-24, r.status.Height), tfLeftVC)

	// Info card: address / node id / last seen.
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), r.card.X, r.card.Y, r.card.Width, r.card.Height, 12)
	rows := [3]struct{ label, value string }{
		{"地址", orUnknown(peer.Addr)},
		{"节点 ID", shortNodeID(peer.ID)},
		{"最后在线", contactLastSeenText(peer)},
	}
	for i, row := range rows {
		rr := r.rows[i]
		drawText(canvas, row.label, a.fonts.smallBold, colTextSub, a.rect(rr.X+20, rr.Y, 84, rr.Height), tfLeftVC)
		drawText(canvas, row.value, a.fonts.body, colTitle, a.rect(rr.X+20+84, rr.Y, rr.Width-20-84-20, rr.Height), tfEllipsis)
		if i < len(rows)-1 {
			fillRect(canvas, a.brush(colHairline), rr.X+20, rr.Y+rr.Height-1, rr.Width-40, 1)
		}
	}

	// Primary action: 发消息.
	bg := colAccent
	if a.contactProfileActionHover {
		bg = colAccentHover
	}
	fillRound(canvas, a.brush(bg), r.action.X, r.action.Y, r.action.Width, r.action.Height, 7)
	drawText(canvas, "发消息", a.fonts.smallBold, walk.RGB(255, 255, 255), r.action, tfCenter)
}

// paneLogoRect centres the 104px empty-pane XChat mark against the full right
// pane. The chat canvas stops above the composer row, which is hidden whenever
// the placeholder is shown, so the row height is added back for centring.
func paneLogoRect(w, h int) walk.Rectangle {
	const markSize = 104
	return walk.Rectangle{
		X:      w/2 - markSize/2,
		Y:      (h+composerHeight)/2 - markSize/2,
		Width:  markSize,
		Height: markSize,
	}
}

// paintPaneLogoPlaceholder draws the quiet big XChat mark used when the right
// pane has nothing else to show: the no-conversation welcome (消息) and the
// contact book with no selected contact. It mirrors the blank right pane of
// WeChat with its large faint logo.
func (a *App) paintPaneLogoPlaceholder(canvas *walk.Canvas, w, h int) {
	a.drawXLogo(canvas, paneLogoRect(w, h), colFieldHi)
}

// paintContactBookEmpty is the quiet placeholder for the contact book when no
// contact is selected yet: one large, faint XChat mark centred on the full
// right pane, mirroring the blank right pane of WeChat's contact book.
func (a *App) paintContactBookEmpty(canvas *walk.Canvas, w, h int) {
	a.paintPaneLogoPlaceholder(canvas, w, h)
}

// composerShouldHide reports whether the message composer row must be hidden:
// the contact book uses the full right pane for the profile card, and the
// messages view with no selected conversation shows only the big logo
// placeholder.
func composerShouldHide(railTab, selectedPeer string) bool {
	return railTab == "contacts" || selectedPeer == ""
}

// syncComposerVisibility hides the composer with raw ShowWindow while the
// contact book or the empty 消息 placeholder fills the right pane. walk's
// SetVisible is avoided: it requests a form layout, and walk's layout invoked
// outside a WM_WINDOWPOSCHANGED handler computes the whole form from its
// minimum size, squashing the window. walk keeps laying the pane out normally
// (chat canvas above the composer row) on real resizes; the profile and
// placeholder paint centred against the full pane height.
func (a *App) syncComposerVisibility() {
	if a.inputPane == nil {
		return
	}
	hide := composerShouldHide(a.railTab, a.selectedPeer)
	if a.composerHidden == hide {
		return
	}
	a.composerHidden = hide
	hwnd := a.inputPane.Handle()
	if hide {
		win.ShowWindow(hwnd, win.SW_HIDE)
		if a.inputEdit != nil && a.mw != nil && win.GetFocus() == a.inputEdit.Handle() {
			_ = a.mw.SetFocus()
		}
	} else {
		win.ShowWindow(hwnd, win.SW_SHOWNA)
	}
	if a.chatPane != nil {
		_ = a.chatPane.Invalidate()
	}
}

// selectContact highlights a contact in the address book and shows their
// profile on the right. It never opens the chat, touches the composer draft
// or marks messages read.
func (a *App) selectContact(peerID string) {
	if peerID == "" || a.contactSelected == peerID {
		return
	}
	a.contactSelected = peerID
	a.contactProfileActionHover = false
	a.invalidateAll()
}

// openChatFromContact is the profile's 发消息 action: leave the contact book,
// open that conversation in the messages view and focus the composer.
func (a *App) openChatFromContact(peerID string) {
	if peerID == "" {
		return
	}
	if _, ok := a.peerByID[peerID]; !ok {
		return
	}
	if a.railTab != "messages" {
		a.switchRailTab("messages")
	}
	a.selectPeer(peerID)
	if a.inputEdit != nil {
		_ = a.inputEdit.SetFocus()
	}
}
