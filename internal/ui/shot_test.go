package ui

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"golang.org/x/image/bmp"

	"qingchat/internal/model"
)

func TestShotNormalizeAndResizeGeometry(t *testing.T) {
	got := shotNormalizeRect(image.Pt(120, 80), image.Pt(20, 30))
	if want := image.Rect(20, 30, 121, 81); got != want {
		t.Fatalf("normalize = %v, want %v", got, want)
	}
	// Dragging from a single point is one pixel and therefore below the
	// minimum selection size.
	if one := shotNormalizeRect(image.Pt(10, 10), image.Pt(10, 10)); one.Dx() != 1 || one.Dy() != 1 {
		t.Fatalf("single pixel selection = %v", one)
	}

	sel := image.Rect(100, 100, 400, 300) // inclusive pixels 100..399, 100..299
	if r := shotResizedSelection(sel, "se", image.Pt(500, 400), 800, 600, 8); r != image.Rect(100, 100, 501, 401) {
		t.Fatalf("se resize = %v", r)
	}
	// NW drag beyond the opposite edge must clamp to minSize, not invert.
	if r := shotResizedSelection(sel, "nw", image.Pt(900, 900), 800, 600, 8); r.Dx() != 8 || r.Dy() != 8 || r.Max != sel.Max {
		t.Fatalf("nw min clamp = %v", r)
	}
	// Screen bounds: dragging the east handle past the right edge clamps.
	if r := shotResizedSelection(sel, "e", image.Pt(5000, 200), 640, 480, 8); r.Max.X != 640 {
		t.Fatalf("east screen clamp = %v", r)
	}
	// Handles are hidden for tiny selections but present for normal ones.
	if shotHandlesEnabled(image.Rect(0, 0, 20, 20), 1) {
		t.Fatal("handles should be disabled for tiny selections")
	}
	if !shotHandlesEnabled(sel, 1) {
		t.Fatal("handles should be enabled for normal selections")
	}
	if h := shotResizeHandleAt(sel, image.Pt(399, 299), 1); h != "se" {
		t.Fatalf("se handle hit = %q", h)
	}
	if h := shotResizeHandleAt(sel, image.Pt(250, 100), 1); h != "n" {
		t.Fatalf("n handle hit = %q", h)
	}
	if h := shotResizeHandleAt(sel, image.Pt(250, 200), 1); h != "" {
		t.Fatalf("interior should not hit a resize handle, got %q", h)
	}
}

func TestShotAnnotationsFollowSelectionResize(t *testing.T) {
	src := []*shotAnnotation{
		{Kind: shotToolRect, Points: []image.Point{{X: 10, Y: 20}, {X: 30, Y: 40}}},
		{Kind: shotToolText, Points: []image.Point{{X: 5, Y: 6}}, Text: "你好"},
	}
	shifted := shotShiftAnnotations(src, -15, 7) // selection moved left 15, down 7
	if shifted[0].Points[0] != (image.Point{X: 25, Y: 13}) || shifted[0].Points[1] != (image.Point{X: 45, Y: 33}) {
		t.Fatalf("rect shift = %v", shifted[0].Points)
	}
	if shifted[1].Points[0] != (image.Point{X: 20, Y: -1}) {
		t.Fatalf("text shift = %v", shifted[1].Points)
	}
	// The original annotations must not be mutated.
	if src[0].Points[0] != (image.Point{X: 10, Y: 20}) {
		t.Fatalf("source annotation mutated: %v", src[0].Points[0])
	}
}

