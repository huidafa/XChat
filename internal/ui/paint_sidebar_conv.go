package ui

import (
	"strings"

	"github.com/lxn/walk"

	"qingchat/internal/core"
)

const (
	convRowHeight = 66
	railIconSize  = 36
	railNavSize   = 40

	glyphPower    = "\uE7E8" // Segoe MDL2 Assets: PowerButton
	glyphContacts = "\uE77B" // Segoe MDL2 Assets: Contact
)

func toLogical(w *walk.CustomWidget, x, y int) (int, int) {
	p := walk.PointTo96DPI(walk.Point{X: x, Y: y}, w.DPI())
	return p.X, p.Y
}

func pointIn(r walk.Rectangle, x, y int) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.Width && y < r.Y+r.Height
}

// ---------------------------------------------------------------------------
// Left navigation rail: own avatar at the top, then the two primary
// destinations (messages and contacts), matching WeChat's ordering. The old
// brand tile and rail exit button were removed at the user's request.
// ---------------------------------------------------------------------------

func (a *App) sidebarAvatarRect() walk.Rectangle {
	b := a.sidebar.ClientBounds()
	return a.rect((b.Width-34)/2, 18, 34, 34)
}

func (a *App) sidebarChatRect() walk.Rectangle {
	b := a.sidebar.ClientBounds()
	return a.rect((b.Width-railNavSize)/2, 74, railNavSize, railNavSize)
}

func (a *App) sidebarContactsRect() walk.Rectangle {
	b := a.sidebar.ClientBounds()
	return a.rect((b.Width-railNavSize)/2, 122, railNavSize, railNavSize)
}

func (a *App) sidebarSettingsRect() walk.Rectangle {
	b := a.sidebar.ClientBounds()
	return a.rect((b.Width-railIconSize)/2, b.Height-14-railIconSize, railIconSize, railIconSize)
}

func (a *App) sidebarThemeRect() walk.Rectangle {
	s := a.sidebarSettingsRect()
	return a.rect(s.X, s.Y-4-railIconSize, railIconSize, railIconSize)
}

func (a *App) paintSidebar(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.sidebar.ClientBounds()
	a.sidebarPaintCount++ // automation diagnostic: proves click-driven repaints happen
	_ = canvas.FillRectangle(a.brush(colRail), b)
	fillRect(canvas, a.brush(colHairline), b.Width-1, 0, 1, b.Height)

	// Own avatar (top): opens the lightweight account popover (profile card +
	// 个人资料 / 退出 XChat), mirroring WeChat's avatar menu. Settings stays on
	// its gear so the same window is not reachable from two avatar rows.
	av := a.sidebarAvatarRect()
	if a.hoverSidebar == 3 || a.avatarMenuOpen {
		fillRound(canvas, a.brush(colRailHover), av.X-3, av.Y-3, av.Width+6, av.Height+6, 11)
	}
	a.drawAvatarOnDark(canvas, av.X, av.Y, av.Width, a.self.Name, 0)

	// Primary destinations — messages then contacts, exactly in WeChat order.
	msgRect := a.sidebarChatRect()
	a.paintRailNav(canvas, msgRect, glyphMessage, a.railTab == "messages", a.hoverSidebar == 1)
	a.paintRailNav(canvas, a.sidebarContactsRect(), glyphContacts, a.railTab == "contacts", a.hoverSidebar == 6)
	// Unread total badge on the messages icon, like the red dot/count on
	// WeChat's chat tab. It stays visible in the contacts view too.
	if unread := a.totalUnread(); unread > 0 {
		label := itoaSmall(unread)
		if unread > 99 {
			label = "99+"
		}
		bw := 16
		if len(label) > 2 {
			bw = 22
		}
		bx, by := msgRect.X+msgRect.Width-bw+2, msgRect.Y-1
		fillRound(canvas, a.brush(colDanger), bx, by, bw, 16, 8)
		drawText(canvas, label, a.fonts.tinyBold, walk.RGB(255, 255, 255), a.rect(bx, by, bw, 16), tfCenter)
	}

	// Quiet divider before the utility cluster at the bottom. The old rail exit
	// button was removed at the user's request: quitting now lives in the
	// avatar popover and the tray menu (the second-instance dialog is gone).
	themeRect := a.sidebarThemeRect()
	fillRect(canvas, a.brush(colHairline), (b.Width-20)/2, themeRect.Y-12, 20, 1)

	// Theme quick toggle just above settings (tiny, quiet, with a tooltip).
	if a.hoverSidebar == 4 {
		fillRound(canvas, a.brush(colRailHover), themeRect.X, themeRect.Y, themeRect.Width, themeRect.Height, 10)
		drawText(canvas, a.themeToggleGlyph(), a.fonts.railIcon, colRailText, themeRect, tfCenter)
	} else {
		drawText(canvas, a.themeToggleGlyph(), a.fonts.railIcon, colRailIcon, themeRect, tfCenter)
	}

	// Settings entry at the bottom.
	settings := a.sidebarSettingsRect()
	if a.hoverSidebar == 2 {
		fillRound(canvas, a.brush(colRailHover), settings.X, settings.Y, settings.Width, settings.Height, 10)
		drawText(canvas, glyphSettings, a.fonts.railIcon, colRailText, settings, tfCenter)
	} else {
		drawText(canvas, glyphSettings, a.fonts.railIcon, colRailIcon, settings, tfCenter)
	}
	return nil
}

