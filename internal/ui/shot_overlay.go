package ui

import (
	"errors"
	"image"
	"log/slog"
	"sync"
	"syscall"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	shotWindowClass   = "XChatShotOverlay"
	shotMsgCommitEdit = win.WM_APP + 1
	shotMsgCancelEdit = win.WM_APP + 2
	shotMsgCheckFocus = win.WM_APP + 3
	shotMsgSaveDialog = win.WM_APP + 4
	shotMsgRefresh    = win.WM_APP + 5
)

var (
	procStretchDIBits     = windows.NewLazySystemDLL("gdi32.dll").NewProc("StretchDIBits")
	procSetDIBitsToDevice = windows.NewLazySystemDLL("gdi32.dll").NewProc("SetDIBitsToDevice")

	shotOverlayProc = syscall.NewCallback(shotOverlayWndProc)

	shotClassMu   sync.Mutex
	shotClassAtom uint16
	shotClassErr  error

	shotCurrent *shotSession
)

func ensureShotWindowClass() error {
	shotClassMu.Lock()
	defer shotClassMu.Unlock()
	if shotClassAtom != 0 || shotClassErr != nil {
		return shotClassErr
	}
	hInst := win.GetModuleHandle(nil)
	if hInst == 0 {
		shotClassErr = errors.New("GetModuleHandle failed")
		return shotClassErr
	}
	name, err := windows.UTF16PtrFromString(shotWindowClass)
	if err != nil {
		shotClassErr = err
		return err
	}
	cursor := win.LoadCursor(0, win.MAKEINTRESOURCE(uintptr(win.IDC_ARROW)))
	wc := win.WNDCLASSEX{
		CbSize:        uint32(unsafe.Sizeof(win.WNDCLASSEX{})),
		Style:         win.CS_HREDRAW | win.CS_VREDRAW | win.CS_DBLCLKS,
		LpfnWndProc:   shotOverlayProc,
		HInstance:     win.HINSTANCE(hInst),
		HCursor:       win.HCURSOR(cursor),
		LpszClassName: name,
	}
	if atom := win.RegisterClassEx(&wc); atom == 0 {
		shotClassErr = errors.New("RegisterClassEx failed for screenshot overlay")
		return shotClassErr
	} else {
		shotClassAtom = uint16(atom)
	}
	return nil
}

func shotPointFromLP(lp uintptr) image.Point {
	return image.Pt(int(int16(lp&0xFFFF)), int(int16((lp>>16)&0xFFFF)))
}

func shotMakeLP(x, y int) uintptr {
	return uintptr(uint16(x)) | uintptr(uint16(y))<<16
}

// shotPresenter owns the BGRA staging buffer used to blit an RGBA frame to a
// Win32 HDC. Rendering always happens off-screen in Go, so the window never
// exposes a half-painted frame.
//
// Presentation uses the same path as Walk's buffered widgets: a top-down DIB
// section selected into a memory DC, then BitBlt to the window DC. That path
// is visibly reliable on Windows 10 / Server 2022, where the former direct
// StretchDIBits-to-window-DC presentation could leave the (otherwise fully
// interactive) full-screen overlay invisible. StretchDIBits and
// SetDIBitsToDevice remain as fallbacks so an unusual display driver still
// gets a chance to present.
type shotPresenter struct {
	w, h    int
	bits    []byte
	memDC   win.HDC
	hBmp    win.HBITMAP
	oldBmp  win.HGDIOBJ
	dibBits unsafe.Pointer
	dibW    int
	dibH    int
	method  string
}

func newShotPresenter(w, h int) *shotPresenter {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return &shotPresenter{w: w, h: h, bits: make([]byte, w*h*4)}
}

func (p *shotPresenter) close() {
	if p == nil {
		return
	}
	if p.memDC != 0 {
		if p.hBmp != 0 {
			if p.oldBmp != 0 {
				win.SelectObject(p.memDC, p.oldBmp)
				p.oldBmp = 0
			}
			win.DeleteObject(win.HGDIOBJ(p.hBmp))
			p.hBmp = 0
		}
		win.DeleteDC(p.memDC)
		p.memDC = 0
	}
	p.dibBits = nil
	p.dibW, p.dibH = 0, 0
}

