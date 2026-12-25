package feiq

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
)

// FeiQ's private "LZW!" image container (SENDIMAGE code=1).
//
// Layout, reverse-engineered from real FeiQ 3.0.0.x captures and verified by
// the embedded CRC-32 of all samples:
//
//	offset 0   "LZW!"        magic
//	offset 4   uint32 LE     rawSize: uncompressed DIB size
//	                         (40-byte BITMAPINFOHEADER + pixel data)
//	offset 8   uint32 LE     CRC-32 (IEEE) of the uncompressed DIB
//	offset 12  bitstream     LZW codes, 9..12 bits wide
//
// The bitstream differs from textbook LZW in three details:
//   - codes are written MSB-first across bytes, but each code's bits are
//     assembled least-significant-bit first (the first bit of a code in the
//     stream is bit 0 of its value);
//   - the code width grows early: 9→10 at 511, 10→11 at 1023, 11→12 at 2047
//     (counted in the decoder's next-free-code counter);
//   - there are no reserved CLEAR/END codes. Literals are 0..255 and the first
//     dictionary entry is 256. Once the 4096-entry table is full it becomes a
//     ring: new entries overwrite slots 256..4095 cyclically while every slot
//     stays addressable, and the classic KwKwK case compares the code against
//     the current write slot.
const (
	lzwMagic          = "LZW!"
	lzwHeaderSize     = 12
	lzwMaxRawBytes    = 64 << 20
	lzwMaxDimension   = 20000
	lzwDictSize       = 4096
	lzwFirstFreeCode  = 256
	lzwMaxCodeWidth   = 12
)

var errBadLZWImage = errors.New("invalid FeiQ LZW image")

// decodeLZWContainer expands a raw "LZW!" container into its original DIB
// bytes and verifies the embedded CRC-32.
func decodeLZWContainer(data []byte) ([]byte, error) {
	if len(data) < lzwHeaderSize || string(data[:4]) != lzwMagic {
		return nil, errBadLZWImage
	}
	rawSize := int(binary.LittleEndian.Uint32(data[4:8]))
	if rawSize < 40 || rawSize > lzwMaxRawBytes {
		return nil, fmt.Errorf("%w: raw size %d", errBadLZWImage, rawSize)
	}
	wantCRC := binary.LittleEndian.Uint32(data[8:12])
	stream := data[lzwHeaderSize:]

	bitPos := 0
	readCode := func(width int) (int, bool) {
		if bitPos+width > len(stream)*8 {
			return 0, false
		}
		v := 0
		for i := 0; i < width; i++ {
			idx := bitPos + i
			bit := int((stream[idx/8] >> uint(7-idx%8)) & 1)
			v |= bit << uint(i)
		}
		bitPos += width
		return v, true
	}

	width := 9
	next := lzwFirstFreeCode
	writeSlot := lzwFirstFreeCode
	full := false
	dict := make([][]byte, lzwDictSize)
	for i := 0; i < 256; i++ {
		dict[i] = []byte{byte(i)}
	}
	out := make([]byte, 0, rawSize)
	var prev []byte
	hasPrev := false
	for len(out) < rawSize {
		code, ok := readCode(width)
		if !ok {
			return nil, fmt.Errorf("%w: truncated stream", errBadLZWImage)
		}
		var cur []byte
		switch {
		case full && code == writeSlot && hasPrev:
			cur = append(append([]byte(nil), prev...), prev[0])
		case full && code < lzwDictSize && dict[code] != nil:
			cur = dict[code]
		case !full && code < next && dict[code] != nil:
			cur = dict[code]
		case !full && code == next && hasPrev:
			cur = append(append([]byte(nil), prev...), prev[0])
		default:
			return nil, fmt.Errorf("%w: bad code %d at %d/%d", errBadLZWImage, code, len(out), rawSize)
		}
		out = append(out, cur...)
		if hasPrev {
			dict[writeSlot] = append(append([]byte(nil), prev...), cur[0])
			writeSlot++
			if !full {
				next++
				if width < lzwMaxCodeWidth && next == (1<<uint(width))-1 {
					width++
				}
			}
			if writeSlot >= lzwDictSize {
				writeSlot = lzwFirstFreeCode
				full = true
			}
		}
		prev = cur
		hasPrev = true
	}
	if len(out) != rawSize {
		return nil, fmt.Errorf("%w: decoded %d of %d bytes", errBadLZWImage, len(out), rawSize)
	}
	if crc32.ChecksumIEEE(out) != wantCRC {
		return nil, fmt.Errorf("%w: checksum mismatch", errBadLZWImage)
	}
	return out, nil
}

