package ui

import (
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/fogleman/gg"
	"github.com/lxn/walk"
	"github.com/lxn/win"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"

	"qingchat/internal/model"
)

// Inline image previews for finished image file messages. This is a pure
// presentation enhancement: transfer, status, click/retry and file persistence
// remain exactly the existing KindFile flow. Only a completed image whose
// actual file exists and decodes is previewed; every other state falls back to
// the original file card.

const (
	shotPreviewMaxH   = 220 // logical px
	shotPreviewPad    = 8
	shotPreviewFooter = 10 + 20 + 2 + 18 + 5 + 20 + 10
	shotPreviewRadius = 8
)

type shotThumbCache struct {
	mu      sync.Mutex
	entries map[string]*shotThumbEntry
	order   []string
}

type shotThumbEntry struct {
	path        string
	modUnixNano int64
	size        int64
	width       int
	height      int
	img         image.Image
	failed      bool
	tiles       map[shotThumbTileKey]*shotThumbTile
}

type shotThumbPreview struct {
	entry        *shotThumbEntry
	cardW, cardH int
	imgW, imgH   int
}

type shotThumbTileKey struct {
	w, h, radius int
	fill, border uint32
}

type shotThumbTile struct {
	w, h int
	bgra []byte
}

func newShotThumbCache() *shotThumbCache {
	return &shotThumbCache{entries: make(map[string]*shotThumbEntry)}
}

func (c *shotThumbCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = make(map[string]*shotThumbEntry)
	c.order = nil
	c.mu.Unlock()
}

func shotIsImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".bmp", ".gif":
		return true
	}
	return false
}

func shotImagePathForMessage(m *model.ChatMessage) string {
	if m == nil || m.Kind != model.KindFile || m.File == nil {
		return ""
	}
	if m.File.Status != model.FileDone {
		return ""
	}
	path := m.File.SourcePath
	if m.Direction == model.DirectionIn {
		path = m.File.SavedPath
	}
	if path == "" || !shotIsImagePath(path) {
		return ""
	}
	return path
}

func (c *shotThumbCache) load(path string) *shotThumbEntry {
	if c == nil || path == "" {
		return nil
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > 96<<20 {
		return nil
	}
	key := path
	mod := st.ModTime().UnixNano()
	size := st.Size()
	c.mu.Lock()
	if e := c.entries[key]; e != nil && e.modUnixNano == mod && e.size == size {
		c.mu.Unlock()
		if e.failed {
			return nil
		}
		return e
	}
	c.mu.Unlock()

	e := &shotThumbEntry{path: path, modUnixNano: mod, size: size, tiles: make(map[shotThumbTileKey]*shotThumbTile)}
	f, err := os.Open(path)
	if err != nil {
		e.failed = true
	} else {
		cfg, _, cfgErr := image.DecodeConfig(f)
		var img image.Image
		var decErr error
		if cfgErr != nil {
			decErr = cfgErr
		} else if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 80_000_000 {
			decErr = io.ErrUnexpectedEOF
		} else if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
			decErr = seekErr
		} else {
			img, _, decErr = image.Decode(f)
		}
		_ = f.Close()
		if decErr != nil || img == nil {
			e.failed = true
		} else {
			b := img.Bounds()
			e.img = img
			e.width, e.height = b.Dx(), b.Dy()
			if e.width <= 0 || e.height <= 0 {
				e.failed = true
				e.img = nil
			}
		}
	}

	c.mu.Lock()
	c.entries[key] = e
	c.order = append(c.order, key)
	for len(c.order) > 48 {
		old := c.order[0]
		c.order = c.order[1:]
		if old != key {
			delete(c.entries, old)
		}
	}
	c.mu.Unlock()
	if e.failed {
		return nil
	}
	return e
}

// shotImagePreviewFor computes the card geometry for a completed image message
// at a given available card width. It returns nil for non-images, unfinished
// or failed transfers, missing files and undecodable images, which makes the
// caller fall back to the untouched file card.
func (a *App) shotImagePreviewFor(m *model.ChatMessage, maxCardW int) *shotThumbPreview {
	path := shotImagePathForMessage(m)
	if path == "" || a == nil || a.shotThumbs == nil {
		return nil
	}
	e := a.shotThumbs.load(path)
	if e == nil || e.width <= 0 || e.height <= 0 {
		return nil
	}
	if maxCardW < 180 {
		maxCardW = 180
	}
	if maxCardW > 320 {
		maxCardW = 320
	}
	maxW := maxCardW - 2*shotPreviewPad
	if maxW < 100 {
		maxW = 100
	}
	maxH := shotPreviewMaxH
	scale := float64(maxW) / float64(e.width)
	if s2 := float64(maxH) / float64(e.height); s2 < scale {
		scale = s2
	}
	if scale > 1 {
		scale = 1
	}
	if scale <= 0 {
		return nil
	}
	imgW := shotRound(float64(e.width) * scale)
	imgH := shotRound(float64(e.height) * scale)
	if imgW < 1 {
		imgW = 1
	}
	if imgH < 1 {
		imgH = 1
	}
	if imgW > maxW {
		imgW = maxW
	}
	if imgH > maxH {
		imgH = maxH
	}
	cardW := imgW + 2*shotPreviewPad
	if cardW < 180 {
		cardW = 180
	}
	if cardW > maxCardW {
		cardW = maxCardW
	}
	cardH := shotPreviewPad + imgH + shotPreviewFooter
	return &shotThumbPreview{entry: e, cardW: cardW, cardH: cardH, imgW: imgW, imgH: imgH}
}

