package ui

import (
	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// Hand-painted dialogs share this tiny interaction layer: a list of button
// rectangles with hover / pressed states, plus consistent surface painters.
// Native Win32 controls stay underneath for all text entry (IME safe).

const (
	btnPrimary = iota
	btnTonal   // neutral filled secondary button
	btnOutline // hairline outline on the canvas surface
	btnQuiet   // text-only tertiary action
	btnDanger  // destructive confirmation (filled semantic red)
	btnHitOnly // invisible hit target (toggle switch rows, theme cards)
)

type uiButton struct {
	id    string
	rect  walk.Rectangle
	label string
	kind  int
}

type dialogUI struct {
	app      *App
	body     *walk.CustomWidget
	hover    string
	pressed  string
	buttons  []uiButton
	onAction func(id string)
	onWheel  func(x, y int, button walk.MouseButton)
	restyle  func() // re-applies theme colours to overlay edits and repaints
}

func (u *dialogUI) resetButtons() {
	u.buttons = u.buttons[:0]
}

func (u *dialogUI) addButtons(bs ...uiButton) {
	u.buttons = append(u.buttons, bs...)
}

func (u *dialogUI) buttonAt(lx, ly int) *uiButton {
	for i := range u.buttons {
		if pointIn(u.buttons[i].rect, lx, ly) {
			return &u.buttons[i]
		}
	}
	return nil
}

func (u *dialogUI) attach() {
	body := u.body
	if body == nil {
		return
	}
	body.MouseMove().Attach(func(x, y int, _ walk.MouseButton) {
		lx, ly := toLogical(body, x, y)
		id := ""
		if b := u.buttonAt(lx, ly); b != nil {
			id = b.id
		}
		changed := false
		if id != u.hover {
			u.hover = id
			changed = true
		}
		// A press that wandered off its button is cancelled on the next move.
		if u.pressed != "" && u.pressed != id {
			u.pressed = ""
			changed = true
		}
		if changed {
			_ = body.Invalidate()
		}
		if id != "" {
			body.SetCursor(walk.CursorHand())
		} else {
			body.SetCursor(walk.CursorArrow())
		}
	})
	body.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		if button != walk.LeftButton {
			return
		}
		lx, ly := toLogical(body, x, y)
		if b := u.buttonAt(lx, ly); b != nil {
			u.pressed = b.id
			_ = body.Invalidate()
		}
	})
	body.MouseUp().Attach(func(x, y int, button walk.MouseButton) {
		if button != walk.LeftButton {
			return
		}
		lx, ly := toLogical(body, x, y)
		b := u.buttonAt(lx, ly)
		pressed := u.pressed
		u.pressed = ""
		_ = body.Invalidate()
		if b != nil && b.id == pressed && u.onAction != nil {
			u.onAction(b.id)
		}
	})
	body.MouseWheel().Attach(func(x, y int, button walk.MouseButton) {
		if u.onWheel != nil {
			u.onWheel(x, y, button)
		}
	})
}

// paintButtons draws every button registered for the current frame. Call it
// after the content-specific hit targets have been registered.
func (u *dialogUI) paintButtons(canvas *walk.Canvas) {
	a := u.app
	for _, b := range u.buttons {
		hover := u.hover == b.id
		pressed := u.pressed == b.id
		r := b.rect
		switch b.kind {
		case btnPrimary:
			bg := colAccent
			if pressed {
				bg = colAccentPressed
			} else if hover {
				bg = colAccentHover
			}
			fillRound(canvas, a.brush(bg), r.X, r.Y, r.Width, r.Height, 7)
			drawText(canvas, b.label, a.fonts.smallBold, walk.RGB(255, 255, 255), r, tfCenter)
		case btnTonal:
			bg := colField
			border := colDivider
			if pressed {
				bg = colAccentSoft
				border = colAccent
			} else if hover {
				bg = colFieldHi
				border = colAccentWave
			}
			fillRoundBorder(canvas, a.brush(border), a.brush(bg), r.X, r.Y, r.Width, r.Height, 7)
			labelColor := colTextSub
			if hover || pressed {
				labelColor = colText
			}
			drawText(canvas, b.label, a.fonts.small, labelColor, r, tfCenter)
		case btnOutline:
			bg := colCanvas
			border := colDivider
			if pressed {
				bg = colAccentSoft
				border = colAccent
			} else if hover {
				bg = colAccentSofter
				border = colAccent
			}
			fillRoundBorder(canvas, a.brush(border), a.brush(bg), r.X, r.Y, r.Width, r.Height, 7)
			labelColor := colText
			if hover || pressed {
				labelColor = colAccentText
			}
			drawText(canvas, b.label, a.fonts.small, labelColor, r, tfCenter)
		case btnQuiet:
			bg := walk.Color(0)
			if pressed {
				bg = colFieldHi
			} else if hover {
				bg = colField
			}
			if bg != 0 {
				fillRound(canvas, a.brush(bg), r.X, r.Y, r.Width, r.Height, 7)
			}
			color := colTextSub
			if hover || pressed {
				color = colText
			}
			drawText(canvas, b.label, a.fonts.small, color, r, tfCenter)
		case btnDanger:
			bg := colDanger
			fillRound(canvas, a.brush(bg), r.X, r.Y, r.Width, r.Height, 7)
			drawText(canvas, b.label, a.fonts.smallBold, walk.RGB(255, 255, 255), r, tfCenter)
		}
	}
}

