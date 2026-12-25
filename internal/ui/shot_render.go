package ui

import (
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	"math"

	"github.com/fogleman/gg"
	"github.com/lxn/walk"

	"qingchat/internal/model"
)

const shotDimAlpha = 0x8A // 54% black outside the selection; selected pixels stay untouched

// shotTheme snapshots the active XChat palette for the overlay toolbar. The
// overlay is frozen while open, so a snapshot keeps painting allocation-free
// and avoids the main window's theme pump racing with the toolbar.
type shotTheme struct {
	dark                                 bool
	bar, barBorder, icon, iconMuted      color.NRGBA
	hover, accent, accentHover           color.NRGBA
	accentText, accentSoft, selectBorder color.NRGBA
	badgeBg, badgeBorder, badgeText      color.NRGBA
	hintBg, hintBorder, hintText         color.NRGBA
	tooltipBg, tooltipBorder             color.NRGBA
}

func shotFromWalk(c walk.Color, alpha uint8) color.NRGBA {
	return color.NRGBA{R: uint8(c), G: uint8(c >> 8), B: uint8(c >> 16), A: alpha}
}

func newShotTheme() shotTheme {
	dark := activeThemeName != model.ThemeLight
	t := shotTheme{dark: dark}
	t.badgeBg = color.NRGBA{R: 0x0F, G: 0x11, B: 0x15, A: 0xEF}
	t.badgeBorder = color.NRGBA{R: 0x5A, G: 0xC8, B: 0xFF, A: 0xD8}
	t.badgeText = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	t.hintBg = color.NRGBA{R: 0x17, G: 0x19, B: 0x1D, A: 0xF2}
	t.hintBorder = color.NRGBA{R: 0x46, G: 0x4B, B: 0x55, A: 0xFF}
	t.hintText = color.NRGBA{R: 0xF5, G: 0xF6, B: 0xF8, A: 0xFF}
	t.tooltipBg = color.NRGBA{R: 0x10, G: 0x12, B: 0x16, A: 0xF5}
	t.tooltipBorder = color.NRGBA{R: 0x50, G: 0x56, B: 0x60, A: 0xFF}
	if dark {
		t.bar = shotFromWalk(colPane, 0xF8)
		t.barBorder = color.NRGBA{R: 0x4A, G: 0x4D, B: 0x52, A: 0xFF}
		t.icon = shotFromWalk(colTitle, 0xFF)
		t.iconMuted = shotFromWalk(colTextFaint, 0xFF)
		t.hover = shotFromWalk(colFieldHi, 0xFF)
		t.accent = shotFromWalk(colAccent, 0xFF)
		t.accentHover = shotFromWalk(colAccentHover, 0xFF)
		t.accentText = shotFromWalk(colAccentText, 0xFF)
		t.accentSoft = shotFromWalk(colAccentSoft, 0xFF)
		t.selectBorder = color.NRGBA{R: 0x3F, G: 0xA9, B: 0xE3, A: 0xFF}
		t.tooltipBg = shotFromWalk(colPane, 0xF8)
		t.tooltipBorder = color.NRGBA{R: 0x55, G: 0x59, B: 0x60, A: 0xFF}
	} else {
		t.bar = shotFromWalk(colCanvas, 0xF8)
		t.barBorder = shotFromWalk(colDivider, 0xFF)
		t.icon = shotFromWalk(colTitle, 0xFF)
		t.iconMuted = shotFromWalk(colTextFaint, 0xFF)
		t.hover = shotFromWalk(colFieldHi, 0xFF)
		t.accent = shotFromWalk(colAccent, 0xFF)
		t.accentHover = shotFromWalk(colAccentHover, 0xFF)
		t.accentText = shotFromWalk(colAccentText, 0xFF)
		t.accentSoft = shotFromWalk(colAccentSoft, 0xFF)
		t.selectBorder = color.NRGBA{R: 0x00, G: 0x7A, B: 0xCC, A: 0xFF}
		t.tooltipBg = shotFromWalk(colCanvas, 0xFA)
		t.tooltipBorder = shotFromWalk(colDivider, 0xFF)
	}
	return t
}

func shotWithAlpha(c color.NRGBA, a uint8) color.NRGBA {
	c.A = a
	return c
}

func (s *shotSession) fontPx(logical float64) int {
	px := shotRound(logical * s.scale)
	if px < 9 {
		px = 9
	}
	return px
}