func shotColorKey(c color.NRGBA) uint32 {
	return uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | uint32(c.A)
}

// tile rasterises the preview at exactly the physical pixel size used by the
// current DPI, with rounded corners pre-composited onto the card fill so it can
// be blitted by plain 32bpp StretchDIBits without any alpha surprises.
func (e *shotThumbEntry) tile(wPx, hPx, radius int, fill, border color.NRGBA) *shotThumbTile {
	if e == nil || e.img == nil || wPx <= 0 || hPx <= 0 {
		return nil
	}
	key := shotThumbTileKey{w: wPx, h: hPx, radius: radius, fill: shotColorKey(fill), border: shotColorKey(border)}
	if t := e.tiles[key]; t != nil {
		return t
	}
	scaled := image.NewRGBA(image.Rect(0, 0, wPx, hPx))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), e.img, e.img.Bounds(), draw.Over, nil)

	tile := image.NewRGBA(image.Rect(0, 0, wPx, hPx))
	draw.Draw(tile, tile.Bounds(), image.NewUniform(fill), image.Point{}, draw.Src)
	dc := gg.NewContextForRGBA(tile)
	dc.Push()
	dc.DrawRoundedRectangle(0, 0, float64(wPx), float64(hPx), float64(radius))
	dc.Clip()
	dc.DrawImage(scaled, 0, 0)
	dc.Pop()
	if border.A > 0 {
		dc.ClearPath()
		dc.SetColor(border)
		dc.SetLineWidth(1.2)
		dc.DrawRoundedRectangle(0.6, 0.6, float64(wPx)-1.2, float64(hPx)-1.2, float64(radius))
		dc.Stroke()
	}
	t := &shotThumbTile{w: wPx, h: hPx, bgra: make([]byte, wPx*hPx*4)}
	for i := 0; i+3 < len(t.bgra); i += 4 {
		t.bgra[i+0] = tile.Pix[i+2]
		t.bgra[i+1] = tile.Pix[i+1]
		t.bgra[i+2] = tile.Pix[i+0]
		t.bgra[i+3] = 0xFF
	}
	if e.tiles == nil {
		e.tiles = make(map[shotThumbTileKey]*shotThumbTile)
	}
	e.tiles[key] = t
	return t
}

// shotBlitBGRA blits a top-down 32bpp DIB straight to a walk paint HDC. Used
// only for the pre-rendered inline image tile.
func shotBlitBGRA(hdc win.HDC, bits []byte, x, y, w, h int) bool {
	if hdc == 0 || len(bits) < w*h*4 || w <= 0 || h <= 0 {
		return false
	}
	var bi win.BITMAPINFO
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	bi.BmiHeader.BiSizeImage = uint32(len(bits))
	ret, _, _ := procStretchDIBits.Call(
		uintptr(hdc),
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, uintptr(w), uintptr(h),
		uintptr(unsafe.Pointer(&bits[0])),
		uintptr(unsafe.Pointer(&bi)),
		uintptr(win.DIB_RGB_COLORS),
		uintptr(win.SRCCOPY),
	)
	return int32(ret) > 0
}

func shotDPIPx(logical int, dpi int) int {
	if dpi <= 0 {
		dpi = 96
	}
	return shotRound(float64(logical) * float64(dpi) / 96.0)
}

// paintShotImageTile paints the inline preview inside an already-painted card.
// card is the card rectangle in logical coordinates with scroll offset already
// applied. It returns false if drawing was not possible (caller may leave the
// card background; geometry already matches the layout).
func (a *App) paintShotImageTile(canvas *walk.Canvas, prev *shotThumbPreview, card walk.Rectangle, fill, border walk.Color, dpi int) bool {
	if prev == nil || prev.entry == nil || canvas == nil {
		return false
	}
	if dpi <= 0 {
		dpi = 96
	}
	imgX := card.X + (card.Width-prev.imgW)/2
	imgY := card.Y + shotPreviewPad
	x := shotDPIPx(imgX, dpi)
	y := shotDPIPx(imgY, dpi)
	w := shotDPIPx(prev.imgW, dpi)
	h := shotDPIPx(prev.imgH, dpi)
	radius := shotDPIPx(shotPreviewRadius, dpi)
	fillC := shotFromWalk(fill, 0xFF)
	borderC := shotFromWalk(border, 0xFF)
	t := prev.entry.tile(w, h, radius, fillC, borderC)
	if t == nil {
		return false
	}
	return shotBlitBGRA(canvas.HDC(), t.bgra, x, y, w, h)
}
