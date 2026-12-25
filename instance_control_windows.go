package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"qingchat/internal/ui"
)

const (
	waitTimeout = 258 // WAIT_TIMEOUT (x/sys/windows exposes it only as an Errno)

	// Hidden developer-only switches for automated testing. Normal launches
	// never honor them and always use the single-instance scope below.
	testMultiInstanceEnv = "QINGCHAT_TEST_MULTI"
	testInstanceScopeEnv = "QINGCHAT_TEST_INSTANCE_SCOPE"

	mainWindowClass = "Walk_MainWindow_Class"
)

func multiInstanceForTesting() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(testMultiInstanceEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// instanceScopeDir decides what the single-instance mutex and show event are
// keyed on. Normal launches always use the current user's default data
// directory, not the -data argument: even passing a different -data must not
// allow a second XChat, and clicking the app should simply surface the running
// window. Tests may opt into a private single-instance scope or (for chat/file
// fixtures that need two peers) into per-directory multi-instance mode.
func instanceScopeDir(dir string) (string, error) {
	if scope := strings.TrimSpace(os.Getenv(testInstanceScopeEnv)); scope != "" {
		return "test-scope:" + scope, nil
	}
	if multiInstanceForTesting() {
		return dir, nil
	}
	return defaultDataDirPath()
}

// acquireInstanceMutex creates a mutex for the given instance scope. The
// returned release function closes it; errAlreadyRunning means another XChat
// owns the scope (for normal use: the current Windows user's single instance).
func acquireInstanceMutex(scope string) (func(), error) {
	sum := sha256.Sum256([]byte(scope))
	name := mutexNamePrefix + hex.EncodeToString(sum[:8])
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateMutex(nil, false, ptr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if handle != 0 {
				_ = windows.CloseHandle(handle)
			}
			return nil, errAlreadyRunning
		}
		return nil, err
	}
	return func() { _ = windows.CloseHandle(handle) }, nil
}

// instanceControl lets a newly launched second process ask the already-running
// instance to show/restore its window. It is deliberately show-only: launching
// the app again must never present a yes/no/cancel dialog or terminate the
// running instance. A named auto-reset event avoids a network listener or
// shared file.
type instanceControl struct {
	show windows.Handle
}

func instanceEventName(scope string) string {
	sum := sha256.Sum256([]byte(scope))
	return "Local\\XChatCtl-Show-" + hex.EncodeToString(sum[:8])
}

func createInstanceControl(scope string) (*instanceControl, error) {
	show, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(instanceEventName(scope)))
	if err != nil {
		return nil, err
	}
	return &instanceControl{show: show}, nil
}

func (c *instanceControl) Close() {
	if c == nil {
		return
	}
	if c.show != 0 {
		_ = windows.CloseHandle(c.show)
		c.show = 0
	}
}

// watch waits for a second-instance show request and dispatches it to the UI
// thread. The event is auto-reset, so each launch surfaces the window once.
func (c *instanceControl) watch(app *ui.App, stop <-chan struct{}, logger *slog.Logger) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		ev, err := windows.WaitForSingleObject(c.show, 200)
		if err != nil {
			logger.Warn("instance control wait failed", "err", err)
			return
		}
		switch ev {
		case windows.WAIT_OBJECT_0:
			logger.Info("second instance requested show")
			app.ShowFromTray()
		case waitTimeout:
			continue
		}
	}
}

func signalExistingInstance(scope string) error {
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, windows.StringToUTF16Ptr(instanceEventName(scope)))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

// focusExistingXChatWindow is a fallback for a running instance that predates
// the per-scope show event (or whose event could not be created): find the
// standard-window-class main window and restore/foreground it directly.
func findExistingXChatWindow() win.HWND {
	cls, err := windows.UTF16PtrFromString(mainWindowClass)
	if err != nil {
		return 0
	}
	main := win.FindWindow(cls, nil)
	if main == 0 {
		return 0
	}
	var pid uint32
	win.GetWindowThreadProcessId(main, &pid)
	// Prefer the topmost visible window of that process: when a modal dialog
	// (Settings / 个人资料 / screenshot overlay) is open, activating the disabled
	// main window underneath would not bring the modal to the front.
	var visible win.HWND
	cb := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var wpid uint32
		win.GetWindowThreadProcessId(win.HWND(hwnd), &wpid)
		if wpid == pid && windows.IsWindowVisible(hwnd) {
			visible = win.HWND(hwnd)
			return 0 // EnumWindows enumerates in top-to-bottom Z order.
		}
		return 1
	})
	_ = windows.EnumWindows(cb, nil)
	if visible != 0 {
		return visible
	}
	// Hidden in the notification area: the main window is not visible, so the
	// enumeration found nothing; return it to be shown/restored explicitly.
	return main
}

var procAllowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// activateExistingWindow restores and foregrounds a window owned by the other
// XChat process. Attaching to the current foreground thread's input queue makes
// SetForegroundWindow reliable even though this launcher process is exiting.
func activateExistingWindow(hwnd win.HWND) {
	if hwnd == 0 {
		return
	}
	// We are the process the user just launched, so we may hand foreground
	// permission to the already-running instance.
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(0xFFFFFFFF)) // ASFW_ANY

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
	if win.IsIconic(hwnd) {
		win.ShowWindow(hwnd, win.SW_RESTORE)
	} else {
		win.ShowWindow(hwnd, win.SW_SHOW)
	}
	win.BringWindowToTop(hwnd)
	win.SetForegroundWindow(hwnd)
	win.SetActiveWindow(hwnd)
	win.SetFocus(hwnd)
	if attached {
		win.AttachThreadInput(int32(cur), int32(fgThread), false)
	}
}

// focusExistingInstance runs in the newly launched process after the scope
// mutex reports an existing instance. The default and only user-visible result
// is "use the running program": restore/focus its window and exit quietly.
// There is no choice dialog and no way to terminate the running instance from
// here; exiting XChat is done from its own avatar menu or tray menu.
func focusExistingInstance(scope string) {
	// Default behavior: restore and foreground the already-running program.
	// Doing this directly from the launching process (then also nudging the
	// show event so the owner refreshes its read state) is more reliable than
	// an event alone, which can leave the old window visible but not focused.
	//
	// A very fast double-click can reach here while the first instance is still
	// creating its UI/watcher. Retry briefly for either a findable window or the
	// show event instead of popping an unnecessary notice.
	deadline := time.Now().Add(2500 * time.Millisecond)
	for {
		hwnd := findExistingXChatWindow()
		signaled := signalExistingInstance(scope) == nil
		if hwnd != 0 {
			activateExistingWindow(hwnd)
			slog.Info("second instance focused existing window", "signaled", signaled)
			return
		}
		if signaled {
			// The auto-reset show event stays pending until the owner's watcher
			// starts, so it will surface the window as soon as the UI is ready.
			slog.Info("second instance signaled show; existing UI is starting")
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	// Very old build without the control event and no discoverable main window:
	// still stay silent and single-instance, with only a plain informational note.
	walk.MsgBox(nil, "XChat 已在运行",
		"XChat 已经在运行。\r\n\r\n它可能最小化在任务栏，或隐藏在通知区域（Windows 11 可点任务栏右下角 ^ 展开）。点击 XChat 图标即可回到窗口。",
		walk.MsgBoxOK|walk.MsgBoxIconInformation|walk.MsgBoxSetForeground)
}
