package ui

import (
	"log/slog"
	"time"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"qingchat/internal/model"
)

// notify.go implements the WeChat-PC-like notification contract:
//
//   - a conversation is marked read only while its chat is actually visible in
//     the foreground, non-minimised main window;
//   - while unread messages exist the tray icon blinks between the normal mark
//     and its red-dot variant (the same alternating-icon flash WeChat uses
//     after it is minimised to the notification area), with unread counts in
//     the title/tooltip;
//   - a new message flashes the taskbar button when the window is visible
//     (on the taskbar or in the background) but not in the foreground;
//   - chat messages never pop a Windows system notification balloon / toast;
//   - clicking the tray icon restores the window from hidden-to-tray as well as
//     from the taskbar-minimised state.

const (
	flashwStop      = 0x00000000
	flashwTray      = 0x00000002
	flashwTimerNoFG = 0x0000000C
)

type flashWindowInfo struct {
	cbSize    uint32
	hwnd      win.HWND
	dwFlags   uint32
	uCount    uint32
	dwTimeout uint32
}

var procFlashWindowEx = windows.NewLazySystemDLL("user32.dll").NewProc("FlashWindowEx")

func flashWindow(hwnd win.HWND, flags, count, timeout uint32) bool {
	if hwnd == 0 {
		return false
	}
	fw := flashWindowInfo{
		cbSize:    uint32(unsafe.Sizeof(flashWindowInfo{})),
		hwnd:      hwnd,
		dwFlags:   flags,
		uCount:    count,
		dwTimeout: timeout,
	}
	ok, _, _ := procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fw)))
	return ok != 0
}

func (a *App) windowIsForeground() bool {
	if a == nil || a.mw == nil {
		return false
	}
	hwnd := a.mw.Handle()
	if hwnd == 0 || !win.IsWindowVisible(hwnd) || win.IsIconic(hwnd) {
		return false
	}
	return win.GetForegroundWindow() == hwnd
}

// viewingPeer reports whether the conversation is genuinely on screen: the
// main window is foreground and not minimised, and this peer (or any protocol
// alias merged into it) is selected.
func (a *App) viewingPeer(peerID string) bool {
	if a == nil || peerID == "" || a.selectedPeer != a.displayPeerID(peerID) {
		return false
	}
	// The contact book shows the profile card rather than the chat, so a
	// selected contact is not an on-screen conversation.
	if a.railTab == "contacts" {
		return false
	}
	return a.windowIsForeground()
}

// markSelectedPeerRead marks the open conversation read when the user has
// deliberately brought its window forward (tray click, taskbar activation, or
// notification click). It does not run for background arrivals.
func (a *App) markSelectedPeerRead() bool {
	if a == nil || a.svc == nil || a.selectedPeer == "" || a.railTab == "contacts" {
		return false
	}
	if _, ok := a.peerByID[a.selectedPeer]; !ok {
		return false
	}
	a.markReadCompat(a.selectedPeer)
	return true
}

// startTaskbarFlash starts the standard Windows taskbar-button flash. A hidden
// (tray) window has no taskbar button to flash; a foreground window doesn't
// need one. Minimised and background-visible windows do.
func (a *App) startTaskbarFlash() {
	if a == nil || a.mw == nil || a.quitting.Load() {
		return
	}
	hwnd := a.mw.Handle()
	if hwnd == 0 || !a.mw.Visible() || a.windowIsForeground() {
		return
	}
	flashWindow(hwnd, flashwTray|flashwTimerNoFG, 0, 0)
	a.flashActive = true
}

func (a *App) stopTaskbarFlash() {
	if a == nil || a.mw == nil || !a.flashActive {
		return
	}
	flashWindow(a.mw.Handle(), flashwStop, 0, 0)
	a.flashActive = false
}

// restoreMainWindow shows/restores/foregrounds the main window without touching
// read state. Used by showMainWindow and by notification activation.
//
// Tray clicks and a second-launch show request do not always hand the UI
// process explicit foreground rights. Joining the current foreground thread's
// input queue for the restore + SetForegroundWindow sequence (the standard
// Windows workaround) makes the window reliably come to the front instead of
// only becoming visible behind the active app.
func (a *App) bringMainWindowToFront() {
	if a == nil || a.mw == nil {
		return
	}
	hwnd := a.mw.Handle()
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
	if !a.mw.Visible() {
		a.mw.Show()
	}
	if win.IsIconic(hwnd) {
		win.ShowWindow(hwnd, win.SW_RESTORE)
	} else {
		win.ShowWindow(hwnd, win.SW_SHOW)
	}
	win.BringWindowToTop(hwnd)
	win.SetForegroundWindow(hwnd)
	_ = a.mw.Activate()
	win.SetFocus(hwnd)
	if attached {
		win.AttachThreadInput(int32(cur), int32(fgThread), false)
	}
}