// paintRailNav draws one primary rail destination. Active uses the VS Code
// activity-bar treatment: a soft highlight, accent icon and a slim blue bar on
// the left edge so the current tab is obvious at a glance.
func (a *App) paintRailNav(canvas *walk.Canvas, r walk.Rectangle, glyph string, active, hover bool) {
	fg := colRailIcon
	if active {
		fillRound(canvas, a.brush(colRailActive), r.X, r.Y, r.Width, r.Height, 11)
		fg = colAccentText
		fillRound(canvas, a.brush(colAccent), 3, r.Y+12, 3, r.Height-24, 2)
	} else if hover {
		fillRound(canvas, a.brush(colRailHover), r.X, r.Y, r.Width, r.Height, 11)
		fg = colRailText
	}
	drawText(canvas, glyph, a.fonts.railIcon, fg, r, tfCenter)
}

func (a *App) themeToggleGlyph() string {
	if activeThemeName == "dark" {
		return glyphThemeLight
	}
	return glyphThemeDark
}

func (a *App) themeToggleTooltip() string {
	if activeThemeName == "dark" {
		return "切换到浅色主题"
	}
	return "切换到深色主题"
}

func (a *App) onSidebarMouseMove(x, y int, _ walk.MouseButton) {
	lx, ly := toLogical(a.sidebar, x, y)
	hover := a.sidebarHoverAt(lx, ly)
	a.setSidebarHover(hover)
	if hover >= 0 {
		a.sidebar.SetCursor(walk.CursorHand())
	} else {
		a.sidebar.SetCursor(walk.CursorArrow())
	}
}

// sidebarHoverAt maps a logical point on the rail to its hover action id.
func (a *App) sidebarHoverAt(lx, ly int) int {
	hover := -1
	switch {
	case pointIn(a.sidebarChatRect(), lx, ly):
		hover = 1
	case pointIn(a.sidebarContactsRect(), lx, ly):
		hover = 6
	case pointIn(a.sidebarSettingsRect(), lx, ly):
		hover = 2
	case pointIn(a.sidebarAvatarRect(), lx, ly):
		hover = 3
	case pointIn(a.sidebarThemeRect(), lx, ly):
		hover = 4
	}
	return hover
}

// setSidebarHover updates the rail hover highlight and tooltip, repainting
// immediately when the state changes.
func (a *App) setSidebarHover(hover int) {
	if hover != a.hoverSidebar {
		a.hoverSidebar = hover
		tip := ""
		switch hover {
		case 1:
			tip = "消息"
		case 2:
			tip = "设置"
		case 3:
			tip = "个人资料与账号"
		case 4:
			tip = a.themeToggleTooltip()
		case 6:
			tip = "通讯录"
		}
		_ = a.sidebar.SetToolTipText(tip)
		_ = a.sidebar.Invalidate()
	}
}

