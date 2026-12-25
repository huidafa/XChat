package ui

import "github.com/lxn/walk"

// Feiq compatibility channel badge: a small quiet pill that distinguishes
// Feiq/IPMsg conversations from XChat's own QUIC peers. Only peers carrying a
// badge in the current view model are affected; XChat peers keep their exact
// existing layout.
const peerBadgeHeight = 18

func (a *App) peerBadgeWidth(canvas *walk.Canvas, label string) int {
	w := textWidth(canvas, label, a.fonts.tinyBold) + 12
	if w < 34 {
		w = 34
	}
	return w
}

// paintPeerBadge draws the pill at x,y and returns its width.
func (a *App) paintPeerBadge(canvas *walk.Canvas, label string, x, y int) int {
	if label == "" {
		return 0
	}
	w := a.peerBadgeWidth(canvas, label)
	fillRound(canvas, a.brush(colAccentSoft), x, y, w, peerBadgeHeight, peerBadgeHeight/2)
	drawText(canvas, label, a.fonts.tinyBold, colAccentText, a.rect(x, y, w, peerBadgeHeight), tfCenter)
	return w
}

// fitNameWithBadge returns the width available to a peer name and the measured
// width to draw before the badge. Names stay ellipsized inside the remaining
// space, so a long nickname can never push the badge into the timestamp.
func (a *App) fitNameWithBadge(canvas *walk.Canvas, name, badge string, x, maxWidth int) (nameWidth, badgeWidth int) {
	badgeWidth = a.peerBadgeWidth(canvas, badge)
	nameWidth = maxWidth - badgeWidth - 6
	if nameWidth < 24 {
		nameWidth = 24
	}
	natural := textWidth(canvas, name, a.fonts.bodyBold)
	if natural < nameWidth {
		nameWidth = natural
	}
	return nameWidth, badgeWidth
}
