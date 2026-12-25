package ui

import (
	"math"
	"strings"
	"syscall"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	tfCenter        = walk.TextCenter | walk.TextVCenter | walk.TextSingleLine | walk.TextNoPrefix
	tfLeftVC        = walk.TextLeft | walk.TextVCenter | walk.TextSingleLine | walk.TextNoPrefix
	tfRightVC       = walk.TextRight | walk.TextVCenter | walk.TextSingleLine | walk.TextNoPrefix
	tfEllipsis      = walk.TextLeft | walk.TextVCenter | walk.TextSingleLine | walk.TextEndEllipsis | walk.TextNoPrefix
	tfRightEllipsis = walk.TextRight | walk.TextVCenter | walk.TextSingleLine | walk.TextEndEllipsis | walk.TextNoPrefix
	tfWrap          = walk.TextLeft | walk.TextTop | walk.TextWordbreak | walk.TextNoPrefix
	tfWrapCenter    = walk.TextCenter | walk.TextTop | walk.TextWordbreak | walk.TextNoPrefix
	tfVCenterWrap   = walk.TextVCenter | walk.TextCenter | walk.TextSingleLine | walk.TextNoPrefix
)

func (a *App) rect(x, y, w, h int) walk.Rectangle {
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	return walk.Rectangle{X: x, Y: y, Width: w, Height: h}
}

// newBgBrush creates a dedicated brush for a widget's persistent Background.
// It must NOT come from uiBrushes: walk disposes a background brush when it is
// replaced or its last window is destroyed, which would invalidate the shared
// paint-cache brushes and turn later GDI fills black. Painting uses the cache;
// SetBackground calls always use a fresh brush owned by that widget.
func newBgBrush(c walk.Color) walk.Brush {
	br, err := walk.NewSolidColorBrush(c)
	if err != nil {
		return nil
	}
	return br
}

func (a *App) brush(c walk.Color) walk.Brush {
	return a.brushes.get(c)
}

func fillRect(canvas *walk.Canvas, br walk.Brush, x, y, w, h int) {
	if w <= 0 || h <= 0 || br == nil {
		return
	}
	_ = canvas.FillRectangle(br, walk.Rectangle{X: x, Y: y, Width: w, Height: h})
}

func fillRound(canvas *walk.Canvas, br walk.Brush, x, y, w, h, radius int) {
	if w <= 0 || h <= 0 || br == nil {
		return
	}
	if radius*2 > w {
		radius = w / 2
	}
	if radius*2 > h {
		radius = h / 2
	}
	if radius < 0 {
		radius = 0
	}
	if fillRoundAAGDIPlus(canvas, br, x, y, w, h, radius) {
		return
	}
	_ = canvas.FillRoundedRectangle(br, walk.Rectangle{X: x, Y: y, Width: w, Height: h}, walk.Size{Width: radius * 2, Height: radius * 2})
}

// fillRoundBorder paints a hairline-bordered rounded rectangle as two stacked
// rounded fills (outer border colour, inner surface colour). It keeps every
// control in the app on the same 1px line weight without relying on GDI pens.
func fillRoundBorder(canvas *walk.Canvas, border, fill walk.Brush, x, y, w, h, radius int) {
	if w <= 1 || h <= 1 {
		return
	}
	if fillRoundBorderGDIPlus(canvas, border, fill, x, y, w, h, radius) {
		return
	}
	fillRound(canvas, border, x, y, w, h, radius)
	innerRadius := radius - 1
	if innerRadius < 0 {
		innerRadius = 0
	}
	fillRound(canvas, fill, x+1, y+1, w-2, h-2, innerRadius)
}

// fillEllipse paints a circle or ellipse with anti-aliased edges (GDI fallback).
func fillEllipse(canvas *walk.Canvas, br walk.Brush, x, y, w, h int) {
	if w <= 0 || h <= 0 || br == nil {
		return
	}
	if fillEllipseGDIPlus(canvas, br, x, y, w, h) {
		return
	}
	_ = canvas.FillEllipse(br, walk.Rectangle{X: x, Y: y, Width: w, Height: h})
}

func drawText(canvas *walk.Canvas, text string, font *walk.Font, color walk.Color, r walk.Rectangle, format walk.DrawTextFormat) {
	if text == "" || font == nil || r.Width <= 0 || r.Height <= 0 {
		return
	}
	_ = canvas.DrawText(text, font, color, r, format)
}

