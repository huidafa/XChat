package ui

import "github.com/lxn/walk"

// avatar_menu.go implements the lightweight account popover shown when the
// user clicks their own avatar at the top of the left navigation rail. This is
// deliberately NOT the settings window. The popover is the account card:
// "个人资料" opens a dedicated compact nickname editor and "退出 XChat" exits.
// Settings is not duplicated here; the gear in the rail (and the tray's 设置…
// command) is the single entry to app/network preferences.

const (
	avatarMenuWidth    = 282
	avatarMenuHeight   = 198
	avatarMenuRowH     = 40
	avatarMenuHeaderH  = 80
	avatarMenuDividerY = 136
)

// avatarMenuLayoutFor computes the popover and its two row hit rectangles in
// conversation-list local (96-DPI logical) coordinates. Pure helper so geometry
// can be unit-tested without a window.
func avatarMenuLayoutFor(width int) (card walk.Rectangle, items [2]walk.Rectangle) {
	if width <= 0 {
		width = 300
	}
	x := 9
	if x+avatarMenuWidth > width-9 {
		x = width - 9 - avatarMenuWidth
	}
	if x < 4 {
		x = 4
	}
	y := 12
	card = walk.Rectangle{X: x, Y: y, Width: avatarMenuWidth, Height: avatarMenuHeight}
	items[0] = walk.Rectangle{X: x + 8, Y: y + 88, Width: avatarMenuWidth - 16, Height: avatarMenuRowH}
	items[1] = walk.Rectangle{X: x + 8, Y: y + 144, Width: avatarMenuWidth - 16, Height: avatarMenuRowH}
	return card, items
}

func (a *App) avatarMenuLayout() (walk.Rectangle, [2]walk.Rectangle) {
	w := 300
	if a.convList != nil {
		if b := a.convList.ClientBounds(); b.Width > 0 {
			w = b.Width
		}
	}
	return avatarMenuLayoutFor(w)
}

func (a *App) avatarMenuItemAt(x, y int) int {
	_, items := a.avatarMenuLayout()
	for i, r := range items {
		if pointIn(r, x, y) {
			return i + 1
		}
	}
	return 0
}

func (a *App) openAvatarMenu() {
	if a.avatarMenuOpen {
		return
	}
	a.closeRecallMenu()
	a.closeConvRowMenu()
	a.avatarMenuOpen = true
	a.avatarMenuHover = 0
	a.hoverPeer = ""
	a.emptySeedHot = false
	if a.convList != nil {
		_ = a.convList.Invalidate()
	}
	if a.sidebar != nil {
		_ = a.sidebar.Invalidate()
	}
}

func (a *App) closeAvatarMenu() {
	if !a.avatarMenuOpen && a.avatarMenuHover == 0 {
		return
	}
	a.avatarMenuOpen = false
	a.avatarMenuHover = 0
	if a.convList != nil {
		_ = a.convList.Invalidate()
	}
	if a.sidebar != nil {
		_ = a.sidebar.Invalidate()
	}
}

func (a *App) toggleAvatarMenu() {
	if a.avatarMenuOpen {
		a.closeAvatarMenu()
	} else {
		a.openAvatarMenu()
	}
}

// activateAvatarMenuItem runs the chosen row. Closing the popover first means
// the profile dialog or exit happens over the normal main view, not the
// popover. The two rows are distinct destinations: profile editor, or quit.
func (a *App) activateAvatarMenuItem(item int) {
	a.closeAvatarMenu()
	switch item {
	case 1:
		a.showProfileDialog()
	case 2:
		a.quit()
	}
}

func (a *App) paintAvatarMenu(canvas *walk.Canvas) {
	card, items := a.avatarMenuLayout()
	if card.Width <= 0 || card.Height <= 0 {
		return
	}
	// Clear the card's square footprint to the column surface first, otherwise
	// the rounded corners would let the underlying selected conversation row's
	// accent border peek through as stray blue pixels (empty states are already
	// pane-coloured, so this is invisible there).
	fillRect(canvas, a.brush(colPane), card.X, card.Y, card.Width, card.Height)
	// A floating card with the same rounded hairline language as settings.
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 14)

	name := nameOr(a.self.Name, "我")
	a.drawAvatar(canvas, card.X+18, card.Y+16, 48, name, a.brush(colCanvas), 0)
	drawText(canvas, name, a.fonts.heading, colTitle,
		a.rect(card.X+80, card.Y+16, card.Width-100, 26), tfEllipsis)
	drawText(canvas, "仅保存在这台电脑", a.fonts.small, colTextMute,
		a.rect(card.X+80, card.Y+45, card.Width-100, 20), tfEllipsis)
	fillRect(canvas, a.brush(colHairline), card.X+16, card.Y+avatarMenuHeaderH, card.Width-32, 1)

	labels := [2]string{"个人资料", "退出 XChat"}
	glyphs := [2]string{glyphContacts, glyphPower}
	for i, r := range items {
		if a.avatarMenuHover == i+1 {
			fillRound(canvas, a.brush(colHover), r.X, r.Y, r.Width, r.Height, 8)
		}
		textColor, iconColor := colText, colTextSub
		if i == 1 {
			textColor, iconColor = colDanger, colDanger
		}
		drawText(canvas, glyphs[i], a.fonts.iconSm, iconColor,
			a.rect(r.X+14, r.Y, 18, r.Height), tfCenter)
		drawText(canvas, labels[i], a.fonts.body, textColor,
			a.rect(r.X+42, r.Y, r.Width-54, r.Height), tfLeftVC)
	}
	fillRect(canvas, a.brush(colHairline), card.X+16, card.Y+avatarMenuDividerY, card.Width-32, 1)
}