func (a *App) restoreMainWindow() {
	if a == nil || a.mw == nil {
		return
	}
	hwnd := a.mw.Handle()
	if hwnd == 0 {
		return
	}
	// Hidden-to-tray windows need SW_SHOW; minimised windows are still
	// "visible" so they need SW_RESTORE. bringMainWindowToFront handles both
	// and reliably moves the window to the foreground for tray/second-launch.
	a.bringMainWindowToFront()
	a.stopTaskbarFlash()
}

// openNotificationTarget is the NotifyIcon.MessageClicked handler for
// informational balloons (first close-to-tray hint / screenshot saved hint):
// clicking one restores the window. Chat messages no longer use system balloons,
// so notificationPeer stays empty for them.
func (a *App) openNotificationTarget() {
	if a == nil || a.mw == nil || a.quitting.Load() {
		return
	}
	peer := a.notificationPeer
	a.notificationPeer = ""
	if peer != "" {
		if _, ok := a.peerByID[peer]; ok {
			// A notification is about a message, so switch the middle column
			// back to the conversation list (and restore the composer if the
			// contact book was open) before opening its row.
			if a.railTab != "messages" {
				a.switchRailTab("messages")
			}
			if a.searchQuery != "" {
				a.searchQuery = ""
				if a.searchEdit != nil {
					_ = a.searchEdit.SetText("")
				}
			}
			a.selectPeer(peer)
		}
	}
	a.showMainWindow()
}

// pickNotification marks every newly observed incoming message as handled and
// returns the newest one that deserves a quiet unread alert (tray red dot,
// unread counters, taskbar flash). Using message IDs instead of timestamps
// means a peer whose clock is ahead cannot make the same message trigger
// alerts repeatedly, and existing unread history at startup stays silent (the
// caller seeds seen with the initial history).
func pickNotification(messages []*model.ChatMessage, seen map[string]struct{}, known func(string) bool, viewing func(string) bool) *model.ChatMessage {
	var latest *model.ChatMessage
	for _, m := range messages {
		if m == nil || m.ID == "" || m.Direction != model.DirectionIn || m.Recalled {
			continue
		}
		if _, ok := seen[m.ID]; ok {
			continue
		}
		if seen != nil {
			seen[m.ID] = struct{}{}
		}
		if m.Read {
			continue
		}
		if known != nil && !known(m.PeerID) {
			continue
		}
		if viewing != nil && viewing(m.PeerID) {
			continue
		}
		if latest == nil || m.Timestamp >= latest.Timestamp {
			latest = m
		}
	}
	return latest
}

// trayBlinkInterval is the WeChat-style unread blink cadence for the
// notification-area icon (alternating normal / red-dot variants).
var trayBlinkInterval = 500 * time.Millisecond

// setTrayUnread drives the WeChat-style tray unread feedback: while unread
// messages exist the tray icon blinks between the normal mark and the red-dot
// variant (eventPump calls toggleTrayBlink every trayBlinkInterval); once
// everything is read the icon settles back on the normal mark. The red dot is
// shown immediately so the first new message is visible before the first
// blink tick.
func (a *App) setTrayUnread(unread bool) {
	if a == nil || a.notify == nil {
		return
	}
	want := unread && a.trayBadgeIcon != nil
	if want == a.trayBlinkActive.Load() {
		return
	}
	a.trayBlinkActive.Store(want)
	a.applyTrayIcon(want)
}

// applyTrayIcon selects the base or red-dot icon. Caller is on the UI thread.
func (a *App) applyTrayIcon(unread bool) {
	if a == nil || a.notify == nil {
		return
	}
	if unread == a.trayBadgeOn {
		return
	}
	var icon walk.Image = a.icon
	if unread {
		if a.trayBadgeIcon == nil {
			return
		}
		icon = a.trayBadgeIcon
	}
	if err := a.notify.SetIcon(icon); err != nil {
		slog.Warn("set tray unread icon failed", "err", err)
		return
	}
	a.trayBadgeOn = unread
}

// toggleTrayBlink advances one phase of the unread blink. It runs on the UI
// thread from eventPump while trayBlinkActive is set.
func (a *App) toggleTrayBlink() {
	if a == nil || a.notify == nil || a.quitting.Load() || !a.trayBlinkActive.Load() {
		return
	}
	a.applyTrayIcon(!a.trayBadgeOn)
}
