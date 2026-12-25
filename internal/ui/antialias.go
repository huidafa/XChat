package ui

import (
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Anti-aliased vector painting on the existing walk canvas HDC via GDI+ flat API.
//
// Standard Win32 GDI RoundRect / Ellipse / LineTo produce hard 1-bit edges with
// no anti-aliasing. GDI+ draws smooth anti-aliased pixels directly onto the same
// device context (including walk's buffered paint memory DC), so shapes land at
// the exact same coordinates, size and colour as before — only their curved
// edges are smooth.
//
// Note on Win32 ABI from Go: LazyProc.Call only populates integer general-purpose
// registers, not XMM float registers. Therefore we exclusively use the GDI+
// integer-parameter entry points (GdipFillEllipseI, GdipAddPathLineI,
// GdipAddPathBezierI, GdipFillPath, ...); cubic Bezier control points for the
// quarter-circle arcs are computed in Go (float math) and rounded to physical
// pixels, giving sub-0.1px curve accuracy at normal radii.

const (
	gdipOKStatus           = 0
	gdipSmoothingAntiAlias = 4
	gdipFillModeAlternate  = 0
	gdipUnitPixel          = 2
)

type gdipStartupInputI struct {
	GdiplusVersion           uint32
	DebugEventCallback       uintptr
	SuppressBackgroundThread int32
	SuppressExternalCodecs   int32
}

var (
	gdipInitOnce  sync.Once
	gdipTokenI    uintptr
	gdipInitCode  uintptr
	gdipDLL       = windows.NewLazySystemDLL("gdiplus.dll")
	procGdStartup = gdipDLL.NewProc("GdiplusStartup")

	procCreateFromHDC  = gdipDLL.NewProc("GdipCreateFromHDC")
	procDeleteGraphics = gdipDLL.NewProc("GdipDeleteGraphics")
	procSetSmoothing   = gdipDLL.NewProc("GdipSetSmoothingMode")
	procCreateSolid    = gdipDLL.NewProc("GdipCreateSolidFill")
	procDeleteBrush    = gdipDLL.NewProc("GdipDeleteBrush")
	procCreatePath     = gdipDLL.NewProc("GdipCreatePath")
	procDeletePath     = gdipDLL.NewProc("GdipDeletePath")
	procAddLineI       = gdipDLL.NewProc("GdipAddPathLineI")
	procAddBezierI     = gdipDLL.NewProc("GdipAddPathBezierI")
	procCloseFigure    = gdipDLL.NewProc("GdipClosePathFigure")
	procFillPath       = gdipDLL.NewProc("GdipFillPath")
	procFillEllipseI   = gdipDLL.NewProc("GdipFillEllipseI")
	procFillPolygonI   = gdipDLL.NewProc("GdipFillPolygonI")
	procSetPixelOffset = gdipDLL.NewProc("GdipSetPixelOffsetMode")
)

func ensureGDIP() bool {
	gdipInitOnce.Do(func() {
		in := gdipStartupInputI{GdiplusVersion: 1}
		r, _, _ := procGdStartup.Call(
			uintptr(unsafe.Pointer(&gdipTokenI)),
			uintptr(unsafe.Pointer(&in)),
			0,
		)
		gdipInitCode = r
	})
	return gdipInitCode == gdipOKStatus && gdipTokenI != 0
}

func solidBrushColor(br walk.Brush) (walk.Color, bool) {
	if br == nil {
		return 0, false
	}
	if c, ok := br.(interface{ Color() walk.Color }); ok {
		return c.Color(), true
	}
	return 0, false
}

func argbFromColor(c walk.Color) uintptr {
	return uintptr(uint32(0xFF000000) | uint32(c.R())<<16 | uint32(c.G())<<8 | uint32(c.B()))
}

// gdipSession wraps a short-lived GDI+ graphics context bound to canvas.HDC().
type gdipSession struct {
	g   uintptr
	dpi int
}

func beginGDIPlusHDC(hdc win.HDC, dpi int) *gdipSession {
	if hdc == 0 || !ensureGDIP() {
		return nil
	}
	var g uintptr
	r, _, _ := procCreateFromHDC.Call(uintptr(hdc), uintptr(unsafe.Pointer(&g)))
	if r != gdipOKStatus || g == 0 {
		return nil
	}
	_, _, _ = procSetSmoothing.Call(g, uintptr(gdipSmoothingAntiAlias))
	if dpi <= 0 {
		dpi = 96
	}
	return &gdipSession{g: g, dpi: dpi}
}

func beginGDIPlus(canvas *walk.Canvas) *gdipSession {
	if canvas == nil {
		return nil
	}
	return beginGDIPlusHDC(canvas.HDC(), canvas.DPI())
}

func (s *gdipSession) close() {
	if s != nil && s.g != 0 {
		_, _, _ = procDeleteGraphics.Call(s.g)
		s.g = 0
	}
}

func (s *gdipSession) px(logical int) int32 {
	return int32(walk.IntFrom96DPI(logical, s.dpi))
}

func (s *gdipSession) withSolidBrush(col walk.Color, fn func(brush uintptr) bool) bool {
	var b uintptr
	r, _, _ := procCreateSolid.Call(argbFromColor(col), uintptr(unsafe.Pointer(&b)))
	if r != gdipOKStatus || b == 0 {
		return false
	}
	defer procDeleteBrush.Call(b)
	return fn(b)
}

// roundedPathI builds a rounded rectangle path using straight segments and
// cubic Bezier quarter-circle arcs. All coords are physical pixels (int32).
func roundedPathI(g uintptr, x, y, w, h int32, radius int32) uintptr {
	if radius < 1 || w <= 2 || h <= 2 {
		return 0
	}
	maxR := w / 2
	if h/2 < maxR {
		maxR = h / 2
	}
	r := radius
	if r > maxR {
		r = maxR
	}
	if r < 1 {
		return 0
	}
	var p uintptr
	code, _, _ := procCreatePath.Call(uintptr(gdipFillModeAlternate), uintptr(unsafe.Pointer(&p)))
	if code != gdipOKStatus || p == 0 {
		return 0
	}
	// Magic ratio for cubic Bezier approximation of a quarter circle.
	k := float64(r) * 0.5522847498
	ik := int32(math.Round(k))

	line := func(x1, y1, x2, y2 int32) bool {
		rc, _, _ := procAddLineI.Call(p, uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2))
		return rc == gdipOKStatus
	}
	bezier := func(x1, y1, x2, y2, x3, y3, x4, y4 int32) bool {
		rc, _, _ := procAddBezierI.Call(p,
			uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2),
			uintptr(x3), uintptr(y3), uintptr(x4), uintptr(y4))
		return rc == gdipOKStatus
	}
	x0, x1 := x, x+w
	y0, y1 := y, y+h

	// Start after top-left arc, go clockwise.
	ok := line(x+r, y0, x1-r, y0) &&
		bezier(x1-r, y0, x1-r+ik, y0, x1, y0+r-ik, x1, y0+r) &&
		line(x1, y0+r, x1, y1-r) &&
		bezier(x1, y1-r, x1, y1-r+ik, x1-r+ik, y1, x1-r, y1) &&
		line(x1-r, y1, x0+r, y1) &&
		bezier(x0+r, y1, x0+r-ik, y1, x0, y1-r+ik, x0, y1-r) &&
		line(x0, y1-r, x0, y0+r) &&
		bezier(x0, y0+r, x0, y0+r-ik, x0+r-ik, y0, x0+r, y0)
	if !ok {
		procDeletePath.Call(p)
		return 0
	}
	_, _, _ = procCloseFigure.Call(p)
	return p
}

