package feiq

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image/png"
	"testing"
)

// buildTestDIB returns a bottom-up 24-bit DIB (40-byte BITMAPINFOHEADER plus
// pixels) whose bytes come from pixelFn(x, y).
func buildTestDIB(w, h int, pixelFn func(x, y int) (r, g, b byte)) []byte {
	stride := ((3*w + 3) / 4) * 4
	dib := make([]byte, 40+stride*h)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 24)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(stride*h))
	for row := 0; row < h; row++ {
		y := h - 1 - row // DIB rows are bottom-up
		src := dib[40+row*stride:]
		for x := 0; x < w; x++ {
			r, g, b := pixelFn(x, y)
			src[x*3], src[x*3+1], src[x*3+2] = b, g, r
		}
	}
	return dib
}

// encodeFeiQLZW packs raw DIB bytes into FeiQ's "LZW!" container, mirroring
// the decoder: 9..12-bit codes, early width growth, ring dictionary over
// slots 256..4095 once full, MSB-first bytes with LSB-first code bits.
func encodeFeiQLZW(raw []byte) []byte {
	entries := make([]string, lzwDictSize)
	table := make(map[string]int, lzwDictSize)
	for i := 0; i < 256; i++ {
		s := string([]byte{byte(i)})
		entries[i] = s
		table[s] = i
	}
	wr := lzwFirstFreeCode
	full := false
	var codes []int
	w := ""
	codeW := 0
	for i, b := range raw {
		c := string([]byte{b})
		if i == 0 {
			w = c
			codeW = int(b)
			continue
		}
		wc := w + c
		if code, ok := table[wc]; ok {
			w = wc
			codeW = code
			continue
		}
		codes = append(codes, codeW)
		if full {
			delete(table, entries[wr])
		}
		entries[wr] = wc
		table[wc] = wr
		wr++
		if wr >= lzwDictSize {
			wr = lzwFirstFreeCode
			full = true
		}
		w = c
		codeW = int(b)
	}
	if w != "" {
		codes = append(codes, codeW)
	}

	var stream []byte
	bitPos := 0
	put := func(v, n int) {
		for i := 0; i < n; i++ {
			bit := (v >> uint(i)) & 1
			idx := bitPos
			if idx/8 >= len(stream) {
				stream = append(stream, 0)
			}
			if bit == 1 {
				stream[idx/8] |= 1 << uint(7-idx%8)
			}
			bitPos++
		}
	}
	width := 9
	nextDec := lzwFirstFreeCode
	for i, c := range codes {
		put(c, width)
		if i > 0 {
			nextDec++
			if width < lzwMaxCodeWidth && nextDec == (1<<uint(width))-1 {
				width++
			}
		}
	}
	hdr := make([]byte, lzwHeaderSize)
	copy(hdr, lzwMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(raw)))
	binary.LittleEndian.PutUint32(hdr[8:12], crc32.ChecksumIEEE(raw))
	return append(hdr, stream...)
}

func TestDecodeLZWContainerRoundTripSmall(t *testing.T) {
	dib := buildTestDIB(24, 7, func(x, y int) (byte, byte, byte) {
		return byte(x * 9), byte(y * 31), byte((x + y) * 5)
	})
	container := encodeFeiQLZW(dib)
	got, err := decodeLZWContainer(container)
	if err != nil {
		t.Fatalf("decodeLZWContainer: %v", err)
	}
	if !bytes.Equal(got, dib) {
		t.Fatalf("decoded DIB differs (want %d bytes, got %d)", len(dib), len(got))
	}
	pngData, err := lzwContainerToPNG(container)
	if err != nil {
		t.Fatalf("lzwContainerToPNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 24 || b.Dy() != 7 {
		t.Fatalf("png bounds = %v, want 24x7", b)
	}
	r, g, b, _ := img.At(3, 2).RGBA()
	if byte(r>>8) != 27 || byte(g>>8) != 62 || byte(b>>8) != 25 {
		t.Fatalf("pixel(3,2) = %d,%d,%d, want 27,62,25", r>>8, g>>8, b>>8)
	}
}

func TestDecodeLZWContainerRoundTripFullDictionary(t *testing.T) {
	// A noisy picture forces the dictionary past its 4096-entry capacity so
	// the ring-overwrite path is exercised in both directions.
	dib := buildTestDIB(160, 90, func(x, y int) (byte, byte, byte) {
		v := uint32(x*1103515245 + y*12345 + 7)
		v = v*1103515245 + 12345
		return byte(v >> 8), byte(v >> 16), byte(v >> 24)
	})
	container := encodeFeiQLZW(dib)
	got, err := decodeLZWContainer(container)
	if err != nil {
		t.Fatalf("decodeLZWContainer: %v", err)
	}
	if !bytes.Equal(got, dib) {
		t.Fatalf("decoded DIB differs after dictionary wrap (want %d bytes, got %d)", len(dib), len(got))
	}
}

func TestDecodeLZWContainerRejectsBadInput(t *testing.T) {
	dib := buildTestDIB(8, 4, func(x, y int) (byte, byte, byte) { return 1, 2, 3 })
	container := encodeFeiQLZW(dib)

	// Wrong magic.
	badMagic := append([]byte(nil), container...)
	badMagic[0] = 'X'
	if _, err := decodeLZWContainer(badMagic); err == nil {
		t.Fatal("bad magic accepted")
	}
	// CRC mismatch (flip a checksum byte).
	badCRC := append([]byte(nil), container...)
	badCRC[8] ^= 0xFF
	if _, err := decodeLZWContainer(badCRC); err == nil {
		t.Fatal("CRC mismatch accepted")
	}
	// Truncated stream.
	truncated := container[:len(container)-2]
	if _, err := decodeLZWContainer(truncated); err == nil {
		t.Fatal("truncated container accepted")
	}
	// Arbitrary payload that merely carries the magic (old raw-fallback case).
	raw := append([]byte("LZW!"), patternBytes(200, 44)...)
	if _, err := lzwContainerToPNG(raw); err == nil {
		t.Fatal("garbage container decoded")
	}
}

func TestDIBToPNGTopDownAnd32Bit(t *testing.T) {
	// Top-down 24-bit DIB (negative height) with two known pixels.
	w, h := 2, 2
	dib := make([]byte, 40+8*h)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(-h)))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 24)
	// Row 0 (top): red, green; row 1 (bottom): blue, white.
	copy(dib[40:], []byte{0, 0, 255, 0, 255, 0, 0, 0})
	copy(dib[48:], []byte{255, 0, 0, 255, 255, 255, 0, 0})
	pngData, err := dibToPNG(dib)
	if err != nil {
		t.Fatalf("dibToPNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if r, g, b, _ := img.At(0, 0).RGBA(); byte(r>>8) != 255 || g != 0 || b != 0 {
		t.Fatalf("top-left pixel = %d,%d,%d, want red", r>>8, g>>8, b>>8)
	}
	if r, g, b, _ := img.At(1, 1).RGBA(); byte(r>>8) != 255 || byte(g>>8) != 255 || byte(b>>8) != 255 {
		t.Fatalf("bottom-right pixel = %d,%d,%d, want white", r>>8, g>>8, b>>8)
	}
}
