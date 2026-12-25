package ui

import (
	"image"
	"image/color"
	"log/slog"
	"math"
	"strings"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

type shotPhase int

const (
	shotPhaseIdle shotPhase = iota
	shotPhaseSelecting
	shotPhaseSelected
)

type shotDragKind int

const (
	shotDragNone shotDragKind = iota
	shotDragSelect
	shotDragResize
	shotDragDraw
	shotDragTextPending
	shotDragReselectPending
)

var (
	procShotCreateFontW      = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateFontW")
	procShotCreateSolidBrush = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush")
)

// shotSession owns one screenshot overlay session. It is created on the UI
// thread (walk's message loop), shows a full-virtual-desktop topmost tool
// window containing a frozen screenshot, runs the select → annotate → send
// state machine, and restores the main window when done.
type shotSession struct {
	app  *App
	hwnd win.HWND

	// Frozen desktop and geometry (all physical pixels).
	screen                 *image.RGBA
	vsX, vsY, fullW, fullH int
	dpi                    int
	scale                  float64
	minSel                 int
	theme                  shotTheme

	// Desktop capture scene.
	phase       shotPhase
	sel         image.Rectangle
	annotations []*shotAnnotation
	draft       *shotAnnotation
	tool        shotTool
	colorIdx    int
	hoverBtn    string
	toolbar     *shotToolbar
	badgeRect   image.Rectangle

	// Pointer interaction.
	dragKind       shotDragKind
	mouseDown      bool
	dragStart      image.Point
	dragCurrent    image.Point
	resizeHandle   string
	resizeBaseSel  image.Rectangle
	resizeBaseAnns []*shotAnnotation

	// Native single-line text EDIT child.
	edit        win.HWND
	editing     bool
	editAt      image.Point // overlay client coords of the annotation anchor
	editRect    image.Rectangle
	editFont    win.HGDIOBJ
	editBrush   win.HGDIOBJ
	editOldProc uintptr
	editBg      color.NRGBA
	editFg      color.NRGBA

	// Lifecycle and main-window restoration.
	closing           bool
	modal             bool
	busy              bool
	windowReady       bool
	wasVisible        bool
	mainWasForeground bool
	prevForeground    win.HWND
	prevFocus         win.HWND
	openedAt          time.Time
	origin            string
	peerID            string
	outcome           string
	closeReason       string
	lastSavedPath     string
	lastSentPath      string
	lastError         string

	// Off-screen frame + DIB presenter.
	paintBuf  *image.RGBA
	presenter *shotPresenter

	// Presentation diagnostics (first-frame logging / automation state).
	firstPaintLogged bool
	presentFailures  int
	paintCount       int
}

func shotAppPeerAvailable(a *App, id string) bool {
	if a == nil || id == "" {
		return false
	}
	if p, ok := a.peerByID[id]; ok && p.ID != "" {
		return true
	}
	if a.svc != nil {
		if p, ok := a.svc.Store().Contact(id); ok && p.ID != "" {
			return true
		}
	}
	return false
}

// startScreenshotShot is the single entry point for the composer button, the
// Alt+A hotkey and the developer automation hook. It must run on the UI
// thread. No screenshot is attempted without a selected friend, matching
// WeChat's "select a chat first" flow.
func (a *App) startScreenshotShot(origin string) bool {
	if a == nil || a.quitting.Load() || a.mw == nil {
		return false
	}
	if a.shot != nil {
		a.shot.reactivate()
		return false
	}
	if a.activeDialog != nil {
		slog.Info("screenshot skipped: dialog open", "origin", origin)
		return false
	}
	if a.selectedPeer == "" || !shotAppPeerAvailable(a, a.selectedPeer) {
		if origin == "hotkey" || origin == "automation" {
			a.showMainWindow()
		}
		a.notifyShotHint("截图", "请先选择一位好友，再截图发送。")
		slog.Info("screenshot skipped: no conversation selected", "origin", origin)
		return false
	}
	if err := ensureShotWindowClass(); err != nil {
		slog.Warn("screenshot unavailable: overlay class", "err", err)
		a.notifyShotHint("截图不可用", "暂时无法创建截图窗口，请稍后重试。")
		return false
	}

	vsX := int(win.GetSystemMetrics(win.SM_XVIRTUALSCREEN))
	vsY := int(win.GetSystemMetrics(win.SM_YVIRTUALSCREEN))
	fullW := int(win.GetSystemMetrics(win.SM_CXVIRTUALSCREEN))
	fullH := int(win.GetSystemMetrics(win.SM_CYVIRTUALSCREEN))
	if fullW < 16 || fullH < 16 {
		slog.Warn("screenshot failed: empty virtual desktop")
		a.notifyShotHint("截图失败", "暂时无法读取桌面尺寸，请稍后重试。")
		return false
	}
	img, err := captureScreenRect(win.RECT{Left: int32(vsX), Top: int32(vsY), Right: int32(vsX + fullW), Bottom: int32(vsY + fullH)}, fullW, fullH)
	if err != nil {
		slog.Warn("screenshot capture failed", "err", err)
		a.notifyShotHint("截图失败", "暂时无法截取当前桌面，请检查显示状态后重试。")
		return false
	}

	s := &shotSession{
		app:            a,
		screen:         img,
		vsX:            vsX,
		vsY:            vsY,
		fullW:          fullW,
		fullH:          fullH,
		dpi:            96,
		scale:          1,
		minSel:         8,
		theme:          newShotTheme(),
		phase:          shotPhaseIdle,
		tool:           shotToolRect,
		openedAt:       time.Now(),
		origin:         origin,
		peerID:         a.selectedPeer,
		wasVisible:     a.mw.Visible(),
		prevForeground: win.GetForegroundWindow(),
		prevFocus:      win.GetFocus(),
	}
	if dpi := int(win.GetDpiForWindow(a.mw.Handle())); dpi >= 72 && dpi <= 480 {
		s.dpi = dpi
	}
	s.scale = float64(s.dpi) / 96.0
	if s.scale < 0.75 {
		s.scale = 0.75
	}
	s.minSel = shotRound(shotMinSelectionLog * s.scale)
	if s.minSel < 8 {
		s.minSel = 8
	}
	if s.prevForeground != 0 && (s.prevForeground == a.mw.Handle() || win.GetAncestor(s.prevForeground, win.GA_ROOT) == a.mw.Handle()) {
		s.mainWasForeground = true
	}
	s.paintBuf = image.NewRGBA(image.Rect(0, 0, fullW, fullH))
	s.presenter = newShotPresenter(fullW, fullH)

	a.resetCaptureHover()
	a.shot = s
	shotCurrent = s
	if err := s.createWindow(); err != nil {
		shotCurrent = nil
		a.shot = nil
		s.screen = nil
		s.paintBuf = nil
		if s.presenter != nil {
			s.presenter.close()
		}
		s.presenter = nil
		slog.Warn("screenshot overlay create failed", "err", err)
		a.notifyShotHint("截图失败", "暂时无法打开截图窗口，请稍后重试。")
		return false
	}
	slog.Info("screenshot started", "origin", origin, "peer", s.peerID, "screen", []int{fullW, fullH}, "dpi", s.dpi)
	return true
}

func (s *shotSession) createWindow() error {
	hInst := win.GetModuleHandle(nil)
	className, err := windows.UTF16PtrFromString(shotWindowClass)
	if err != nil {
		return err
	}
	title, _ := windows.UTF16PtrFromString("XChat 截图")
	hwnd := win.CreateWindowEx(
		win.WS_EX_TOPMOST|win.WS_EX_TOOLWINDOW,
		className, title,
		win.WS_POPUP|win.WS_CLIPCHILDREN|win.WS_VISIBLE,
		int32(s.vsX), int32(s.vsY), int32(s.fullW), int32(s.fullH),
		0, 0, win.HINSTANCE(hInst), nil,
	)
	if hwnd == 0 {
		return errShotWindowCreate
	}
	if s.hwnd == 0 {
		s.hwnd = hwnd
	}
	win.SetWindowPos(hwnd, win.HWND_TOPMOST, int32(s.vsX), int32(s.vsY), int32(s.fullW), int32(s.fullH), win.SWP_SHOWWINDOW)
	win.ShowWindow(hwnd, win.SW_SHOW)
	win.BringWindowToTop(hwnd)
	win.SetForegroundWindow(hwnd)
	win.SetFocus(hwnd)
	// Force the first visible frame. Do not rely on ShowWindow alone having
	// marked the fresh client area dirty (it did not on Windows 10 / Server
	// 2022, leaving the interactive overlay invisible); then queue one more
	// repaint for after the message loop regains control.
	win.InvalidateRect(hwnd, nil, true)
	win.UpdateWindow(hwnd)
	win.PostMessage(hwnd, shotMsgRefresh, 0, 0)
	slog.Info("screenshot overlay shown", "visible", win.IsWindowVisible(hwnd),
		"foreground", win.GetForegroundWindow() == hwnd, "rect", []int{s.vsX, s.vsY, s.fullW, s.fullH})
	s.openedAt = time.Now()
	return nil
}

var errShotWindowCreate = &shotError{"CreateWindowEx failed"}

type shotError struct{ msg string }

func (e *shotError) Error() string { return e.msg }

// reactivate brings an already-open overlay back to the foreground (for
// example when Alt+A is pressed again after Alt+Tab). Esc still cancels it.
func (s *shotSession) reactivate() {
	if s == nil || s.hwnd == 0 || s.closing {
		return
	}
	win.SetWindowPos(s.hwnd, win.HWND_TOPMOST, int32(s.vsX), int32(s.vsY), int32(s.fullW), int32(s.fullH), 0)
	win.ShowWindow(s.hwnd, win.SW_SHOW)
	win.SetForegroundWindow(s.hwnd)
	win.BringWindowToTop(s.hwnd)
	if s.edit != 0 {
		win.SetFocus(s.edit)
	} else {
		win.SetFocus(s.hwnd)
	}
	s.invalidate()
}

func (s *shotSession) onMouseMove(p image.Point) {
	if s.closing || s.busy {
		return
	}
	if s.phase == shotPhaseSelected && s.toolbar != nil && !s.editing {
		hover := ""
		if it := s.toolbar.hit(p); it != nil {
			hover = it.ID
		}
		if hover != s.hoverBtn {
			s.hoverBtn = hover
			s.invalidate()
		}
	} else if s.hoverBtn != "" {
		s.hoverBtn = ""
		s.invalidate()
	}
	s.applyCursor(p)
	if !s.mouseDown {
		return
	}
	switch s.dragKind {
	case shotDragSelect:
		cur := s.clampPoint(p)
		s.sel = shotNormalizeRect(s.dragStart, cur)
		s.dragCurrent = cur
		s.invalidate()
	case shotDragResize:
		newSel := shotResizedSelection(s.resizeBaseSel, s.resizeHandle, p, s.fullW, s.fullH, s.minSel)
		if newSel == s.sel {
			return
		}
		dx := newSel.Min.X - s.resizeBaseSel.Min.X
		dy := newSel.Min.Y - s.resizeBaseSel.Min.Y
		s.sel = newSel
		s.annotations = shotShiftAnnotations(s.resizeBaseAnns, dx, dy)
		s.toolbar = shotToolbarLayout(s.sel, s.fullW, s.fullH, s.scale)
		s.invalidate()
	case shotDragDraw:
		s.updateDraftDrag(p)
		s.invalidate()
	case shotDragTextPending, shotDragReselectPending:
		if s.dragKind == shotDragReselectPending && shotDist(s.dragStart, s.clampPoint(p)) >= 3*s.scale {
			// Dragging in the dimmed area starts a brand-new selection and
			// discards the previous marks only once the drag really begins.
			s.phase = shotPhaseSelecting
			s.annotations = nil
			s.draft = nil
			s.toolbar = nil
			s.hoverBtn = ""
			s.dragKind = shotDragSelect
			s.sel = shotNormalizeRect(s.dragStart, s.clampPoint(p))
			s.dragCurrent = s.clampPoint(p)
			s.invalidate()
		}
	}
}

func (s *shotSession) clampPoint(p image.Point) image.Point {
	if s.fullW < 1 || s.fullH < 1 {
		return image.Point{}
	}
	return image.Pt(shotClampInt(p.X, 0, s.fullW-1), shotClampInt(p.Y, 0, s.fullH-1))
}

func (s *shotSession) localPoint(p image.Point) image.Point {
	if s.sel.Empty() {
		return image.Point{}
	}
	return image.Pt(shotClampInt(p.X-s.sel.Min.X, 0, s.sel.Dx()-1), shotClampInt(p.Y-s.sel.Min.Y, 0, s.sel.Dy()-1))
}

func (s *shotSession) shapeStroke() float64 {
	return math.Max(2.2, 3.0*s.scale)
}

func (s *shotSession) brushStroke() float64 {
	return math.Max(2.6, 3.6*s.scale)
}

func (s *shotSession) textFontPx() int {
	return s.fontPx(20)
}

func (s *shotSession) mosaicBlockPx() int {
	b := shotRound(14 * s.scale)
	if b < 10 {
		b = 10
	}
	return b
}

func (s *shotSession) currentColor() color.NRGBA {
	idx := shotClampInt(s.colorIdx, 0, len(shotPalette)-1)
	return shotPalette[idx].Color
}

func (s *shotSession) resizeHandleAt(p image.Point) string {
	if s.phase != shotPhaseSelected {
		return ""
	}
	return shotResizeHandleAt(s.sel, p, s.scale)
}

func (s *shotSession) updateDraftDrag(p image.Point) {
	if s.draft == nil || s.sel.Empty() {
		return
	}
	lp := s.localPoint(p)
	switch s.draft.Kind {
	case shotToolRect, shotToolEllipse, shotToolArrow:
		if len(s.draft.Points) >= 2 {
			s.draft.Points[1] = lp
		}
	case shotToolBrush:
		step := math.Max(1.4, 1.8*s.scale)
		if len(s.draft.Points) == 0 || shotDist(s.draft.Points[len(s.draft.Points)-1], lp) >= step {
			s.draft.Points = append(s.draft.Points, lp)
		}
	case shotToolMosaic:
		step := math.Max(2.2, 2.8*s.scale)
		if len(s.draft.Points) == 0 || shotDist(s.draft.Points[len(s.draft.Points)-1], lp) >= step {
			s.draft.Points = append(s.draft.Points, lp)
		}
	}
}

func (s *shotSession) onLeftDown(p image.Point) {
	if s.closing || s.busy || s.modal {
		return
	}
	if s.editing {
		// Clicking the painted overlay (outside the native EDIT) commits the
		// text first, then processes the click normally.
		s.commitTextEdit()
	}
	switch s.phase {
	case shotPhaseIdle:
		start := s.clampPoint(p)
		s.dragKind = shotDragSelect
		s.dragStart = start
		s.dragCurrent = start
		s.sel = shotNormalizeRect(start, start)
		s.phase = shotPhaseSelecting
		s.annotations = nil
		s.draft = nil
		s.toolbar = nil
		s.hoverBtn = ""
		s.mouseDown = true
		win.SetCapture(s.hwnd)
		s.invalidate()
	case shotPhaseSelecting:
		// A new drag while the previous capture is still active is ignored.
	case shotPhaseSelected:
		if s.toolbar == nil {
			s.toolbar = shotToolbarLayout(s.sel, s.fullW, s.fullH, s.scale)
		}
		if it := s.toolbar.hit(p); it != nil {
			s.executeToolbarItem(it)
			return
		}
		if h := s.resizeHandleAt(p); h != "" {
			s.dragKind = shotDragResize
			s.resizeHandle = h
			s.resizeBaseSel = s.sel
			s.resizeBaseAnns = shotCloneAnnotations(s.annotations)
			s.dragStart = p
			s.dragCurrent = p
			s.mouseDown = true
			s.hoverBtn = ""
			win.SetCapture(s.hwnd)
			s.invalidate()
			return
		}
		if p.In(s.sel) {
			lp := s.localPoint(p)
			s.hoverBtn = ""
			switch s.tool {
			case shotToolText:
				s.dragKind = shotDragTextPending
				s.dragStart = p
				s.dragCurrent = p
				s.mouseDown = true
				win.SetCapture(s.hwnd)
			case shotToolBrush:
				s.draft = &shotAnnotation{Kind: shotToolBrush, Color: s.currentColor(), Stroke: s.brushStroke(), Points: []image.Point{lp}}
				s.dragKind = shotDragDraw
				s.mouseDown = true
				win.SetCapture(s.hwnd)
				s.invalidate()
			case shotToolMosaic:
				s.draft = &shotAnnotation{
					Kind: shotToolMosaic, Color: s.currentColor(), Points: []image.Point{lp},
					Block: s.mosaicBlockPx(), Radius: 20 * s.scale,
				}
				s.dragKind = shotDragDraw
				s.mouseDown = true
				win.SetCapture(s.hwnd)
				s.invalidate()
			default:
				s.draft = &shotAnnotation{Kind: s.tool, Color: s.currentColor(), Stroke: s.shapeStroke(), Points: []image.Point{lp, lp}}
				s.dragKind = shotDragDraw
				s.mouseDown = true
				win.SetCapture(s.hwnd)
				s.invalidate()
			}
			return
		}
		// Mousedown in the dimmed area: wait for a small drag before
		// replacing the selection (so a stray click does not wipe marks).
		s.dragKind = shotDragReselectPending
		s.dragStart = s.clampPoint(p)
		s.dragCurrent = p
		s.mouseDown = true
		win.SetCapture(s.hwnd)
	}
}

func (s *shotSession) onLeftUp(p image.Point) {
	if s.closing || !s.mouseDown {
		return
	}
	s.mouseDown = false
	kind := s.dragKind
	s.dragKind = shotDragNone
	win.ReleaseCapture()
	switch kind {
	case shotDragSelect:
		end := s.clampPoint(p)
		sel := shotNormalizeRect(s.dragStart, end)
		if sel.Dx() >= s.minSel && sel.Dy() >= s.minSel {
			s.phase = shotPhaseSelected
			s.sel = sel
			s.annotations = nil
			s.draft = nil
			s.hoverBtn = ""
			s.toolbar = shotToolbarLayout(s.sel, s.fullW, s.fullH, s.scale)
			s.tool = shotToolRect
			s.colorIdx = 0
		} else {
			s.phase = shotPhaseIdle
			s.sel = image.Rectangle{}
			s.annotations = nil
			s.draft = nil
			s.toolbar = nil
		}
		s.invalidate()
	case shotDragResize:
		newSel := shotResizedSelection(s.resizeBaseSel, s.resizeHandle, p, s.fullW, s.fullH, s.minSel)
		dx := newSel.Min.X - s.resizeBaseSel.Min.X
		dy := newSel.Min.Y - s.resizeBaseSel.Min.Y
		s.sel = newSel
		s.annotations = shotShiftAnnotations(s.resizeBaseAnns, dx, dy)
		s.toolbar = shotToolbarLayout(s.sel, s.fullW, s.fullH, s.scale)
		s.resizeHandle = ""
		s.resizeBaseAnns = nil
		s.invalidate()
	case shotDragDraw:
		s.updateDraftDrag(p)
		if s.draft != nil && s.annotationUsable(s.draft) {
			s.annotations = append(s.annotations, s.draft)
		}
		s.draft = nil
		s.invalidate()
	case shotDragTextPending:
		s.dragKind = shotDragNone
		if shotDist(s.dragStart, s.clampPoint(p)) <= 5*s.scale && p.In(s.sel) {
			s.beginTextEdit(s.clampPoint(p))
		}
	case shotDragReselectPending:
		s.invalidate()
	}
}

func (s *shotSession) annotationUsable(a *shotAnnotation) bool {
	if a == nil || len(a.Points) == 0 {
		return false
	}
	switch a.Kind {
	case shotToolRect, shotToolEllipse:
		x0, y0, x1, y1 := shotPointsPair(a)
		return x1-x0 >= shotRound(3*s.scale) && y1-y0 >= shotRound(3*s.scale)
	case shotToolArrow:
		if len(a.Points) < 2 {
			return false
		}
		return shotDist(a.Points[0], a.Points[1]) >= 6*s.scale
	case shotToolBrush, shotToolMosaic:
		if len(a.Points) < 2 {
			return false
		}
		total := 0.0
		for i := 1; i < len(a.Points); i++ {
			total += shotDist(a.Points[i-1], a.Points[i])
		}
		return total >= 3*s.scale
	case shotToolText:
		return strings.TrimSpace(a.Text) != ""
	}
	return false
}

func (s *shotSession) onLeftDoubleClick(p image.Point) {
	if s.closing || s.busy || s.modal || s.editing {
		return
	}
	if s.phase != shotPhaseSelected || !p.In(s.sel) {
		return
	}
	if s.toolbar != nil && s.toolbar.hit(p) != nil {
		return
	}
	if s.resizeHandleAt(p) != "" {
		return
	}
	// Double-clicking inside the selection is a shortcut for Enter / ✓.
	s.finishSend()
}

func (s *shotSession) onRightDown(p image.Point) {
	if s.closing || s.busy || s.modal {
		return
	}
	if s.editing {
		// First right-click dismisses the in-progress text edit; right-clicking
		// again (or in any non-editing state) cancels the whole screenshot.
		s.cancelTextEdit()
		return
	}
	s.cancel("right-click")
}

func (s *shotSession) onKeyDown(key int) bool {
	if s.closing || s.busy {
		return false
	}
	ctrl := shotKeyDown(win.VK_CONTROL)
	switch key {
	case win.VK_ESCAPE:
		if s.editing {
			s.cancelTextEdit()
		} else {
			s.cancel("esc")
		}
		return true
	case win.VK_RETURN:
		if s.editing {
			s.commitTextEdit()
		} else if s.phase == shotPhaseSelected {
			s.finishSend()
		}
		return true
	case shotVKLetter('Z'):
		if ctrl {
			s.undo()
			return true
		}
	case shotVKLetter('C'):
		if ctrl {
			s.copyAndClose()
			return true
		}
	case shotVKLetter('S'):
		if ctrl {
			s.handleSaveButton()
			return true
		}
	}
	return false
}

func (s *shotSession) onCommand(wp, lp uintptr) bool {
	if s.edit == 0 || win.HWND(lp) != s.edit {
		return false
	}
	if uint16(wp>>16) == win.EN_CHANGE {
		s.resizeTextEdit()
		return true
	}
	return false
}

func (s *shotSession) checkFocusAfterDeactivate() {
	if s.closing || s.modal || s.busy {
		return
	}
	if time.Since(s.openedAt) < 350*time.Millisecond {
		// Activation right after ShowWindow can race with the shell; try to
		// reclaim it once and let the next activation message decide.
		if win.GetForegroundWindow() != s.hwnd && !s.busy && !s.modal {
			s.reactivate()
		}
		return
	}
	fg := win.GetForegroundWindow()
	if fg == 0 || fg == s.hwnd {
		return
	}
	if win.GetAncestor(fg, win.GA_ROOT) == s.hwnd {
		return
	}
	if s.edit != 0 && fg == s.edit {
		return
	}
	s.cancel("focus-lost")
}

func (s *shotSession) executeToolbarItem(it *shotToolbarItem) {
	if it == nil {
		return
	}
	switch it.Kind {
	case "tool":
		s.tool = it.Tool
		s.invalidate()
	case "color":
		if it.Color >= 0 && it.Color < len(shotPalette) {
			s.colorIdx = it.Color
			s.invalidate()
		}
	case "undo":
		s.undo()
	case "copy":
		s.copyAndClose()
	case "save":
		s.handleSaveButton()
	case "cancel":
		s.cancel("button")
	case "send":
		s.finishSend()
	}
}

func (s *shotSession) undo() {
	if s.editing {
		s.commitTextEdit()
	}
	if len(s.annotations) == 0 {
		return
	}
	s.annotations = s.annotations[:len(s.annotations)-1]
	s.invalidate()
}

// ---------------------------------------------------------------------------
// Native single-line EDIT for text annotations
// ---------------------------------------------------------------------------

func shotWindowText(hwnd win.HWND) string {
	if hwnd == 0 {
		return ""
	}
	n := int(win.SendMessage(hwnd, win.WM_GETTEXTLENGTH, 0, 0))
	if n < 0 {
		n = 0
	}
	if n > 4096 {
		n = 4096
	}
	buf := make([]uint16, n+2)
	win.SendMessage(hwnd, win.WM_GETTEXT, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	return windows.UTF16ToString(buf)
}

func shotEditColors(fg color.NRGBA) (bg color.NRGBA, ink color.NRGBA) {
	// Pick the editor background by the ink's luminance so the current colour
	// stays readable while typing. The committed text still uses the exact
	// palette ink on the screenshot.
	lum := 0.299*float64(fg.R) + 0.587*float64(fg.G) + 0.114*float64(fg.B)
	if lum > 135 {
		return color.NRGBA{R: 0x1E, G: 0x1E, B: 0x1E, A: 0xFF}, fg
	}
	return color.NRGBA{R: 0xF7, G: 0xF7, B: 0xF8, A: 0xFF}, fg
}

func (s *shotSession) editHeight() int {
	th := shotTextHeight(true, s.textFontPx())
	h := shotRound(34 * s.scale)
	if th+shotRound(10*s.scale) > h {
		h = th + shotRound(10*s.scale)
	}
	if h < 24 {
		h = 24
	}
	return h
}

func (s *shotSession) beginTextEdit(at image.Point) {
	if s.phase != shotPhaseSelected || s.editing || s.closing || s.busy {
		return
	}
	fontPx := s.textFontPx()
	h := s.editHeight()
	w := shotRound(150 * s.scale)
	if w < 90 {
		w = 90
	}
	pad := shotRound(3 * s.scale)
	r := image.Rect(at.X-pad, at.Y-pad, at.X-pad+w, at.Y-pad+h)
	if r.Max.X > s.fullW-shotRound(6*s.scale) {
		r.Max.X = s.fullW - shotRound(6*s.scale)
	}
	if r.Max.Y > s.fullH-shotRound(6*s.scale) {
		r.Max.Y = s.fullH - shotRound(6*s.scale)
	}
	if r.Dx() < 40 {
		r.Min.X = shotClampInt(r.Min.X, 0, s.fullW-40)
		r.Max.X = r.Min.X + 40
	}
	if r.Dy() < 24 {
		r.Min.Y = shotClampInt(r.Min.Y, 0, s.fullH-24)
		r.Max.Y = r.Min.Y + 24
	}
	s.editAt = at
	s.editRect = r
	s.editBg, s.editFg = shotEditColors(s.currentColor())

	hInst := win.GetModuleHandle(nil)
	cls, _ := windows.UTF16PtrFromString("EDIT")
	edit := win.CreateWindowEx(0, cls, nil,
		win.WS_CHILD|win.WS_VISIBLE|win.ES_AUTOHSCROLL|win.ES_LEFT|win.ES_NOHIDESEL,
		int32(r.Min.X), int32(r.Min.Y), int32(r.Dx()), int32(r.Dy()),
		s.hwnd, win.HMENU(101), win.HINSTANCE(hInst), nil)
	if edit == 0 {
		slog.Warn("screenshot text edit create failed")
		return
	}
	// Native font: negative height is pixel height; YaHei UI / ClearType keeps
	// Chinese input and IME composition crisp.
	facePtr, _ := windows.UTF16PtrFromString("Microsoft YaHei UI")
	weight := uintptr(700) // bold, matching the committed GDI+ annotation face
	hfont, _, _ := procShotCreateFontW.Call(
		uintptr(-fontPx), 0, 0, 0, weight, 0, 0, 0,
		1, 0, 0, 5, 0, uintptr(unsafe.Pointer(facePtr)),
	)
	if hfont != 0 {
		s.editFont = win.HGDIOBJ(hfont)
		win.SendMessage(edit, win.WM_SETFONT, hfont, 1)
	}
	win.SendMessage(edit, win.EM_SETLIMITTEXT, 200, 0)
	// Leave no heavy client edge; the parent paints a 2px VS Code blue ring.
	win.SendMessage(edit, win.EM_SETMARGINS, 3, uintptr(win.MAKELONG(2, 2)))
	cue, _ := windows.UTF16PtrFromString("输入文字…")
	win.SendMessage(edit, win.EM_SETCUEBANNER, 1, uintptr(unsafe.Pointer(cue)))
	bgRef := uint32(s.editBg.R) | uint32(s.editBg.G)<<8 | uint32(s.editBg.B)<<16
	brush, _, _ := procShotCreateSolidBrush.Call(uintptr(bgRef))
	if brush != 0 {
		s.editBrush = win.HGDIOBJ(brush)
	}
	s.edit = edit
	s.editing = true
	s.hoverBtn = ""
	s.editOldProc = win.SetWindowLongPtr(edit, win.GWLP_WNDPROC, shotEditProc)
	win.SetFocus(edit)
	s.invalidate()
}

func (s *shotSession) dropEditWindow() {
	if s.edit == 0 {
		return
	}
	hwnd := s.edit
	s.edit = 0
	s.editing = false
	s.editRect = image.Rectangle{}
	if s.editOldProc != 0 {
		win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, s.editOldProc)
		s.editOldProc = 0
	}
	win.ShowWindow(hwnd, win.SW_HIDE)
	win.DestroyWindow(hwnd)
	if s.editFont != 0 {
		win.DeleteObject(s.editFont)
		s.editFont = 0
	}
	if s.editBrush != 0 {
		win.DeleteObject(s.editBrush)
		s.editBrush = 0
	}
}

func (s *shotSession) commitTextEdit() {
	if s.edit == 0 {
		return
	}
	text := strings.TrimSpace(shotWindowText(s.edit))
	at := s.editAt
	s.dropEditWindow()
	if text != "" && s.phase == shotPhaseSelected && !s.sel.Empty() && at.In(s.sel) {
		a := &shotAnnotation{
			Kind:   shotToolText,
			Color:  s.currentColor(),
			Text:   text,
			Points: []image.Point{at.Sub(s.sel.Min)},
			FontPx: s.textFontPx(),
		}
		s.annotations = append(s.annotations, a)
	}
	if s.hwnd != 0 && win.GetForegroundWindow() == s.hwnd {
		win.SetFocus(s.hwnd)
	}
	s.invalidate()
}

func (s *shotSession) cancelTextEdit() {
	if s.edit == 0 {
		return
	}
	s.dropEditWindow()
	if s.hwnd != 0 && win.GetForegroundWindow() == s.hwnd {
		win.SetFocus(s.hwnd)
	}
	s.invalidate()
}

func (s *shotSession) resizeTextEdit() {
	if s.edit == 0 || s.closing {
		return
	}
	text := shotWindowText(s.edit)
	fontPx := s.textFontPx()
	w := shotTextWidth(text, true, fontPx) + shotRound(22*s.scale)
	minW := shotRound(150 * s.scale)
	if w < minW {
		w = minW
	}
	if w < 60 {
		w = 60
	}
	maxW := s.fullW - s.editRect.Min.X - shotRound(8*s.scale)
	if maxW < 60 {
		maxW = 60
	}
	if w > maxW {
		w = maxW
	}
	h := s.editHeight()
	if s.editRect.Max.Y > s.fullH-shotRound(6*s.scale) {
		s.editRect.Max.Y = s.fullH - shotRound(6*s.scale)
		s.editRect.Min.Y = s.editRect.Max.Y - h
	}
	newRect := image.Rect(s.editRect.Min.X, s.editRect.Min.Y, s.editRect.Min.X+w, s.editRect.Min.Y+h)
	if newRect == s.editRect {
		return
	}
	s.editRect = newRect
	win.SetWindowPos(s.edit, 0, int32(newRect.Min.X), int32(newRect.Min.Y), int32(newRect.Dx()), int32(newRect.Dy()), win.SWP_NOZORDER|win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW)
	s.invalidate()
}

// ---------------------------------------------------------------------------
// Overlay window teardown and main-window restoration
// ---------------------------------------------------------------------------

// closeWindow destroys the overlay and clears App state. It is safe to call
// from inside the overlay's own WndProc (including Esc/Ctrl+C/Send handlers).
func (s *shotSession) closeWindow() {
	if s.closing {
		return
	}
	s.closing = true
	if s.mouseDown {
		win.ReleaseCapture()
		s.mouseDown = false
	}
	s.dropEditWindow()
	if s.hwnd != 0 {
		hwnd := s.hwnd
		s.hwnd = 0
		win.ShowWindow(hwnd, win.SW_HIDE)
		win.DestroyWindow(hwnd)
	}
	if shotCurrent == s {
		shotCurrent = nil
	}
	if s.app != nil && s.app.shot == s {
		s.app.shot = nil
	}
	s.screen = nil
	s.annotations = nil
	s.draft = nil
	s.toolbar = nil
	s.paintBuf = nil
	if s.presenter != nil {
		s.presenter.close()
	}
	s.presenter = nil
	s.resizeBaseAnns = nil
}

// activateMainAfterShot returns keyboard focus to the main window after the
// overlay has been destroyed. prevFocus is only restored when it still belongs
// to XChat (for example the composer edit); otherwise the composer or window
// gets focus.
func (s *shotSession) activateMainAfterShot(prevFocus win.HWND) {
	a := s.app
	if a == nil || a.mw == nil || a.quitting.Load() {
		return
	}
	if !a.mw.Visible() {
		return
	}
	win.SetForegroundWindow(a.mw.Handle())
	win.BringWindowToTop(a.mw.Handle())
	a.refreshData(false)
	a.invalidateAll()
	target := prevFocus
	if target != 0 {
		if win.GetAncestor(target, win.GA_ROOT) != a.mw.Handle() || !win.IsWindowVisible(target) {
			target = 0
		}
	}
	if target == 0 && a.selectedPeer != "" && a.inputEdit != nil {
		target = a.inputEdit.Handle()
	}
	if target == 0 {
		target = a.mw.Handle()
	}
	win.SetFocus(target)
}

// finishClose performs the shared bookkeeping after an action has decided the
// overlay outcome. It restores the previous foreground window when the
// screenshot was started from another app via the global hotkey and the user
// canceled/saved/copied; sending or clicking the composer brings XChat back.
func (s *shotSession) finishClose(activateMain bool) {
	a := s.app
	origin := s.origin
	wasVisible := s.wasVisible
	mainWasFg := s.mainWasForeground
	prevFg := s.prevForeground
	prevFocus := s.prevFocus
	s.closeWindow()
	if a == nil {
		return
	}
	if origin == "quit" {
		return
	}
	if wasVisible && activateMain {
		s.activateMainAfterShot(prevFocus)
		return
	}
	if !activateMain && !mainWasFg && prevFg != 0 {
		win.SetForegroundWindow(prevFg)
	}
	if wasVisible && a.mw != nil {
		a.refreshData(false)
		a.invalidateAll()
	}
}
