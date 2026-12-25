package ui

import (
	"syscall"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Drag-and-drop file staging for the composer: dropping files anywhere onto
// the input box appends them to the pending tray, exactly like the attach
// icon; they are sent only when the user presses 发送 / Enter.
//
// The composer is a stack of native child windows (pane/outer/card/edit/bar),
// so every one of them accepts drops and forwards WM_DROPFILES. A small
// WndProc subclass per handle intercepts the message and passes everything
// else to walk's original procedure.

var (
	composerDropApp     *App
	composerDropOldProc = map[win.HWND]uintptr{}
	composerDropProc    = syscall.NewCallback(composerDropWndProc)
)

// setupComposerDrop installs DragAcceptFiles + a WM_DROPFILES subclass on the
// composer's child windows. Call once after the main window is created.
func (a *App) setupComposerDrop() {
	if a == nil || a.mw == nil {
		return
	}
	composerDropApp = a
	for _, w := range []walk.Window{a.inputPane, a.composerOuter, a.composerCard, a.inputEdit, a.inputBar} {
		if w == nil || w.Handle() == 0 {
			continue
		}
		hwnd := w.Handle()
		win.DragAcceptFiles(hwnd, true)
		if _, ok := composerDropOldProc[hwnd]; ok {
			continue
		}
		composerDropOldProc[hwnd] = win.GetWindowLongPtr(hwnd, win.GWLP_WNDPROC)
		win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, composerDropProc)
	}
}

func composerDropWndProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	if msg == win.WM_DROPFILES {
		paths := droppedFilePaths(win.HDROP(wParam))
		win.DragFinish(win.HDROP(wParam))
		if app := composerDropApp; app != nil && len(paths) > 0 {
			app.addPendingFiles(paths)
		}
		return 0
	}
	old := composerDropOldProc[hwnd]
	if old == 0 {
		return win.DefWindowProc(hwnd, msg, wParam, lParam)
	}
	return win.CallWindowProc(old, hwnd, msg, wParam, lParam)
}

// droppedFilePaths reads the UTF-16 file list from an HDROP. The caller owns
// DragFinish.
func droppedFilePaths(hDrop win.HDROP) []string {
	if hDrop == 0 {
		return nil
	}
	count := int(win.DragQueryFile(hDrop, 0xFFFFFFFF, nil, 0))
	if count <= 0 || count > 4096 {
		return nil
	}
	paths := make([]string, 0, count)
	buf := make([]uint16, 1024)
	for i := 0; i < count; i++ {
		for {
			n := int(win.DragQueryFile(hDrop, uint(i), &buf[0], uint(len(buf))))
			if n <= 0 {
				break
			}
			if n >= len(buf) {
				buf = make([]uint16, n+1)
				continue
			}
			paths = append(paths, windows.UTF16ToString(buf[:n]))
			break
		}
	}
	return paths
}
