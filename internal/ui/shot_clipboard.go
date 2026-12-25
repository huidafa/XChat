package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"strings"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var (
	procRegisterClipboardFormatW = windows.NewLazySystemDLL("user32.dll").NewProc("RegisterClipboardFormatW")
	procGlobalSize               = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalSize")
	shotPNGClipboardFormat       uint32
)

func shotRegisterPNGFormat() uint32 {
	if shotPNGClipboardFormat != 0 {
		return shotPNGClipboardFormat
	}
	name, _ := windows.UTF16PtrFromString("PNG")
	r, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name)))
	shotPNGClipboardFormat = uint32(r)
	return shotPNGClipboardFormat
}

// shotBuildDIB builds a bottom-up 24bpp CF_DIB payload. 24bpp BI_RGB is the
// most universally supported bitmap clipboard format (Paint, Word, browsers,
// Office, image editors), while the accompanying "PNG" clipboard format gives
// modern apps lossless alpha-aware access.
func shotBuildDIB(img *image.RGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	stride := ((w*24 + 31) / 32) * 4
	out := make([]byte, 40+stride*h)
	binary.LittleEndian.PutUint32(out[0:], 40)
	binary.LittleEndian.PutUint32(out[4:], uint32(int32(w)))
	binary.LittleEndian.PutUint32(out[8:], uint32(int32(h))) // positive = bottom-up
	binary.LittleEndian.PutUint16(out[12:], 1)
	binary.LittleEndian.PutUint16(out[14:], 24)
	binary.LittleEndian.PutUint32(out[16:], 0) // BI_RGB
	binary.LittleEndian.PutUint32(out[20:], uint32(stride*h))
	binary.LittleEndian.PutUint32(out[24:], 3780)
	binary.LittleEndian.PutUint32(out[28:], 3780)
	for y := 0; y < h; y++ {
		srcOff := img.PixOffset(0, h-1-y)
		dstOff := 40 + y*stride
		for x := 0; x < w; x++ {
			src := srcOff + x*4
			dst := dstOff + x*3
			out[dst+0] = img.Pix[src+2]
			out[dst+1] = img.Pix[src+1]
			out[dst+2] = img.Pix[src+0]
		}
	}
	return out
}

func shotGlobalFromBytes(data []byte) (win.HGLOBAL, error) {
	if len(data) == 0 {
		return 0, errors.New("empty clipboard payload")
	}
	h := win.GlobalAlloc(win.GMEM_MOVEABLE, uintptr(len(data)))
	if h == 0 {
		return 0, errors.New("GlobalAlloc failed")
	}
	p := win.GlobalLock(h)
	if p == nil {
		win.GlobalFree(h)
		return 0, errors.New("GlobalLock failed")
	}
	copy(unsafe.Slice((*byte)(p), len(data)), data)
	win.GlobalUnlock(h)
	return h, nil
}

func shotOpenClipboard(owner win.HWND) bool {
	for i := 0; i < 14; i++ {
		if win.OpenClipboard(owner) {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

// clipboardWriteImage puts both CF_DIB and a registered PNG clipboard format
// on the clipboard. The system takes ownership of the global memory handles;
// on failure the caller's image is untouched and the overlay stays open.
func clipboardWriteImage(img *image.RGBA, owner win.HWND) error {
	if img == nil || img.Rect.Empty() {
		return errors.New("empty image")
	}
	dib := shotBuildDIB(img)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return err
	}
	pngData := pngBuf.Bytes()
	dibHandle, err := shotGlobalFromBytes(dib)
	if err != nil {
		return err
	}
	pngHandle, err := shotGlobalFromBytes(pngData)
	if err != nil {
		win.GlobalFree(dibHandle)
		return err
	}
	if !shotOpenClipboard(owner) {
		win.GlobalFree(dibHandle)
		win.GlobalFree(pngHandle)
		return errors.New("OpenClipboard failed")
	}
	opened := true
	defer func() {
		if opened {
			win.CloseClipboard()
		}
	}()
	if !win.EmptyClipboard() {
		win.GlobalFree(dibHandle)
		win.GlobalFree(pngHandle)
		return errors.New("EmptyClipboard failed")
	}
	gotDIB := false
	if win.SetClipboardData(win.CF_DIB, win.HANDLE(dibHandle)) != 0 {
		gotDIB = true
	}
	pngFmt := shotRegisterPNGFormat()
	gotPNG := false
	if pngFmt != 0 && win.SetClipboardData(pngFmt, win.HANDLE(pngHandle)) != 0 {
		gotPNG = true
	}
	if !gotDIB {
		win.GlobalFree(dibHandle)
	}
	if !gotPNG {
		win.GlobalFree(pngHandle)
	}
	if !gotDIB && !gotPNG {
		return errors.New("SetClipboardData failed")
	}
	return nil
}

func shotReadClipboardBytes(format uint32) ([]byte, error) {
	if format == 0 {
		return nil, errors.New("no format")
	}
	if !shotOpenClipboard(0) {
		return nil, errors.New("OpenClipboard failed")
	}
	defer win.CloseClipboard()
	h := win.GetClipboardData(format)
	if h == 0 {
		return nil, errors.New("clipboard format missing")
	}
	p := win.GlobalLock(win.HGLOBAL(h))
	if p == nil {
		return nil, errors.New("GlobalLock failed")
	}
	defer win.GlobalUnlock(win.HGLOBAL(h))
	size := 0
	if r, _, _ := procGlobalSize.Call(uintptr(h)); r > 0 && r < 128*1024*1024 {
		size = int(r)
	}
	if size <= 0 {
		return nil, errors.New("empty clipboard memory")
	}
	data := make([]byte, size)
	copy(data, unsafe.Slice((*byte)(p), size))
	return data, nil
}

// shotClipboardReport is a developer-only readback check used by automation:
// it proves that both formats are really on the Windows clipboard after the
// overlay closes, and reports the PNG dimensions/hash.
func shotClipboardReport() string {
	cfDIB := win.IsClipboardFormatAvailable(win.CF_DIB)
	pngFmt := shotRegisterPNGFormat()
	parts := []string{fmt.Sprintf("cf_dib=%v", cfDIB)}
	if pngFmt == 0 {
		parts = append(parts, "png_format=0")
		return strings.Join(parts, " ")
	}
	if !win.IsClipboardFormatAvailable(pngFmt) {
		parts = append(parts, "png_format=1 png_available=false")
		return strings.Join(parts, " ")
	}
	data, err := shotReadClipboardBytes(pngFmt)
	if err != nil {
		parts = append(parts, "png_error="+err.Error())
		return strings.Join(parts, " ")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		parts = append(parts, "png_decode_error="+err.Error())
		return strings.Join(parts, " ")
	}
	sum := sha256.Sum256(data)
	parts = append(parts,
		"png_available=true",
		fmt.Sprintf("png_bytes=%d", len(data)),
		fmt.Sprintf("png_dims=%dx%d", cfg.Width, cfg.Height),
		"png_sha256="+hex.EncodeToString(sum[:]),
	)
	return strings.Join(parts, " ")
}
