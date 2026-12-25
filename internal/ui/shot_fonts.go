package ui

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Screenshot text uses the real Microsoft YaHei collection shipped with
// Windows, rasterised through x/image's pure-Go OpenType/font stack. That keeps
// Chinese input crisp without CGO, GDI+ or a bundled multi-megabyte font: the
// app still builds as one small static exe. Bold comes from msyhbd.ttc.
type shotFaceKey struct {
	bold bool
	px   int
}

type shotFontStore struct {
	regular *sfnt.Font
	bold    *sfnt.Font
	faces   map[shotFaceKey]font.Face
	loaded  bool
	err     error
}

var (
	shotFontsMu    sync.Mutex
	shotFontsStore shotFontStore
)

func shotOpenFontFile(paths ...string) *sfnt.Font {
	for _, path := range paths {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			continue
		}
		if coll, err := sfnt.ParseCollection(data); err == nil && coll.NumFonts() > 0 {
			if f, err := coll.Font(0); err == nil && f != nil {
				return f
			}
		}
		if f, err := sfnt.Parse(data); err == nil && f != nil {
			return f
		}
	}
	return nil
}

func shotWindowsFontsDir() string {
	if windir := os.Getenv("WINDIR"); windir != "" {
		return filepath.Join(windir, "Fonts")
	}
	return `C:\Windows\Fonts`
}

func shotLoadFontsLocked() {
	if shotFontsStore.loaded {
		return
	}
	shotFontsStore.loaded = true
	dir := shotWindowsFontsDir()
	// Prefer Microsoft YaHei UI, then DengXian / SimHei, with the Go fonts as
	// a last-resort fallback (Latin only, but the overlay never crashes).
	shotFontsStore.regular = shotOpenFontFile(
		filepath.Join(dir, "msyh.ttc"),
		filepath.Join(dir, "Deng.ttf"),
		filepath.Join(dir, "simhei.ttf"),
	)
	shotFontsStore.bold = shotOpenFontFile(
		filepath.Join(dir, "msyhbd.ttc"),
		filepath.Join(dir, "Dengb.ttf"),
		filepath.Join(dir, "msyh.ttc"),
		filepath.Join(dir, "simhei.ttf"),
	)
	if shotFontsStore.regular == nil {
		if f, err := opentype.Parse(goregular.TTF); err == nil {
			shotFontsStore.regular = f
		} else {
			shotFontsStore.err = err
		}
	}
	if shotFontsStore.bold == nil {
		if f, err := opentype.Parse(gobold.TTF); err == nil {
			shotFontsStore.bold = f
		} else if shotFontsStore.regular != nil {
			shotFontsStore.bold = shotFontsStore.regular
		} else {
			shotFontsStore.err = err
		}
	}
	shotFontsStore.faces = make(map[shotFaceKey]font.Face)
}

// shotFace returns a cached face. Sizes are pixel em sizes at 72 DPI so a
// 20-pixel setting is 20 screenshot pixels, matching GDI's negative-height
// convention used for the native text-edit child.
func shotFace(bold bool, px int) font.Face {
	if px < 6 {
		px = 6
	}
	shotFontsMu.Lock()
	defer shotFontsMu.Unlock()
	shotLoadFontsLocked()
	key := shotFaceKey{bold: bold, px: px}
	if f := shotFontsStore.faces[key]; f != nil {
		return f
	}
	src := shotFontsStore.regular
	if bold && shotFontsStore.bold != nil {
		src = shotFontsStore.bold
	}
	if src == nil {
		return nil
	}
	face, err := opentype.NewFace(src, &opentype.FaceOptions{
		Size:    float64(px),
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil
	}
	shotFontsStore.faces[key] = face
	return face
}

func shotFaceMetrics(face font.Face) (ascent, descent, height int) {
	if face == nil {
		return 0, 0, 0
	}
	m := face.Metrics()
	a := m.Ascent.Ceil()
	d := m.Descent.Ceil()
	h := m.Height.Ceil()
	if h < a+d {
		h = a + d
	}
	return a, d, h
}

func shotTextWidth(text string, bold bool, px int) int {
	face := shotFace(bold, px)
	if face == nil || text == "" {
		return 0
	}
	return font.MeasureString(face, text).Ceil()
}

func shotTextHeight(bold bool, px int) int {
	a, d, _ := shotFaceMetrics(shotFace(bold, px))
	if a+d <= 0 {
		return px + 4
	}
	return a + d
}

func shotDrawTextBaseline(dst *image.RGBA, text string, bold bool, px int, col color.NRGBA, x, baseline int) {
	if dst == nil || text == "" {
		return
	}
	face := shotFace(bold, px)
	if face == nil {
		return
	}
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, baseline),
	}
	d.DrawString(text)
}

// shotDrawTextTop draws text with its layout box top at y and returns the
// advance width. This top-left anchor is what the text tool click point maps
// to, both in the live edit and in the final exported annotation.
func shotDrawTextTop(dst *image.RGBA, text string, bold bool, px int, col color.NRGBA, x, y int) int {
	face := shotFace(bold, px)
	if face == nil || text == "" {
		return 0
	}
	asc, _, _ := shotFaceMetrics(face)
	shotDrawTextBaseline(dst, text, bold, px, col, x, y+asc)
	return shotTextWidth(text, bold, px)
}

// shotDrawTextInRect draws a single line, vertically centred in r.
// align: -1 = left, 0 = centre, 1 = right.
func shotDrawTextInRect(dst *image.RGBA, text string, bold bool, px int, col color.NRGBA, r image.Rectangle, align int) {
	if dst == nil || text == "" || r.Dx() <= 0 || r.Dy() <= 0 {
		return
	}
	face := shotFace(bold, px)
	if face == nil {
		return
	}
	asc, desc, _ := shotFaceMetrics(face)
	w := font.MeasureString(face, text).Ceil()
	x := r.Min.X
	switch align {
	case 0:
		x = r.Min.X + (r.Dx()-w)/2
	case 1:
		x = r.Max.X - w
	}
	baseline := r.Min.Y + (r.Dy()-(asc+desc))/2 + asc
	shotDrawTextBaseline(dst, text, bold, px, col, x, baseline)
}
