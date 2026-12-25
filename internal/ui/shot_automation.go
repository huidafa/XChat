package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"os"
	"strings"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Developer-only screenshot automation commands, reachable from the existing
// QINGCHAT_UI_SCRIPT / QINGCHAT_UI_SCRIPT_FILE hook. They exercise the same
// native window messages and toolbar hit-testing a human uses; nothing here is
// reachable without the environment variable.

func shotLP(x, y int) uintptr {
	return uintptr(uint16(x)) | uintptr(uint16(y))<<16
}

// shotSync runs fn on the walk UI thread and waits for completion. walk's
// Window.Synchronize is intentionally fire-and-forget (it posts a message), so
// automation needs this tiny channel-backed wrapper before it reads state or
// logs results.
func (a *App) shotSync(fn func()) bool {
	done := make(chan struct{})
	a.mw.Synchronize(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return true
	case <-time.After(6 * time.Second):
		return false
	}
}

func (a *App) shotAutomationStateLocked() string {
	if a.shot == nil {
		return fmt.Sprintf("active=false outcome=%s path=%q reason=%s error=%q", a.lastShotOutcome, a.lastShotPath, a.lastShotReason, a.lastShotError)
	}
	s := a.shot
	phase := "idle"
	switch s.phase {
	case shotPhaseSelecting:
		phase = "selecting"
	case shotPhaseSelected:
		phase = "selected"
	}
	sel := "-"
	if !s.sel.Empty() {
		sel = fmt.Sprintf("%d,%d,%d,%d", s.sel.Min.X, s.sel.Min.Y, s.sel.Dx(), s.sel.Dy())
	}
	method := ""
	if s.presenter != nil {
		method = s.presenter.method
	}
	visible := s.hwnd != 0 && win.IsWindowVisible(s.hwnd)
	return fmt.Sprintf("active=true phase=%s sel=%s tool=%s color=%d annotations=%d editing=%v hover=%q modal=%v editingRect=%v paints=%d present=%q failures=%d visible=%v",
		phase, sel, s.tool, s.colorIdx, len(s.annotations), s.editing, s.hoverBtn, s.modal, s.editRect,
		s.paintCount, method, s.presentFailures, visible)
}

func (a *App) shotAutomationState() string {
	out := ""
	a.shotSync(func() { out = a.shotAutomationStateLocked() })
	return out
}

// shotDragMessagesLocked sends one real left-button drag to the overlay. It
// must be called on the UI thread so SendMessage re-enters the overlay WndProc
// directly and state is consistent on return.
func (a *App) shotDragMessagesLocked(from, to image.Point, steps int) bool {
	return a.shotDragPathMessagesLocked([]image.Point{from, to}, steps)
}

// shotDragPathMessagesLocked drives a multi-point left-button drag (used for
// curvy freehand/mosaic verification). The first point receives LBUTTONDOWN,
// each following segment is interpolated, and the final point gets LBUTTONUP.
func (a *App) shotDragPathMessagesLocked(points []image.Point, steps int) bool {
	s := a.shot
	if s == nil || s.hwnd == 0 || len(points) == 0 {
		return false
	}
	hwnd := s.hwnd
	if steps < 1 {
		steps = 1
	}
	first := points[0]
	win.SendMessage(hwnd, win.WM_MOUSEMOVE, 0, shotLP(first.X, first.Y))
	win.SendMessage(hwnd, win.WM_LBUTTONDOWN, 0x0001, shotLP(first.X, first.Y))
	for pi := 1; pi < len(points); pi++ {
		from, to := points[pi-1], points[pi]
		for i := 1; i <= steps; i++ {
			if a.shot == nil || a.shot.hwnd != hwnd {
				return true
			}
			t := float64(i) / float64(steps)
			x := int(float64(from.X) + (float64(to.X)-float64(from.X))*t + 0.5)
			y := int(float64(from.Y) + (float64(to.Y)-float64(from.Y))*t + 0.5)
			win.SendMessage(hwnd, win.WM_MOUSEMOVE, 0x0001, shotLP(x, y))
		}
	}
	last := points[len(points)-1]
	if a.shot != nil && a.shot.hwnd == hwnd {
		win.SendMessage(hwnd, win.WM_LBUTTONUP, 0, shotLP(last.X, last.Y))
	}
	return true
}

