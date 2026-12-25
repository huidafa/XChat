package ui

import (
	"image"
	"math"
)

// Logical (96-DPI) toolbar geometry. Everything is scaled by the overlay's
// DPI factor so the same layout is crisp at 100%, 125%, 150% and beyond.
const (
	shotToolbarHLogical    = 48.0
	shotToolbarBtnLogical  = 34.0
	shotToolbarGapLogical  = 2.0
	shotToolbarColorSlot   = 22.0
	shotToolbarPadLogical  = 8.0
	shotToolbarSepGap      = 4.0
	shotToolbarSepMargin   = 7.0
	shotToolbarRadiusLg    = 12.0
	shotToolbarRadiusBtn   = 8.0
	shotToolbarTopPad      = 7.0
	shotToolbarOutsideGap  = 10.0
	shotToolbarScreenEdge  = 8.0
	shotBadgeScreenEdge    = 4.0
	shotBadgeGap           = 6.0
	shotHandleLogical      = 4.5
	shotHandleHitLogical   = 7.0
	shotMinSelectionLog    = 8.0
	shotMinHandleSelLog    = 44.0
	shotMinHandleSelHeight = 32.0
)

type shotLogicalItem struct {
	ID    string
	Kind  string
	Tool  shotTool
	Color int
	Label string
	Rect  image.Rectangle
}

type shotLogicalLayout struct {
	W     int
	H     int
	Items []shotLogicalItem
	Seps  []image.Rectangle
}

func shotToolbarLabel(id string) string {
	for _, t := range shotTools {
		if t.ID == id {
			return t.Label
		}
	}
	for i, c := range shotPalette {
		if c.ID == id {
			return c.Name
		}
		_ = i
	}
	switch id {
	case "undo":
		return "撤销 (Ctrl+Z)"
	case "copy":
		return "复制到剪贴板 (Ctrl+C)"
	case "save":
		return "另存为 PNG (Ctrl+S)"
	case "cancel":
		return "取消 (Esc)"
	case "send":
		return "放入输入框 (Enter)"
	}
	return ""
}

// shotLogicalToolbar computes the toolbar in logical units. It is always one
// row: 6 tools · separator · 7 colours · separator · undo/copy/save ·
// separator · cancel × · confirm ✓ (a matching square icon button).
func shotLogicalToolbar() shotLogicalLayout {
	const btn = int(shotToolbarBtnLogical)
	const gap = int(shotToolbarGapLogical)
	x := int(shotToolbarPadLogical)
	y := int(shotToolbarTopPad)
	l := shotLogicalLayout{H: int(shotToolbarHLogical)}
	add := func(it shotLogicalItem) {
		it.Rect = image.Rect(x, y, x+it.Rect.Dx(), y+int(shotToolbarBtnLogical))
		l.Items = append(l.Items, it)
	}
	for _, t := range shotTools {
		it := shotLogicalItem{ID: t.ID, Kind: "tool", Tool: t.Tool, Label: t.Label}
		it.Rect = image.Rect(0, 0, btn, btn)
		add(it)
		x += btn + gap
	}
	addSep := func() {
		x += shotToolbarSepGap - gap
		l.Seps = append(l.Seps, image.Rect(x, y+9, x+1, y+int(shotToolbarBtnLogical)-9))
		x += 1 + shotToolbarSepMargin
	}
	addSep()
	for i, c := range shotPalette {
		it := shotLogicalItem{ID: "color-" + c.ID, Kind: "color", Color: i, Label: c.Name}
		it.Rect = image.Rect(0, 0, int(shotToolbarColorSlot), btn)
		add(it)
		x += int(shotToolbarColorSlot)
	}
	addSep()
	for _, a := range []struct{ id, kind string }{
		{"undo", "undo"}, {"copy", "copy"}, {"save", "save"},
	} {
		it := shotLogicalItem{ID: a.id, Kind: a.kind, Label: shotToolbarLabel(a.id)}
		it.Rect = image.Rect(0, 0, btn, btn)
		add(it)
		x += btn + gap
	}
	addSep()
	{
		it := shotLogicalItem{ID: "cancel", Kind: "cancel", Label: shotToolbarLabel("cancel")}
		it.Rect = image.Rect(0, 0, btn, btn)
		add(it)
		x += btn + gap
	}
	{
		it := shotLogicalItem{ID: "send", Kind: "send", Label: shotToolbarLabel("send")}
		it.Rect = image.Rect(0, 0, btn, btn)
		add(it)
		x += btn
	}
	l.W = x + int(shotToolbarPadLogical)
	return l
}