// ---------------------------------------------------------------------------
// Annotation layer
// ---------------------------------------------------------------------------

func (s *shotSession) renderAnnotationsLayer() *image.RGBA {
	w, h := s.sel.Dx(), s.sel.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	layer := image.NewRGBA(image.Rect(0, 0, w, h))
	dc := gg.NewContextForRGBA(layer)
	for _, a := range s.annotations {
		s.drawAnnotation(dc, layer, a)
	}
	if s.draft != nil {
		s.drawAnnotation(dc, layer, s.draft)
	}
	return layer
}

func shotPointsPair(a *shotAnnotation) (x0, y0, x1, y1 int) {
	if a == nil || len(a.Points) == 0 {
		return 0, 0, 0, 0
	}
	x0, y0 = a.Points[0].X, a.Points[0].Y
	x1, y1 = x0, y0
	if len(a.Points) > 1 {
		x1, y1 = a.Points[1].X, a.Points[1].Y
	}
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return
}

func shotSetStroke(dc *gg.Context, col color.NRGBA, width float64) {
	dc.SetColor(col)
	dc.SetLineWidth(width)
	dc.SetLineCapRound()
	dc.SetLineJoinRound()
}

func (s *shotSession) drawAnnotation(dc *gg.Context, layer *image.RGBA, a *shotAnnotation) {
	if a == nil || len(a.Points) == 0 {
		return
	}
	dc.ClearPath()
	switch a.Kind {
	case shotToolRect:
		x0, y0, x1, y1 := shotPointsPair(a)
		if x1-x0 < 1 || y1-y0 < 1 {
			return
		}
		shotSetStroke(dc, a.Color, a.Stroke)
		dc.DrawRectangle(float64(x0), float64(y0), float64(x1-x0), float64(y1-y0))
		dc.Stroke()
	case shotToolEllipse:
		x0, y0, x1, y1 := shotPointsPair(a)
		if x1-x0 < 1 || y1-y0 < 1 {
			return
		}
		shotSetStroke(dc, a.Color, a.Stroke)
		dc.DrawEllipse(float64(x0+x1)/2, float64(y0+y1)/2, float64(x1-x0)/2, float64(y1-y0)/2)
		dc.Stroke()
	case shotToolArrow:
		x0, y0, x1, y1 := shotPointsPair(a)
		shotDrawArrow(dc, float64(x0), float64(y0), float64(x1), float64(y1), a.Stroke, a.Color, s.scale)
	case shotToolBrush:
		shotStrokePolyline(dc, a.Points, a.Stroke, a.Color)
	case shotToolMosaic:
		s.drawMosaic(layer, a)
	case shotToolText:
		if a.Text != "" {
			shotDrawTextTop(layer, a.Text, true, a.FontPx, a.Color, a.Points[0].X, a.Points[0].Y)
		}
	}
}

func shotDrawArrow(dc *gg.Context, x0, y0, x1, y1, stroke float64, col color.NRGBA, scale float64) {
	dx, dy := x1-x0, y1-y0
	l := math.Hypot(dx, dy)
	if l < 2 {
		return
	}
	ux, uy := dx/l, dy/l
	headLen := 16*scale + stroke*1.7
	if headLen > l*0.64 {
		headLen = l * 0.64
	}
	if headLen < 4*scale {
		headLen = 4 * scale
	}
	headHalf := 7.6*scale + stroke*0.85
	if headHalf > headLen*0.95 {
		headHalf = headLen * 0.95
	}
	baseX, baseY := x1-ux*headLen, y1-uy*headLen
	shaftEndX, shaftEndY := x1-ux*headLen*0.72, y1-uy*headLen*0.72
	shotSetStroke(dc, col, stroke)
	dc.MoveTo(x0, y0)
	dc.LineTo(shaftEndX, shaftEndY)
	dc.Stroke()
	px, py := -uy, ux
	dc.ClearPath()
	dc.SetColor(col)
	dc.MoveTo(x1, y1)
	dc.LineTo(baseX+px*headHalf, baseY+py*headHalf)
	dc.LineTo(baseX-px*headHalf, baseY-py*headHalf)
	dc.ClosePath()
	dc.Fill()
}

