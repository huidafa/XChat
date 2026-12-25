package ui

import (
	"time"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"qingchat/internal/model"
)

var (
	procDwmSetWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

// setWindowDarkTitle asks DWM to draw the window frame / title bar in dark
// mode while a dark theme is active. Attribute 20 is the modern
// DWMWA_USE_IMMERSIVE_DARK_MODE; attribute 19 is the pre-20H1 fallback.
func setWindowDarkTitle(hwnd win.HWND, dark bool) {
	if hwnd == 0 || procDwmSetWindowAttribute.Find() != nil {
		return
	}
	v := int32(0)
	if dark {
		v = 1
	}
	r, _, _ := procDwmSetWindowAttribute.Call(uintptr(hwnd), 20, uintptr(unsafe.Pointer(&v)), unsafe.Sizeof(v))
	if r != 0 {
		_, _, _ = procDwmSetWindowAttribute.Call(uintptr(hwnd), 19, uintptr(unsafe.Pointer(&v)), unsafe.Sizeof(v))
	}
	// Nudge the non-client area to repaint immediately after a live switch.
	win.SetWindowPos(hwnd, 0, 0, 0, 0, 0,
		win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOZORDER|win.SWP_NOACTIVATE|win.SWP_FRAMECHANGED)
}

// applyTheme swaps the global palette, restyles every native surface and
// repaints the window. If a hand-painted dialog is open, its own restyle hook
// updates the overlay edits and repaints the body as well.
func (a *App) applyTheme(name string) {
	name = model.NormalizeTheme(name)
	applyPalette(name)
	a.theme = name
	a.self.Theme = name
	a.restyleWindow()
	a.invalidateAll()
	if a.activeDialogUI != nil && a.activeDialogUI.restyle != nil {
		a.activeDialogUI.restyle()
	}
}

// toggleTheme is the quick rail action: persist dark↔light immediately, then
// apply it live. No restart is needed.
func (a *App) toggleTheme() {
	if a.svc == nil {
		return
	}
	next := model.ThemeLight
	if activeThemeName == model.ThemeLight {
		next = model.ThemeDark
	}
	if err := a.svc.SetTheme(next); err != nil {
		if a.mw != nil {
			walk.MsgBox(a.mw, "切换主题失败", "暂时无法保存主题设置，请稍后重试。", walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
		return
	}
	a.applyTheme(next)
}

// restyleWindow re-applies the active theme to every surface that is not
// repainted from tokens on each frame: window/composite backgrounds, native
// edit colours, focus borders and the DWM title bar.
func (a *App) restyleWindow() {
	if a.mw == nil {
		return
	}

	// Every SetBackground gets a fresh, widget-owned brush. Sharing the paint
	// brush cache here would let walk dispose cache handles on the next theme
	// swap, corrupting all later fills.
	a.mw.SetBackground(newBgBrush(colCanvas))
	if a.convPane != nil {
		a.convPane.SetBackground(newBgBrush(colPane))
	}
	if a.headerPane != nil {
		a.headerPane.SetBackground(newBgBrush(colPane))
	}
	if a.searchWrapPane != nil {
		a.searchWrapPane.SetBackground(newBgBrush(colPane))
	}
	if a.chatPane != nil {
		a.chatPane.SetBackground(newBgBrush(colCanvas))
	}
	if a.inputPane != nil {
		a.inputPane.SetBackground(newBgBrush(colCanvas))
	}
	if a.searchInner != nil {
		a.searchInner.SetBackground(newBgBrush(colCanvas))
	}
	if a.searchEditWrap != nil {
		a.searchEditWrap.SetBackground(newBgBrush(colCanvas))
	}
	if a.composerCard != nil {
		a.composerCard.SetBackground(newBgBrush(colField))
	}
	if a.searchEdit != nil {
		a.searchEdit.SetBackground(newBgBrush(colCanvas))
		a.searchEdit.SetTextColor(colText)
	}
	if a.inputEdit != nil {
		a.inputEdit.SetBackground(newBgBrush(colField))
		a.inputEdit.SetTextColor(colText)
	}
	a.updateInputFocus()
	setWindowDarkTitle(a.mw.Handle(), activeThemeName == model.ThemeDark)
}

// updateInputFocus colours the 1px border around the search field and the
// composer card: VS Code blue while the inner native edit owns focus, the
// neutral divider otherwise. Fresh widget-owned brushes are used for the same
// reason as in restyleWindow.
func (a *App) updateInputFocus() {
	if a.searchOuter == nil {
		return
	}
	f := win.GetFocus()
	searchBorder, composerBorder := colDivider, colDivider
	if a.searchEdit != nil && f == a.searchEdit.Handle() {
		searchBorder = colAccent
	}
	if a.inputEdit != nil && f == a.inputEdit.Handle() {
		composerBorder = colAccent
	}
	a.searchOuter.SetBackground(newBgBrush(searchBorder))
	_ = a.searchOuter.Invalidate()
	if a.composerOuter != nil {
		a.composerOuter.SetBackground(newBgBrush(composerBorder))
		_ = a.composerOuter.Invalidate()
	}
}

// focusPump watches the focused HWND at a low rate. A native EDIT does not emit
// a walk FocusedChanged event, so this is how painted focus rings (dialog
// fields, search and composer borders) learn that focus moved. GetFocus only
// reports focus for the calling thread's input queue, so the check runs on the
// UI thread via Synchronize; a background-thread GetFocus would always be 0.
func (a *App) focusPump() {
	if a.focusDone != nil {
		defer close(a.focusDone)
	}
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-a.stopPump:
			return
		case <-ticker.C:
			if a.quitting.Load() {
				return
			}
			select {
			case <-a.stopPump:
				return
			default:
			}
			a.mw.Synchronize(func() {
				if a.quitting.Load() {
					return
				}
				// The same low-rate UI tick also clears hover highlights left
				// behind when the real pointer leaves a custom-painted control.
				a.clearStaleHovers()
				f := uintptr(win.GetFocus())
				if f == a.focusedHwnd {
					return
				}
				a.focusedHwnd = f
				a.updateInputFocus()
				if a.activeDialogUI != nil && a.activeDialogUI.body != nil {
					_ = a.activeDialogUI.body.Invalidate()
				}
			})
		}
	}
}
