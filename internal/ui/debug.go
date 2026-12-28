package ui

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"qingchat/internal/model"
)

var (
	procPrintWindow           = windows.NewLazySystemDLL("user32.dll").NewProc("PrintWindow")
	procDwmGetWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	procGetKeyboardState      = windows.NewLazySystemDLL("user32.dll").NewProc("GetKeyboardState")
	procSetKeyboardState      = windows.NewLazySystemDLL("user32.dll").NewProc("SetKeyboardState")
	procFindWindowW           = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowW")
	procMouseEvent            = windows.NewLazySystemDLL("user32.dll").NewProc("mouse_event")
	procGlobalAlloc           = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalAlloc")
	procGlobalLock            = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalLock")
	procGlobalUnlock          = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalUnlock")
	procRtlMoveMemory         = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")
)

// findSystemMenuWindow locates the active Win32 popup menu window (class
// "#32768") opened by TrackPopupMenuEx.
func findSystemMenuWindow() win.HWND {
	class, _ := windows.UTF16PtrFromString("#32768")
	r, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(class)), 0)
	return win.HWND(r)
}

// captureWindow grabs the visible window as the user sees it. The primary
// path copies the real desktop pixels inside the DWM extended frame bounds:
// that includes the composited dark/light title bar and drops the invisible
// resize borders, so Dark+ screenshots have no white caption strip and no black
// margin. If the desktop copy fails (for example a locked session), it falls
// back to PrintWindow, which still captures all content but paints the caption
// in the legacy white style.
func captureWindow(hwnd win.HWND) (*image.RGBA, error) {
	var wr win.RECT
	if !win.GetWindowRect(hwnd, &wr) {
		return nil, errors.New("GetWindowRect failed")
	}
	fullW, fullH := int(wr.Right-wr.Left), int(wr.Bottom-wr.Top)
	if fullW <= 0 || fullH <= 0 {
		return nil, errors.New("empty window bounds")
	}

	// DWMWA_EXTENDED_FRAME_BOUNDS = 9: the visible frame, excluding the
	// invisible resize borders that GetWindowRect includes.
	ext := wr
	rc, _, _ := procDwmGetWindowAttribute.Call(uintptr(hwnd), 9, uintptr(unsafe.Pointer(&ext)), unsafe.Sizeof(ext))
	if rc != 0 {
		ext = wr
	}
	visW, visH := int(ext.Right-ext.Left), int(ext.Bottom-ext.Top)
	if rc == 0 && visW > 0 && visH > 0 && visW <= fullW && visH <= fullH {
		if img, err := captureScreenRect(ext, visW, visH); err == nil {
			return img, nil
		}
	}
	return capturePrintWindow(hwnd, fullW, fullH)
}

