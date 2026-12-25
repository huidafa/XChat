package ui

import (
	"testing"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// TestGDIPlusRoundedFillSmoothAndIntact verifies that GDI+ rounded fills keep
// the exact shape bounds (no stretched/missing bands) and produce smooth
// anti-aliased blend pixels along curved corners on a real device context.
func TestGDIPlusRoundedFillSmoothAndIntact(t *testing.T) {
	memDC := win.CreateCompatibleDC(0)
	if memDC == 0 {
		t.Fatal("CreateCompatibleDC failed")
	}
	defer win.DeleteDC(memDC)

	const size = 100
	bi := win.BITMAPINFO{}
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = size
	bi.BmiHeader.BiHeight = -size
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	bi.BmiHeader.BiSizeImage = size * size * 4
	var bits unsafe.Pointer
	hBmp := win.CreateDIBSection(memDC, &bi.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hBmp == 0 || bits == nil {
		t.Fatal("CreateDIBSection failed")
	}
	defer win.DeleteObject(win.HGDIOBJ(hBmp))
	old := win.SelectObject(memDC, win.HGDIOBJ(hBmp))
	defer win.SelectObject(memDC, old)

	pix := unsafe.Slice((*byte)(bits), size*size*4)
	for i := 0; i+3 < len(pix); i += 4 {
		pix[i+0], pix[i+1], pix[i+2], pix[i+3] = 30, 30, 30, 255 // background #1E1E1E
	}
	win.GdiFlush()

	s := beginGDIPlusHDC(memDC, 96)
	if s == nil {
		t.Fatal("beginGDIPlusHDC failed")
	}
	blue := walk.RGB(0, 122, 204)
	ok := s.withSolidBrush(blue, func(b uintptr) bool {
		return s.fillRoundRectPath(b, 20, 20, 60, 50, 12)
	})
	// Also draw an anti-aliased circle at (20, 75, 30, 30)? Keep rect area clean for checks.
	s.close()
	if !ok {
		t.Fatal("fillRoundRectPath returned false")
	}
	win.GdiFlush()

	pureBlue := 0
	blendEdge := 0
	for y := 20; y < 70; y++ {
		for x := 20; x < 80; x++ {
			o := (y*size + x) * 4
			b, g, r := int(pix[o+0]), int(pix[o+1]), int(pix[o+2])
			if r == 0 && g == 122 && b == 204 {
				pureBlue++
			} else if !(r == 30 && g == 30 && b == 30) {
				blendEdge++
			}
		}
	}
	// A 60x50 rect with r=12 corners has area ~2900 px; interior pure blue must be well over half.
	if pureBlue < 2000 {
		t.Fatalf("interior pure blue pixels = %d, want >= 2000 (shape geometry broken?)", pureBlue)
	}
	// Rows near top-middle and bottom-middle must both be solid blue (not separated bands).
	for _, yy := range []int{22, 45, 67} {
		o := (yy*size + 50) * 4
		if pix[o] != 204 || pix[o+1] != 122 {
			t.Fatalf("row y=%d center pixel is %v, expected solid blue across full rect height", yy, pix[o:o+4])
		}
	}
	if blendEdge < 25 {
		t.Fatalf("anti-aliased blend pixels = %d, want >= 25 (corners not anti-aliased?)", blendEdge)
	}
	// Outer corner (20,20) outside the 12px radius must remain pure background.
	c := (20*size + 20) * 4
	if pix[c] != 30 || pix[c+1] != 30 || pix[c+2] != 30 {
		t.Fatalf("outer corner not preserved: %v", pix[c:c+4])
	}
}