func TestShotToolbarLayoutAndBounds(t *testing.T) {
	seen := map[string]bool{}
	for _, sel := range []image.Rectangle{
		image.Rect(100, 100, 700, 500),
		image.Rect(8, 8, 500, 300),
		image.Rect(1000, 760, 1500, 1020),
		image.Rect(0, 0, 1920, 1080),
		image.Rect(1700, 100, 1910, 300),
	} {
		tb := shotToolbarLayout(sel, 1920, 1080, 1)
		if tb == nil {
			t.Fatalf("nil toolbar for %v", sel)
		}
		full := image.Rect(0, 0, 1920, 1080)
		if !tb.Rect.In(full) {
			t.Fatalf("toolbar %v is clipped for selection %v", tb.Rect, sel)
		}
		for _, it := range tb.Items {
			if !it.Rect.In(tb.Rect) {
				t.Fatalf("item %s %v outside toolbar %v", it.ID, it.Rect, tb.Rect)
			}
			if it.Rect.Empty() {
				t.Fatalf("empty item %s", it.ID)
			}
			if got := tb.hit(image.Pt(it.Rect.Min.X+it.Rect.Dx()/2, it.Rect.Min.Y+it.Rect.Dy()/2)); got == nil || got.ID != it.ID {
				t.Fatalf("hit test for %s = %v", it.ID, got)
			}
			seen[it.ID] = true
		}
		for _, sep := range tb.seps {
			if !sep.In(tb.Rect) {
				t.Fatalf("separator %v outside toolbar", sep)
			}
		}
		// The size badge should stay on-screen and avoid the toolbar.
		badge := shotBadgeRect(sel, 90, 28, tb, 1920, 1080, 1)
		if !badge.In(full) {
			t.Fatalf("badge %v clipped for selection %v", badge, sel)
		}
		if badge.Overlaps(tb.Rect) {
			t.Fatalf("badge %v overlaps toolbar %v for selection %v", badge, tb.Rect, sel)
		}
	}
	for _, id := range []string{
		"tool-rect", "tool-ellipse", "tool-arrow", "tool-brush", "tool-mosaic", "tool-text",
		"undo", "copy", "save", "cancel", "send",
	} {
		if !seen[id] {
			t.Errorf("toolbar is missing %s", id)
		}
	}
	if len(shotPalette) < 4 {
		t.Fatalf("palette has only %d colours", len(shotPalette))
	}
	for _, c := range shotPalette {
		if !seen["color-"+c.ID] {
			t.Errorf("toolbar is missing colour %s", c.ID)
		}
	}

	// Near the bottom the toolbar should move above the selection.
	low := image.Rect(1000, 900, 1400, 1020)
	tb := shotToolbarLayout(low, 1920, 1080, 1)
	if !tb.isAbove(low) {
		t.Fatalf("bottom toolbar should be above selection; tb=%v sel=%v", tb.Rect, low)
	}
	// A full-width selection still leaves the toolbar completely on-screen.
	full := shotToolbarLayout(image.Rect(0, 0, 1920, 1080), 1920, 1080, 1)
	if full.Rect.Min.X < 0 || full.Rect.Max.X > 1920 || full.Rect.Max.Y > 1080 {
		t.Fatalf("full-screen toolbar clipped: %v", full.Rect)
	}

	// The rightmost confirm action is a single ✓ icon button matching the ×
	// button beside it (no wide “✓ 发送” pill anymore).
	tb0 := shotToolbarLayout(image.Rect(100, 100, 700, 500), 1920, 1080, 1)
	cancelIt, sendIt := tb0.item("cancel"), tb0.item("send")
	if cancelIt == nil || sendIt == nil {
		t.Fatalf("toolbar missing cancel/send: %+v", tb0.Items)
	}
	if sendIt.Rect.Dx() != cancelIt.Rect.Dx() || sendIt.Rect.Dy() != cancelIt.Rect.Dy() {
		t.Errorf("send button %v should match cancel size %v", sendIt.Rect, cancelIt.Rect)
	}
	if sendIt.Rect.Min.X <= cancelIt.Rect.Max.X {
		t.Errorf("send %v should sit right of cancel %v", sendIt.Rect, cancelIt.Rect)
	}
}