// shotToolbarLayout places the toolbar in physical pixels. It prefers just
// below the selection, moves above when the bottom would clip, and finally
// falls back inside the bottom edge for full-screen selections.
func shotToolbarLayout(sel image.Rectangle, fullW, fullH int, scale float64) *shotToolbar {
	ll := shotLogicalToolbar()
	bw := shotRound(float64(ll.W) * scale)
	bh := shotRound(float64(ll.H) * scale)
	if bw > fullW-2*shotRound(shotToolbarScreenEdge*scale) {
		// Very small virtual desktops: allow it to sit flush without clipping.
		bw = fullW
	}
	edge := shotRound(shotToolbarScreenEdge * scale)
	gap := shotRound(shotToolbarOutsideGap * scale)
	x := sel.Min.X + (sel.Dx()-bw)/2
	maxX := fullW - bw - edge
	if maxX < edge {
		maxX = edge
	}
	x = shotClampInt(x, edge, maxX)
	bh = shotRound(float64(ll.H) * scale)
	below := sel.Max.Y + gap
	above := sel.Min.Y - gap - bh
	y := 0
	switch {
	case below+bh <= fullH-edge:
		y = below
	case above >= edge:
		y = above
	default:
		y = fullH - bh - edge
		if y < edge {
			y = edge
		}
	}
	tb := &shotToolbar{Rect: image.Rect(x, y, x+bw, y+bh)}
	ox, oy := x, y
	for _, it := range ll.Items {
		r := image.Rect(
			ox+shotRound(float64(it.Rect.Min.X)*scale),
			oy+shotRound(float64(it.Rect.Min.Y)*scale),
			ox+shotRound(float64(it.Rect.Max.X)*scale),
			oy+shotRound(float64(it.Rect.Max.Y)*scale),
		)
		tb.Items = append(tb.Items, shotToolbarItem{
			ID: it.ID, Kind: it.Kind, Rect: r, Tool: it.Tool, Color: it.Color, Label: it.Label,
		})
	}
	for _, sr := range ll.Seps {
		tb.seps = append(tb.seps, image.Rect(
			ox+shotRound(float64(sr.Min.X)*scale),
			oy+shotRound(float64(sr.Min.Y)*scale),
			ox+shotRound(float64(sr.Max.X)*scale),
			oy+shotRound(float64(sr.Max.Y)*scale),
		))
	}
	return tb
}

// shotBadgeRect places the "640 × 360" pill above the selection when possible,
// never over the toolbar and never off-screen.
func shotBadgeRect(sel image.Rectangle, badgeW, badgeH int, tb *shotToolbar, fullW, fullH int, scale float64) image.Rectangle {
	edge := shotRound(shotBadgeScreenEdge * scale)
	gap := shotRound(shotBadgeGap * scale)
	inset := shotRound(8 * scale)
	x, y := sel.Min.X, sel.Min.Y-badgeH-gap
	if y < edge {
		x, y = sel.Min.X+inset, sel.Min.Y+inset
	}
	x = shotClampInt(x, edge, fullW-badgeW-edge)
	y = shotClampInt(y, edge, fullH-badgeH-edge)
	r := image.Rect(x, y, x+badgeW, y+badgeH)
	if tb != nil && r.Overlaps(tb.Rect) {
		if tb.isAbove(sel) {
			// Toolbar sits above: tuck the badge into the top-left corner.
			x, y = sel.Min.X+inset, sel.Min.Y+inset
		} else {
			// Toolbar sits below or inside bottom: prefer above-right.
			x, y = sel.Max.X-badgeW, sel.Min.Y-badgeH-gap
			if y < edge {
				x, y = sel.Min.X+inset, sel.Min.Y+inset
			}
		}
		x = shotClampInt(x, edge, fullW-badgeW-edge)
		y = shotClampInt(y, edge, fullH-badgeH-edge)
		r = image.Rect(x, y, x+badgeW, y+badgeH)
		if r.Overlaps(tb.Rect) {
			// Last resort: centre it inside the top of the selection.
			x = shotClampInt(sel.Min.X+(sel.Dx()-badgeW)/2, edge, fullW-badgeW-edge)
			y = shotClampInt(sel.Min.Y+inset, edge, fullH-badgeH-edge)
			r = image.Rect(x, y, x+badgeW, y+badgeH)
		}
	}
	return r
}

