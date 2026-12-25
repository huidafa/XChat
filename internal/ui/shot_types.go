package ui

import (
	"image"
	"image/color"
	"math"
)

// shotTool identifies one of the six annotation tools in the screenshot
// toolbar. Values are deliberately short strings so debug scripts and logs
// stay readable.
type shotTool string

const (
	shotToolRect    shotTool = "rect"
	shotToolEllipse shotTool = "ellipse"
	shotToolArrow   shotTool = "arrow"
	shotToolBrush   shotTool = "brush"
	shotToolMosaic  shotTool = "mosaic"
	shotToolText    shotTool = "text"
)

type shotToolDef struct {
	Tool  shotTool
	ID    string
	Label string
}

// shotTools is also the left-to-right order of the six tool buttons.
var shotTools = []shotToolDef{
	{shotToolRect, "tool-rect", "矩形框"},
	{shotToolEllipse, "tool-ellipse", "椭圆"},
	{shotToolArrow, "tool-arrow", "箭头"},
	{shotToolBrush, "tool-brush", "自由画笔"},
	{shotToolMosaic, "tool-mosaic", "马赛克"},
	{shotToolText, "tool-text", "文字"},
}

// shotColorChoice is one palette dot. Red is first and selected by default.
type shotColorChoice struct {
	ID    string
	Name  string
	Color color.NRGBA
}

var shotPalette = []shotColorChoice{
	{"red", "红色", color.NRGBA{R: 0xFF, G: 0x45, B: 0x3A, A: 0xFF}},
	{"orange", "橙色", color.NRGBA{R: 0xFF, G: 0x9F, B: 0x0A, A: 0xFF}},
	{"yellow", "黄色", color.NRGBA{R: 0xFF, G: 0xD6, B: 0x0A, A: 0xFF}},
	{"green", "绿色", color.NRGBA{R: 0x32, G: 0xD7, B: 0x4B, A: 0xFF}},
	{"blue", "蓝色", color.NRGBA{R: 0x0A, G: 0x84, B: 0xFF, A: 0xFF}},
	{"white", "白色", color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}},
	{"black", "黑色", color.NRGBA{R: 0x11, G: 0x11, B: 0x11, A: 0xFF}},
}

// shotAnnotation is one committed (or in-progress) mark. Points are stored in
// selection-local physical pixels, independent of the virtual-screen origin.
// The same annotations are rendered both into the live overlay (composited at
// the selection origin) and into the exported PNG (at 0,0), which keeps the
// preview and the saved image pixel-identical.
type shotAnnotation struct {
	Kind   shotTool
	Color  color.NRGBA
	Points []image.Point
	Text   string
	Stroke float64
	FontPx int
	Block  int
	Radius float64
}

// shotToolbarItem is a hit-tested toolbar slot. All rectangles are physical
// client pixels, computed from the same layout that paints the toolbar.
type shotToolbarItem struct {
	ID    string
	Kind  string // tool, color, undo, copy, save, cancel, send
	Rect  image.Rectangle
	Tool  shotTool
	Color int
	Label string
}

type shotToolbar struct {
	Rect  image.Rectangle
	Items []shotToolbarItem
	seps  []image.Rectangle
}

func (t *shotToolbar) item(id string) *shotToolbarItem {
	if t == nil {
		return nil
	}
	for i := range t.Items {
		if t.Items[i].ID == id {
			return &t.Items[i]
		}
	}
	return nil
}

// hit returns the toolbar slot under p, or nil.
func (t *shotToolbar) hit(p image.Point) *shotToolbarItem {
	if t == nil || !p.In(t.Rect) {
		return nil
	}
	for i := range t.Items {
		if p.In(t.Items[i].Rect) {
			return &t.Items[i]
		}
	}
	return nil
}

func (t *shotToolbar) isAbove(sel image.Rectangle) bool {
	return t != nil && t.Rect.Max.Y <= sel.Min.Y
}

func shotClampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func shotRound(v float64) int {
	return int(math.Round(v))
}

func (a *shotAnnotation) clone() *shotAnnotation {
	if a == nil {
		return nil
	}
	c := *a
	c.Points = append([]image.Point(nil), a.Points...)
	return &c
}

func shotCloneAnnotations(src []*shotAnnotation) []*shotAnnotation {
	if len(src) == 0 {
		return nil
	}
	out := make([]*shotAnnotation, len(src))
	for i, a := range src {
		out[i] = a.clone()
	}
	return out
}

// shotShiftAnnotations re-anchors annotations when the selection origin moves
// during a resize: screen-absolute marks stay on the same screenshot pixels.
func shotShiftAnnotations(src []*shotAnnotation, dx, dy int) []*shotAnnotation {
	out := shotCloneAnnotations(src)
	for _, a := range out {
		for i := range a.Points {
			a.Points[i].X -= dx
			a.Points[i].Y -= dy
		}
	}
	return out
}

func shotNormalizeRect(a, b image.Point) image.Rectangle {
	if a.X > b.X {
		a.X, b.X = b.X, a.X
	}
	if a.Y > b.Y {
		a.Y, b.Y = b.Y, a.Y
	}
	// Pixel coordinates are inclusive: the pixel under the cursor belongs to
	// the selection, so a 640-pixel drag reports 640 × …
	return image.Rect(a.X, a.Y, b.X+1, b.Y+1)
}

func shotAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func shotDist(a, b image.Point) float64 {
	return math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y))
}