func TestShotFileNamingAndUniquePaths(t *testing.T) {
	dir := t.TempDir()
	stamp := time.Date(2026, 12, 21, 15, 45, 1, 0, time.Local)
	want := "XChat截图_20261221_154501.png"
	if got := shotDefaultFilename(stamp); got != want {
		t.Fatalf("default filename = %q, want %q", got, want)
	}
	p1 := shotUniquePath(dir, stamp)
	if filepath.Base(p1) != want {
		t.Fatalf("first path = %q", p1)
	}
	if err := os.WriteFile(p1, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2 := shotUniquePath(dir, stamp)
	if filepath.Base(p2) != "XChat截图_20261221_154501_2.png" {
		t.Fatalf("collision path = %q", p2)
	}
	if got := shotEnsurePNGExt("C:\\tmp\\a"); got != "C:\\tmp\\a.png" {
		t.Fatalf("ensure ext = %q", got)
	}
	if got := shotEnsurePNGExt("C:\\tmp\\a.PNG"); got != "C:\\tmp\\a.PNG" {
		t.Fatalf("existing png ext = %q", got)
	}
	re := regexp.MustCompile(`^XChat截图_\d{8}_\d{6}(_\d+)?\.png$`)
	if !re.MatchString(filepath.Base(p2)) {
		t.Fatalf("filename %q does not match expected pattern", filepath.Base(p2))
	}
}

func TestShotBuildDIB(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	img.SetRGBA(1, 0, color.RGBA{G: 255, A: 255})
	img.SetRGBA(0, 1, color.RGBA{B: 255, A: 255})
	img.SetRGBA(1, 1, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	dib := shotBuildDIB(img)
	if len(dib) != 40+8*2 {
		t.Fatalf("DIB size = %d, want %d", len(dib), 40+8*2)
	}
	if got := binary.LittleEndian.Uint32(dib[0:]); got != 40 {
		t.Fatalf("biSize = %d", got)
	}
	if w, h := int(int32(binary.LittleEndian.Uint32(dib[4:]))), int(int32(binary.LittleEndian.Uint32(dib[8:]))); w != 2 || h != 2 {
		t.Fatalf("DIB dims = %dx%d", w, h)
	}
	if bits := binary.LittleEndian.Uint16(dib[14:]); bits != 24 {
		t.Fatalf("bit count = %d", bits)
	}
	// Bottom-up: row 0 is the source's bottom row. BGR order.
	if dib[40] != 255 || dib[41] != 0 || dib[42] != 0 {
		t.Fatalf("bottom-left BGR = %v, want blue", dib[40:43])
	}
	if dib[40+3] != 30 || dib[40+4] != 20 || dib[40+5] != 10 {
		t.Fatalf("bottom-right BGR = %v, want (30,20,10)", dib[40+3:40+6])
	}
	// Top row, first pixel is red in BGR order.
	if dib[40+8] != 0 || dib[41+8] != 0 || dib[42+8] != 255 {
		t.Fatalf("top-left BGR = %v, want red", dib[40+8:40+11])
	}
}

func shotTestBaseImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := uint8((x*7 + y*3) % 256)
			g := uint8((x*2 + y*5 + 40) % 256)
			b := uint8((x*5 + y*11 + 90) % 256)
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

func TestShotRenderFinalImageAndPNG(t *testing.T) {
	if shotFace(true, 20) == nil {
		t.Skip("no rasterisable font available")
	}
	base := shotTestBaseImage(340, 260)
	sel := image.Rect(40, 30, 300, 210) // 260×180
	s := &shotSession{
		screen: base,
		sel:    sel,
		scale:  1,
		theme:  newShotTheme(),
	}
	textTop := image.Pt(20, 120)
	s.annotations = []*shotAnnotation{
		{Kind: shotToolRect, Color: shotPalette[1].Color, Stroke: 3, Points: []image.Point{{X: 10, Y: 10}, {X: 80, Y: 50}}},
		{Kind: shotToolEllipse, Color: shotPalette[3].Color, Stroke: 3, Points: []image.Point{{X: 100, Y: 10}, {X: 170, Y: 50}}},
		{Kind: shotToolArrow, Color: shotPalette[0].Color, Stroke: 3, Points: []image.Point{{X: 230, Y: 15}, {X: 190, Y: 60}}},
		{Kind: shotToolBrush, Color: shotPalette[4].Color, Stroke: 3.6, Points: []image.Point{{X: 10, Y: 80}, {X: 30, Y: 70}, {X: 50, Y: 95}, {X: 75, Y: 75}}},
		{Kind: shotToolMosaic, Points: []image.Point{{X: 140, Y: 90}, {X: 160, Y: 84}}, Block: 14, Radius: 20},
		{Kind: shotToolText, Color: shotPalette[0].Color, Text: "改到 15:00", FontPx: 20, Points: []image.Point{textTop}},
	}
	// This arrow intentionally extends past the selection; the exported image
	// must clip annotations to the selection rectangle.
	s.annotations = append(s.annotations, &shotAnnotation{
		Kind: shotToolArrow, Color: shotPalette[0].Color, Stroke: 3,
		Points: []image.Point{{X: 250, Y: 170}, {X: 330, Y: 170}},
	})

	out, err := s.renderFinalImage()
	if err != nil {
		t.Fatalf("renderFinalImage: %v", err)
	}
	if out.Rect.Dx() != 260 || out.Rect.Dy() != 180 {
		t.Fatalf("export dims = %v, want 260x180", out.Rect)
	}
	// An unannotated patch must be pixel-identical to the screenshot (no dim,
	// no border, no toolbar) and annotations must not leak past the selection.
	check := stdPixelsEqual(t, base, sel, image.Pt(240, 140), out, image.Pt(240, 140))
	if !check {
		t.Fatal("untouched pixel differs from original screenshot")
	}
	if !stdPixelsEqual(t, base, sel, image.Pt(10, 165), out, image.Pt(10, 165)) {
		t.Fatal("unannotated bottom-left pixel changed")
	}

	changed := func(x0, y0, x1, y1 int) int {
		n := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				so := base.PixOffset(sel.Min.X+x, sel.Min.Y+y)
				do := out.PixOffset(x, y)
				if base.Pix[so] != out.Pix[do] || base.Pix[so+1] != out.Pix[do+1] || base.Pix[so+2] != out.Pix[do+2] {
					n++
				}
			}
		}
		return n
	}
	if n := changed(8, 8, 84, 54); n < 80 {
		t.Fatalf("rectangle left only %d changed pixels", n)
	}
	if n := changed(98, 8, 174, 54); n < 80 {
		t.Fatalf("ellipse left only %d changed pixels", n)
	}
	if n := changed(188, 12, 236, 64); n < 80 {
		t.Fatalf("arrow left only %d changed pixels", n)
	}
	if n := changed(8, 68, 82, 100); n < 80 {
		t.Fatalf("brush left only %d changed pixels", n)
	}
	if n := changed(120, 72, 182, 106); n < 80 {
		t.Fatalf("mosaic left only %d changed pixels", n)
	}
	if n := changed(18, 118, 140, 150); n < 80 {
		t.Fatalf("text left only %d changed pixels", n)
	}

	// Mosaic must produce crisp, constant-colour 14px cells. The cell covering
	// local (140..153, 84..97) is inside the stroke's radius.
	cellX, cellY := 140, 84
	want := out.RGBAAt(cellX, cellY)
	for y := cellY; y < cellY+14; y++ {
		for x := cellX; x < cellX+14; x++ {
			if got := out.RGBAAt(x, y); got != want {
				t.Fatalf("mosaic cell not flat at (%d,%d): got %v want %v", x, y, got, want)
			}
		}
	}
	// The source base image is a gradient pattern, so the same cell cannot be
	// flat in the original screenshot.
	if base.RGBAAt(sel.Min.X+cellX, sel.Min.Y+cellY) == base.RGBAAt(sel.Min.X+cellX+10, sel.Min.Y+cellY+10) {
		t.Fatal("test base image is unexpectedly flat; mosaic test is not meaningful")
	}

	// Text pixels are visibly red in the anchor region.
	red := 0
	for y := 120; y < 150; y++ {
		for x := 20; x < 120; x++ {
			c := out.RGBAAt(x, y)
			if c.R > 200 && c.G < 140 && c.B < 140 {
				red++
			}
		}
	}
	if red < 30 {
		t.Fatalf("expected red text pixels, found %d", red)
	}

	// Save/encode round-trip and verify the PNG keeps the exact dimensions.
	path := filepath.Join(t.TempDir(), "XChat截图_test.png")
	if err := saveShotPNG(path, out); err != nil {
		t.Fatalf("saveShotPNG: %v", err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		t.Fatalf("decode png config: %v", err)
	}
	if cfg.Width != 260 || cfg.Height != 180 {
		t.Fatalf("PNG dims = %dx%d", cfg.Width, cfg.Height)
	}
}

func stdPixelsEqual(t *testing.T, base *image.RGBA, sel image.Rectangle, local image.Point, out *image.RGBA, outPt image.Point) bool {
	t.Helper()
	a := base.RGBAAt(sel.Min.X+local.X, sel.Min.Y+local.Y)
	b := out.RGBAAt(outPt.X, outPt.Y)
	return a == b
}

func TestShotUTF16MultiTermination(t *testing.T) {
	u := shotUTF16Multi("PNG 图片 (*.png)", "*.png", "所有文件 (*.*)", "*.*")
	if len(u) < 8 {
		t.Fatalf("unexpected filter len %d", len(u))
	}
	if u[0] != 'P' || u[len(u)-1] != 0 || u[len(u)-2] != 0 {
		t.Fatalf("filter is not double-NUL terminated: %v", u)
	}
}

func TestShotImagePreviewsAndFallbacks(t *testing.T) {
	dir := t.TempDir()
	src := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y * 2), B: 180, A: 255})
		}
	}
	paths := map[string]string{}
	for _, ext := range []string{".png", ".jpg", ".gif", ".bmp"} {
		p := filepath.Join(dir, "shot"+ext)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		switch ext {
		case ".png":
			err = png.Encode(f, src)
		case ".jpg":
			err = jpeg.Encode(f, src, &jpeg.Options{Quality: 85})
		case ".gif":
			err = gif.Encode(f, src, nil)
		case ".bmp":
			err = bmp.Encode(f, src)
		}
		if err != nil {
			t.Fatalf("encode %s: %v", ext, err)
		}
		_ = f.Close()
		paths[ext] = p
	}

	a := &App{shotThumbs: newShotThumbCache()}
	for _, ext := range []string{".png", ".jpg", ".gif", ".bmp"} {
		m := &model.ChatMessage{
			Kind: model.KindFile, Direction: model.DirectionOut,
			File: &model.FileInfo{Name: "shot" + ext, Status: model.FileDone, SourcePath: paths[ext]},
		}
		prev := a.shotImagePreviewFor(m, 320)
		if prev == nil {
			t.Fatalf("%s preview missing", ext)
		}
		if prev.imgW <= 0 || prev.imgH <= 0 || prev.imgW > 304 || prev.imgH > shotPreviewMaxH {
			t.Fatalf("%s preview dims out of bounds: %dx%d", ext, prev.imgW, prev.imgH)
		}
		if prev.cardW < 180 || prev.cardW > 320 || prev.cardH != shotPreviewPad+prev.imgH+shotPreviewFooter {
			t.Fatalf("%s card geometry: %dx%d", ext, prev.cardW, prev.cardH)
		}
		// The 200x100 source at max width 304 stays 1:1 (no upscaling).
		if ext != ".jpg" && (prev.imgW != 200 || prev.imgH != 100) {
			t.Fatalf("%s expected 200x100 preview, got %dx%d", ext, prev.imgW, prev.imgH)
		}
		fill := color.NRGBA{R: 30, G: 30, B: 30, A: 255}
		border := color.NRGBA{R: 60, G: 60, B: 60, A: 255}
		tile := prev.entry.tile(200, 100, 8, fill, border)
		if tile == nil || len(tile.bgra) != 200*100*4 {
			t.Fatalf("%s thumbnail tile not rendered", ext)
		}
		// Rounded corners are pre-blended onto the card fill.
		if tile.bgra[0] != fill.B || tile.bgra[1] != fill.G || tile.bgra[2] != fill.R {
			t.Fatalf("%s tile corner was not pre-blended onto card fill: %v", ext, tile.bgra[:4])
		}
	}

	// Receiver uses SavedPath; outgoing path must not be consulted there.
	in := &model.ChatMessage{
		Kind: model.KindFile, Direction: model.DirectionIn,
		File: &model.FileInfo{Name: "saved.png", Status: model.FileDone, SavedPath: paths[".png"], SourcePath: paths[".jpg"]},
	}
	if prev := a.shotImagePreviewFor(in, 320); prev == nil || prev.entry.path != paths[".png"] {
		t.Fatalf("incoming preview did not use SavedPath: %+v", prev)
	}

	// Waiting/failed/missing/non-image must all fall back to the plain card.
	for name, m := range map[string]*model.ChatMessage{
		"waiting":   {Kind: model.KindFile, Direction: model.DirectionIn, File: &model.FileInfo{Status: model.FileWaiting, SavedPath: paths[".png"]}},
		"failed":    {Kind: model.KindFile, Direction: model.DirectionIn, File: &model.FileInfo{Status: model.FileFailed, SavedPath: paths[".png"]}},
		"missing":   {Kind: model.KindFile, Direction: model.DirectionIn, File: &model.FileInfo{Status: model.FileDone, SavedPath: filepath.Join(dir, "nope.png")}},
		"nonimage":  {Kind: model.KindFile, Direction: model.DirectionIn, File: &model.FileInfo{Status: model.FileDone, SavedPath: paths[".png"] + ".txt"}},
		"nilfile":   {Kind: model.KindFile, Direction: model.DirectionIn},
		"nilmsg":    nil,
		"text-kind": {Kind: model.KindText, Text: "hi", File: &model.FileInfo{Status: model.FileDone, SavedPath: paths[".png"]}},
	} {
		if prev := a.shotImagePreviewFor(m, 320); prev != nil {
			t.Fatalf("%s should fall back to plain card, got %+v", name, prev)
		}
	}

	// A file that claims .png but contains garbage is rejected, not painted
	// as a broken thumbnail.
	bad := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(bad, []byte("not a png"), 0o644); err != nil {
		t.Fatal(err)
	}
	badMsg := &model.ChatMessage{
		Kind: model.KindFile, Direction: model.DirectionIn,
		File: &model.FileInfo{Name: "bad.png", Status: model.FileDone, SavedPath: bad},
	}
	if prev := a.shotImagePreviewFor(badMsg, 320); prev != nil {
		t.Fatal("corrupt image should fall back to plain file card")
	}
}