func (a *App) onSidebarMouseDown(x, y int, button walk.MouseButton) {
	a.closeRecallMenu()
	a.closeConvRowMenu()
	if button != walk.LeftButton {
		return
	}
	lx, ly := toLogical(a.sidebar, x, y)
	// Reflect the pressed button straight away. Real mouse clicks usually have
	// a preceding MouseMove, but the first click after activation, pen/touch
	// input or a synthetic click may arrive without one. More importantly, a
	// tab switch changes the *active* highlight; that is painted from railTab,
	// so it must invalidate the rail itself below instead of waiting for the
	// next mouse move (which was the "highlight appears only after moving the
	// mouse away" bug).
	a.setSidebarHover(a.sidebarHoverAt(lx, ly))
	_ = a.sidebar.Invalidate()
	if pointIn(a.sidebarAvatarRect(), lx, ly) {
		a.toggleAvatarMenu()
		return
	}
	a.closeAvatarMenu()
	if pointIn(a.sidebarChatRect(), lx, ly) {
		a.switchRailTab("messages")
		return
	}
	if pointIn(a.sidebarContactsRect(), lx, ly) {
		a.switchRailTab("contacts")
		return
	}
	if pointIn(a.sidebarSettingsRect(), lx, ly) {
		a.showSettingsDialog()
		return
	}
	if pointIn(a.sidebarThemeRect(), lx, ly) {
		a.toggleTheme()
	}
}

// switchRailTab switches the middle column between recent messages and the
// full contact book. Clicking the already-active messages tab scrolls to the
// latest message and focuses the composer; switching tabs clears the search
// and resets the list scroll.
func (a *App) switchRailTab(tab string) {
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	if tab != "contacts" {
		tab = "messages"
	}
	if a.railTab == tab {
		if tab == "messages" {
			a.focusChatFromRail()
		} else if a.searchEdit != nil {
			_ = a.searchEdit.SetFocus()
		}
		return
	}
	a.closeRecallMenu()
	a.railTab = tab
	a.closeEmojiPicker()
	a.clearTextSelection()
	a.resetChatClickTracking()
	a.contactProfileActionHover = false
	a.hoverFileMsg = ""
	if tab == "contacts" {
		// Start with the currently open chat as the profile target so the
		// right pane immediately shows a real profile rather than a placeholder.
		if _, ok := a.peerByID[a.contactSelected]; !ok {
			if _, ok := a.peerByID[a.selectedPeer]; ok {
				a.contactSelected = a.selectedPeer
			}
		}
	} else {
		a.contactProfileActionRect = walk.Rectangle{}
	}
	a.syncComposerVisibility()
	a.updateConvListTooltip()
	// The active tab highlight is drawn by paintSidebar; repaint it now so the
	// clicked destination highlights without waiting for a hover change.
	if a.sidebar != nil {
		_ = a.sidebar.Invalidate()
	}
	a.hoverPeer = ""
	a.searchQuery = ""
	a.convScroll = 0
	if a.searchEdit != nil {
		_ = a.searchEdit.SetText("")
		if tab == "contacts" {
			_ = a.searchEdit.SetCueBanner("搜索联系人")
		} else {
			_ = a.searchEdit.SetCueBanner("搜索好友或消息")
		}
	}
	a.rebuildFilteredList()
	if tab == "messages" && a.svc != nil && a.selectedPeer != "" && a.viewingPeer(a.selectedPeer) {
		// Returning to the conversation while the window is in front makes it
		// read again; while the profile card was showing it stayed unread.
		a.markReadCompat(a.selectedPeer)
		a.refreshData(false)
	}
	a.clampConvScroll()
	if a.convList != nil {
		_ = a.convList.Invalidate()
	}
	a.invalidateAll()
}

// updateConvListTooltip makes the right-click deletion affordance discoverable
// without cluttering rows or adding keyboard-inaccessible controls.
func (a *App) updateConvListTooltip() {
	if a.convList == nil {
		return
	}
	if a.railTab == "contacts" {
		_ = a.convList.SetToolTipText("右键离线好友可删除好友")
	} else {
		_ = a.convList.SetToolTipText("右键会话可删除聊天记录")
	}
}

// focusChatFromRail returns to the bottom of the current conversation and puts
// the cursor back into the composer, or focuses the search field when no
// friend is selected.
func (a *App) focusChatFromRail() {
	a.closeRecallMenu()
	if a.selectedPeer != "" {
		maxScroll := a.chatContentH - a.chatViewportH
		if maxScroll < 0 {
			maxScroll = 0
		}
		a.chatScrollTop = maxScroll
		a.chatStick = true
		if a.chatView != nil {
			_ = a.chatView.Invalidate()
		}
		if a.inputEdit != nil {
			_ = a.inputEdit.SetFocus()
		}
		return
	}
	if a.searchEdit != nil {
		_ = a.searchEdit.SetFocus()
	}
}

// ---------------------------------------------------------------------------
// Conversation column header (search chrome + add-friend plate)
// ---------------------------------------------------------------------------

