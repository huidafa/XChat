package ui

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/lxn/walk"
)

// pendingAttachment is a file staged in the composer (chosen via the attach
// icon, dropped onto the input box, or confirmed from the screenshot overlay).
// Nothing is transferred until the user presses 发送 (or Enter).
type pendingAttachment struct {
	peer   string
	path   string
	isShot bool
}

// pendingForSelected returns the staged attachments belonging to the open
// conversation.
func (a *App) pendingForSelected() []pendingAttachment {
	if a == nil || a.selectedPeer == "" || len(a.pendingAttach) == 0 {
		return nil
	}
	out := make([]pendingAttachment, 0, len(a.pendingAttach))
	for _, p := range a.pendingAttach {
		if p.peer == a.selectedPeer {
			out = append(out, p)
		}
	}
	return out
}

// prunePendingAttachments drops staged files that no longer belong to the
// selected conversation (switching peers clears the pending tray).
func (a *App) prunePendingAttachments() {
	if len(a.pendingAttach) == 0 {
		return
	}
	a.pendingHoverRemove = ""
	kept := a.pendingAttach[:0]
	for _, p := range a.pendingAttach {
		if a.selectedPeer != "" && p.peer == a.selectedPeer {
			kept = append(kept, p)
		}
	}
	a.pendingAttach = kept
}

// dropPendingAttachmentsFor removes staged files for one conversation.
func (a *App) dropPendingAttachmentsFor(peerID string) {
	if len(a.pendingAttach) == 0 {
		return
	}
	a.pendingHoverRemove = ""
	kept := a.pendingAttach[:0]
	for _, p := range a.pendingAttach {
		if p.peer != peerID {
			kept = append(kept, p)
		}
	}
	a.pendingAttach = kept
}

// addPendingFiles stages regular files for the open conversation. Directories
// and duplicate paths are skipped.
func (a *App) addPendingFiles(paths []string) {
	if a == nil || a.selectedPeer == "" || a.railTab == "contacts" || len(paths) == 0 {
		return
	}
	added := false
	for _, raw := range paths {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		dup := false
		for _, existing := range a.pendingAttach {
			if existing.peer == a.selectedPeer && existing.path == abs {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		a.pendingAttach = append(a.pendingAttach, pendingAttachment{peer: a.selectedPeer, path: abs})
		added = true
	}
	if !added {
		return
	}
	a.afterPendingChanged()
}

// stagePendingShot puts a confirmed screenshot into the composer as a pending
// attachment for the selected friend.
func (a *App) stagePendingShot(peerID, path string) {
	if a == nil || peerID == "" || path == "" || a.selectedPeer != peerID {
		return
	}
	if a.railTab != "messages" {
		a.switchRailTab("messages")
	}
	a.pendingAttach = append(a.pendingAttach, pendingAttachment{peer: peerID, path: path, isShot: true})
	a.afterPendingChanged()
}

func (a *App) afterPendingChanged() {
	a.hoverInput = 0
	a.pendingHoverRemove = ""
	a.inputTooltip = ""
	if a.inputBar != nil {
		_ = a.inputBar.SetToolTipText("")
	}
	a.invalidateAll()
	if a.inputEdit != nil {
		_ = a.inputEdit.SetFocus()
	}
}

func isPreviewImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".bmp":
		return true
	}
	return false
}

const (
	pendingChipH     = 28
	pendingTopY      = 7 // leaves room for the corner × badge above the card
	pendingGap       = 6
	pendingRadius    = 6
	pendingRemoveD   = 12 // visual circle diameter of the remove badge
	pendingRemoveR   = pendingRemoveD / 2
	pendingRemoveHit = 18 // clickable hit target around the badge
)

// pendingPreviewItem is one laid-out staged attachment card. The same layout is
// used by the painter and by pointer hit-testing so the painted × always matches
// the clickable area.
type pendingPreviewItem struct {
	pending   pendingAttachment
	card      walk.Rectangle
	remove    walk.Rectangle // clickable remove target
	removeBtn walk.Rectangle // painted 12px round badge straddling the card corner
	thumb     *shotThumbEntry
}

// pendingRemoveRects centers a small round remove badge exactly on the card's
// top-right corner, so half of it sits outside the box. The hit target is wider
// than the badge for easy clicking and is clamped to the visible bar.
func pendingRemoveRects(card walk.Rectangle, barW int) (btn, hit walk.Rectangle) {
	cx := card.X + card.Width
	cy := card.Y
	btn = walk.Rectangle{X: cx - pendingRemoveR, Y: cy - pendingRemoveR, Width: pendingRemoveD, Height: pendingRemoveD}
	hit = walk.Rectangle{X: cx - pendingRemoveHit/2, Y: cy - pendingRemoveHit/2, Width: pendingRemoveHit, Height: pendingRemoveHit}
	if hit.X < 0 {
		hit.X = 0
	}
	if hit.X+hit.Width > barW {
		hit.Width = barW - hit.X
	}
	if hit.Y < 0 {
		hit.Y = 0
	}
	return
}