func (s *gdipSession) fillRoundRectPath(brush uintptr, x, y, w, h, radius int32) bool {
	if radius < 1 || w <= 2 || h <= 2 {
		return true
	}
	p := roundedPathI(s.g, x, y, w, h, radius)
	if p == 0 {
		return false
	}
	defer procDeletePath.Call(p)
	rc, _, _ := procFillPath.Call(s.g, brush, p)
	return rc == gdipOKStatus
}

// fillRoundAAGDIPlus fills a rounded rectangle on canvas.HDC() with anti-aliased
// curved corners at the exact physical rectangle [x,y,w,h] used by walk.
func fillRoundAAGDIPlus(canvas *walk.Canvas, br walk.Brush, x, y, w, h, radius int) bool {
	c, ok := solidBrushColor(br)
	if !ok {
		return false
	}
	s := beginGDIPlus(canvas)
	if s == nil {
		return false
	}
	defer s.close()
	px, py := s.px(x), s.px(y)
	pw, ph := s.px(w), s.px(h)
	if pw <= 0 || ph <= 0 {
		return true
	}
	pr := int32(math.Round(float64(radius) * float64(s.dpi) / 96.0))
	if pr < 1 {
		// Square rectangle: plain GDI fill is already crisp and exact.
		return false
	}
	return s.withSolidBrush(c, func(b uintptr) bool {
		return s.fillRoundRectPath(b, px, py, pw, ph, pr)
	})
}

