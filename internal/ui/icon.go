package ui

import (
	"bytes"
	_ "embed"
	"image"
	_ "image/png"
)

// appIconPNG is the same 256px master artwork that tools/gen_icon.py writes to
// assets/app.png. Embedding it keeps the title-bar icon, tray icon and the
// executable resource identical, with proper anti-aliased CJK typography that
// pure GDI sampling at runtime cannot match.
//
//go:embed appicon.png
var appIconPNG []byte

// makeAppImage returns the XChat brand icon for the window and tray.
func makeAppImage(size int) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(appIconPNG))
	if err != nil {
		return nil, err
	}
	return img, nil
}