func (p *shotPresenter) ensureDIB(w, h int) bool {
	if p.memDC != 0 && p.dibW == w && p.dibH == h && p.dibBits != nil {
		return true
	}
	p.close()
	memDC := win.CreateCompatibleDC(0)
	if memDC == 0 {
		return false
	}
	var bi win.BITMAPINFO
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	bi.BmiHeader.BiSizeImage = uint32(w * h * 4)
	var bits unsafe.Pointer
	hBmp := win.CreateDIBSection(memDC, &bi.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hBmp == 0 || bits == nil {
		if hBmp != 0 {
			win.DeleteObject(win.HGDIOBJ(hBmp))
		}
		win.DeleteDC(memDC)
		return false
	}
	old := win.SelectObject(memDC, win.HGDIOBJ(hBmp))
	p.memDC, p.hBmp, p.oldBmp, p.dibBits = memDC, hBmp, old, bits
	p.dibW, p.dibH = w, h
	return true
}

func (p *shotPresenter) present(hdc win.HDC, img *image.RGBA) bool {
	if p == nil || img == nil || hdc == 0 {
		return false
	}
	if img.Rect.Dx() != p.w || img.Rect.Dy() != p.h {
		p.w, p.h = img.Rect.Dx(), img.Rect.Dy()
		p.bits = make([]byte, p.w*p.h*4)
	}
	src := img.Pix
	dst := p.bits
	for i := 0; i+3 < len(dst) && i+3 < len(src); i += 4 {
		dst[i+0] = src[i+2]
		dst[i+1] = src[i+1]
		dst[i+2] = src[i+0]
		dst[i+3] = 0xFF
	}
	// Primary path: copy the BGRA staging pixels into a DIB section, then
	// BitBlt from its memory DC. A DIB+BitBlt is the conventional GDI path and
	// works independently of the DWM redirection quirks that made a direct
	// StretchDIBits-to-HDC blit invisible on Windows 10 / Server 2022.
	if p.ensureDIB(p.w, p.h) {
		copy(unsafe.Slice((*byte)(p.dibBits), p.w*p.h*4), p.bits)
		win.GdiFlush()
		if win.BitBlt(hdc, 0, 0, int32(p.w), int32(p.h), p.memDC, 0, 0, win.SRCCOPY) {
			win.GdiFlush()
			p.method = "bitblt"
			return true
		}
	}
	var bi win.BITMAPINFO
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(p.w)
	bi.BmiHeader.BiHeight = -int32(p.h)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	bi.BmiHeader.BiSizeImage = uint32(len(p.bits))
	ret, _, _ := procStretchDIBits.Call(
		uintptr(hdc),
		0, 0,
		uintptr(p.w), uintptr(p.h),
		0, 0,
		uintptr(p.w), uintptr(p.h),
		uintptr(unsafe.Pointer(&p.bits[0])),
		uintptr(unsafe.Pointer(&bi)),
		uintptr(win.DIB_RGB_COLORS),
		uintptr(win.SRCCOPY),
	)
	if int32(ret) > 0 {
		win.GdiFlush()
		p.method = "stretchdibits"
		return true
	}
	// Last resort: a direct DIB-to-device copy (no stretching involved).
	ret, _, _ = procSetDIBitsToDevice.Call(
		uintptr(hdc),
		0, 0,
		uintptr(p.w), uintptr(p.h),
		0, 0, 0,
		uintptr(p.h),
		uintptr(unsafe.Pointer(&p.bits[0])),
		uintptr(unsafe.Pointer(&bi)),
		uintptr(win.DIB_RGB_COLORS),
	)
	if int32(ret) > 0 {
		win.GdiFlush()
		p.method = "setdibitstodevice"
		return true
	}
	p.method = ""
	return false
}

// shotOverlayWndProc is the native window procedure for the full-screen
// screenshot overlay. All mutable state lives on shotCurrent and is only
// touched on the UI thread (the window belongs to the walk message loop).
func shotOverlayWndProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	s := shotCurrent
	if s == nil || (s.hwnd != 0 && s.hwnd != hwnd) {
		return win.DefWindowProc(hwnd, msg, wParam, lParam)
	}
	switch msg {
	case win.WM_CREATE:
		s.hwnd = hwnd
		s.windowReady = true
		return 0
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		hdc := win.BeginPaint(hwnd, &ps)
		if hdc != 0 {
			s.paintFrame(hdc)
			win.EndPaint(hwnd, &ps)
		}
		return 0
	case win.WM_MOUSEMOVE:
		s.onMouseMove(shotPointFromLP(lParam))
		return 0
	case win.WM_LBUTTONDOWN:
		s.onLeftDown(shotPointFromLP(lParam))
		return 0
	case win.WM_LBUTTONDBLCLK:
		s.onLeftDoubleClick(shotPointFromLP(lParam))
		return 0
	case win.WM_LBUTTONUP:
		s.onLeftUp(shotPointFromLP(lParam))
		return 0
	case win.WM_RBUTTONDOWN:
		s.onRightDown(shotPointFromLP(lParam))
		return 0
	case win.WM_RBUTTONUP:
		return 0
	case win.WM_SETCURSOR:
		if uint16(lParam) != win.HTCLIENT {
			return win.DefWindowProc(hwnd, msg, wParam, lParam)
		}
		s.refreshCursorFromOS()
		return 1
	case win.WM_KEYDOWN:
		if s.onKeyDown(int(wParam)) {
			return 0
		}
	case win.WM_CHAR:
		// Enter/Esc are handled on WM_KEYDOWN; swallow the pending WM_CHAR so
		// the overlay never beeps or inserts control characters.
		return 0
	case win.WM_COMMAND:
		if s.onCommand(wParam, lParam) {
			return 0
		}
	case win.WM_MOUSEACTIVATE:
		return 1 // MA_ACTIVATE
	case win.WM_ACTIVATE:
		if uint16(wParam) == win.WA_INACTIVE && !s.modal && !s.closing {
			win.PostMessage(hwnd, shotMsgCheckFocus, 0, 0)
		}
		return 0
	case shotMsgCheckFocus:
		s.checkFocusAfterDeactivate()
		return 0
	case shotMsgCommitEdit:
		s.commitTextEdit()
		return 0
	case shotMsgCancelEdit:
		s.cancelTextEdit()
		return 0
	case shotMsgSaveDialog:
		s.handleSaveButton()
		return 0
	case shotMsgRefresh:
		// A queued post-show repaint: guarantees the first visible frame is
		// produced after the message loop has finished creating/activating the
		// overlay, even if the initial ShowWindow->WM_PAINT ordering was lost.
		if !s.closing && s.hwnd != 0 {
			s.invalidate()
		}
		return 0
	case win.WM_CAPTURECHANGED:
		s.onCaptureLost()
		return 0
	case win.WM_CLOSE:
		s.cancel("close")
		return 0
	case win.WM_SYSCOMMAND:
		if (wParam & 0xFFF0) == win.SC_CLOSE {
			s.cancel("sysclose")
			return 0
		}
	case win.WM_DISPLAYCHANGE:
		// The frozen desktop and selection geometry are no longer valid after
		// a resolution/arrangement change. Cancel synchronously; this handler
		// runs on the UI thread.
		s.cancel("display-change")
		return 0
	case win.WM_NCDESTROY:
		if shotCurrent == s {
			shotCurrent = nil
		}
		return win.DefWindowProc(hwnd, msg, wParam, lParam)
	}
	return win.DefWindowProc(hwnd, msg, wParam, lParam)
}