// shotStrokePolyline draws a smooth quadratic-through-midpoints brush stroke:
// the curve passes through the midpoints and is pulled toward each sample, so
// freehand input reads as a rounded pen line instead of jagged segments.
func shotStrokePolyline(dc *gg.Context, pts []image.Point, stroke float64, col color.NRGBA) {
	if len(pts) == 0 {
		return
	}
	shotSetStroke(dc, col, stroke)
	if len(pts) == 1 {
		dc.DrawCircle(float64(pts[0].X), float64(pts[0].Y), stroke/2)
		dc.Fill()
		return
	}
	dc.ClearPath()
	dc.MoveTo(float64(pts[0].X), float64(pts[0].Y))
	if len(pts) == 2 {
		dc.LineTo(float64(pts[1].X), float64(pts[1].Y))
	} else {
		for i := 1; i < len(pts)-1; i++ {
			mx := float64(pts[i].X+pts[i+1].X) / 2
			my := float64(pts[i].Y+pts[i+1].Y) / 2
			dc.QuadraticTo(float64(pts[i].X), float64(pts[i].Y), mx, my)
		}
		last := pts[len(pts)-1]
		dc.LineTo(float64(last.X), float64(last.Y))
	}
	dc.Stroke()
}

func (s *shotSession) drawMosaic(layer *image.RGBA, a *shotAnnotation) {
	if len(a.Points) == 0 || s.screen == nil {
		return
	}
	block := a.Block
	if block < 4 {
		block = 12
	}
	if a.Radius <= 0 {
		a.Radius = float64(block) * 1.5
	}
	sw, sh := s.sel.Dx(), s.sel.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	// Interpolate the sampled path so long mouse jumps still leave a solid
	// smear; the raster itself is written as crisp, pixel-aligned blocks.
	samples := make([]image.Point, 0, len(a.Points)+8)
	samples = append(samples, a.Points[0])
	step := math.Max(2, a.Radius*0.38)
	for i := 1; i < len(a.Points); i++ {
		p0, p1 := a.Points[i-1], a.Points[i]
		d := shotDist(p0, p1)
		n := int(math.Ceil(d / step))
		if n < 1 {
			n = 1
		}
		for k := 1; k <= n; k++ {
			t := float64(k) / float64(n)
			samples = append(samples, image.Pt(
				int(math.Round(float64(p0.X)+(float64(p1.X)-float64(p0.X))*t)),
				int(math.Round(float64(p0.Y)+(float64(p1.Y)-float64(p0.Y))*t)),
			))
		}
	}
	seen := make(map[int]struct{}, len(samples)*4)
	maxBx := (sw + block - 1) / block
	maxBy := (sh + block - 1) / block
	reach := a.Radius + float64(block)*0.55
	r4 := reach * reach
	for _, p := range samples {
		bx0 := (p.X - int(reach) - block) / block
		bx1 := (p.X + int(reach) + block) / block
		by0 := (p.Y - int(reach) - block) / block
		by1 := (p.Y + int(reach) + block) / block
		if bx0 < 0 {
			bx0 = 0
		}
		if by0 < 0 {
			by0 = 0
		}
		if bx1 >= maxBx {
			bx1 = maxBx - 1
		}
		if by1 >= maxBy {
			by1 = maxBy - 1
		}
		for by := by0; by <= by1; by++ {
			for bx := bx0; bx <= bx1; bx++ {
				key := by*100003 + bx
				if _, ok := seen[key]; ok {
					continue
				}
				ccx := float64(bx*block) + float64(block)/2
				ccy := float64(by*block) + float64(block)/2
				dx, dy := ccx-float64(p.X), ccy-float64(p.Y)
				if dx*dx+dy*dy > r4 {
					continue
				}
				seen[key] = struct{}{}
				lx, ly := bx*block, by*block
				bw, bh := block, block
				if lx+bw > sw {
					bw = sw - lx
				}
				if ly+bh > sh {
					bh = sh - ly
				}
				if bw <= 0 || bh <= 0 {
					continue
				}
				r, g, b := s.mosaicSample(lx, ly, bw, bh)
				for yy := 0; yy < bh; yy++ {
					row := layer.PixOffset(lx, ly+yy)
					for xx := 0; xx < bw; xx++ {
						off := row + xx*4
						layer.Pix[off+0] = r
						layer.Pix[off+1] = g
						layer.Pix[off+2] = b
						layer.Pix[off+3] = 0xFF
					}
				}
			}
		}
	}
}

