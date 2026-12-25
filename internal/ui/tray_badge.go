package ui

import (
	"image"
	"image/color"
	"math"

	xdraw "golang.org/x/image/draw"
)

// tray_badge.go builds the WeChat-style unread marker for the notification
// area icon: the normal blue XChat mark with a red dot at its top-right. A red
// dot stays readable at the 16–24 px tray sizes where a numeral would not.
//
// The badge is rendered once at startup into a fixed walk.Icon and swapped in
// by App.setTrayUnread / App.toggleTrayBlink while unread messages blink the
// tray icon (WeChat-style); the base icon remains untouched for the window
// title bar and for the read state.

const (
	trayIconSize      = 64
	trayBadgeCenterX  = 46.0
	trayBadgeCenterY  = 18.0
	trayBadgeOuterR   = 20.0
	trayBadgeInnerR   = 15.5
	trayBadgeColorRed = 0xF5
	trayBadgeColorGrn = 0x4A
	trayBadgeColorBlu = 0x45
)

func makeTrayBadgeImage() (image.Image, error) {
	base, err := makeAppImage(256)
	if err != nil {
		return nil, err
	}
	dst := image.NewNRGBA(image.Rect(0, 0, trayIconSize, trayIconSize))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), base, base.Bounds(), xdraw.Over, nil)

	white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	red := color.NRGBA{R: trayBadgeColorRed, G: trayBadgeColorGrn, B: trayBadgeColorBlu, A: 0xFF}
	for y := 0; y < trayIconSize; y++ {
		for x := 0; x < trayIconSize; x++ {
			dx := float64(x) + 0.5 - trayBadgeCenterX
			dy := float64(y) + 0.5 - trayBadgeCenterY
			d := math.Hypot(dx, dy)
			// A narrow white ring keeps the marker separate from the blue icon
			// even on dark taskbars. Coverage falls off over one pixel so the
			// circle stays smooth at small sizes.
			if a := clamp01(trayBadgeOuterR + 0.8 - d); a > 0 {
				overNRGBA(dst, x, y, white, a)
			}
			if a := clamp01(trayBadgeInnerR + 0.8 - d); a > 0 {
				overNRGBA(dst, x, y, red, a)
			}
		}
	}
	return dst, nil
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// overNRGBA composites a straight-alpha source colour over one NRGBA pixel.
// It is intentionally tiny and self-contained so the badge icon has no GUI
// dependency and can be unit-tested without a desktop session.
func overNRGBA(dst *image.NRGBA, x, y int, src color.NRGBA, alpha float64) {
	if alpha <= 0 {
		return
	}
	old := dst.NRGBAAt(x, y)
	sa := (float64(src.A) / 255.0) * clamp01(alpha)
	oa := float64(old.A) / 255.0
	outA := sa + oa*(1-sa)
	if outA <= 0 {
		dst.SetNRGBA(x, y, color.NRGBA{})
		return
	}
	blend := func(s, o uint8) uint8 {
		v := (float64(s)*sa + float64(o)*oa*(1-sa)) / outA
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		return uint8(math.Round(v))
	}
	dst.SetNRGBA(x, y, color.NRGBA{
		R: blend(src.R, old.R),
		G: blend(src.G, old.G),
		B: blend(src.B, old.B),
		A: uint8(math.Round(outA * 255)),
	})
}