func (a *App) shotClickPointLocked(x, y int) bool {
	s := a.shot
	if s == nil || s.hwnd == 0 {
		return false
	}
	hwnd := s.hwnd
	lp := shotLP(x, y)
	win.SendMessage(hwnd, win.WM_MOUSEMOVE, 0, lp)
	win.SendMessage(hwnd, win.WM_LBUTTONDOWN, 0x0001, lp)
	if a.shot != nil && a.shot.hwnd == hwnd {
		win.SendMessage(hwnd, win.WM_LBUTTONUP, 0, lp)
	}
	return true
}

func (a *App) shotClickToolbarLocked(id string, logf func(string, ...any)) bool {
	s := a.shot
	if s == nil || s.hwnd == 0 {
		logf("shot toolbar: no active overlay")
		return false
	}
	if s.toolbar == nil {
		logf("shot toolbar: no toolbar in current phase")
		return false
	}
	it := s.toolbar.item(id)
	if it == nil {
		logf("shot toolbar: item %q not found", id)
		return false
	}
	cx := it.Rect.Min.X + it.Rect.Dx()/2
	cy := it.Rect.Min.Y + it.Rect.Dy()/2
	hwnd := s.hwnd
	lp := shotLP(cx, cy)
	win.SendMessage(hwnd, win.WM_MOUSEMOVE, 0, lp)
	win.SendMessage(hwnd, win.WM_LBUTTONDOWN, 0x0001, lp)
	if a.shot != nil && a.shot.hwnd == hwnd {
		win.SendMessage(hwnd, win.WM_LBUTTONUP, 0, lp)
	}
	logf("shot toolbar: clicked %s at (%d,%d)", id, cx, cy)
	return true
}

func (a *App) shotSendKeyToOverlayLocked(vk int) bool {
	s := a.shot
	if s == nil || s.hwnd == 0 {
		return false
	}
	hwnd := s.hwnd
	win.SendMessage(hwnd, win.WM_KEYDOWN, uintptr(vk), 0)
	if a.shot != nil && a.shot.hwnd == hwnd {
		win.SendMessage(hwnd, win.WM_KEYUP, uintptr(vk), 0)
	}
	return true
}

func (a *App) shotSnapshot(path string, logf func(string, ...any)) {
	a.shotSync(func() {
		s := a.shot
		if s == nil || s.hwnd == 0 {
			return
		}
		s.hoverBtn = ""
		s.invalidate()
		win.SetWindowPos(s.hwnd, win.HWND_TOPMOST, 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW)
		win.UpdateWindow(s.hwnd)
	})
	time.Sleep(140 * time.Millisecond)
	var img *image.RGBA
	var err error
	a.shotSync(func() {
		if s := a.shot; s != nil && s.hwnd != 0 {
			img, err = captureWindow(s.hwnd)
		}
	})
	if img == nil {
		logf("shot-snapshot: no active overlay or capture failed")
		return
	}
	if err != nil {
		logf("shot-snapshot error: %v", err)
		return
	}
	if err := savePNG(path, img); err != nil {
		logf("shot-snapshot save error: %v", err)
		return
	}
	logf("shot-snapshot saved: %s dims=%dx%d", path, img.Rect.Dx(), img.Rect.Dy())
}

func (a *App) shotAutomationSave(arg string, logf func(string, ...any)) {
	var (
		saved    string
		savedErr error
		closed   bool
	)
	a.shotSync(func() {
		s := a.shot
		if s == nil {
			savedErr = fmt.Errorf("no active overlay")
			return
		}
		s.commitTextEdit()
		img, err := s.renderFinalImage()
		if err != nil {
			savedErr = err
			return
		}
		path := strings.TrimSpace(arg)
		if path == "" {
			dir := a.shotDir()
			if err := os.MkdirAll(dir, 0o755); err != nil {
				savedErr = err
				return
			}
			path = shotUniquePath(dir, time.Now())
		}
		path = shotEnsurePNGExt(path)
		if err := saveShotPNG(path, img); err != nil {
			savedErr = err
			return
		}
		saved = path
		s.lastSavedPath = path
		s.outcome = "saved"
		s.closeReason = "save-automation"
		a.recordShotResult("saved", path, "save-automation", nil)
		s.finishClose(s.shouldActivateMainOnDismiss())
		closed = true
	})
	if savedErr != nil {
		logf("shot-save error: %v", savedErr)
		return
	}
	if saved == "" {
		logf("shot-save: nothing saved")
		return
	}
	st, _ := os.Stat(saved)
	size := int64(0)
	if st != nil {
		size = st.Size()
	}
	logf("shot-save: saved %s bytes=%d closed=%v sha256=%s", saved, size, closed, shotFileSHA256(saved))
}