func (a *App) paintSearchIcon(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.searchIcon.ClientBounds()
	if b.Width <= 0 || b.Height <= 0 {
		return nil
	}
	_ = canvas.FillRectangle(a.brush(colCanvas), b)
	drawText(canvas, glyphSearch, a.fonts.icon, colTextSub, a.rect(0, 0, b.Width, b.Height), tfCenter)
	return nil
}

func (a *App) paintAddSeedButton(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.addSeedBtn.ClientBounds()
	if b.Width <= 0 || b.Height <= 0 {
		return nil
	}
	_ = canvas.FillRectangle(a.brush(colPane), b)
	if a.hoverAddSeed {
		fillRound(canvas, a.brush(colHover), 1, 1, b.Width-2, b.Height-2, 8)
		drawText(canvas, glyphAdd, a.fonts.icon, colAccent, a.rect(0, 0, b.Width, b.Height), tfCenter)
	} else {
		drawText(canvas, glyphAdd, a.fonts.icon, colTextSub, a.rect(0, 0, b.Width, b.Height), tfCenter)
	}
	return nil
}

func (a *App) onAddSeedMouseDown(x, y int, button walk.MouseButton) {
	if button != walk.LeftButton {
		return
	}
	a.showAddSeedDialog()
}

func (a *App) onAddSeedMouseMove(x, y int, _ walk.MouseButton) {
	if !a.hoverAddSeed {
		a.hoverAddSeed = true
		_ = a.addSeedBtn.Invalidate()
	}
	a.addSeedBtn.SetCursor(walk.CursorHand())
}

// ---------------------------------------------------------------------------
// Conversation list
// ---------------------------------------------------------------------------

func (a *App) convContentHeight() int {
	return len(a.filtered) * convRowHeight
}

func (a *App) clampConvScroll() {
	h := 0
	if a.convList != nil {
		h = a.convList.ClientBounds().Height
	}
	maxScroll := a.convContentHeight() - h
	if maxScroll < 0 {
		maxScroll = 0
	}
	if a.convScroll < 0 {
		a.convScroll = 0
	}
	if a.convScroll > maxScroll {
		a.convScroll = maxScroll
	}
}

func (a *App) convRowAt(lx, ly int) int {
	if len(a.filtered) == 0 {
		return -1
	}
	idx := (ly + a.convScroll) / convRowHeight
	if idx < 0 || idx >= len(a.filtered) {
		return -1
	}
	return idx
}