func (s *shotSession) mosaicSample(lx, ly, bw, bh int) (uint8, uint8, uint8) {
	sx, sy := s.sel.Min.X+lx, s.sel.Min.Y+ly
	var sr, sg, sb, n uint64
	for y := 0; y < bh; y++ {
		off := s.screen.PixOffset(sx, sy+y)
		for x := 0; x < bw; x++ {
			o := off + x*4
			sr += uint64(s.screen.Pix[o+0])
			sg += uint64(s.screen.Pix[o+1])
			sb += uint64(s.screen.Pix[o+2])
			n++
		}
	}
	if n == 0 {
		return 0, 0, 0
	}
	return uint8(sr / n), uint8(sg / n), uint8(sb / n)
}

// ---------------------------------------------------------------------------
// Overlay chrome
// ---------------------------------------------------------------------------

func shotFillRound(dc *gg.Context, r image.Rectangle, radius float64, c color.NRGBA) {
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return
	}
	dc.ClearPath()
	dc.SetColor(c)
	dc.DrawRoundedRectangle(float64(r.Min.X), float64(r.Min.Y), float64(r.Dx()), float64(r.Dy()), radius)
	dc.Fill()
}

func shotStrokeRound(dc *gg.Context, r image.Rectangle, radius float64, c color.NRGBA, width float64) {
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return
	}
	dc.ClearPath()
	dc.SetColor(c)
	dc.SetLineWidth(width)
	dc.DrawRoundedRectangle(float64(r.Min.X), float64(r.Min.Y), float64(r.Dx()), float64(r.Dy()), radius)
	dc.Stroke()
}

func (s *shotSession) paintOverlay(buf *image.RGBA) {
	if buf == nil || s.screen == nil {
		return
	}
	full := buf.Bounds()
	copy(buf.Pix, s.screen.Pix)

	// Dim the whole desktop, then restore the selected pixels verbatim. This
	// makes the selection show true screen brightness and means no overlay
	// chrome (dim, border, toolbar) can leak into the exported image.
	stddraw.Draw(buf, full, image.NewUniform(color.NRGBA{R: 0, G: 0, B: 0, A: shotDimAlpha}), image.Point{}, stddraw.Over)
	if s.phase == shotPhaseIdle {
		dc := gg.NewContextForRGBA(buf)
		s.drawIdleHint(dc, buf)
		return
	}
	if !s.sel.Empty() {
		stddraw.Draw(buf, s.sel, s.screen, s.sel.Min, stddraw.Src)
		if s.phase == shotPhaseSelected || len(s.annotations) > 0 || s.draft != nil {
			layer := s.renderAnnotationsLayer()
			if layer != nil {
				stddraw.Draw(buf, s.sel, layer, image.Point{}, stddraw.Over)
			}
		}
	}

	dc := gg.NewContextForRGBA(buf)
	if !s.sel.Empty() {
		s.drawSelectionChrome(dc, buf)
	}
	if s.phase == shotPhaseSelected && s.toolbar != nil {
		s.drawToolbar(dc, buf)
		s.drawHoverTip(dc, buf)
	}
	if s.editing && !s.editRect.Empty() {
		s.drawTextEditRing(dc)
	}
}

func (s *shotSession) drawIdleHint(dc *gg.Context, buf *image.RGBA) {
	text := "拖动鼠标框选区域  ·  Esc 或右键取消"
	px := s.fontPx(14)
	w := shotTextWidth(text, false, px)
	th := shotTextHeight(false, px)
	padX := shotRound(18 * s.scale)
	padY := shotRound(10 * s.scale)
	dot := shotRound(7 * s.scale)
	gap := shotRound(10 * s.scale)
	pw := padX*2 + dot + gap + w
	ph := padY*2 + th
	if ph < shotRound(36*s.scale) {
		ph = shotRound(36 * s.scale)
	}
	x := (s.fullW - pw) / 2
	y := shotRound(26 * s.scale)
	r := image.Rect(x, y, x+pw, y+ph)
	rad := float64(shotRound(11 * s.scale))
	shotFillRound(dc, r.Add(image.Pt(0, shotRound(4*s.scale))), rad, color.NRGBA{A: 70})
	shotFillRound(dc, r, rad, s.theme.hintBg)
	shotStrokeRound(dc, r, rad, s.theme.hintBorder, 1)
	// Accent dot gives the hint an XChat identity without shouting.
	cx := float64(x + padX + dot/2)
	cy := float64(y + ph/2)
	dc.SetColor(color.NRGBA{R: 0x3B, G: 0xA8, B: 0xF5, A: 0xFF})
	dc.DrawCircle(cx, cy, float64(dot)/2)
	dc.Fill()
	shotDrawTextInRect(buf, text, false, px, s.theme.hintText, image.Rect(x+padX+dot+gap, y, x+pw-padX, y+ph), -1)
}