func measureText(canvas *walk.Canvas, text string, font *walk.Font, r walk.Rectangle, format walk.DrawTextFormat) (walk.Rectangle, bool) {
	if font == nil || r.Width <= 0 || r.Height <= 0 {
		return walk.Rectangle{}, false
	}
	// walk's MeasureText wraps DrawTextEx but does not add DT_CALCRECT itself:
	// without it the returned width stays clamped to the bounds we passed in.
	// Always request the calculated rectangle so callers get natural metrics.
	m, _, err := canvas.MeasureText(text, font, r, format|walk.TextCalcRect)
	if err != nil {
		return walk.Rectangle{}, false
	}
	return m, true
}

// textWidth measures a single line of text, used to centre pills and chips.
func textWidth(canvas *walk.Canvas, text string, font *walk.Font) int {
	if m, ok := measureText(canvas, text, font, walk.Rectangle{X: 0, Y: 0, Width: 100000, Height: 1000}, walk.TextSingleLine|walk.TextNoPrefix|walk.TextLeft); ok {
		if m.Width > 0 && m.Width < 100000 {
			return m.Width
		}
	}
	return len([]rune(text)) * 10
}

// drawAvatar paints a circular monochrome initial avatar. ring is the brush of
// the surface behind the avatar (used to carve the online dot out of the
// circle). dot: 0 none, 1 online (sage), 2 muted offline.
func (a *App) drawAvatar(canvas *walk.Canvas, x, y, size int, name string, ring walk.Brush, dot int) {
	a.drawAvatarTint(canvas, x, y, size, name, colAvatarBg, colAvatarInk, ring, dot)
}

func (a *App) drawAvatarOnDark(canvas *walk.Canvas, x, y, size int, name string, dot int) {
	a.drawAvatarTint(canvas, x, y, size, name, colAvatarDarkBg, colAvatarDarkInk, a.brush(colRail), dot)
}

func (a *App) drawAvatarTint(canvas *walk.Canvas, x, y, size int, name string, bg, ink walk.Color, ring walk.Brush, dot int) {
	if size <= 0 {
		return
	}
	fillEllipse(canvas, a.brush(bg), x, y, size, size)
	font := a.fonts.avatarSm
	switch {
	case size >= 46:
		font = a.fonts.avatarLg
	case size >= 30:
		font = a.fonts.avatarMd
	}
	drawText(canvas, avatarInitial(name), font, ink, a.rect(x, y, size, size), tfCenter)
	if dot == 0 {
		return
	}
	dotD := size / 4
	if dotD < 8 {
		dotD = 8
	}
	cx := x + size - dotD/2 - 1
	cy := y + size - dotD/2 - 1
	halo := dotD + 6
	if ring != nil {
		fillEllipse(canvas, ring, cx-halo/2, cy-halo/2, halo, halo)
	}
	dotColor := colOffline
	if dot == 1 {
		dotColor = colOnline
	}
	fillEllipse(canvas, a.brush(dotColor), cx-dotD/2, cy-dotD/2, dotD, dotD)
}

// drawXLogo paints the geometric X brand mark inside r with rounded stroke
// caps. It is the in-app counterpart of the X in assets/app.ico.
func (a *App) drawXLogo(canvas *walk.Canvas, r walk.Rectangle, color walk.Color) {
	if r.Width < 4 || r.Height < 4 {
		return
	}
	d := float64(r.Width)
	if float64(r.Height) < d {
		d = float64(r.Height)
	}
	stroke := math.Max(2, d*0.12)
	pad := d * 0.22
	ox := float64(r.X) + (float64(r.Width)-d)/2
	oy := float64(r.Y) + (float64(r.Height)-d)/2
	x0, y0 := ox+pad, oy+pad
	x1, y1 := ox+d-pad, oy+d-pad
	ok1 := drawLineRoundGDIPlus(canvas, color, x0, y0, x1, y1, stroke)
	ok2 := drawLineRoundGDIPlus(canvas, color, x1, y0, x0, y1, stroke)
	if ok1 && ok2 {
		return
	}
	is := int(stroke)
	if is < 2 {
		is = 2
	}
	pen, err := walk.NewGeometricPen(walk.PenSolid|walk.PenCapRound|walk.PenJoinRound, is, a.brushes.get(color))
	if err != nil {
		return
	}
	defer pen.Dispose()
	_ = canvas.DrawLine(pen, walk.Point{X: int(x0), Y: int(y0)}, walk.Point{X: int(x1), Y: int(y1)})
	_ = canvas.DrawLine(pen, walk.Point{X: int(x1), Y: int(y0)}, walk.Point{X: int(x0), Y: int(y1)})
}

// drawBrandTile paints the XChat app tile: a VS Code blue rounded square with
// the white geometric X.
func (a *App) drawBrandTile(canvas *walk.Canvas, x, y, size, radius int) {
	fillRound(canvas, a.brush(colAccent), x, y, size, size, radius)
	a.drawXLogo(canvas, a.rect(x, y, size, size), walk.RGB(255, 255, 255))
}