// dibToPNG converts the decoded Windows DIB (bottom-up or top-down, 8/24/32
// bits per pixel, BI_RGB) into PNG bytes for the inline preview and the
// default image viewer.
func dibToPNG(dib []byte) ([]byte, error) {
	if len(dib) < 40 {
		return nil, errors.New("short DIB header")
	}
	headerSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if headerSize < 40 || headerSize > len(dib) || headerSize > 4096 {
		return nil, fmt.Errorf("unsupported DIB header size %d", headerSize)
	}
	width := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	height := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	if width <= 0 || height == 0 || width > lzwMaxDimension || height > lzwMaxDimension || height < -lzwMaxDimension {
		return nil, fmt.Errorf("unsupported DIB size %dx%d", width, height)
	}
	if binary.LittleEndian.Uint16(dib[12:14]) != 1 {
		return nil, errors.New("unsupported DIB planes")
	}
	bpp := int(binary.LittleEndian.Uint16(dib[14:16]))
	if binary.LittleEndian.Uint32(dib[16:20]) != 0 {
		return nil, errors.New("compressed DIB not supported")
	}
	if bpp != 8 && bpp != 24 && bpp != 32 {
		return nil, fmt.Errorf("unsupported DIB bit depth %d", bpp)
	}
	pixelOffset := headerSize
	var palette []color.RGBA
	if bpp == 8 {
		used := int(binary.LittleEndian.Uint32(dib[32:36]))
		if used == 0 || used > 256 {
			used = 256
		}
		if pixelOffset+used*4 > len(dib) {
			return nil, errors.New("DIB palette out of range")
		}
		palette = make([]color.RGBA, used)
		for i := 0; i < used; i++ {
			p := dib[pixelOffset+i*4:]
			palette[i] = color.RGBA{R: p[2], G: p[1], B: p[0], A: 255}
		}
		pixelOffset += used * 4
	}
	topDown := height < 0
	rows := height
	if topDown {
		rows = -height
	}
	stride := ((bpp*width + 31) / 32) * 4
	if pixelOffset+stride*rows > len(dib) {
		return nil, errors.New("DIB pixel data out of range")
	}
	img := image.NewRGBA(image.Rect(0, 0, width, rows))
	for row := 0; row < rows; row++ {
		src := dib[pixelOffset+row*stride:]
		y := rows - 1 - row
		if topDown {
			y = row
		}
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < width; x++ {
			var r, g, b uint8
			switch bpp {
			case 24:
				b, g, r = src[x*3], src[x*3+1], src[x*3+2]
			case 32:
				b, g, r = src[x*4], src[x*4+1], src[x*4+2]
			case 8:
				idx := int(src[x])
				if idx < len(palette) {
					r, g, b = palette[idx].R, palette[idx].G, palette[idx].B
				}
			}
			dst[x*4] = r
			dst[x*4+1] = g
			dst[x*4+2] = b
			dst[x*4+3] = 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// lzwContainerToPNG decodes a FeiQ "LZW!" image container into PNG bytes.
func lzwContainerToPNG(data []byte) ([]byte, error) {
	dib, err := decodeLZWContainer(data)
	if err != nil {
		return nil, err
	}
	return dibToPNG(dib)
}