func (a *App) paintConvList(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.convList.ClientBounds()
	w, h := b.Width, b.Height
	_ = canvas.FillRectangle(a.brush(colPane), b)
	a.emptySeedRect = walk.Rectangle{}
	if w <= 0 || h <= 0 {
		return nil
	}
	// The account popover floats over the conversation column; deferring its
	// paint keeps the empty/no-results early returns working while still drawing
	// it on top of whichever list state is currently visible.
	if a.avatarMenuOpen {
		defer a.paintAvatarMenu(canvas)
	}
	if len(a.peers) == 0 {
		a.paintConvDiscoveryEmpty(canvas, w, h)
		return nil
	}
	if len(a.filtered) == 0 {
		if a.railTab == "messages" && strings.TrimSpace(a.searchQuery) == "" {
			a.paintConvNoConversations(canvas, w, h)
		} else {
			a.paintConvNoResults(canvas, w, h)
		}
		return nil
	}
	a.clampConvScroll()
	contentH := len(a.filtered) * convRowHeight

	// The contact book highlights its own profile selection; browsing contacts
	// must not move the conversation selection (and vice versa).
	selectedID := a.selectedPeer
	if a.railTab == "contacts" {
		selectedID = a.contactSelected
	}

	// Row separators first so hover and selection surfaces sit cleanly on top.
	for i, p := range a.filtered {
		y := i*convRowHeight - a.convScroll
		if y+convRowHeight <= 0 || y >= h {
			continue
		}
		if p.ID != selectedID && p.ID != a.hoverPeer {
			fillRect(canvas, a.brush(colHairline), 66, y+convRowHeight-1, w-66-16, 1)
		}
	}

	for i, p := range a.filtered {
		y := i*convRowHeight - a.convScroll
		if y+convRowHeight <= 0 {
			continue
		}
		if y >= h {
			break
		}
		selected := p.ID == selectedID
		if a.avatarMenuOpen {
			// The account popover floats over the top rows; temporarily drop
			// the selected-row accent so its blue border does not peek out
			// around the card's rounded corners.
			selected = false
		}
		hovered := p.ID == a.hoverPeer && !selected
		rowBrush := a.brush(colPane)
		cardX, cardY, cardW, cardH := 8, y+3, w-16, convRowHeight-6
		switch {
		case selected:
			fillRoundBorder(canvas, a.brush(colSelLine), a.brush(colSelBg), cardX, cardY, cardW, cardH, 10)
			rowBrush = a.brush(colSelBg)
		case hovered:
			fillRound(canvas, a.brush(colHover), cardX, cardY, cardW, cardH, 10)
			rowBrush = a.brush(colHover)
		}

		if a.railTab == "contacts" {
			a.paintContactRow(canvas, p, y, w, rowBrush)
			continue
		}

		// Monochrome initial avatar; only online peers carry a sage dot.
		avSize := 36
		dot := 0
		if p.Online {
			dot = 1
		}
		a.drawAvatar(canvas, 18, y+(convRowHeight-avSize)/2, avSize, p.Name, rowBrush, dot)

		textX := 66
		nameW := (w - 16 - 62) - textX
		if nameW < 40 {
			nameW = 40
		}
		if badge := a.peerBadge(p.ID); badge != "" {
			drawW, _ := a.fitNameWithBadge(canvas, p.Name, badge, textX, nameW)
			drawText(canvas, p.Name, a.fonts.bodyBold, colTitle, a.rect(textX, y+11, drawW, 20), tfEllipsis)
			a.paintPeerBadge(canvas, badge, textX+drawW+6, y+12)
		} else {
			drawText(canvas, p.Name, a.fonts.bodyBold, colTitle, a.rect(textX, y+11, nameW, 20), tfEllipsis)
		}

		last := a.lastMessage(p.ID)
		timeColor := colTextMute
		if selected {
			timeColor = colTextSub
		}
		if last != nil {
			drawText(canvas, formatListTime(last.Timestamp), a.fonts.tiny, timeColor,
				a.rect(w-16-60, y+12, 60, 18), tfRightEllipsis)
		}
		preview := "打个招呼吧"
		if last != nil {
			preview = messagePreview(last)
		}
		previewW := w - textX - 16
		unread := a.unreadCount(p.ID)
		if unread > 0 {
			previewW -= 26
		}
		previewColor := colTextMute
		if unread > 0 || selected {
			previewColor = colTextSub
		}
		drawText(canvas, preview, a.fonts.small, previewColor, a.rect(textX, y+32, previewW, 19), tfEllipsis)

		if unread > 0 {
			label := itoaSmall(unread)
			if unread > 99 {
				label = "99+"
			}
			badgeW := 18
			if len(label) > 2 {
				badgeW = 26
			}
			bx := w - 16 - badgeW
			fillRound(canvas, a.brush(colAccent), bx, y+32, badgeW, 18, 9)
			drawText(canvas, label, a.fonts.tinyBold, walk.RGB(255, 255, 255), a.rect(bx, y+32, badgeW, 18), tfCenter)
		}
	}

	if contentH > h {
		maxScroll := contentH - h
		if maxScroll > 0 {
			thumbH := h * h / contentH
			if thumbH < 32 {
				thumbH = 32
			}
			if thumbH > h {
				thumbH = h
			}
			thumbY := (h - thumbH) * a.convScroll / maxScroll
			fillRound(canvas, a.brush(colThumb), w-6, thumbY, 3, thumbH, 2)
		}
	}
	if a.convMenuOpen {
		a.paintConvRowMenu(canvas)
	}
	return nil
}