// pendingPreviewLayout computes the visible pending attachment cards for barW.
// It stops before cards that would overflow and reports the overflow start and
// hidden count (rendered as a trailing "+N").
func (a *App) pendingPreviewLayout(barW int) (items []pendingPreviewItem, overflowX, overflow int) {
	list := a.pendingForSelected()
	if len(list) == 0 || barW <= 0 {
		return nil, 0, 0
	}
	items = make([]pendingPreviewItem, 0, len(list))
	x := 0
	for i, p := range list {
		var e *shotThumbEntry
		if isPreviewImagePath(p.path) && a.shotThumbs != nil {
			e = a.shotThumbs.load(p.path)
		}
		if e != nil && e.width > 0 && e.height > 0 && e.img != nil {
			w := shotRound(float64(pendingChipH) * float64(e.width) / float64(e.height))
			if w < 28 {
				w = 28
			}
			if w > 120 {
				w = 120
			}
			if x+w+pendingRemoveR > barW {
				return items, x, len(list) - i
			}
			card := a.rect(x, pendingTopY, w, pendingChipH)
			btn, hit := pendingRemoveRects(card, barW)
			items = append(items, pendingPreviewItem{pending: p, card: card, remove: hit, removeBtn: btn, thumb: e})
			x += w + pendingGap
			continue
		}
		w := 150
		if x+w+pendingRemoveR > barW {
			maxW := barW - x - pendingRemoveR
			if maxW < 96 {
				return items, x, len(list) - i
			}
			w = maxW
		}
		card := a.rect(x, pendingTopY, w, pendingChipH)
		btn, hit := pendingRemoveRects(card, barW)
		items = append(items, pendingPreviewItem{pending: p, card: card, remove: hit, removeBtn: btn})
		x += w + pendingGap
	}
	return items, x, 0
}

// pendingRemoveAt reports the staged attachment whose remove badge contains the
// logical point (lx, ly) in the input action bar.
func (a *App) pendingRemoveAt(barW, lx, ly int) (pendingAttachment, bool) {
	items, _, _ := a.pendingPreviewLayout(barW)
	for _, it := range items {
		if pointIn(it.remove, lx, ly) {
			return it.pending, true
		}
	}
	return pendingAttachment{}, false
}

// removePendingAttachment takes one staged file off the composer without
// touching its file on disk. It returns true when a matching item was removed.
func (a *App) removePendingAttachment(target pendingAttachment) bool {
	for i, p := range a.pendingAttach {
		if p.peer == target.peer && p.path == target.path && p.isShot == target.isShot {
			a.pendingAttach = append(a.pendingAttach[:i], a.pendingAttach[i+1:]...)
			a.afterPendingChanged()
			return true
		}
	}
	return false
}

// paintComposerPendingPreviews draws the staged attachments in the free strip
// above the composer action row: image files and screenshots as small rounded
// thumbnails, other files as compact name chips. Every visible card carries a
// small top-right × that removes it from the pending list. Overflow is
// summarized by a trailing "+N".
func (a *App) paintComposerPendingPreviews(canvas *walk.Canvas, barW int) {
	items, overflowX, overflow := a.pendingPreviewLayout(barW)
	if len(items) == 0 && overflow == 0 {
		return
	}
	dpi := canvas.DPI()
	if dpi <= 0 {
		dpi = 96
	}
	for _, it := range items {
		card := it.card
		if it.thumb != nil {
			wPx := shotDPIPx(card.Width, dpi)
			hPx := shotDPIPx(card.Height, dpi)
			t := it.thumb.tile(wPx, hPx, shotDPIPx(pendingRadius, dpi), shotFromWalk(colField, 0xFF), shotFromWalk(colDivider, 0xFF))
			if t != nil {
				shotBlitBGRA(canvas.HDC(), t.bgra, shotDPIPx(card.X, dpi), shotDPIPx(card.Y, dpi), wPx, hPx)
			} else {
				fillRoundBorder(canvas, a.brush(colDivider), a.brush(colField), card.X, card.Y, card.Width, card.Height, pendingRadius)
			}
		} else {
			fillRoundBorder(canvas, a.brush(colDivider), a.brush(colField), card.X, card.Y, card.Width, card.Height, pendingRadius)
			drawText(canvas, glyphDocument, a.fonts.iconSm, colAccentText, a.rect(card.X+8, card.Y, 18, card.Height), tfCenter)
			drawText(canvas, filepath.Base(it.pending.path), a.fonts.small, colText, a.rect(card.X+30, card.Y, card.Width-38, card.Height), tfEllipsis)
		}
		a.paintPendingRemoveBadge(canvas, it)
	}
	if overflow > 0 {
		a.paintPendingOverflow(canvas, overflowX, pendingTopY, pendingChipH, overflow)
	}
}

// paintPendingRemoveBadge paints the small round × centered exactly on the
// card's top-right corner. The × is drawn as two centred diagonal strokes so
// its glyph cannot drift off-centre; hovering turns the disc danger-red.
func (a *App) paintPendingRemoveBadge(canvas *walk.Canvas, it pendingPreviewItem) {
	btn := it.removeBtn
	hovered := a.pendingHoverRemove != "" && a.pendingHoverRemove == it.pending.path
	bg := colFieldHi
	fg := colTextMute
	if hovered {
		bg = colDanger
		fg = walk.RGB(255, 255, 255)
	}
	fillEllipse(canvas, a.brush(bg), btn.X, btn.Y, btn.Width, btn.Height)
	cx := float64(btn.X) + float64(btn.Width)/2
	cy := float64(btn.Y) + float64(btn.Height)/2
	const half, stroke = 2.5, 1.25
	_ = drawLineRoundGDIPlus(canvas, fg, cx-half, cy-half, cx+half, cy+half, stroke)
	_ = drawLineRoundGDIPlus(canvas, fg, cx+half, cy-half, cx-half, cy+half, stroke)
}

func (a *App) paintPendingOverflow(canvas *walk.Canvas, x, topY, chipH, remaining int) {
	if remaining <= 0 {
		return
	}
	drawText(canvas, "+"+itoaSmall(remaining), a.fonts.tiny, colTextMute, a.rect(x, topY, 44, chipH), tfLeftVC)
}