func shotHandlesEnabled(sel image.Rectangle, scale float64) bool {
	return sel.Dx() >= shotRound(shotMinHandleSelLog*scale) && sel.Dy() >= shotRound(shotMinHandleSelHeight*scale)
}

type shotHandle struct {
	ID string
	At image.Point
}

func shotHandlePoints(sel image.Rectangle) []shotHandle {
	x0, y0 := sel.Min.X, sel.Min.Y
	x1, y1 := sel.Max.X-1, sel.Max.Y-1
	cx := (x0 + x1) / 2
	cy := (y0 + y1) / 2
	return []shotHandle{
		{"nw", image.Pt(x0, y0)}, {"n", image.Pt(cx, y0)}, {"ne", image.Pt(x1, y0)},
		{"e", image.Pt(x1, cy)}, {"se", image.Pt(x1, y1)}, {"s", image.Pt(cx, y1)},
		{"sw", image.Pt(x0, y1)}, {"w", image.Pt(x0, cy)},
	}
}

func shotResizeHandleAt(sel image.Rectangle, p image.Point, scale float64) string {
	if !shotHandlesEnabled(sel, scale) {
		return ""
	}
	hit := shotRound(shotHandleHitLogical * scale)
	best := ""
	bestD := math.MaxFloat64
	for _, h := range shotHandlePoints(sel) {
		if shotAbsInt(p.X-h.At.X) <= hit && shotAbsInt(p.Y-h.At.Y) <= hit {
			d := shotDist(p, h.At)
			if d < bestD {
				bestD = d
				best = h.ID
			}
		}
	}
	return best
}

// shotResizedSelection applies a handle drag while keeping the opposite edges
// anchored, clamped to the virtual desktop and never smaller than minSize.
func shotResizedSelection(orig image.Rectangle, handle string, p image.Point, fullW, fullH, minSize int) image.Rectangle {
	x0, y0, x1, y1 := orig.Min.X, orig.Min.Y, orig.Max.X, orig.Max.Y
	px := shotClampInt(p.X, 0, fullW-1)
	py := shotClampInt(p.Y, 0, fullH-1)
	switch handle {
	case "nw":
		x0 = shotClampInt(px, 0, x1-minSize)
		y0 = shotClampInt(py, 0, y1-minSize)
	case "n":
		y0 = shotClampInt(py, 0, y1-minSize)
	case "ne":
		x1 = shotClampInt(px+1, x0+minSize, fullW)
		y0 = shotClampInt(py, 0, y1-minSize)
	case "e":
		x1 = shotClampInt(px+1, x0+minSize, fullW)
	case "se":
		x1 = shotClampInt(px+1, x0+minSize, fullW)
		y1 = shotClampInt(py+1, y0+minSize, fullH)
	case "s":
		y1 = shotClampInt(py+1, y0+minSize, fullH)
	case "sw":
		x0 = shotClampInt(px, 0, x1-minSize)
		y1 = shotClampInt(py+1, y0+minSize, fullH)
	case "w":
		x0 = shotClampInt(px, 0, x1-minSize)
	}
	return image.Rect(x0, y0, x1, y1)
}