// paintContactRow renders the lighter contact-book row: avatar + name + an
// online/offline status with the peer's dial address. No timestamps or message
// previews, matching the calmer WeChat contacts list.
func (a *App) paintContactRow(canvas *walk.Canvas, p core.PeerView, y, w int, rowBrush walk.Brush) {
	avSize := 36
	dot := 0
	if p.Online {
		dot = 1
	}
	a.drawAvatar(canvas, 18, y+(convRowHeight-avSize)/2, avSize, p.Name, rowBrush, dot)

	textX := 66
	if badge := a.peerBadge(p.ID); badge != "" {
		drawW, _ := a.fitNameWithBadge(canvas, p.Name, badge, textX, w-textX-16)
		drawText(canvas, p.Name, a.fonts.bodyBold, colTitle, a.rect(textX, y+12, drawW, 21), tfEllipsis)
		a.paintPeerBadge(canvas, badge, textX+drawW+6, y+13)
	} else {
		drawText(canvas, p.Name, a.fonts.bodyBold, colTitle, a.rect(textX, y+12, w-textX-16, 21), tfEllipsis)
	}
	status, statusColor := "离线", colTextMute
	if p.Online {
		status, statusColor = "在线", colOnline
	}
	drawText(canvas, status, a.fonts.small, statusColor, a.rect(textX, y+34, 36, 19), tfLeftVC)
	if addr := strings.TrimSpace(p.Addr); addr != "" {
		drawText(canvas, "· "+addr, a.fonts.small, colTextMute, a.rect(textX+36, y+34, w-textX-36-16, 19), tfEllipsis)
	}
}

func (a *App) paintConvDiscoveryEmpty(canvas *walk.Canvas, w, h int) {
	cx := w / 2
	cy := h/2 - 104
	if cy < 84 {
		cy = 84
	}
	// Soft emblem.
	fillEllipse(canvas, a.brush(colAccentSoft), cx-32, cy-32, 64, 64)
	drawText(canvas, glyphPeople, a.fonts.iconXl, colAccentText, a.rect(cx-32, cy-32, 64, 64), tfCenter)

	drawText(canvas, "还没有好友", a.fonts.bodyBold, colTitle, a.rect(0, cy+42, w, 24), tfCenter)
	drawText(canvas, "同一网络的好友会自动出现在这里", a.fonts.small, colTextMute, a.rect(12, cy+68, w-24, 20), tfCenter)
	drawText(canvas, "也可以输入好友分享的地址，添加其他网络的好友", a.fonts.tiny, colTextMute, a.rect(12, cy+88, w-24, 18), tfCenter)

	// Inline action that mirrors the add-friend plate in the header.
	btnW, btnH := 112, 32
	bx, by := cx-btnW/2, cy+120
	border, surface := a.brush(colDivider), a.brush(colCanvas)
	textColor := colAccentText
	if a.emptySeedHot {
		border, surface = a.brush(colAccentLine), a.brush(colAccentSoft)
		textColor = colAccentText
	}
	fillRoundBorder(canvas, border, surface, bx, by, btnW, btnH, 9)
	drawText(canvas, glyphAdd, a.fonts.iconSm, textColor, a.rect(bx+16, by, 12, btnH), tfCenter)
	drawText(canvas, "添加好友", a.fonts.small, textColor, a.rect(bx+30, by, btnW-38, btnH), tfCenter)
	a.emptySeedRect = a.rect(bx, by, btnW, btnH)
}

func (a *App) paintConvNoResults(canvas *walk.Canvas, w, h int) {
	cy := h/2 - 78
	if cy < 48 {
		cy = 48
	}
	fillEllipse(canvas, a.brush(colField), w/2-26, cy-26, 52, 52)
	drawText(canvas, glyphSearch, a.fonts.iconXl, colTextMute, a.rect(w/2-26, cy-26, 52, 52), tfCenter)
	drawText(canvas, "没有找到匹配的结果", a.fonts.bodyBold, colTitle, a.rect(0, cy+38, w, 24), tfCenter)
	hint := "试试其他昵称、地址或消息关键词"
	if a.railTab == "contacts" {
		hint = "试试其他昵称、地址或 ID"
	}
	drawText(canvas, hint, a.fonts.small, colTextMute, a.rect(12, cy+64, w-24, 20), tfCenter)
}

// paintConvNoConversations is the 消息-tab empty state when there are contacts
// but none of them have chat history yet. (Contacts are all still available in
// contacts tab); the first message creates a conversation row here.)
func (a *App) paintConvNoConversations(canvas *walk.Canvas, w, h int) {
	cy := h/2 - 92
	if cy < 96 {
		cy = 96
	}
	fillEllipse(canvas, a.brush(colField), w/2-28, cy-28, 56, 56)
	drawText(canvas, glyphMessage, a.fonts.iconXl, colTextMute, a.rect(w/2-28, cy-28, 56, 56), tfCenter)
	drawText(canvas, "还没有聊天记录", a.fonts.bodyBold, colTitle, a.rect(0, cy+40, w, 24), tfCenter)
	hint := "去左侧「通讯录」选一位好友，开始聊天吧"
	if a.selectedPeer != "" {
		hint = "在右侧发送第一条消息，会话就会出现在这里"
	}
	drawText(canvas, hint, a.fonts.small, colTextMute, a.rect(12, cy+68, w-24, 20), tfCenter)
	drawText(canvas, "这里只显示有聊天记录的会话", a.fonts.tiny, colTextMute, a.rect(12, cy+90, w-24, 18), tfCenter)
}

