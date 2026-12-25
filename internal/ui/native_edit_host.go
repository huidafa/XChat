package ui

import (
	"syscall"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Native dialog edits live under the painted CustomWidget body (so they always
// sit above the painting layer). Because a CustomWidget is not a walk Container,
// Windows would otherwise fall back to a white system EDIT background: the
// WM_CTLCOLOREDIT message sent to the body must be answered by us. A tiny
// WndProc subclass on the active dialog body returns our theme brush and sets
// the text/background colours for the registered edit handles.
var (
	procCreateSolidBrush = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush")

	nativeHostBody       win.HWND
	nativeHostOldProc    uintptr
	nativeHostEdits      = map[win.HWND]struct{}{}
	nativeHostBrush      uintptr
	nativeHostBrushColor walk.Color
	nativeHostProc       = syscall.NewCallback(nativeEditHostWndProc)
)

// hostNativeEdit registers an overlay edit with the active dialog body and
// installs the colour subclass on the body the first time it is used.
func hostNativeEdit(body, edit win.HWND) {
	if body == 0 || edit == 0 {
		return
	}
	if nativeHostBody != body {
		nativeHostBody = body
		nativeHostEdits = map[win.HWND]struct{}{}
		nativeHostOldProc = win.GetWindowLongPtr(body, win.GWLP_WNDPROC)
		win.SetWindowLongPtr(body, win.GWLP_WNDPROC, nativeHostProc)
	}
	nativeHostEdits[edit] = struct{}{}
}

func nativeEditHostWndProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	if (msg == win.WM_CTLCOLOREDIT || msg == win.WM_CTLCOLORSTATIC) && hwnd == nativeHostBody {
		if _, ok := nativeHostEdits[win.HWND(lParam)]; ok {
			if nativeHostBrush != 0 && nativeHostBrushColor != colField {
				win.DeleteObject(win.HGDIOBJ(nativeHostBrush))
				nativeHostBrush = 0
			}
			if nativeHostBrush == 0 {
				nativeHostBrush, _, _ = procCreateSolidBrush.Call(uintptr(win.COLORREF(colField)))
				nativeHostBrushColor = colField
			}
			hdc := win.HDC(wParam)
			win.SetTextColor(hdc, win.COLORREF(colText))
			win.SetBkColor(hdc, win.COLORREF(colField))
			if nativeHostBrush != 0 {
				return nativeHostBrush
			}
		}
	}
	return win.CallWindowProc(nativeHostOldProc, hwnd, msg, wParam, lParam)
}