func (s *shotSession) drawSelectionChrome(dc *gg.Context, buf *image.RGBA) {
	sel := s.sel
	w, h := float64(sel.Dx()), float64(sel.Dy())
	dc.ClearPath()
	// Soft dark halo + crisp VS Code blue line. The dark under-stroke keeps
	// the border readable on bright wallpapers; the white glint keeps it
	// readable on dark ones.
	dc.SetColor(color.NRGBA{A: 110})
	dc.SetLineWidth(3)
	dc.SetLineCapButt()
	dc.DrawRectangle(float64(sel.Min.X)-1, float64(sel.Min.Y)-1, w+2, h+2)
	dc.Stroke()
	dc.ClearPath()
	dc.SetColor(s.theme.selectBorder)
	dc.SetLineWidth(2)
	dc.DrawRectangle(float64(sel.Min.X)-0.5, float64(sel.Min.Y)-0.5, w+1, h+1)
	dc.Stroke()

	if s.phase == shotPhaseSelected && shotHandlesEnabled(sel, s.scale) {
		// Handles sit on the border at the corners and edge midpoints.
		for _, hp := range shotHandlePoints(sel) {
			cx, cy := float64(hp.At.X), float64(hp.At.Y)
			dc.ClearPath()
			dc.SetColor(color.NRGBA{A: 80})
			dc.DrawCircle(cx, cy+0.8, shotHandleLogical*s.scale+1.2*s.scale)
			dc.Fill()
			dc.SetColor(color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			dc.DrawCircle(cx, cy, shotHandleLogical*s.scale)
			dc.Fill()
			dc.SetColor(s.theme.selectBorder)
			dc.SetLineWidth(math.Max(1.2, 1.6*s.scale))
			dc.DrawCircle(cx, cy, shotHandleLogical*s.scale)
			dc.Stroke()
		}
	}

	// Pixel-size pill.
	if !sel.Empty() {
		s.drawSizeBadge(dc, buf)
	}
}

func (s *shotSession) drawSizeBadge(dc *gg.Context, buf *image.RGBA) {
	sel := s.sel
	if sel.Empty() {
		return
	}
	text := fmt.Sprintf("%d × %d", sel.Dx(), sel.Dy())
	px := s.fontPx(13)
	w := shotTextWidth(text, true, px)
	th := shotTextHeight(true, px)
	padX := shotRound(11 * s.scale)
	padY := shotRound(6 * s.scale)
	bw := w + padX*2
	bh := th + padY*2
	if bh < shotRound(28*s.scale) {
		bh = shotRound(28 * s.scale)
	}
	r := shotBadgeRect(sel, bw, bh, s.toolbar, s.fullW, s.fullH, s.scale)
	s.badgeRect = r
	rad := float64(shotRound(8 * s.scale))
	shotFillRound(dc, r.Add(image.Pt(0, shotRound(2*s.scale))), rad, color.NRGBA{A: 80})
	shotFillRound(dc, r, rad, s.theme.badgeBg)
	shotStrokeRound(dc, r, rad, s.theme.badgeBorder, 1)
	shotDrawTextInRect(buf, text, true, px, s.theme.badgeText, r, 0)
}

func (s *shotSession) drawToolbar(dc *gg.Context, buf *image.RGBA) {
	tb := s.toolbar
	if tb == nil {
		return
	}
	tr := tb.Rect
	rad := float64(shotRound(shotToolbarRadiusLg * s.scale))
	// Layered soft shadow; no blur filter needed for a 48px floating bar.
	shotFillRound(dc, image.Rect(tr.Min.X-shotRound(3*s.scale), tr.Min.Y+shotRound(5*s.scale), tr.Max.X+shotRound(3*s.scale), tr.Max.Y+shotRound(7*s.scale)), rad+3*s.scale, color.NRGBA{A: 64})
	shotFillRound(dc, image.Rect(tr.Min.X-shotRound(1*s.scale), tr.Min.Y+shotRound(3*s.scale), tr.Max.X+shotRound(1*s.scale), tr.Max.Y+shotRound(4*s.scale)), rad+1*s.scale, color.NRGBA{A: 54})
	shotFillRound(dc, tr, rad, s.theme.bar)
	shotStrokeRound(dc, tr, rad, s.theme.barBorder, 1)

	for _, sep := range tb.seps {
		dc.ClearPath()
		dc.SetColor(shotWithAlpha(s.theme.barBorder, 0xD8))
		dc.DrawRectangle(float64(sep.Min.X), float64(sep.Min.Y), math.Max(1, float64(sep.Dx())), float64(sep.Dy()))
		dc.Fill()
	}

	for i := range tb.Items {
		it := &tb.Items[i]
		hover := s.hoverBtn == it.ID
		switch it.Kind {
		case "tool":
			selected := s.tool == it.Tool
			if selected {
				shotFillRound(dc, it.Rect, shotToolbarRadiusBtn*s.scale, s.theme.accent)
			} else if hover {
				shotFillRound(dc, it.Rect, shotToolbarRadiusBtn*s.scale, s.theme.hover)
			}
			fg := s.theme.icon
			if selected {
				fg = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			}
			shotDrawToolbarIcon(dc, it.ID, it.Rect, fg, s.theme.bar, s.scale)
		case "color":
			if hover {
				shotFillRound(dc, it.Rect, shotToolbarRadiusBtn*s.scale, s.theme.hover)
			}
			drawColorDot(dc, it.Rect, shotPalette[it.Color].Color, s.colorIdx == it.Color, s.theme, s.scale)
		case "undo":
			disabled := len(s.annotations) == 0 && s.draft == nil
			if hover && !disabled {
				shotFillRound(dc, it.Rect, shotToolbarRadiusBtn*s.scale, s.theme.hover)
			}
			fg := s.theme.icon
			if disabled {
				fg = s.theme.iconMuted
			}
			shotDrawToolbarIcon(dc, it.ID, it.Rect, fg, s.theme.bar, s.scale)
		case "copy", "save", "cancel", "send":
			bg := s.theme.bar
			if hover {
				shotFillRound(dc, it.Rect, shotToolbarRadiusBtn*s.scale, s.theme.hover)
				bg = s.theme.hover
			}
			shotDrawToolbarIcon(dc, it.ID, it.Rect, s.theme.icon, bg, s.scale)
		}
	}
}

func drawColorDot(dc *gg.Context, slot image.Rectangle, c color.NRGBA, selected bool, th shotTheme, scale float64) {
	cx := float64(slot.Min.X + slot.Dx()/2)
	cy := float64(slot.Min.Y + slot.Dy()/2)
	rad := 9 * scale
	dc.ClearPath()
	dc.SetColor(c)
	dc.DrawCircle(cx, cy, rad)
	dc.Fill()
	// Hairline outline keeps white readable on the light toolbar and black on
	// the dark toolbar.
	dc.ClearPath()
	dc.SetColor(shotWithAlpha(th.iconMuted, 0xB0))
	dc.SetLineWidth(math.Max(1, 1.2*scale))
	dc.DrawCircle(cx, cy, rad)
	dc.Stroke()
	if selected {
		dc.ClearPath()
		dc.SetColor(th.selectBorder)
		dc.SetLineWidth(math.Max(1.8, 2.2*scale))
		dc.DrawCircle(cx, cy, rad+3.2*scale)
		dc.Stroke()
	}
}

func (s *shotSession) drawHoverTip(dc *gg.Context, buf *image.RGBA) {
	if s.hoverBtn == "" || s.editing || s.toolbar == nil {
		return
	}
	it := s.toolbar.item(s.hoverBtn)
	if it == nil || it.Label == "" {
		return
	}
	px := s.fontPx(12)
	w := shotTextWidth(it.Label, false, px)
	th := shotTextHeight(false, px)
	padX := shotRound(10 * s.scale)
	bw := w + padX*2
	bh := th + shotRound(12*s.scale)
	if bh < shotRound(26*s.scale) {
		bh = shotRound(26 * s.scale)
	}
	cx := it.Rect.Min.X + it.Rect.Dx()/2
	x := cx - bw/2
	y := s.toolbar.Rect.Min.Y - bh - shotRound(10*s.scale)
	if y < shotRound(4*s.scale) {
		y = s.toolbar.Rect.Max.Y + shotRound(8*s.scale)
	}
	x = shotClampInt(x, shotRound(4*s.scale), s.fullW-bw-shotRound(4*s.scale))
	y = shotClampInt(y, shotRound(4*s.scale), s.fullH-bh-shotRound(4*s.scale))
	r := image.Rect(x, y, x+bw, y+bh)
	rad := float64(shotRound(8 * s.scale))
	shotFillRound(dc, r.Add(image.Pt(0, shotRound(2*s.scale))), rad, color.NRGBA{A: 80})
	shotFillRound(dc, r, rad, s.theme.tooltipBg)
	shotStrokeRound(dc, r, rad, s.theme.tooltipBorder, 1)
	shotDrawTextInRect(buf, it.Label, false, px, s.theme.icon, r, 0)
}

func (s *shotSession) drawTextEditRing(dc *gg.Context) {
	r := s.editRect.Inset(-shotRound(2 * s.scale))
	rad := float64(shotRound(5 * s.scale))
	// The native EDIT paints itself on top; this ring frames it in VS Code blue.
	shotFillRound(dc, r, rad, s.theme.accent)
	shotFillRound(dc, r.Inset(shotRound(2*s.scale)), rad-1, s.theme.accentText)
}

// ---------------------------------------------------------------------------
// Vector toolbar icons (no emoji, no icon font dependence)
// ---------------------------------------------------------------------------

func shotDrawToolbarIcon(dc *gg.Context, id string, r image.Rectangle, fg, bg color.NRGBA, scale float64) {
	cx := float64(r.Min.X+r.Dx()/2) + 0.5
	cy := float64(r.Min.Y+r.Dy()/2) + 0.5
	u := float64(r.Dx()) / 34.0
	if u < scale*0.75 {
		u = scale * 0.75
	}
	dc.ClearPath()
	dc.SetColor(fg)
	dc.SetLineCapRound()
	dc.SetLineJoinRound()
	switch id {
	case "tool-rect":
		dc.SetLineWidth(1.8 * u)
		dc.DrawRoundedRectangle(cx-8*u, cy-6.5*u, 16*u, 13*u, 2.2*u)
		dc.Stroke()
	case "tool-ellipse":
		dc.SetLineWidth(1.8 * u)
		dc.DrawEllipse(cx, cy, 8*u, 6.5*u)
		dc.Stroke()
	case "tool-arrow":
		shotDrawIconArrow(dc, cx-7.5*u, cy+7.5*u, cx+8*u, cy-8*u, u, fg)
	case "tool-brush":
		pts := []image.Point{
			{X: shotRound(cx - 8*u), Y: shotRound(cy + 3*u)},
			{X: shotRound(cx - 5.5*u), Y: shotRound(cy - 5*u)},
			{X: shotRound(cx - 1.5*u), Y: shotRound(cy + 4*u)},
			{X: shotRound(cx + 2.2*u), Y: shotRound(cy + 3.5*u)},
			{X: shotRound(cx + 7*u), Y: shotRound(cy - 5*u)},
		}
		shotStrokePolyline(dc, pts, 2.0*u, fg)
	case "tool-mosaic":
		q := 7.0 * u
		dc.ClearPath()
		dc.SetColor(fg)
		dc.DrawRectangle(cx-q-1.2*u, cy-q-1.2*u, q, q)
		dc.Fill()
		dc.DrawRectangle(cx+1.2*u, cy+1.2*u, q, q)
		dc.Fill()
		dc.SetColor(shotWithAlpha(fg, 0x88))
		dc.DrawRectangle(cx+1.2*u, cy-q-1.2*u, q, q)
		dc.Fill()
		dc.DrawRectangle(cx-q-1.2*u, cy+1.2*u, q, q)
		dc.Fill()
	case "tool-text":
		dc.SetLineWidth(2.1 * u)
		dc.MoveTo(cx-6.4*u, cy-6.4*u)
		dc.LineTo(cx+6.4*u, cy-6.4*u)
		dc.Stroke()
		dc.ClearPath()
		dc.MoveTo(cx, cy-6.4*u)
		dc.LineTo(cx, cy+7.2*u)
		dc.Stroke()
	case "undo":
		dc.SetLineWidth(1.9 * u)
		dc.MoveTo(cx+6.2*u, cy+6.2*u)
		dc.CubicTo(cx+8.2*u, cy-3.4*u, cx-1.2*u, cy-8.2*u, cx-7.0*u, cy-3.2*u)
		dc.Stroke()
		shotDrawIconHead(dc, cx-7.0*u, cy-3.2*u, -0.68, 0.64, 4.7*u, 3.7*u, fg)
	case "copy":
		// back sheet, then a filled front sheet so overlap reads cleanly
		dc.SetLineWidth(1.7 * u)
		dc.DrawRoundedRectangle(cx-1.2*u, cy-7.2*u, 9.6*u, 11.6*u, 2.0*u)
		dc.Stroke()
		dc.ClearPath()
		dc.SetColor(bg)
		dc.DrawRoundedRectangle(cx-7.2*u, cy-3.2*u, 9.6*u, 11.6*u, 2.0*u)
		dc.Fill()
		dc.ClearPath()
		dc.SetColor(fg)
		dc.SetLineWidth(1.7 * u)
		dc.DrawRoundedRectangle(cx-7.2*u, cy-3.2*u, 9.6*u, 11.6*u, 2.0*u)
		dc.Stroke()
	case "save":
		dc.SetLineWidth(1.8 * u)
		dc.DrawRoundedRectangle(cx-7.2*u, cy-7.2*u, 14.4*u, 14.4*u, 2.0*u)
		dc.Stroke()
		dc.ClearPath()
		dc.DrawRoundedRectangle(cx-3.6*u, cy-7.2*u, 7.2*u, 4.8*u, 1.0*u)
		dc.Stroke()
		dc.ClearPath()
		dc.DrawRoundedRectangle(cx-4.7*u, cy+1.0*u, 9.4*u, 6.2*u, 1.0*u)
		dc.Stroke()
	case "cancel":
		dc.SetLineWidth(2.1 * u)
		dc.MoveTo(cx-5.4*u, cy-5.4*u)
		dc.LineTo(cx+5.4*u, cy+5.4*u)
		dc.Stroke()
		dc.ClearPath()
		dc.MoveTo(cx+5.4*u, cy-5.4*u)
		dc.LineTo(cx-5.4*u, cy+5.4*u)
		dc.Stroke()
	case "send":
		dc.SetLineWidth(2.1 * u)
		dc.MoveTo(cx-5.6*u, cy+0.6*u)
		dc.LineTo(cx-1.4*u, cy+4.8*u)
		dc.LineTo(cx+6.2*u, cy-4.8*u)
		dc.Stroke()
	}
}

func shotDrawIconArrow(dc *gg.Context, x0, y0, x1, y1, u float64, col color.NRGBA) {
	dx, dy := x1-x0, y1-y0
	l := math.Hypot(dx, dy)
	if l < 1 {
		return
	}
	ux, uy := dx/l, dy/l
	hl := 7.6 * u
	hw := 4.5 * u
	bx, by := x1-ux*hl, y1-uy*hl
	dc.ClearPath()
	dc.SetColor(col)
	dc.SetLineWidth(1.9 * u)
	dc.SetLineCapRound()
	dc.MoveTo(x0, y0)
	dc.LineTo(x1-ux*hl*0.6, y1-uy*hl*0.6)
	dc.Stroke()
	dc.ClearPath()
	dc.SetColor(col)
	dc.MoveTo(x1, y1)
	dc.LineTo(bx-uy*hw, by+ux*hw)
	dc.LineTo(bx+uy*hw, by-ux*hw)
	dc.ClosePath()
	dc.Fill()
}

// shotDrawIconHead paints a small filled arrowhead at (x,y), pointing along
// the unit-ish vector (dx,dy).
func shotDrawIconHead(dc *gg.Context, x, y, dx, dy, length, half float64, col color.NRGBA) {
	norm := math.Hypot(dx, dy)
	if norm < 0.001 {
		return
	}
	dx, dy = dx/norm, dy/norm
	tipX, tipY := x+dx*length*0.72, y+dy*length*0.72
	baseX, baseY := tipX-dx*length, tipY-dy*length
	dc.ClearPath()
	dc.SetColor(col)
	dc.MoveTo(tipX, tipY)
	dc.LineTo(baseX-dy*half, baseY+dx*half)
	dc.LineTo(baseX+dy*half, baseY-dx*half)
	dc.ClosePath()
	dc.Fill()
}