func itoaSmall(n int) string {
	if n <= 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func (a *App) totalUnread() int {
	total := 0
	for _, p := range a.peers {
		total += a.unreadCount(p.ID)
	}
	return total
}

func (a *App) onConvMouseMove(x, y int, _ walk.MouseButton) {
	lx, ly := toLogical(a.convList, x, y)
	if a.avatarMenuOpen {
		hover := a.avatarMenuItemAt(lx, ly)
		if hover != a.avatarMenuHover {
			a.avatarMenuHover = hover
			_ = a.convList.Invalidate()
		}
		if hover > 0 {
			a.convList.SetCursor(walk.CursorHand())
		} else {
			a.convList.SetCursor(walk.CursorArrow())
		}
		return
	}
	if a.convMenuOpen {
		hover := pointIn(a.convMenuRect, lx, ly)
		if hover != a.convMenuHover {
			a.convMenuHover = hover
			_ = a.convList.Invalidate()
		}
		if hover {
			a.convList.SetCursor(walk.CursorHand())
		} else {
			a.convList.SetCursor(walk.CursorArrow())
		}
		return
	}
	idx := a.convRowAt(lx, ly)
	hover := ""
	if idx >= 0 {
		hover = a.filtered[idx].ID
	}
	seedHot := len(a.peers) == 0 && pointIn(a.emptySeedRect, lx, ly)
	changed := false
	if hover != a.hoverPeer {
		a.hoverPeer = hover
		changed = true
	}
	if seedHot != a.emptySeedHot {
		a.emptySeedHot = seedHot
		changed = true
	}
	if changed {
		_ = a.convList.Invalidate()
	}
	if idx >= 0 || seedHot {
		a.convList.SetCursor(walk.CursorHand())
	} else {
		a.convList.SetCursor(walk.CursorArrow())
	}
}

func (a *App) onConvMouseDown(x, y int, button walk.MouseButton) {
	a.closeRecallMenu()
	lx, ly := toLogical(a.convList, x, y)
	if a.avatarMenuOpen {
		if button == walk.LeftButton {
			if item := a.avatarMenuItemAt(lx, ly); item > 0 {
				a.activateAvatarMenuItem(item)
				return
			}
			card, _ := a.avatarMenuLayout()
			if pointIn(card, lx, ly) {
				return
			}
			a.closeAvatarMenu()
			return
		}
		a.closeAvatarMenu()
		return
	}
	if a.convMenuOpen {
		if button == walk.LeftButton && pointIn(a.convMenuRect, lx, ly) {
			peerID, action := a.convMenuPeer, a.convMenuAction
			a.closeConvRowMenu()
			a.startConvMenuAction(peerID, action)
			return
		}
		a.closeConvRowMenu()
		if button == walk.LeftButton {
			// A left click outside only dismisses the menu; don't also select a
			// row or trigger something underneath.
			return
		}
	}
	if button == walk.RightButton {
		a.openConvRowMenuAt(lx, ly)
		return
	}
	if button != walk.LeftButton {
		return
	}
	if len(a.peers) == 0 && pointIn(a.emptySeedRect, lx, ly) {
		a.showAddSeedDialog()
		return
	}
	idx := a.convRowAt(lx, ly)
	if idx >= 0 && idx < len(a.filtered) {
		if a.railTab == "contacts" {
			// In the contact book a click only highlights the row and shows the
			// profile card; 发消息 opens the conversation.
			a.selectContact(a.filtered[idx].ID)
		} else {
			a.selectPeer(a.filtered[idx].ID)
		}
	}
}

func (a *App) onConvMouseUp(x, y int, button walk.MouseButton) {}

func (a *App) onConvMouseWheel(x, y int, button walk.MouseButton) {
	a.closeConvRowMenu()
	if a.avatarMenuOpen {
		a.closeAvatarMenu()
		return
	}
	delta := walk.MouseWheelEventDelta(button)
	if delta == 0 {
		return
	}
	a.convScroll -= delta / 2
	a.clampConvScroll()
	_ = a.convList.Invalidate()
}