// fillRoundBorderGDIPlus paints an anti-aliased rounded hairline frame using the
// same outer/inset coordinates as the original GDI painter.
func fillRoundBorderGDIPlus(canvas *walk.Canvas, border, fill walk.Brush, x, y, w, h, radius int) bool {
	bc, ok1 := solidBrushColor(border)
	fc, ok2 := solidBrushColor(fill)
	if !ok1 || !ok2 {
		return false
	}
	s := beginGDIPlus(canvas)
	if s == nil {
		return false
	}
	defer s.close()
	px, py := s.px(x), s.px(y)
	pw, ph := s.px(w), s.px(h)
	pr := int32(math.Round(float64(radius) * float64(s.dpi) / 96.0))
	if pw <= 0 || ph <= 0 || pr < 1 {
		return false
	}
	outerOK := s.withSolidBrush(bc, func(b uintptr) bool {
		return s.fillRoundRectPath(b, px, py, pw, ph, pr)
	})
	ix, iy := s.px(x+1), s.px(y+1)
	iw, ih := s.px(w-2), s.px(h-2)
	ir := pr - int32(s.px(1))
	if ir < 0 {
		ir = 0
	}
	innerOK := true
	if ir >= 1 {
		innerOK = s.withSolidBrush(fc, func(b uintptr) bool {
			return s.fillRoundRectPath(b, ix, iy, iw, ih, ir)
		})
	} else {
		innerOK = s.fillPlainRect(fc, ix, iy, iw, ih)
	}
	return outerOK && innerOK
}

func (s *gdipSession) fillPlainRect(col walk.Color, x, y, w, h int32) bool {
	if w <= 0 || h <= 0 {
		return true
	}
	// Plain rectangle can be filled via GDI+ GdipFillRectangleI-free path or a 4-point polygon.
	pts := [4]win.POINT{{X: x, Y: y}, {X: x + w, Y: y}, {X: x + w, Y: y + h}, {X: x, Y: y + h}}
	return s.fillPolygon(col, pts[:])
}

func (s *gdipSession) fillPolygon(col walk.Color, pts []win.POINT) bool {
	if len(pts) < 3 {
		return false
	}
	ok := s.withSolidBrush(col, func(b uintptr) bool {
		rc, _, _ := procFillPolygonI.Call(
			s.g, b,
			uintptr(unsafe.Pointer(&pts[0])),
			uintptr(len(pts)),
			uintptr(gdipFillModeAlternate),
		)
		return rc == gdipOKStatus
	})
	runtime.KeepAlive(pts)
	return ok
}

// fillEllipseGDIPlus draws an anti-aliased ellipse/circle directly on canvas.HDC().
func fillEllipseGDIPlus(canvas *walk.Canvas, br walk.Brush, x, y, w, h int) bool {
	c, ok := solidBrushColor(br)
	if !ok {
		return false
	}
	s := beginGDIPlus(canvas)
	if s == nil {
		return false
	}
	defer s.close()
	px, py := s.px(x), s.px(y)
	pw, ph := s.px(w), s.px(h)
	if pw <= 0 || ph <= 0 {
		return true
	}
	return s.withSolidBrush(c, func(b uintptr) bool {
		rc, _, _ := procFillEllipseI.Call(s.g, b, uintptr(px), uintptr(py), uintptr(pw), uintptr(ph))
		return rc == gdipOKStatus
	})
}

// drawLineRoundGDIPlus draws an anti-aliased round-capped thick segment using a
// filled polygon body plus two end circles (all-integer GDI+ entry points).
func drawLineRoundGDIPlus(canvas *walk.Canvas, col walk.Color, x0, y0, x1, y1 float64, strokeLogical float64) bool {
	s := beginGDIPlus(canvas)
	if s == nil {
		return false
	}
	defer s.close()
	scale := float64(s.dpi) / 96.0
	ax, ay := x0*scale, y0*scale
	bx, by := x1*scale, y1*scale
	w := math.Max(1, strokeLogical*scale)
	dx, dy := bx-ax, by-ay
	length := math.Hypot(dx, dy)
	if length < 0.01 {
		return true
	}
	nx, ny := -dy/length*(w/2), dx/length*(w/2)
	i32 := func(v float64) int32 { return int32(math.Round(v)) }
	pts := []win.POINT{
		{X: i32(ax + nx), Y: i32(ay + ny)},
		{X: i32(bx + nx), Y: i32(by + ny)},
		{X: i32(bx - nx), Y: i32(by - ny)},
		{X: i32(ax - nx), Y: i32(ay - ny)},
	}
	bodyOK := s.fillPolygon(col, pts)
	// Round caps at both endpoints.
	for _, p := range [][2]float64{{ax, ay}, {bx, by}} {
		cx, cy := p[0], p[1]
		_ = s.withSolidBrush(col, func(b uintptr) bool {
			rc, _, _ := procFillEllipseI.Call(s.g, b,
				uintptr(i32(cx-w/2)), uintptr(i32(cy-w/2)),
				uintptr(i32(w)), uintptr(i32(w)))
			return rc == gdipOKStatus
		})
	}
	return bodyOK
}