func shotFileSHA256(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// runShotAutomation is called from debug.go for commands it does not handle
// itself. It reports whether cmd belonged to the screenshot namespace.
func (a *App) runShotAutomation(cmd, arg string, logf func(string, ...any)) bool {
	switch cmd {
	case "shot-start":
		started := false
		a.shotSync(func() { started = a.startScreenshotShot("automation") })
		logf("shot-start: started=%v", started)
		if started {
			time.Sleep(420 * time.Millisecond)
		}
		return true
	case "shot-entry":
		// Exercise the actual composer screenshot button hit-test + click path.
		ok := false
		started := false
		a.shotSync(func() {
			if a.selectedPeer == "" {
				logf("shot-entry: no selected peer (button is disabled)")
				return
			}
			r := a.inputShotRect()
			before := a.shot
			sendClickLogical(a.inputBar, r.X+r.Width/2, r.Y+r.Height/2)
			started = a.shot != nil && a.shot != before
			ok = true
		})
		logf("shot-entry: clicked=%v started=%v", ok, started)
		if started {
			time.Sleep(500 * time.Millisecond)
			logf("shot-entry state: %s", a.shotAutomationState())
		}
		return true
	case "shot-entry-hover":
		a.shotSync(func() {
			r := a.inputShotRect()
			dpi := a.inputBar.DPI()
			if dpi <= 0 {
				dpi = 96
			}
			px := int(float64(r.X+r.Width/2)*float64(dpi)/96.0 + 0.5)
			py := int(float64(r.Y+r.Height/2)*float64(dpi)/96.0 + 0.5)
			win.SendMessage(a.inputBar.Handle(), win.WM_MOUSEMOVE, 0, shotLP(px, py))
			logf("shot-entry-hover: hoverInput=%d tooltip=%q expected=%q", a.hoverInput, a.inputBar.ToolTipText(), a.shotHotkeyTooltip())
		})
		return true
	case "shot-hotkey":
		a.shotSync(func() {
			win.PostMessage(a.mw.Handle(), win.WM_HOTKEY, uintptr(shotHotkeyIDAltA), 0)
		})
		time.Sleep(520 * time.Millisecond)
		logf("shot-hotkey: posted WM_HOTKEY; %s", a.shotAutomationState())
		return true
	case "shot-select":
		var x, y, w, h int
		if _, err := fmt.Sscanf(strings.ReplaceAll(arg, ",", " "), "%d %d %d %d", &x, &y, &w, &h); err != nil {
			logf("shot-select: usage x y w h")
			return true
		}
		ok := false
		a.shotSync(func() {
			if a.shot == nil {
				return
			}
			from := image.Pt(x, y)
			to := image.Pt(x+w-1, y+h-1)
			ok = a.shotDragMessagesLocked(from, to, 18)
		})
		time.Sleep(160 * time.Millisecond)
		logf("shot-select: dragged=%v %s", ok, a.shotAutomationState())
		return true
	case "shot-drag":
		var x1, y1, x2, y2 int
		if _, err := fmt.Sscanf(strings.ReplaceAll(arg, ",", " "), "%d %d %d %d", &x1, &y1, &x2, &y2); err != nil {
			logf("shot-drag: usage x1 y1 x2 y2")
			return true
		}
		ok := false
		a.shotSync(func() {
			ok = a.shotDragMessagesLocked(image.Pt(x1, y1), image.Pt(x2, y2), 20)
		})
		time.Sleep(140 * time.Millisecond)
		logf("shot-drag: dragged=%v %s", ok, a.shotAutomationState())
		return true
	case "shot-draw-path":
		fields := strings.Fields(strings.ReplaceAll(arg, ",", " "))
		if len(fields) < 4 || len(fields)%2 != 0 {
			logf("shot-draw-path: usage x1 y1 x2 y2 [x3 y3 ...]")
			return true
		}
		pts := make([]image.Point, 0, len(fields)/2)
		for i := 0; i+1 < len(fields); i += 2 {
			var x, y int
			if _, err := fmt.Sscanf(fields[i], "%d", &x); err != nil {
				logf("shot-draw-path: invalid x %q", fields[i])
				return true
			}
			if _, err := fmt.Sscanf(fields[i+1], "%d", &y); err != nil {
				logf("shot-draw-path: invalid y %q", fields[i+1])
				return true
			}
			pts = append(pts, image.Pt(x, y))
		}
		ok := false
		a.shotSync(func() { ok = a.shotDragPathMessagesLocked(pts, 8) })
		time.Sleep(150 * time.Millisecond)
		logf("shot-draw-path: points=%d ok=%v %s", len(pts), ok, a.shotAutomationState())
		return true
	case "shot-click":
		var x, y int
		if _, err := fmt.Sscanf(strings.ReplaceAll(arg, ",", " "), "%d %d", &x, &y); err != nil {
			logf("shot-click: usage x y")
			return true
		}
		a.shotSync(func() { a.shotClickPointLocked(x, y) })
		time.Sleep(180 * time.Millisecond)
		logf("shot-click: %s", a.shotAutomationState())
		return true
	case "shot-dblclick":
		var x, y int
		if _, err := fmt.Sscanf(strings.ReplaceAll(arg, ",", " "), "%d %d", &x, &y); err != nil {
			logf("shot-dblclick: usage x y")
			return true
		}
		a.shotSync(func() {
			s := a.shot
			if s == nil || s.hwnd == 0 {
				return
			}
			hwnd := s.hwnd
			lp := shotLP(x, y)
			win.SendMessage(hwnd, win.WM_MOUSEMOVE, 0, lp)
			win.SendMessage(hwnd, win.WM_LBUTTONDOWN, 0x0001, lp)
			win.SendMessage(hwnd, win.WM_LBUTTONUP, 0, lp)
			if a.shot != nil && a.shot.hwnd == hwnd {
				win.SendMessage(hwnd, win.WM_LBUTTONDBLCLK, 0x0001, lp)
			}
			if a.shot != nil && a.shot.hwnd == hwnd {
				win.SendMessage(hwnd, win.WM_LBUTTONUP, 0, lp)
			}
		})
		time.Sleep(500 * time.Millisecond)
		logf("shot-dblclick: %s", a.shotAutomationState())
		return true
	case "shot-tool":
		id := strings.TrimSpace(arg)
		if id != "" && !strings.HasPrefix(id, "tool-") {
			id = "tool-" + id
		}
		a.shotSync(func() { a.shotClickToolbarLocked(id, logf) })
		time.Sleep(120 * time.Millisecond)
		logf("shot-tool: %s", a.shotAutomationState())
		return true
	case "shot-color":
		id := strings.TrimSpace(arg)
		if id != "" && id[0] >= '0' && id[0] <= '9' {
			idx := 0
			_, _ = fmt.Sscanf(id, "%d", &idx)
			if idx >= 0 && idx < len(shotPalette) {
				id = shotPalette[idx].ID
			}
		}
		if id != "" && !strings.HasPrefix(id, "color-") {
			id = "color-" + id
		}
		a.shotSync(func() { a.shotClickToolbarLocked(id, logf) })
		time.Sleep(120 * time.Millisecond)
		logf("shot-color: %s", a.shotAutomationState())
		return true
	case "shot-undo":
		a.shotSync(func() { a.shotClickToolbarLocked("undo", logf) })
		time.Sleep(140 * time.Millisecond)
		logf("shot-undo: %s", a.shotAutomationState())
		return true
	case "shot-text":
		var msg string
		a.shotSync(func() {
			s := a.shot
			if s == nil {
				msg = "no active overlay"
				return
			}
			if s.edit == 0 {
				msg = "no active text edit"
				return
			}
			text := []rune(arg)
			if len(text) > 200 {
				text = text[:200]
			}
			ptr, err := windows.UTF16PtrFromString(string(text))
			if err != nil {
				msg = err.Error()
				return
			}
			win.SendMessage(s.edit, win.WM_SETTEXT, 0, uintptr(unsafe.Pointer(ptr)))
			win.SendMessage(s.edit, win.WM_KEYDOWN, uintptr(win.VK_RETURN), 0)
			msg = "set text and sent Enter"
		})
		time.Sleep(200 * time.Millisecond)
		logf("shot-text: %s; %s", msg, a.shotAutomationState())
		return true
	case "shot-settext":
		// Set the active EDIT's text without pressing Enter; used to verify
		// blur-to-commit and Esc-in-edit semantics with real window messages.
		var msg string
		a.shotSync(func() {
			s := a.shot
			if s == nil {
				msg = "no active overlay"
				return
			}
			if s.edit == 0 {
				msg = "no active text edit"
				return
			}
			text := []rune(arg)
			if len(text) > 200 {
				text = text[:200]
			}
			ptr, err := windows.UTF16PtrFromString(string(text))
			if err != nil {
				msg = err.Error()
				return
			}
			win.SendMessage(s.edit, win.WM_SETTEXT, 0, uintptr(unsafe.Pointer(ptr)))
			msg = "text set without Enter"
		})
		time.Sleep(140 * time.Millisecond)
		logf("shot-settext: %s; %s", msg, a.shotAutomationState())
		return true
	case "shot-copy":
		a.shotSync(func() { a.shotClickToolbarLocked("copy", logf) })
		time.Sleep(320 * time.Millisecond)
		report := shotClipboardReport()
		logf("shot-copy: %s clipboard: %s", a.shotAutomationState(), report)
		return true
	case "shot-save":
		a.shotAutomationSave(arg, logf)
		time.Sleep(180 * time.Millisecond)
		logf("shot-save state: %s", a.shotAutomationState())
		return true
	case "shot-save-dialog":
		// Open the real native Save dialog via a queued toolbar click. The
		// automation script can then inspect/close the dialog from outside.
		var hwnd win.HWND
		var lp uintptr
		a.shotSync(func() {
			s := a.shot
			if s == nil || s.toolbar == nil {
				return
			}
			it := s.toolbar.item("save")
			if it == nil {
				return
			}
			hwnd = s.hwnd
			lp = shotLP(it.Rect.Min.X+it.Rect.Dx()/2, it.Rect.Min.Y+it.Rect.Dy()/2)
		})
		if hwnd != 0 {
			win.PostMessage(hwnd, win.WM_MOUSEMOVE, 0, lp)
			win.PostMessage(hwnd, win.WM_LBUTTONDOWN, 0x0001, lp)
			win.PostMessage(hwnd, win.WM_LBUTTONUP, 0, lp)
		}
		time.Sleep(750 * time.Millisecond)
		logf("shot-save-dialog: requested; %s", a.shotAutomationState())
		return true
	case "shot-finish":
		if strings.TrimSpace(arg) == "button" {
			a.shotSync(func() { a.shotClickToolbarLocked("send", logf) })
		} else {
			a.shotSync(func() { a.shotSendKeyToOverlayLocked(win.VK_RETURN) })
		}
		time.Sleep(650 * time.Millisecond)
		logf("shot-finish: %s", a.shotAutomationState())
		return true
	case "shot-cancel":
		a.shotSync(func() {
			s := a.shot
			if s == nil || s.hwnd == 0 {
				return
			}
			if strings.TrimSpace(arg) == "right" {
				cx, cy := s.fullW/2, s.fullH/2
				if !s.sel.Empty() {
					cx = s.sel.Min.X + s.sel.Dx()/2
					cy = s.sel.Min.Y + s.sel.Dy()/2
				}
				hwnd := s.hwnd
				win.SendMessage(hwnd, win.WM_RBUTTONDOWN, 0, shotLP(cx, cy))
				if a.shot != nil && a.shot.hwnd == hwnd {
					win.SendMessage(hwnd, win.WM_RBUTTONUP, 0, shotLP(cx, cy))
				}
				return
			}
			if s.editing && s.edit != 0 {
				win.SendMessage(s.edit, win.WM_KEYDOWN, uintptr(win.VK_ESCAPE), 0)
			} else {
				a.shotSendKeyToOverlayLocked(win.VK_ESCAPE)
			}
		})
		time.Sleep(280 * time.Millisecond)
		logf("shot-cancel: %s", a.shotAutomationState())
		return true
	case "shot-resize":
		fields := strings.Fields(strings.ReplaceAll(arg, ",", " "))
		if len(fields) != 3 {
			logf("shot-resize: usage handle x y")
			return true
		}
		handle := fields[0]
		var tx, ty int
		_, _ = fmt.Sscanf(fields[1], "%d", &tx)
		_, _ = fmt.Sscanf(fields[2], "%d", &ty)
		ok := false
		a.shotSync(func() {
			s := a.shot
			if s == nil || s.sel.Empty() {
				return
			}
			var from image.Point
			found := false
			for _, hp := range shotHandlePoints(s.sel) {
				if hp.ID == handle {
					from = hp.At
					found = true
					break
				}
			}
			if !found {
				logf("shot-resize: unknown handle %q", handle)
				return
			}
			ok = a.shotDragMessagesLocked(from, image.Pt(tx, ty), 12)
		})
		time.Sleep(160 * time.Millisecond)
		logf("shot-resize: ok=%v %s", ok, a.shotAutomationState())
		return true
	case "shot-status":
		logf("shot-status: %s", a.shotAutomationState())
		return true
	case "shot-snapshot":
		if strings.TrimSpace(arg) == "" {
			logf("shot-snapshot: usage <png path>")
			return true
		}
		a.shotSnapshot(arg, logf)
		return true
	case "shot-debug-paths":
		logf("shot-debug-paths: dir=%s last=%s", a.shotDir(), a.lastShotPath)
		return true
	}
	return false
}