// captureScreenRect copies a screen rectangle through a top-down DIB.
func captureScreenRect(rect win.RECT, width, height int) (*image.RGBA, error) {
	bi := win.BITMAPINFO{}
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(width)
	bi.BmiHeader.BiHeight = -int32(height) // top-down DIB
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	memDC := win.CreateCompatibleDC(0)
	if memDC == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer win.DeleteDC(memDC)
	var bits unsafe.Pointer
	hBmp := win.CreateDIBSection(memDC, &bi.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hBmp == 0 || bits == nil {
		return nil, errors.New("CreateDIBSection failed")
	}
	defer win.DeleteObject(win.HGDIOBJ(hBmp))
	old := win.SelectObject(memDC, win.HGDIOBJ(hBmp))
	defer win.SelectObject(memDC, old)

	screenDC := win.GetDC(0)
	if screenDC == 0 {
		return nil, errors.New("GetDC failed")
	}
	defer win.ReleaseDC(0, screenDC)
	if !win.BitBlt(memDC, 0, 0, int32(width), int32(height), screenDC, rect.Left, rect.Top, win.SRCCOPY|win.CAPTUREBLT) {
		return nil, errors.New("screen BitBlt failed")
	}
	return dibToImage(bits, width, height), nil
}

// capturePrintWindow is the obscured-window fallback.
func capturePrintWindow(hwnd win.HWND, width, height int) (*image.RGBA, error) {
	bi := win.BITMAPINFO{}
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(width)
	bi.BmiHeader.BiHeight = -int32(height)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = win.BI_RGB
	memDC := win.CreateCompatibleDC(0)
	if memDC == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer win.DeleteDC(memDC)
	var bits unsafe.Pointer
	hBmp := win.CreateDIBSection(memDC, &bi.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hBmp == 0 || bits == nil {
		return nil, errors.New("CreateDIBSection failed")
	}
	defer win.DeleteObject(win.HGDIOBJ(hBmp))
	old := win.SelectObject(memDC, win.HGDIOBJ(hBmp))
	defer win.SelectObject(memDC, old)

	// PW_RENDERFULLCONTENT = 2
	ok, _, _ := procPrintWindow.Call(uintptr(hwnd), uintptr(memDC), 2)
	if ok == 0 {
		return nil, errors.New("PrintWindow failed")
	}
	return dibToImage(bits, width, height), nil
}

func dibToImage(bits unsafe.Pointer, width, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	src := unsafe.Slice((*byte)(bits), width*height*4)
	for i := 0; i < width*height; i++ {
		b := src[i*4+0]
		g := src[i*4+1]
		rr := src[i*4+2]
		img.SetRGBA(i%width, i/width, color.RGBA{R: rr, G: g, B: b, A: 255})
	}
	return img
}

func savePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// TakeScreenshot saves a PNG of the main window. It is used by the developer
// smoke-test env hook QINGCHAT_SNAPSHOT and is safe to call from any goroutine.
func (a *App) TakeScreenshot(path string) {
	if a.mw == nil {
		return
	}
	a.mw.Synchronize(func() { bringWindowToFrontForCapture(a.mw.Handle()) })
	time.Sleep(180 * time.Millisecond)
	a.mw.Synchronize(func() {
		defer restoreWindowAfterCapture(a.mw.Handle())
		if bf := os.Getenv("QINGCHAT_BOUNDS_FILE"); bf != "" {
			_ = os.WriteFile(bf, []byte(a.dumpBounds()), 0o644)
		}
		img, err := captureWindow(a.mw.Handle())
		if err != nil {
			return
		}
		f, err := os.Create(path)
		if err != nil {
			return
		}
		_ = png.Encode(f, img)
		_ = f.Close()
	})
}

// bringWindowToFrontForCapture temporarily floats a window above everything so
// the real desktop copy used by screenshots contains only our own pixels. It
// does not activate the window or steal keyboard focus.
func bringWindowToFrontForCapture(hwnd win.HWND) {
	if hwnd == 0 {
		return
	}
	win.SetWindowPos(hwnd, win.HWND_TOPMOST, 0, 0, 0, 0,
		win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW)
}

// forceForegroundForAutomation simulates the user activating the main window
// from the taskbar (a real tray/taskbar click gives the process foreground
// rights that an automation process doesn't have). It is only called from the
// env-gated smoke-test script.
func forceForegroundForAutomation(hwnd win.HWND) {
	if hwnd == 0 {
		return
	}
	cur := win.GetCurrentThreadId()
	fgThread := uint32(0)
	if fg := win.GetForegroundWindow(); fg != 0 {
		var pid uint32
		fgThread = win.GetWindowThreadProcessId(fg, &pid)
	}
	attached := false
	if fgThread != 0 && fgThread != cur {
		attached = win.AttachThreadInput(int32(cur), int32(fgThread), true)
	}
	win.ShowWindow(hwnd, win.SW_RESTORE)
	win.BringWindowToTop(hwnd)
	win.SetForegroundWindow(hwnd)
	win.SetActiveWindow(hwnd)
	win.SetFocus(hwnd)
	if attached {
		win.AttachThreadInput(int32(cur), int32(fgThread), false)
	}
}

func restoreWindowAfterCapture(hwnd win.HWND) {
	if hwnd == 0 {
		return
	}
	win.SetWindowPos(hwnd, win.HWND_NOTOPMOST, 0, 0, 0, 0,
		win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE)
}

// StartAutomation runs a developer-only UI script from QINGCHAT_UI_SCRIPT or
// QINGCHAT_UI_SCRIPT_FILE. It exists so the UI can be smoke-tested without a
// human at the mouse; it is inactive unless one of those env vars is set.
func (a *App) StartAutomation() {
	script := os.Getenv("QINGCHAT_UI_SCRIPT")
	if f := os.Getenv("QINGCHAT_UI_SCRIPT_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			script = string(b)
		}
	}
	script = strings.TrimPrefix(script, "\uFEFF")
	if strings.TrimSpace(script) == "" {
		return
	}
	logPath := os.Getenv("QINGCHAT_AUTOMATION_LOG")
	logf := func(format string, args ...any) {
		if logPath == "" {
			return
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, time.Now().Format("15:04:05.000 ")+format+"\n", args...)
	}
	go func() {
		time.Sleep(350 * time.Millisecond)
		for _, raw := range strings.Split(script, "\n") {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			cmd, arg := line, ""
			if i := strings.IndexByte(line, ' '); i >= 0 {
				cmd, arg = strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
			}
			logf("cmd=%s arg=%s", cmd, arg)
			switch cmd {
			case "sleep":
				var ms int
				_, _ = fmt.Sscanf(arg, "%d", &ms)
				time.Sleep(time.Duration(ms) * time.Millisecond)
			case "window-close":
				a.mw.Synchronize(func() {
					_ = a.mw.Close()
					logf("window close requested")
				})
				time.Sleep(450 * time.Millisecond)
				a.mw.Synchronize(func() { logf("after close: visible=%v quitting=%v", a.mw.Visible(), a.quitting.Load()) })
				time.Sleep(150 * time.Millisecond)
			case "window-show":
				a.mw.Synchronize(func() {
					a.showMainWindow()
					logf("window shown")
				})
				time.Sleep(450 * time.Millisecond)
			case "window-minimize":
				a.mw.Synchronize(func() {
					win.ShowWindow(a.mw.Handle(), win.SW_MINIMIZE)
					logf("window minimized")
				})
				time.Sleep(550 * time.Millisecond)
			case "window-activate":
				// Simulate a taskbar-button click: restore if iconic and give the
				// window foreground without calling App.showMainWindow, so the
				// normal Activating handler is exercised instead of the tray path.
				a.mw.Synchronize(func() {
					forceForegroundForAutomation(a.mw.Handle())
					logf("window activated")
				})
				time.Sleep(500 * time.Millisecond)
			case "notify-state":
				a.mw.Synchronize(func() {
					hwnd := a.mw.Handle()
					selectedName := ""
					if a.selectedPeer != "" {
						selectedName = a.peerName(a.selectedPeer)
					}
					lastPeer := ""
					if a.notificationPeer != "" {
						lastPeer = a.peerName(a.notificationPeer)
					}
					tip := ""
					if a.notify != nil {
						tip = a.notify.ToolTip()
					}
					logf("notify-state: visible=%v iconic=%v foreground=%v viewing=%v selected=%q unread=%d title=%q trayTip=%q trayBadge=%v trayBlink=%v flash=%v attempts=%d lastPeer=%q lastTitle=%q lastBody=%q",
						a.mw.Visible(), win.IsIconic(hwnd), win.GetForegroundWindow() == hwnd,
						a.viewingPeer(a.selectedPeer), selectedName, a.totalUnread(), a.mw.Title(), tip,
						a.trayBadgeOn, a.trayBlinkActive.Load(), a.flashActive, a.notificationCount, lastPeer,
						a.lastNotifyTitle, a.lastNotifyBody)
				})
				time.Sleep(150 * time.Millisecond)
			case "notify-click":
				// Simulate NIN_BALLOONUSERCLICK: the same handler the tray icon's
				// MessageClicked event invokes for a real Windows notification.
				a.mw.Synchronize(func() {
					a.openNotificationTarget()
					logf("notify-click: notification clicked")
				})
				time.Sleep(600 * time.Millisecond)
			case "tray-menu-state":
				// Developer smoke-test: read the live tray context-menu actions
				// (item labels/order) without popping the native menu.
				a.mw.Synchronize(func() {
					if a.notify == nil {
						logf("tray-menu-state: no tray icon")
						return
					}
					actions := a.notify.ContextMenu().Actions()
					names := make([]string, 0, actions.Len())
					for i := 0; i < actions.Len(); i++ {
						names = append(names, actions.At(i).Text())
					}
					logf("tray-menu-state: count=%d items=%q", actions.Len(), names)
				})
				time.Sleep(150 * time.Millisecond)
			case "select-index":
				var idx int
				_, _ = fmt.Sscanf(arg, "%d", &idx)
				a.mw.Synchronize(func() {
					if idx >= 0 && idx < len(a.filtered) {
						a.selectPeer(a.filtered[idx].ID)
						logf("selected peer %s", a.filtered[idx].Name)
					} else {
						logf("select-index out of range: %d (len=%d)", idx, len(a.filtered))
					}
				})
				time.Sleep(150 * time.Millisecond)
			case "input":
				a.mw.Synchronize(func() {
					_ = a.inputEdit.SetText(arg)
					a.onInputChanged()
				})
				time.Sleep(80 * time.Millisecond)
			case "send":
				a.mw.Synchronize(func() {
					a.sendCurrentText()
					logf("send invoked")
				})
				time.Sleep(150 * time.Millisecond)
			case "files":
				a.mw.Synchronize(func() {
					if a.selectedPeer == "" {
						logf("files skipped: no selected peer")
						return
					}
					paths := strings.Split(arg, "|")
					if err := a.sendFilesCompat(a.selectedPeer, paths); err != nil {
						logf("SendFiles error: %v", err)
					} else {
						logf("SendFiles started: %d", len(paths))
					}
					a.chatStick = true
					a.refreshData(false)
					a.invalidateAll()
				})
				time.Sleep(150 * time.Millisecond)
			case "feiq-state":
				// Developer smoke-test: inspect the optional Feiq compatibility
				// channel without touching XChat's own snapshot/contacts.
				a.mw.Synchronize(func() {
					if a.feiq == nil {
						logf("feiq-state: engine=nil")
						return
					}
					st := a.feiq.Status()
					fs := a.feiq.Snapshot()
					badge := ""
					for id, b := range a.peerClient {
						if a.isFeiqPeer(id) {
							badge = b
							break
						}
					}
					if badge == "" && a.selectedPeer != "" {
						badge = a.peerBadge(a.selectedPeer)
					}
					logf("feiq-state: enabled=%v running=%v port=%d lastError=%q peers=%d online=%d startupWarned=%v startupPromptShown=%v promptDismissed=%v notifyTitle=%q notifyBody=%q",
						st.Enabled, st.Running, st.Port, st.LastError, st.PeerCount, st.OnlineCount, a.feiqStartupWarned, a.feiqStartupPromptShown, a.feiq.StartupPromptDismissed(), a.lastNotifyTitle, a.lastNotifyBody)
					logf("feiq-state: uiPeers=%d uiBadge=%q uiSelected=%q uiMessages=%d", len(fs.Peers), badge, a.selectedPeer, len(fs.Messages))
					for _, p := range fs.Peers {
						logf("feiq-state: peer=%s name=%q host=%q addr=%s online=%v client=%q", p.ID, p.Name, p.Host, p.Addr, p.Online, p.Client)
					}
					for _, m := range fs.Messages {
						fileStatus := ""
						if m.File != nil {
							fileStatus = " file=" + m.File.Status
						}
						logf("feiq-state: msg=%s dir=%s kind=%s status=%s read=%v text=%q%s", m.ID, m.Direction, m.Kind, m.Status, m.Read, m.Text, fileStatus)
					}
				})
				time.Sleep(150 * time.Millisecond)
			case "snapshot":
				a.mw.Synchronize(func() {
					a.resetCaptureHover()
					bringWindowToFrontForCapture(a.mw.Handle())
				})
				time.Sleep(180 * time.Millisecond)
				var img *image.RGBA
				var capErr error
				done := make(chan struct{})
				a.mw.Synchronize(func() {
					img, capErr = captureWindow(a.mw.Handle())
					restoreWindowAfterCapture(a.mw.Handle())
					close(done)
				})
				select {
				case <-done:
				case <-time.After(4 * time.Second):
					a.mw.Synchronize(func() { restoreWindowAfterCapture(a.mw.Handle()) })
					logf("snapshot timed out")
					continue
				}
				if capErr != nil {
					logf("snapshot error: %v", capErr)
				} else if err := savePNG(arg, img); err != nil {
					logf("snapshot save error: %v", err)
				} else {
					logf("snapshot saved: %s", arg)
				}
			case "dialog-snapshot":
				var target win.HWND
				ready := make(chan struct{})
				a.mw.Synchronize(func() {
					// Prefer the dialog we opened ourselves: the app may not be the
					// foreground window in automated runs, in which case
					// walk.App().ActiveForm() is empty.
					var form walk.Form
					if a.activeDialog != nil {
						form = a.activeDialog
					} else {
						form = walk.App().ActiveForm()
					}
					if form != nil {
						target = form.Handle()
						bringWindowToFrontForCapture(target)
					}
					if a.activeDialogUI != nil {
						a.activeDialogUI.hover = ""
						a.activeDialogUI.pressed = ""
						if a.activeDialogUI.body != nil {
							_ = a.activeDialogUI.body.Invalidate()
						}
					}
					close(ready)
				})
				select {
				case <-ready:
				case <-time.After(2 * time.Second):
					logf("dialog snapshot error: UI did not respond")
					continue
				}
				if target == 0 {
					logf("dialog snapshot error: no active form")
					continue
				}
				time.Sleep(180 * time.Millisecond)
				var img *image.RGBA
				var capErr error
				done := make(chan struct{})
				a.mw.Synchronize(func() {
					img, capErr = captureWindow(target)
					restoreWindowAfterCapture(target)
					close(done)
				})
				select {
				case <-done:
				case <-time.After(4 * time.Second):
					a.mw.Synchronize(func() { restoreWindowAfterCapture(target) })
					logf("dialog snapshot timed out")
					continue
				}
				if capErr != nil {
					logf("dialog snapshot error: %v", capErr)
				} else if err := savePNG(arg, img); err != nil {
					logf("dialog snapshot save error: %v", err)
				} else {
					logf("dialog snapshot saved: %s", arg)
				}
			case "settings":
				a.mw.Synchronize(func() {
					a.showSettingsDialog()
					logf("settings closed")
				})
				time.Sleep(450 * time.Millisecond)
			case "about":
				// Developer smoke-test: open 关于 XChat directly from the main
				// window (the same dialog the settings nav and tray open).
				a.mw.Synchronize(func() {
					a.showAboutDialog(a.mw)
					logf("about closed")
				})
				time.Sleep(450 * time.Millisecond)
			case "add-seed":
				a.mw.Synchronize(func() {
					a.showAddSeedDialog()
					logf("add-seed closed")
				})
				time.Sleep(450 * time.Millisecond)
			case "dialog-cancel":
				a.mw.Synchronize(func() {
					if a.activeDialog != nil {
						a.activeDialog.Cancel()
						return
					}
					if af := walk.App().ActiveForm(); af != nil {
						if d, ok := af.(*walk.Dialog); ok && d != nil {
							d.Cancel()
						}
					}
				})
				time.Sleep(200 * time.Millisecond)
			case "dialog-click":
				// Developer smoke-test: deliver real mouse messages to the
				// painted dialog surface so hit-testing and dispatch are covered.
				a.mw.Synchronize(func() {
					u := a.activeDialogUI
					if u == nil || u.body == nil {
						logf("dialog-click: no active painted dialog")
						return
					}
					for _, b := range u.buttons {
						if b.id == arg {
							sendClickLogical(u.body, b.rect.X+b.rect.Width/2, b.rect.Y+b.rect.Height/2)
							logf("dialog-click: clicked %s", arg)
							return
						}
					}
					logf("dialog-click: button %q not found", arg)
				})
				time.Sleep(280 * time.Millisecond)
			case "dialog-settext":
				// Developer smoke-test: set the text of the focused edit in the
				// active modal dialog (usually the first field).
				a.mw.Synchronize(func() {
					hwnd := win.GetFocus()
					if hwnd == 0 {
						logf("dialog-settext: no focused control")
						return
					}
					ptr, err := windows.UTF16PtrFromString(arg)
					if err != nil {
						logf("dialog-settext: %v", err)
						return
					}
					win.SendMessage(hwnd, win.WM_SETTEXT, 0, uintptr(unsafe.Pointer(ptr)))
					logf("dialog-settext: set %d chars", len(arg))
				})
				time.Sleep(120 * time.Millisecond)
			case "dialog-type":
				// Developer smoke-test: type literal characters into the focused
				// native edit via WM_CHAR so digit filters are exercised for real.
				a.mw.Synchronize(func() {
					hwnd := win.GetFocus()
					if hwnd == 0 {
						logf("dialog-type: no focused control")
						return
					}
					for _, r := range arg {
						win.PostMessage(hwnd, win.WM_CHAR, uintptr(r), 0)
					}
					logf("dialog-type: typed %d chars", len([]rune(arg)))
				})
				time.Sleep(260 * time.Millisecond)
			case "dialog-key":
				// Developer smoke-test: deliver a real Esc/Enter key pair to the
				// focused control (or the dialog when nothing is focused).
				if key := strings.ToLower(strings.TrimSpace(arg)); key == "shifttab" || key == "shift-tab" {
					a.mw.Synchronize(func() {
						// Shift+Tab needs ModifiersDown() to see Shift. Set the
						// thread keyboard state for a moment, post Tab, and
						// restore it shortly after the modal loop handles it.
						hwnd := win.GetFocus()
						if hwnd == 0 {
							logf("dialog-key: no focused control for shift+tab")
							return
						}
						var kb [256]byte
						procGetKeyboardState.Call(uintptr(unsafe.Pointer(&kb[0])))
						orig := kb
						kb[win.VK_SHIFT] |= 0x80
						procSetKeyboardState.Call(uintptr(unsafe.Pointer(&kb[0])))
						win.PostMessage(hwnd, win.WM_KEYDOWN, uintptr(win.VK_TAB), 0)
						win.PostMessage(hwnd, win.WM_KEYUP, uintptr(win.VK_TAB), 0)
						go func(saved [256]byte) {
							time.Sleep(220 * time.Millisecond)
							a.mw.Synchronize(func() {
								procSetKeyboardState.Call(uintptr(unsafe.Pointer(&saved[0])))
							})
						}(orig)
						logf("dialog-key: posted shift+tab via keyboard state")
					})
					time.Sleep(350 * time.Millisecond)
					continue
				}
				var vk uintptr
				switch strings.ToLower(strings.TrimSpace(arg)) {
				case "esc", "escape":
					vk = win.VK_ESCAPE
				case "enter", "return":
					vk = win.VK_RETURN
				case "tab":
					vk = win.VK_TAB
				default:
					logf("dialog-key: unknown key %q", arg)
					continue
				}
				a.mw.Synchronize(func() {
					hwnd := win.GetFocus()
					if hwnd == 0 && a.activeDialog != nil {
						hwnd = a.activeDialog.Handle()
					}
					if hwnd == 0 {
						logf("dialog-key: no target")
						return
					}
					cls := make([]uint16, 128)
					n, _ := win.GetClassName(hwnd, &cls[0], len(cls))
					logf("dialog-key: target=%x class=%s", hwnd, windows.UTF16ToString(cls[:n]))
					win.PostMessage(hwnd, win.WM_KEYDOWN, vk, 0)
					win.PostMessage(hwnd, win.WM_KEYUP, vk, 0)
					logf("dialog-key: posted %s to %x", strings.ToLower(arg), hwnd)
				})
				time.Sleep(350 * time.Millisecond)
			case "dialog-focus":
				a.mw.Synchronize(func() {
					hwnd := win.GetFocus()
					if hwnd == 0 {
						logf("dialog-focus: none")
						return
					}
					cls := make([]uint16, 128)
					n, _ := win.GetClassName(hwnd, &cls[0], len(cls))
					buf := make([]uint16, 256)
					win.SendMessage(hwnd, win.WM_GETTEXT, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
					where := ""
					if u := a.activeDialogUI; u != nil && u.body != nil {
						if hwnd == u.body.Handle() {
							where = " body"
						} else if hwnd == u.body.Parent().Handle() {
							where = " dialog"
						}
					}
					logf("dialog-focus: %x class=%s%s text=%q", hwnd, windows.UTF16ToString(cls[:n]), where, windows.UTF16ToString(buf))
				})
				time.Sleep(150 * time.Millisecond)
			case "dialog-wheel":
				// Developer smoke-test: deliver a mouse-wheel message to the
				// painted dialog body (for the network table scroll region).
				var lines int
				_, _ = fmt.Sscanf(arg, "%d", &lines)
				a.mw.Synchronize(func() {
					u := a.activeDialogUI
					if u == nil || u.body == nil {
						logf("dialog-wheel: no active painted dialog")
						return
					}
					delta := lines * 120
					wp := uintptr(uint32(uint16(int16(delta))) << 16)
					b := u.body.ClientBounds()
					lp := uintptr(uint32(uint16(b.Width/2)) | (uint32(uint16(b.Height/2)) << 16))
					win.SendMessage(u.body.Handle(), win.WM_MOUSEWHEEL, wp, lp)
					logf("dialog-wheel: sent %d lines", lines)
				})
				time.Sleep(300 * time.Millisecond)
			case "click-conv":
				// Developer smoke-test: click a conversation row via real
				// window messages on the painted list widget.
				var idx int
				_, _ = fmt.Sscanf(arg, "%d", &idx)
				a.mw.Synchronize(func() {
					if idx < 0 || idx >= len(a.filtered) {
						logf("click-conv: index %d out of range (%d)", idx, len(a.filtered))
						return
					}
					y := idx*convRowHeight - a.convScroll + convRowHeight/2
					sendClickLogical(a.convList, 140, y)
					logf("click-conv: clicked row %d (%s)", idx, a.filtered[idx].Name)
				})
				time.Sleep(250 * time.Millisecond)
			case "conv-right-click":
				// Developer smoke-test: right-click a conversation/contact row
				// to open the delete context menu (messages: chat history;
				// contacts: offline friend only).
				var idx int
				_, _ = fmt.Sscanf(arg, "%d", &idx)
				a.mw.Synchronize(func() {
					if idx < 0 || idx >= len(a.filtered) {
						logf("conv-right-click: row %d out of range (%d)", idx, len(a.filtered))
						return
					}
					y := idx*convRowHeight - a.convScroll + convRowHeight/2
					sendRightClickLogical(a.convList, 140, y)
					logf("conv-right-click: row %d (%s) railTab=%s menu=%v action=%s", idx, a.filtered[idx].Name, a.railTab, a.convMenuOpen, a.convMenuAction)
				})
				time.Sleep(280 * time.Millisecond)
			case "conv-menu-state":
				a.mw.Synchronize(func() {
					peer := ""
					if a.convMenuPeer != "" {
						peer = a.peerName(a.convMenuPeer)
					}
					logf("conv-menu-state: open=%v peer=%q action=%s hover=%v rect=%v", a.convMenuOpen, peer, a.convMenuAction, a.convMenuHover, a.convMenuRect)
				})
				time.Sleep(120 * time.Millisecond)
			case "conv-menu-click":
				// Click the open row context menu through its real painted hit rect.
				a.mw.Synchronize(func() {
					if !a.convMenuOpen {
						logf("conv-menu-click: no row context menu open")
						return
					}
					r := a.convMenuRect
					sendClickLogical(a.convList, r.X+r.Width/2, r.Y+r.Height/2)
				})
				time.Sleep(500 * time.Millisecond)
			case "contact-profile-state":
				// Developer smoke-test: contact-book profile pane vs. conversation state.
				a.mw.Synchronize(func() {
					_, hasProfile := a.peerByID[a.contactSelected]
					inputVisible := a.inputPane != nil && a.inputPane.Visible()
					r := a.contactProfileActionRect
					mb := a.mw.ClientBounds()
					sb := a.sidebar.ClientBounds()
					cv := a.chatView.ClientBounds()
					logf("contact-profile-state: railTab=%s selected=%q contact=%q hasProfile=%v action=(%d,%d,%d,%d) inputVisible=%v main=%dx%d sidebar=%dx%d chatView=%dx%d",
						a.railTab, a.selectedPeer, a.contactSelected, hasProfile, r.X, r.Y, r.Width, r.Height, inputVisible,
						mb.Width, mb.Height, sb.Width, sb.Height, cv.Width, cv.Height)
				})
				time.Sleep(120 * time.Millisecond)
			case "click-contact-send":
				// Developer smoke-test: real click on the profile card's 发消息 button.
				a.mw.Synchronize(func() {
					r := a.contactProfileActionRect
					if r.Width <= 0 || r.Height <= 0 {
						logf("click-contact-send: profile action is not visible (railTab=%s contact=%q)", a.railTab, a.contactSelected)
						return
					}
					sendClickLogical(a.chatView, r.X+r.Width/2, r.Y+r.Height/2)
					logf("click-contact-send: clicked action railTab=%s selected=%q contact=%q", a.railTab, a.selectedPeer, a.contactSelected)
				})
				time.Sleep(400 * time.Millisecond)
			case "hover-input":
				// Developer smoke-test: move the synthetic pointer onto a composer
				// action and report the resulting hover highlight and tooltip.
				var r walk.Rectangle
				target := strings.TrimSpace(arg)
				a.mw.Synchronize(func() {
					switch target {
					case "attach":
						r = a.inputAttachRect()
					case "shot":
						r = a.inputShotRect()
					case "send":
						r = a.inputSendRect()
					default:
						logf("hover-input: unknown target %q", target)
						return
					}
					scale := float64(a.inputBar.DPI()) / 96.0
					px := int(float64(r.X+r.Width/2)*scale + 0.5)
					py := int(float64(r.Y+r.Height/2)*scale + 0.5)
					lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
					win.SendMessage(a.inputBar.Handle(), win.WM_MOUSEMOVE, 0, lp)
					logf("hover-input: target=%s rect=(%d,%d,%d,%d) hoverInput=%d tooltip=%q", target, r.X, r.Y, r.Width, r.Height, a.hoverInput, a.inputBar.ToolTipText())
				})
				time.Sleep(180 * time.Millisecond)
			case "data-state":
				a.mw.Synchronize(func() {
					logf("data-state: railTab=%s peers=%d messages=%d selected=%q contact=%q unread=%d visible=%d self=%q nicknameSet=%v",
						a.railTab, len(a.peers), len(a.msgByID), a.selectedPeer, a.contactSelected, a.totalUnread(),
						len(a.filtered), a.svc.Self().Name, a.svc.Store().Config().NicknameSet)
					for _, p := range a.peers {
						logf("data-state: peer=%q id=%s online=%v msgs=%d", p.Name, p.ID, p.Online, len(a.messagesByPeer[p.ID]))
						logf("data-state: merged id=%s aliases=%v channel=%q badge=%q", p.ID, a.peerAliases[p.ID], a.peerChannelOf(p.ID), a.peerBadge(p.ID))
					}
				})
				time.Sleep(150 * time.Millisecond)
			case "onboarding-state":
				a.mw.Synchronize(func() {
					logf("onboarding-state: needed=%v open=%v dialog=%v nicknameSet=%v name=%q",
						a.svc.NeedsNicknameSetup(), a.onboardingOpen, a.activeDialog != nil,
						a.svc.Store().Config().NicknameSet, a.svc.Self().Name)
				})
				time.Sleep(150 * time.Millisecond)
			case "click-send":
				a.mw.Synchronize(func() {
					r := a.inputSendRect()
					if !a.inputSendEnabled() {
						logf("click-send: send disabled")
						return
					}
					sendClickLogical(a.inputBar, r.X+r.Width/2, r.Y+r.Height/2)
					logf("click-send: clicked send")
				})
				time.Sleep(220 * time.Millisecond)
			case "drop-files":
				// Developer smoke-test: deliver a real WM_DROPFILES block to the
				// composer input pane; paths are separated by '|'.
				paths := strings.Split(arg, "|")
				a.mw.Synchronize(func() {
					if a.inputPane == nil {
						logf("drop-files: no input pane")
						return
					}
					ok := sendTestDropFiles(a.inputPane.Handle(), paths)
					logf("drop-files: sent=%v paths=%d pending=%d sendEnabled=%v", ok, len(paths), len(a.pendingForSelected()), a.inputSendEnabled())
				})
				time.Sleep(280 * time.Millisecond)
			case "composer-state":
				a.mw.Synchronize(func() {
					list := a.pendingForSelected()
					names := make([]string, 0, len(list))
					for _, p := range list {
						names = append(names, p.path)
					}
					logf("composer-state: pending=%d files=%q sendEnabled=%v", len(list), names, a.inputSendEnabled())
				})
				time.Sleep(120 * time.Millisecond)
			case "composer-remove":
				// Developer smoke-test: click the painted top-right × of a visible
				// staged attachment through real mouse messages on inputBar.
				var idx int
				_, _ = fmt.Sscanf(arg, "%d", &idx)
				a.mw.Synchronize(func() {
					if a.inputBar == nil {
						logf("composer-remove: no input bar")
						return
					}
					items, _, _ := a.pendingPreviewLayout(a.inputBar.ClientBounds().Width)
					if len(items) == 0 {
						logf("composer-remove: no visible pending attachments")
						return
					}
					if idx < 0 || idx >= len(items) {
						logf("composer-remove: index %d out of range (visible=%d)", idx, len(items))
						return
					}
					it := items[idx]
					sendClickLogical(a.inputBar, it.remove.X+it.remove.Width/2, it.remove.Y+it.remove.Height/2)
					list := a.pendingForSelected()
					logf("composer-remove: clicked index=%d path=%q pending=%d sendEnabled=%v", idx, it.pending.path, len(list), a.inputSendEnabled())
				})
				time.Sleep(220 * time.Millisecond)
			case "click-settings":
				a.mw.Synchronize(func() {
					r := a.sidebarSettingsRect()
					sendClickLogical(a.sidebar, r.X+r.Width/2, r.Y+r.Height/2)
					clearSidebarHover(a.sidebar)
					logf("click-settings: clicked gear")
				})
				time.Sleep(550 * time.Millisecond)
			case "click-theme":
				// Developer smoke-test: the quiet rail button next to the gear.
				a.mw.Synchronize(func() {
					r := a.sidebarThemeRect()
					b := a.sidebar.ClientBounds()
					sendClickLogical(a.sidebar, r.X+r.Width/2, r.Y+r.Height/2)
					clearSidebarHover(a.sidebar)
					logf("click-theme: clicked theme toggle rect=(%d,%d,%d,%d) sidebar=(%d,%d) railTab=%s", r.X, r.Y, r.Width, r.Height, b.Width, b.Height, a.railTab)
				})
				time.Sleep(550 * time.Millisecond)
			case "click-sidebar-chat":
				// Developer smoke-test: click the messages icon on the rail.
				a.mw.Synchronize(func() {
					r := a.sidebarChatRect()
					sendClickLogical(a.sidebar, r.X+r.Width/2, r.Y+r.Height/2)
					clearSidebarHover(a.sidebar)
					logf("click-sidebar-chat: clicked message icon, railTab=%s", a.railTab)
				})
				time.Sleep(350 * time.Millisecond)
			case "click-sidebar-contacts":
				// Developer smoke-test: click the contacts icon on the rail.
				a.mw.Synchronize(func() {
					r := a.sidebarContactsRect()
					sendClickLogical(a.sidebar, r.X+r.Width/2, r.Y+r.Height/2)
					clearSidebarHover(a.sidebar)
					logf("click-sidebar-contacts: clicked contacts icon, railTab=%s peers=%d filtered=%d", a.railTab, len(a.peers), len(a.filtered))
				})
				time.Sleep(350 * time.Millisecond)
			case "click-sidebar-raw":
				// Developer smoke-test: deliver a click with NO preceding WM_MOUSEMOVE
				// and no hover clearing, exactly the path that exposed the "active
				// tab only highlights after moving the mouse away" bug.
				target := strings.ToLower(strings.TrimSpace(arg))
				a.mw.Synchronize(func() {
					var r walk.Rectangle
					switch target {
					case "chat", "messages":
						r = a.sidebarChatRect()
					case "contacts":
						r = a.sidebarContactsRect()
					case "theme":
						r = a.sidebarThemeRect()
					case "avatar":
						r = a.sidebarAvatarRect()
					default:
						logf("click-sidebar-raw: unknown target %q", arg)
						return
					}
					sendClickLogicalNoMove(a.sidebar, r.X+r.Width/2, r.Y+r.Height/2)
					logf("click-sidebar-raw: clicked %s railTab=%s hover=%d paints=%d", target, a.railTab, a.hoverSidebar, a.sidebarPaintCount)
				})
				time.Sleep(350 * time.Millisecond)
			case "sidebar-state":
				a.mw.Synchronize(func() {
					logf("sidebar-state: railTab=%s hover=%d paints=%d avatarOpen=%v", a.railTab, a.hoverSidebar, a.sidebarPaintCount, a.avatarMenuOpen)
				})
				time.Sleep(120 * time.Millisecond)
			case "sidebar-hover-away":
				// Move the synthetic pointer off the rail (without clicking), which
				// clears hover through the normal MouseMove path (and used to be
				// the only thing that repainted the active tab highlight).
				a.mw.Synchronize(func() {
					sendHoverLogical(a.sidebar, 1, 1)
					logf("sidebar-hover-away: moved pointer off rail")
				})
				time.Sleep(250 * time.Millisecond)
			case "click-sidebar-avatar":
				// Developer smoke-test: clicking the own avatar opens the
				// lightweight account popover (not the Settings dialog).
				a.mw.Synchronize(func() {
					r := a.sidebarAvatarRect()
					sendClickLogical(a.sidebar, r.X+r.Width/2, r.Y+r.Height/2)
					clearSidebarHover(a.sidebar)
					logf("click-sidebar-avatar: avatarMenuOpen=%v", a.avatarMenuOpen)
				})
				time.Sleep(350 * time.Millisecond)
			case "avatar-menu-state":
				a.mw.Synchronize(func() {
					logf("avatar-menu-state: open=%v hover=%d", a.avatarMenuOpen, a.avatarMenuHover)
				})
				time.Sleep(120 * time.Millisecond)
			case "click-avatar-item":
				// Developer smoke-test: click a row in the account popover
				// through the same hit rectangles real mouse input uses.
				item := strings.ToLower(strings.TrimSpace(arg))
				idx := 0
				switch item {
				case "profile", "个人资料":
					idx = 1
				case "exit", "quit", "退出", "退出 xchat":
					idx = 2
				}
				if idx == 0 {
					logf("click-avatar-item: unknown item %q", arg)
					time.Sleep(120 * time.Millisecond)
					break
				}
				a.mw.Synchronize(func() {
					if !a.avatarMenuOpen {
						logf("click-avatar-item: avatar menu is not open")
						return
					}
					_, items := a.avatarMenuLayout()
					r := items[idx-1]
					logf("click-avatar-item: clicking %s at (%d,%d)", item, r.X+r.Width/2, r.Y+r.Height/2)
					sendClickLogical(a.convList, r.X+r.Width/2, r.Y+r.Height/2)
				})
				time.Sleep(450 * time.Millisecond)
			case "hover-avatar-item":
				// Developer smoke-test: move the synthetic pointer onto an
				// account-popover row so hover styling can be captured.
				item := strings.ToLower(strings.TrimSpace(arg))
				idx := 0
				switch item {
				case "profile", "个人资料":
					idx = 1
				case "exit", "quit", "退出", "退出 xchat":
					idx = 2
				}
				if idx == 0 {
					logf("hover-avatar-item: unknown item %q", arg)
					time.Sleep(120 * time.Millisecond)
					break
				}
				a.mw.Synchronize(func() {
					if !a.avatarMenuOpen {
						logf("hover-avatar-item: avatar menu is not open")
						return
					}
					_, items := a.avatarMenuLayout()
					r := items[idx-1]
					sendHoverLogical(a.convList, r.X+r.Width/2, r.Y+r.Height/2)
					logf("hover-avatar-item: hovering %s (hover=%d)", item, a.avatarMenuHover)
				})
				time.Sleep(220 * time.Millisecond)
			case "click-add-friend":
				a.mw.Synchronize(func() {
					r := a.addSeedBtn.ClientBounds()
					sendClickLogical(a.addSeedBtn, r.Width/2, r.Height/2)
					clearSidebarHover(a.sidebar)
					logf("click-add-friend: clicked plus")
				})
				time.Sleep(550 * time.Millisecond)
			case "click-empty-add":
				// Developer smoke-test: the 添加好友 button in the empty
				// conversation list must open the same 好友与网段 section.
				a.mw.Synchronize(func() {
					r := a.emptySeedRect
					if r.Width == 0 || r.Height == 0 {
						logf("click-empty-add: empty-state button is not visible")
						return
					}
					sendClickLogical(a.convList, r.X+r.Width/2, r.Y+r.Height/2)
					logf("click-empty-add: clicked empty-state 添加好友")
				})
				time.Sleep(600 * time.Millisecond)
			case "click-input-edit":
				// Developer smoke-test: click the native composer edit so
				// popover/menu dismissal on outside clicks can be verified.
				a.mw.Synchronize(func() {
					if a.inputEdit == nil {
						logf("click-input-edit: no input edit")
						return
					}
					r := a.inputEdit.ClientBounds()
					sendClickLogical(a.inputEdit, r.Width/2, r.Height/2)
					logf("click-input-edit: clicked composer edit")
				})
				time.Sleep(300 * time.Millisecond)
			case "click-chat-blank":
				// Developer smoke-test: left-click an empty part of the chat
				// canvas (used for dismissing floating menus).
				a.mw.Synchronize(func() {
					sendClickLogical(a.chatView, 240, 320)
					logf("click-chat-blank: clicked chat canvas")
				})
				time.Sleep(300 * time.Millisecond)
			case "chat-right-click":
				// Developer smoke-test: right-click an outgoing message to open
				// the painted recall menu through the real mouse event path.
				// arg: last-out | last-text-out | last-file-out | <message id>
				a.mw.Synchronize(func() {
					if a.selectedPeer == "" {
						logf("chat-right-click: no selected peer")
						return
					}
					targetID := ""
					msgs := a.messagesByPeer[a.selectedPeer]
					for i := len(msgs) - 1; i >= 0; i-- {
						m := msgs[i]
						if m.Direction != model.DirectionOut || m.Recalled {
							continue
						}
						match := false
						switch arg {
						case "last-out":
							match = true
						case "last-text-out":
							match = m.Kind == model.KindText
						case "last-file-out":
							match = m.Kind == model.KindFile && m.File != nil && m.File.Status == model.FileDone
						default:
							match = m.ID == arg
						}
						if match {
							targetID = m.ID
							break
						}
					}
					if targetID == "" {
						logf("chat-right-click: no matching outgoing message for %q", arg)
						return
					}
					var rect walk.Rectangle
					found := false
					for i := len(a.chatMsgRects) - 1; i >= 0; i-- {
						if a.chatMsgRects[i].msgID == targetID {
							rect = a.chatMsgRects[i].rect
							found = true
							break
						}
					}
					if !found {
						logf("chat-right-click: message %s is not visible in the chat viewport", targetID)
						return
					}
					cx, cy := rect.X+rect.Width/2, rect.Y+rect.Height/2
					scale := float64(a.chatView.DPI()) / 96.0
					px := int(float64(cx)*scale + 0.5)
					py := int(float64(cy)*scale + 0.5)
					lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
					win.SendMessage(a.chatView.Handle(), win.WM_MOUSEMOVE, 0, lp)
					win.SendMessage(a.chatView.Handle(), win.WM_RBUTTONDOWN, uintptr(win.MK_RBUTTON), lp)
					win.SendMessage(a.chatView.Handle(), win.WM_RBUTTONUP, 0, lp)
					menuOpen := a.chatMenu != nil
					menuMsg, items := "", ""
					if a.chatMenu != nil {
						menuMsg = a.chatMenu.msgID
						for _, it := range a.chatMenu.items {
							if items != "" {
								items += ","
							}
							items += it.id
						}
					}
					logf("chat-right-click: msg=%s at (%d,%d) menu=%v msg=%s items=%s", targetID, cx, cy, menuOpen, menuMsg, items)
				})
				time.Sleep(260 * time.Millisecond)
			case "recall-click":
				// Developer smoke-test: left-click the recall entry of the open
				// painted context menu.
				a.mw.Synchronize(func() {
					if a.chatMenu == nil {
						logf("recall-click: context menu is not open")
						return
					}
					msgID := a.chatMenu.msgID
					for _, it := range a.chatMenu.items {
						if it.id == "recall" {
							sendClickLogical(a.chatView, it.rect.X+it.rect.Width/2, it.rect.Y+it.rect.Height/2)
							logf("recall-click: clicked recall for %s", msgID)
							return
						}
					}
					logf("recall-click: menu for %s has no recall entry", msgID)
				})
				time.Sleep(500 * time.Millisecond)
			case "chat-menu-click":
				// Developer smoke-test: click one entry (recall|delete) of the
				// painted chat message context menu.
				a.mw.Synchronize(func() {
					target := strings.TrimSpace(arg)
					if a.chatMenu == nil {
						logf("chat-menu-click: context menu is not open")
						return
					}
					msgID := a.chatMenu.msgID
					available := ""
					for _, it := range a.chatMenu.items {
						if available != "" {
							available += ","
						}
						available += it.id
						if it.id == target {
							sendClickLogical(a.chatView, it.rect.X+it.rect.Width/2, it.rect.Y+it.rect.Height/2)
							logf("chat-menu-click: clicked %s for %s", target, msgID)
							return
						}
					}
					logf("chat-menu-click: menu for %s has items [%s], want %q", msgID, available, target)
				})
				time.Sleep(500 * time.Millisecond)
			case "chat-recall-state":
				// Developer smoke-test: log recall-relevant message states.
				a.mw.Synchronize(func() {
					if a.selectedPeer == "" {
						logf("chat-recall-state: no selected peer")
						return
					}
					for _, m := range a.messagesByPeer[a.selectedPeer] {
						status := m.Status
						if m.File != nil {
							status = m.File.Status
						}
						logf("chat-recall-state: id=%s kind=%s dir=%s status=%s recalled=%v text=%q menuOpen=%v", m.ID, m.Kind, m.Direction, status, m.Recalled, m.Text, a.chatMenu != nil)
					}
				})
				time.Sleep(80 * time.Millisecond)
			case "hit-state":
				// Developer smoke-test: list the painted clickable hit regions
				// (file cards, folder links, text links) and picker state.
				a.mw.Synchronize(func() {
					input := ""
					if a.inputEdit != nil {
						input = a.inputEdit.Text()
					}
					logf("hit-state: emojiOpen=%v emojiHover=%d regions=%d input=%q", a.emojiOpen, a.emojiHover, len(a.hitRegions), input)
					for _, r := range a.hitRegions {
						logf("hit-state: msg=%s action=%s url=%q rect=%d,%d,%d,%d", r.msgID, r.action, r.url, r.rect.X, r.rect.Y, r.rect.Width, r.rect.Height)
					}
				})
				time.Sleep(80 * time.Millisecond)
			case "emoji-toggle":
				// Developer smoke-test: open/close the composer emoji picker.
				a.mw.Synchronize(func() {
					a.toggleEmojiPicker()
					logf("emoji-toggle: open=%v", a.emojiOpen)
				})
				time.Sleep(220 * time.Millisecond)
			case "emoji-click":
				// Developer smoke-test: click emoji cell <idx> of the open picker
				// through the real chat-canvas mouse path.
				idx := 0
				_, _ = fmt.Sscanf(arg, "%d", &idx)
				a.mw.Synchronize(func() {
					if !a.emojiOpen {
						logf("emoji-click: picker is not open")
						return
					}
					b := a.chatView.ClientBounds()
					_, cells := a.emojiPickerLayout(b.Width, b.Height)
					if idx < 0 || idx >= len(cells) {
						logf("emoji-click: index %d out of range (len=%d)", idx, len(cells))
						return
					}
					c := cells[idx]
					sendClickLogical(a.chatView, c.X+c.Width/2, c.Y+c.Height/2)
					text := ""
					if a.inputEdit != nil {
						text = a.inputEdit.Text()
					}
					logf("emoji-click: clicked cell %d at (%d,%d) input=%q open=%v", idx, c.X+c.Width/2, c.Y+c.Height/2, text, a.emojiOpen)
				})
				time.Sleep(220 * time.Millisecond)
			case "chat-text-state":
				// Developer smoke-test: log painted text bubbles and current selection.
				a.mw.Synchronize(func() {
					logf("chat-text-state: selMsg=%q anchor=%d start=%d end=%d dragging=%v regions=%d", a.selMsgID, a.selAnchor, a.selStart, a.selEnd, a.selDragging, len(a.chatTextRects))
					for _, r := range a.chatTextRects {
						logf("chat-text-state: msg=%s bubble=%d,%d,%d,%d text=%d,%d,%d,%d runes=%d", r.msgID, r.bubble.X, r.bubble.Y, r.bubble.Width, r.bubble.Height, r.rect.X, r.rect.Y, r.rect.Width, r.rect.Height, r.runes)
					}
					if m := a.msgByID[a.selMsgID]; m != nil && a.selStart < a.selEnd {
						logf("chat-text-state: selected=%q", a.selectedText(m))
					}
				})
				time.Sleep(80 * time.Millisecond)
			case "chat-drag-select":
				// Developer smoke-test: drag the left button over a text bubble
				// from rune boundary <from> to <to> through real mouse messages.
				// arg: "<msgID> <fromRune> <toRune>"
				fields := strings.Fields(arg)
				a.mw.Synchronize(func() {
					if len(fields) != 3 {
						logf("chat-drag-select: want '<msgID> <fromRune> <toRune>'")
						return
					}
					msgID := fields[0]
					from, to := 0, 0
					_, _ = fmt.Sscanf(fields[1], "%d", &from)
					_, _ = fmt.Sscanf(fields[2], "%d", &to)
					var reg *chatTextRegion
					for i := range a.chatTextRects {
						if a.chatTextRects[i].msgID == msgID {
							reg = &a.chatTextRects[i]
							break
						}
					}
					if reg == nil || reg.layout == nil {
						logf("chat-drag-select: message %s has no painted text region", msgID)
						return
					}
					x1, y1 := reg.layout.runePoint(from, reg.runes)
					x2, y2 := reg.layout.runePoint(to, reg.runes)
					sx, sy := reg.rect.X+x1, reg.rect.Y+y1
					ex, ey := reg.rect.X+x2, reg.rect.Y+y2
					if to > from {
						sx++
						ex--
					} else if to < from {
						sx--
						ex++
					}
					sendMouseMsgLogical(a.chatView, win.WM_MOUSEMOVE, sx, sy, 0)
					sendMouseMsgLogical(a.chatView, win.WM_LBUTTONDOWN, sx, sy, uintptr(win.MK_LBUTTON))
					const steps = 4
					for i := 1; i <= steps; i++ {
						mx := sx + (ex-sx)*i/steps
						my := sy + (ey-sy)*i/steps
						sendMouseMsgLogical(a.chatView, win.WM_MOUSEMOVE, mx, my, uintptr(win.MK_LBUTTON))
					}
					sendMouseMsgLogical(a.chatView, win.WM_LBUTTONUP, ex, ey, 0)
					logf("chat-drag-select: msg=%s from=%d to=%d at (%d,%d)->(%d,%d) sel=%d..%d msgSel=%q", msgID, from, to, sx, sy, ex, ey, a.selStart, a.selEnd, a.selMsgID)
				})
				time.Sleep(200 * time.Millisecond)
			case "chat-double-click":
				// Developer smoke-test: two real left clicks inside a text bubble
				// within the double-click window select the whole message text.
				// arg: "<msgID>"
				msgIDArg := strings.TrimSpace(arg)
				a.mw.Synchronize(func() {
					var reg *chatTextRegion
					for i := range a.chatTextRects {
						if a.chatTextRects[i].msgID == msgIDArg {
							reg = &a.chatTextRects[i]
							break
						}
					}
					if reg == nil || reg.layout == nil {
						logf("chat-double-click: message %s has no painted text region", msgIDArg)
						return
					}
					x, y := reg.layout.runePoint(0, reg.runes)
					cx, cy := reg.rect.X+x+2, reg.rect.Y+y
					for i := 0; i < 2; i++ {
						sendMouseMsgLogical(a.chatView, win.WM_MOUSEMOVE, cx, cy, 0)
						sendMouseMsgLogical(a.chatView, win.WM_LBUTTONDOWN, cx, cy, uintptr(win.MK_LBUTTON))
						sendMouseMsgLogical(a.chatView, win.WM_LBUTTONUP, cx, cy, 0)
						time.Sleep(60 * time.Millisecond)
					}
					logf("chat-double-click: msg=%s at (%d,%d) sel=%d..%d msgSel=%q", msgIDArg, cx, cy, a.selStart, a.selEnd, a.selMsgID)
				})
				time.Sleep(200 * time.Millisecond)
			case "tray-context-menu-quit":
				// Developer smoke-test: reproduce the REAL tray context-menu exit
				// path (windowProc -> notifyIconWndProc -> TrackPopupMenuEx ->
				// action.raiseTriggered -> a.quit). The last menu item ("退出") is
				// clicked by posting mouse messages directly to the popup menu
				// window (#32768), which does not depend on desktop foreground/focus.
				a.mw.Synchronize(func() {
					var r win.RECT
					if win.GetWindowRect(a.mw.Handle(), &r) {
						win.SetCursorPos((r.Left+r.Right)/2, (r.Top+r.Bottom)/2)
					}
				})
				time.Sleep(200 * time.Millisecond)
				win.PostMessage(a.mw.Handle(), win.WM_APP, 0, uintptr(win.WM_CONTEXTMENU))
				time.Sleep(600 * time.Millisecond)
				menuHwnd := findSystemMenuWindow()
				if menuHwnd == 0 {
					logf("tray-context-menu-quit: system menu window #32768 not found")
					return
				}
				var mr win.RECT
				if !win.GetWindowRect(menuHwnd, &mr) {
					logf("tray-context-menu-quit: GetWindowRect on menu failed")
					return
				}
				// Real-click near the bottom of the popup: the last item is "退出".
				// System popup menus track hit-testing via the real cursor position,
				// so move the cursor onto the item and inject mouse_event clicks.
				w, h := mr.Right-mr.Left, mr.Bottom-mr.Top
				sx, sy := (mr.Left+mr.Right)/2, mr.Bottom-12
				win.SetCursorPos(sx, sy)
				time.Sleep(120 * time.Millisecond)
				procMouseEvent.Call(0x0002, 0, 0, 0, 0) // MOUSEEVENTF_LEFTDOWN
				time.Sleep(60 * time.Millisecond)
				procMouseEvent.Call(0x0004, 0, 0, 0, 0) // MOUSEEVENTF_LEFTUP
				logf("tray-context-menu-quit: real-clicked bottom item of %dx%d menu at screen (%d,%d)", w, h, sx, sy)
				return
			case "quit":
				a.mw.Synchronize(a.quit)
				return
			default:
				if msg, handled := a.runSettingsAutomation(cmd, arg); handled {
					if msg != "" {
						logf("%s", msg)
					}
					continue
				}
				if !a.runShotAutomation(cmd, arg, logf) {
					logf("unknown automation command: %s", line)
				}
			}
		}
	}()
}

// sendMouseMsgLogical delivers one raw mouse message at a logical (96-DPI)
// coordinate with an explicit wParam button mask. Used only by the env-gated
// automation smoke tests in debug.go.
func sendMouseMsgLogical(w walk.Window, msg uint32, x, y int, wParam uintptr) {
	if w == nil || w.Handle() == 0 {
		return
	}
	scale := float64(w.DPI()) / 96.0
	px := int(float64(x)*scale + 0.5)
	py := int(float64(y)*scale + 0.5)
	lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
	win.SendMessage(w.Handle(), msg, wParam, lp)
}

// sendClickLogical delivers a left-button click at a logical (96-DPI) widget
// coordinate using native window messages. Used only by the env-gated
// automation smoke tests in debug.go.
func sendClickLogical(w walk.Window, x, y int) {
	if w == nil || w.Handle() == 0 {
		return
	}
	scale := float64(w.DPI()) / 96.0
	px := int(float64(x)*scale + 0.5)
	py := int(float64(y)*scale + 0.5)
	lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
	win.SendMessage(w.Handle(), win.WM_MOUSEMOVE, 0, lp)
	win.SendMessage(w.Handle(), win.WM_LBUTTONDOWN, uintptr(win.MK_LBUTTON), lp)
	win.SendMessage(w.Handle(), win.WM_LBUTTONUP, 0, lp)
}

// sendClickLogicalNoMove delivers only button down/up, without the synthetic
// WM_MOUSEMOVE that sendClickLogical sends first. Used to verify that a real
// click (which may arrive without a fresh hover update) repaints highlight and
// active state immediately.
func sendClickLogicalNoMove(w walk.Window, x, y int) {
	if w == nil || w.Handle() == 0 {
		return
	}
	scale := float64(w.DPI()) / 96.0
	px := int(float64(x)*scale + 0.5)
	py := int(float64(y)*scale + 0.5)
	lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
	win.SendMessage(w.Handle(), win.WM_LBUTTONDOWN, uintptr(win.MK_LBUTTON), lp)
	win.SendMessage(w.Handle(), win.WM_LBUTTONUP, 0, lp)
}

// sendRightClickLogical delivers a right-button down/up at a logical point,
// used by row-menu automation (context menus open on right-button down).
func sendRightClickLogical(w walk.Window, x, y int) {
	if w == nil || w.Handle() == 0 {
		return
	}
	scale := float64(w.DPI()) / 96.0
	px := int(float64(x)*scale + 0.5)
	py := int(float64(y)*scale + 0.5)
	lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
	win.SendMessage(w.Handle(), win.WM_RBUTTONDOWN, uintptr(win.MK_RBUTTON), lp)
	win.SendMessage(w.Handle(), win.WM_RBUTTONUP, 0, lp)
}

func sendHoverLogical(w walk.Window, x, y int) {
	if w == nil || w.Handle() == 0 {
		return
	}
	scale := float64(w.DPI()) / 96.0
	px := int(float64(x)*scale + 0.5)
	py := int(float64(y)*scale + 0.5)
	lp := uintptr(uint32(uint16(px)) | (uint32(uint16(py)) << 16))
	win.SendMessage(w.Handle(), win.WM_MOUSEMOVE, 0, lp)
}

// clearSidebarHover moves the synthetic pointer off the rail after a scripted
// sidebar click so follow-up screenshots show the resting (non-hover) state.
func clearSidebarHover(sidebar *walk.CustomWidget) {
	if sidebar == nil || sidebar.Handle() == 0 {
		return
	}
	win.SendMessage(sidebar.Handle(), win.WM_MOUSEMOVE, 0, uintptr(uint32(1)|(uint32(1)<<16)))
}

// resetCaptureHover clears transient mouse-over highlights right before a
// scripted screenshot so the captured state does not depend on where the real
// pointer happened to rest when the automation started.
func (a *App) resetCaptureHover() {
	a.hoverSidebar = -1
	a.hoverPeer = ""
	a.hoverAddSeed = false
	a.hoverInput = 0
	a.pendingHoverRemove = ""
	a.hoverFileMsg = ""
	a.inputTooltip = ""
	for _, w := range []*walk.CustomWidget{a.sidebar, a.convList, a.chatView, a.inputBar, a.addSeedBtn} {
		if w != nil {
			_ = w.Invalidate()
		}
	}
	if a.inputBar != nil {
		_ = a.inputBar.SetToolTipText("")
	}
}

// sendTestDropFiles builds a real HDROP block (DROPFILES header + UTF-16
// double-null-terminated list) and sends WM_DROPFILES to hwnd. Automation-only.
func sendTestDropFiles(hwnd win.HWND, paths []string) bool {
	if hwnd == 0 || len(paths) == 0 {
		return false
	}
	const headerLen = 20
	buf := make([]byte, headerLen)
	binary.LittleEndian.PutUint32(buf[0:4], headerLen) // pFiles offset
	binary.LittleEndian.PutUint32(buf[16:20], 1)       // fWide
	for _, p := range paths {
		for _, u := range utf16.Encode([]rune(p)) {
			buf = append(buf, byte(u), byte(u>>8))
		}
		buf = append(buf, 0, 0)
	}
	buf = append(buf, 0, 0)
	mem, _, _ := procGlobalAlloc.Call(0x0042, uintptr(len(buf))) // GHND
	if mem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(mem)
	if ptr == 0 {
		return false
	}
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	procGlobalUnlock.Call(mem)
	win.SendMessage(hwnd, win.WM_DROPFILES, mem, 0)
	return true
}

func (a *App) dumpBounds() string {
	var sb strings.Builder
	items := []struct {
		name string
		w    interface {
			Bounds() walk.Rectangle
			ClientBounds() walk.Rectangle
		}
	}{
		{"main", a.mw}, {"sidebar", a.sidebar}, {"convPane", a.convPane},
		{"searchEdit", a.searchEdit}, {"addSeed", a.addSeedBtn}, {"convList", a.convList},
		{"chatPane", a.chatPane}, {"chatView", a.chatView}, {"inputPane", a.inputPane},
		{"inputEdit", a.inputEdit}, {"inputBar", a.inputBar},
	}
	for _, it := range items {
		if it.w == nil {
			continue
		}
		b := it.w.Bounds()
		c := it.w.ClientBounds()
		fmt.Fprintf(&sb, "%s bounds=(%d,%d,%d,%d) client=(%d,%d,%d,%d)\n", it.name, b.X, b.Y, b.Width, b.Height, c.X, c.Y, c.Width, c.Height)
	}
	return sb.String()
}

// runSettingsAutomation bridges the env-gated script goroutine to the active
// settings/profile dialog's closure state (the profile dialog installs the same
// hook for its profile-* commands). Synchronize() only queues work, so wait for
// the UI thread to finish the command and return its log line.
func (a *App) runSettingsAutomation(cmd, arg string) (msg string, handled bool) {
	if a == nil || a.mw == nil {
		return "", false
	}
	done := make(chan struct{})
	a.mw.Synchronize(func() {
		if a.settingsAuto != nil {
			msg, handled = a.settingsAuto(cmd, arg)
		}
		close(done)
	})
	select {
	case <-done:
		return msg, handled
	case <-time.After(1500 * time.Millisecond):
		return "settings automation timeout: " + cmd, true
	}
}

// Quit requests application exit from any goroutine.
func (a *App) Quit() {
	if a.mw != nil {
		a.mw.Synchronize(a.quit)
	}
}