// drawInputPlate paints the rounded field surface behind a native edit: a
// visible 1px border at rest and a crisp 2px VS Code blue focus ring when the
// field owns keyboard focus. The edit background is colField so it melts into
// this plate.
func (a *App) drawInputPlate(canvas *walk.Canvas, r walk.Rectangle, focused bool) {
	if focused {
		fillRound(canvas, a.brush(colAccent), r.X-2, r.Y-2, r.Width+4, r.Height+4, 11)
		fillRound(canvas, a.brush(colField), r.X, r.Y, r.Width, r.Height, 9)
		return
	}
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colField), r.X, r.Y, r.Width, r.Height, 9)
}

// drawToggleSwitch paints a 38x22 VS Code blue switch in the on/off state.
func (a *App) drawToggleSwitch(canvas *walk.Canvas, x, y int, on, hot bool) {
	const w, h, knob = 38, 22, 16
	bg := colToggleOff
	if hot {
		bg = colOffline
	}
	if on {
		bg = colAccent
		if hot {
			bg = colAccentHover
		}
	}
	fillRound(canvas, a.brush(bg), x, y, w, h, h/2)
	kx := x + 3
	if on {
		kx = x + w - 3 - knob
	}
	fillEllipse(canvas, a.brush(colKnob), kx, y+3, knob, knob)
}

func (a *App) drawSectionRule(canvas *walk.Canvas, x, y, w int) {
	fillRect(canvas, a.brush(colHairline), x, y, w, 1)
}

// controlFocused reports whether the given native edit window currently owns
// keyboard focus. Dialog body paints call this directly; the focus watcher
// invalidates the active dialog body whenever focus moves.
func controlFocused(w walk.Window) bool {
	if w == nil || w.Handle() == 0 {
		return false
	}
	return win.GetFocus() == w.Handle()
}

// fitDialogClientSize grows/shrinks the outer window size so its client area
// matches wantW x wantH logical pixels.
func fitDialogClientSize(dlg *walk.Dialog, wantW, wantH int) {
	if dlg == nil {
		return
	}
	ob := dlg.Bounds()
	cb := dlg.ClientBounds()
	extraW, extraH := ob.Width-cb.Width, ob.Height-cb.Height
	target := walk.Size{Width: wantW + extraW, Height: wantH + extraH}
	// Dialog.Show() sizes layout-backed forms from their layout's minimum
	// hint; pin the outer minimum to our design size so the hand-painted
	// canvas keeps its intended client box.
	_ = dlg.SetMinMaxSize(target, target)
	_ = dlg.SetSize(target)
}

// setDialogBody lays a full-bleed painted body over the dialog client area and
// keeps it sized on every resize.
func setDialogBody(dlg *walk.Dialog, body *walk.CustomWidget) {
	relayout := func() {
		b := dlg.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return
		}
		_ = body.SetBounds(walk.Rectangle{X: 0, Y: 0, Width: b.Width, Height: b.Height})
	}
	dlg.SizeChanged().Attach(relayout)
	relayout()
}

// detachOverlay lifts a native edit out of the dialog's layout child list and
// re-parents its HWND under the painted body. The dialog can then use a normal
// one-child layout while the edit sits above the painted chrome. The body's
// WndProc subclass (native_edit_host.go) answers WM_CTLCOLOREDIT so the edit
// keeps the themed background and text colour instead of the system white.
func detachOverlay(dlg *walk.Dialog, body *walk.CustomWidget, w walk.Widget) {
	if dlg == nil || body == nil || w == nil {
		return
	}
	_ = dlg.Children().Remove(w)
	hwnd := w.Handle()
	if hwnd == 0 {
		return
	}
	win.SetParent(hwnd, body.Handle())
	st := uint32(win.GetWindowLong(hwnd, win.GWL_STYLE))
	st = (st &^ uint32(win.WS_POPUP)) | uint32(win.WS_CHILD) | uint32(win.WS_VISIBLE)
	win.SetWindowLong(hwnd, win.GWL_STYLE, int32(st))
	win.ShowWindow(hwnd, win.SW_SHOW)
	hostNativeEdit(body.Handle(), hwnd)
}

// finishDialogLayout gives the dialog a trivial full-bleed layout containing
// only the painted body. Child edits live under the body as overlay windows.
func finishDialogLayout(dlg *walk.Dialog, body *walk.CustomWidget, overlays ...walk.Widget) {
	for _, w := range overlays {
		detachOverlay(dlg, body, w)
	}
	l := walk.NewHBoxLayout()
	_ = l.SetMargins(walk.Margins{})
	_ = dlg.SetLayout(l)
	setDialogBody(dlg, body)
}
