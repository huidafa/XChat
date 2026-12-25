package ui

import (
	"image"
	"image/color"
	"testing"
	"unsafe"

	"github.com/lxn/win"
)

// TestShotPresenterPresentsViaDIBBitBlt verifies the new Windows 10/Server
// compatible presentation path: BGRA -> DIB section memory DC -> BitBlt to the
// target DC. A DIB-section target lets us read the exact pixels back.
func TestShotPresenterPresentsViaDIBBitBlt(t *testing.T) {
	const w, h = 3, 2
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	want := []color.NRGBA{
		{R: 10, G: 20, B: 30, A: 255},
		{R: 40, G: 50, B: 60, A: 255},
		{R: 70, G: 80, B: 90, A: 255},
		{R: 100, G: 110, B: 120, A: 255},
		{R: 130, G: 140, B: 150, A: 255},
		{R: 160, G: 170, B: 180, A: 255},
	}
	for i, c := range want {
		// Deliberately pass alpha 0 in the source: presentation should still
		// produce a fully opaque window frame.
		img.SetRGBA(i%w, i/w, color.RGBA{R: c.R, G: c.G, B: c.B, A: 0})
	}

	p := newShotPresenter(w, h)
	defer p.close()
	if !p.present(0, img) {
		// present(0) must fail without touching GDI; then run the real check.
	} else {
		t.Fatal("present with nil HDC unexpectedly succeeded")
	}

	memDC := win.CreateCompatibleDC(0)
	if memDC == 0 {
		t.Fatal("CreateCompatibleDC failed")
	}
	defer win.DeleteDC(memDC)
	var bi win.BITMAPINFO
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = w
	bi.BmiHeader.BiHeight = -h
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	bi.BmiHeader.BiSizeImage = w * h * 4
	var bits unsafe.Pointer
	hBmp := win.CreateDIBSection(memDC, &bi.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hBmp == 0 || bits == nil {
		t.Fatal("CreateDIBSection failed")
	}
	defer win.DeleteObject(win.HGDIOBJ(hBmp))
	old := win.SelectObject(memDC, win.HGDIOBJ(hBmp))
	defer win.SelectObject(memDC, old)

	if !p.present(memDC, img) {
		t.Fatal("shotPresenter.present failed")
	}
	if p.method != "bitblt" {
		t.Fatalf("present method = %q, want bitblt", p.method)
	}
	got := unsafe.Slice((*byte)(bits), w*h*4)
	for i, c := range want {
		off := i * 4
		if got[off] != c.B || got[off+1] != c.G || got[off+2] != c.R || got[off+3] != 0xFF {
			t.Fatalf("pixel %d = BGRA(%d,%d,%d,%d), want BGRA(%d,%d,%d,255)",
				i, got[off], got[off+1], got[off+2], got[off+3], c.B, c.G, c.R)
		}
	}
}