func (s *shotSession) invalidate() {
	if s.hwnd != 0 && s.windowReady && !s.closing {
		win.InvalidateRect(s.hwnd, nil, false)
		// Paint synchronously from the interaction/key handler. WM_PAINT is a
		// low-priority message: on a slow Windows 10 / Server 2022 VM with a
		// continuous mouse-move flood it may not be dispatched until after the
		// user has already pressed Enter/Esc, leaving the interactive overlay
		// visually blank ("blind" screenshot). UpdateWindow sends WM_PAINT now.
		win.UpdateWindow(s.hwnd)
	}
}

func (s *shotSession) paintFrame(hdc win.HDC) {
	if s.paintBuf == nil || s.presenter == nil {
		return
	}
	s.paintCount++
	s.paintOverlay(s.paintBuf)
	if s.presenter.present(hdc, s.paintBuf) {
		if !s.firstPaintLogged {
			s.firstPaintLogged = true
			slog.Info("screenshot overlay painted", "method", s.presenter.method, "size", []int{s.fullW, s.fullH})
		}
		return
	}
	s.presentFailures++
	if s.presentFailures <= 3 {
		slog.Warn("screenshot overlay present failed", "attempt", s.presentFailures, "size", []int{s.fullW, s.fullH})
	}
}

func shotLoadCursor(id int) win.HCURSOR {
	return win.LoadCursor(0, win.MAKEINTRESOURCE(uintptr(id)))
}

