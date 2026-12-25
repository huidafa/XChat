package ui

import (
	"log/slog"
	"syscall"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	shotHotkeyIDAltA    = 0x5841 // 'XA' — Alt+A
	shotHotkeyIDCtrlAlt = 0x5842 // Ctrl+Alt+A

	shotMODAlt      = 0x0001
	shotMODControl  = 0x0002
	shotMODNoRepeat = 0x4000
)

var (
	procShotRegisterHotKey   = windows.NewLazySystemDLL("user32.dll").NewProc("RegisterHotKey")
	procShotUnregisterHotKey = windows.NewLazySystemDLL("user32.dll").NewProc("UnregisterHotKey")

	shotMainApp     *App
	shotMainOldProc uintptr
	shotMainProc    = syscall.NewCallback(shotMainWindowProc)
)

// setupScreenshotHotkeys subclasses the main window so WM_HOTKEY reaches us
// without adding a message-only window/thread, then registers Alt+A and the
// optional Ctrl+Alt+A companion. Registration failures are non-fatal: the
// composer button still works and the tooltip explains what happened.
func (a *App) setupScreenshotHotkeys() {
	if a == nil || a.mw == nil {
		return
	}
	hwnd := a.mw.Handle()
	if hwnd == 0 {
		return
	}
	shotMainApp = a
	if shotMainOldProc == 0 {
		old := win.GetWindowLongPtr(hwnd, win.GWLP_WNDPROC)
		if old != 0 {
			win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, shotMainProc)
			shotMainOldProc = old
		}
	}
	a.shotHotkeyHWND = hwnd

	modsAlt := uintptr(shotMODAlt | shotMODNoRepeat)
	modsCtrlAlt := uintptr(shotMODAlt | shotMODControl | shotMODNoRepeat)
	if r, _, err := procShotRegisterHotKey.Call(uintptr(hwnd), shotHotkeyIDAltA, modsAlt, uintptr('A')); r != 0 {
		a.shotHotkeyAltA = true
		slog.Info("screenshot hotkey registered", "shortcut", "Alt+A")
	} else {
		slog.Warn("screenshot hotkey unavailable", "shortcut", "Alt+A", "err", err)
	}
	if r, _, err := procShotRegisterHotKey.Call(uintptr(hwnd), shotHotkeyIDCtrlAlt, modsCtrlAlt, uintptr('A')); r != 0 {
		a.shotHotkeyCtrlAlt = true
		slog.Info("screenshot hotkey registered", "shortcut", "Ctrl+Alt+A")
	} else {
		slog.Debug("screenshot alternate hotkey unavailable", "shortcut", "Ctrl+Alt+A", "err", err)
	}
	if !a.shotHotkeyAltA && !a.shotHotkeyCtrlAlt {
		slog.Warn("all screenshot hotkeys are occupied; use the composer screenshot button")
	}
}

func (a *App) unregisterScreenshotHotkeys() {
	if a == nil || a.shotHotkeyHWND == 0 {
		return
	}
	hwnd := a.shotHotkeyHWND
	if a.shotHotkeyAltA {
		procShotUnregisterHotKey.Call(uintptr(hwnd), shotHotkeyIDAltA)
		a.shotHotkeyAltA = false
	}
	if a.shotHotkeyCtrlAlt {
		procShotUnregisterHotKey.Call(uintptr(hwnd), shotHotkeyIDCtrlAlt)
		a.shotHotkeyCtrlAlt = false
	}
}

// shotHotkeyTooltip is shown when hovering the composer screenshot button. It
// always advertises Alt+A when that shortcut is ours; if it was occupied, it
// names the working fallback or tells the user to click instead.
func (a *App) shotHotkeyTooltip() string {
	if a != nil && a.shotHotkeyAltA {
		return "截图（Alt+A）"
	}
	if a != nil && a.shotHotkeyCtrlAlt {
		return "截图（Ctrl+Alt+A，Alt+A 已被占用）"
	}
	return "截图（快捷键已被占用，点击使用）"
}

func shotMainWindowProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	if msg == win.WM_HOTKEY && shotMainApp != nil {
		id := int(wParam)
		if id == shotHotkeyIDAltA || id == shotHotkeyIDCtrlAlt {
			a := shotMainApp
			if !a.quitting.Load() {
				a.startScreenshotShot("hotkey")
			}
			return 0
		}
	}
	if shotMainOldProc != 0 {
		return win.CallWindowProc(shotMainOldProc, hwnd, msg, wParam, lParam)
	}
	return win.DefWindowProc(hwnd, msg, wParam, lParam)
}