func wrapRectForWidth(canvas *walk.Canvas, text string, font *walk.Font, maxWidth int) (int, int) {
	if maxWidth < 10 {
		maxWidth = 10
	}
	if m, ok := measureText(canvas, text, font, walk.Rectangle{X: 0, Y: 0, Width: maxWidth, Height: 20000}, tfWrap); ok {
		w := m.Width
		if w > maxWidth {
			w = maxWidth
		}
		h := m.Height
		if h <= 0 {
			h = 18
		}
		return w, h
	}
	lines := strings.Count(text, "\n") + 1
	return maxWidth, lines * 20
}

// drawChevron paints a small right-pointing chevron using the icon font.
func (a *App) drawChevron(canvas *walk.Canvas, color walk.Color, r walk.Rectangle) {
	drawText(canvas, glyphChevronRight, a.fonts.iconSm, color, r, tfCenter)
}

// flattenEdit strips the classic client-edge border from a native edit so it
// can sit borderlessly on a painted surface. The control remains a real Win32
// EDIT (IME, selection, clipboard, accessibility all keep working).
func flattenEdit(hwnd win.HWND) {
	if hwnd == 0 {
		return
	}
	ex := win.GetWindowLong(hwnd, win.GWL_EXSTYLE)
	if ex&win.WS_EX_CLIENTEDGE != 0 {
		win.SetWindowLong(hwnd, win.GWL_EXSTYLE, ex&^win.WS_EX_CLIENTEDGE)
	}
	style := win.GetWindowLong(hwnd, win.GWL_STYLE)
	if style&win.WS_BORDER != 0 {
		win.SetWindowLong(hwnd, win.GWL_STYLE, style&^win.WS_BORDER)
	}
	win.SetWindowPos(hwnd, 0, 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOZORDER|win.SWP_NOACTIVATE|win.SWP_FRAMECHANGED)
}

// setCueAlways shows the cue banner even while the edit owns focus (walk's
// SetCueBanner passes FALSE for wParam, which hides the hint on focus).
func setCueAlways(le *walk.LineEdit, text string) {
	if le == nil {
		return
	}
	p := syscall.StringToUTF16Ptr(text)
	le.SendMessage(win.EM_SETCUEBANNER, 1, uintptr(unsafe.Pointer(p)))
}

var (
	procCreateRoundRectRgn = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateRoundRectRgn")
	procSetWindowRgn       = windows.NewLazySystemDLL("user32.dll").NewProc("SetWindowRgn")
)

// setRoundRegion clips a plain walk Composite to rounded corners so it can act
// as a card / field surface while still being laid out by walk. The region is
// rebuilt whenever the control changes size (including DPI changes).
func (a *App) setRoundRegion(w *walk.Composite, radius int) {
	if w == nil {
		return
	}
	refresh := func() {
		bw, bh := w.WidthPixels(), w.HeightPixels()
		if bw <= 0 || bh <= 0 {
			return
		}
		r := walk.IntFrom96DPI(radius, w.DPI())
		if r < 1 {
			r = 1
		}
		rgn, _, _ := procCreateRoundRectRgn.Call(0, 0, uintptr(bw+1), uintptr(bh+1), uintptr(r*2), uintptr(r*2))
		if rgn != 0 {
			procSetWindowRgn.Call(uintptr(w.Handle()), rgn, 1)
		}
	}
	w.SizeChanged().Attach(refresh)
	refresh()
}

// Glyph constants for the single Segoe MDL2 Assets icon language used across
// custom painting and dialog controls.
const (
	glyphMessage      = "\uE8BD" // Message
	glyphSettings     = "\uE713" // Settings
	glyphAdd          = "\uE710" // Add
	glyphSearch       = "\uE721" // Search
	glyphAttach       = "\uE723" // Attach
	glyphSend         = "\uE724" // Send
	glyphDocument     = "\uE8A5" // Document
	glyphLock         = "\uE72E" // Lock
	glyphPeople       = "\uE716" // People
	glyphGlobe        = "\uE774" // Globe
	glyphSync         = "\uE895" // Sync
	glyphCheck        = "\uE73E" // CheckMark
	glyphChevronRight = "\uE76C"
	glyphCancel       = "\uE711"
	glyphWarning      = "\uE7BA"
	glyphDelete       = "\uE74D" // Delete (trash can), used by row menus and delete confirmations
	glyphFolder       = "\uE838" // FolderOpen
	glyphThemeLight   = "\uE706" // Brightness (sun): shown while Dark+ is active
	glyphThemeDark    = "\uE708" // QuietHours (moon): shown while Light+ is active
)