// refreshCursorFromOS picks the cursor for the real pointer position. It is
// called from WM_SETCURSOR and after mouse moves so the selection border,
// handles, toolbar and drawing canvas each get the right pointer.
func (s *shotSession) refreshCursorFromOS() {
	var pt win.POINT
	if !win.GetCursorPos(&pt) {
		return
	}
	if !win.ScreenToClient(s.hwnd, &pt) {
		return
	}
	s.applyCursor(image.Pt(int(pt.X), int(pt.Y)))
}

func (s *shotSession) applyCursor(p image.Point) {
	if s.hwnd == 0 || s.closing {
		return
	}
	if s.editing && p.In(s.editRect) {
		return // the native EDIT supplies its own I-beam
	}
	id := win.IDC_CROSS
	if s.phase == shotPhaseSelected && s.toolbar != nil && s.toolbar.hit(p) != nil {
		id = win.IDC_HAND
	} else if s.phase == shotPhaseSelected {
		switch s.resizeHandleAt(p) {
		case "nw", "se":
			id = win.IDC_SIZENWSE
		case "ne", "sw":
			id = win.IDC_SIZENESW
		case "n", "s":
			id = win.IDC_SIZENS
		case "w", "e":
			id = win.IDC_SIZEWE
		}
	}
	win.SetCursor(shotLoadCursor(id))
}

func (s *shotSession) onCaptureLost() {
	if s.closing || !s.mouseDown {
		return
	}
	s.mouseDown = false
	s.dragKind = shotDragNone
	s.draft = nil
	s.resizeHandle = ""
	s.dragStart = image.Point{}
	if s.phase == shotPhaseSelecting {
		s.phase = shotPhaseIdle
		s.sel = image.Rectangle{}
		s.annotations = nil
		s.toolbar = nil
	}
	s.invalidate()
}

func shotVKLetter(ch byte) int {
	return int(ch)
}

var shotEditProc = syscall.NewCallback(shotEditWndProc)

// shotEditWndProc subclasses the native single-line EDIT so Enter commits the
// text (never the whole screenshot), Esc abandons only the in-progress text,
// Ctrl+S falls through to save, and losing focus commits. All other messages
// go to the original EDIT procedure, which preserves IME, selection, native
// undo/redo and clipboard behaviour.
func shotEditWndProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	s := shotCurrent
	if s == nil || s.edit != hwnd {
		return win.DefWindowProc(hwnd, msg, wParam, lParam)
	}
	switch msg {
	case win.WM_KEYDOWN:
		switch int(wParam) {
		case win.VK_RETURN:
			win.PostMessage(s.hwnd, shotMsgCommitEdit, 0, 0)
			return 0
		case win.VK_ESCAPE:
			win.PostMessage(s.hwnd, shotMsgCancelEdit, 0, 0)
			return 0
		case shotVKLetter('S'):
			if shotKeyDown(win.VK_CONTROL) {
				win.PostMessage(s.hwnd, shotMsgSaveDialog, 0, 0)
				return 0
			}
		}
	case win.WM_CHAR:
		if wParam == win.VK_RETURN || wParam == win.VK_ESCAPE {
			return 0
		}
	case win.WM_KILLFOCUS:
		if s.edit == hwnd && !s.closing && !s.modal {
			// Commit off the EDIT's WndProc stack; dropEditWindow restores the
			// original procedure and destroys the child safely.
			win.PostMessage(s.hwnd, shotMsgCommitEdit, 0, 0)
		}
	}
	if s.editOldProc != 0 {
		return win.CallWindowProc(s.editOldProc, hwnd, msg, wParam, lParam)
	}
	return win.DefWindowProc(hwnd, msg, wParam, lParam)
}

// shotGlobalKeyDown reports whether a virtual key is currently down in the
// foreground input queue. Modifier state is read at the time of WM_KEYDOWN.
func shotKeyDown(vk int) bool {
	return win.GetKeyState(int32(vk)) < 0
}
