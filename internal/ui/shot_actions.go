package ui

import (
	"errors"
	"fmt"
	"image"
	stddraw "image/draw"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var (
	procShotMessageBoxW = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW")
)

const (
	shotSaveTitle = "保存 XChat 截图"
)

// shotDir is the local screenshot directory: <dataDir>/screenshots. It is
// created lazily only when a screenshot is actually saved or sent.
func (a *App) shotDir() string {
	dir := ""
	if a != nil {
		dir = a.self.DataDir
		if dir == "" && a.svc != nil {
			dir = a.svc.Self().DataDir
		}
	}
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dir = filepath.Join(base, "XChat")
		} else {
			dir = os.TempDir()
		}
	}
	return filepath.Join(dir, "screenshots")
}

func shotDefaultFilename(t time.Time) string {
	return "XChat截图_" + t.Format("20060102_150405") + ".png"
}

// shotUniquePath returns a non-existing PNG path in dir. The first candidate
// follows the product naming exactly; collisions in the same second get _2,
// _3, … suffixes.
func shotUniquePath(dir string, t time.Time) string {
	base := shotDefaultFilename(t)
	candidate := filepath.Join(dir, base)
	if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	stem := strings.TrimSuffix(base, ".png")
	for i := 2; i < 10000; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s_%d.png", stem, i))
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d.png", stem, time.Now().UnixNano()))
}

func shotEnsurePNGExt(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return path
	}
	if strings.EqualFold(filepath.Ext(path), ".png") {
		return path
	}
	return path + ".png"
}

// saveShotPNG writes atomically: encode to a temp file in the destination
// folder, close it, then rename. Canceling a screenshot never reaches this
// function; a failed save never leaves a half-written PNG at the target path.
func saveShotPNG(path string, img *image.RGBA) error {
	path = shotEnsurePNGExt(path)
	if img == nil {
		return errors.New("empty image")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".xchat-shot-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := png.Encode(tmp, img); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// A save-dialog overwrite may hit a lingering destination handle.
		if removeErr := os.Remove(path); removeErr == nil {
			if err2 := os.Rename(tmpName, path); err2 == nil {
				ok = true
				return nil
			}
		}
		return err
	}
	ok = true
	return nil
}

// renderFinalImage renders screenshot[selection] + annotations at 1:1 physical
// pixels. Overlay chrome (dim, border, handles, badge, toolbar) is never part
// of this image; annotations use the same coordinates and renderer as the live
// preview, so the PNG matches what the user saw inside the selection.
func (s *shotSession) renderFinalImage() (*image.RGBA, error) {
	if s == nil || s.screen == nil || s.sel.Empty() {
		return nil, errors.New("empty selection")
	}
	w, h := s.sel.Dx(), s.sel.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	stddraw.Draw(out, out.Bounds(), s.screen, s.sel.Min, stddraw.Src)
	if layer := s.renderAnnotationsLayer(); layer != nil {
		stddraw.Draw(out, out.Bounds(), layer, image.Point{}, stddraw.Over)
	}
	return out, nil
}

func (s *shotSession) shouldActivateMainOnDismiss() bool {
	return s.mainWasForeground || s.origin == "button" || s.origin == "automation"
}

func (a *App) recordShotResult(outcome, path, reason string, err error) {
	if a == nil {
		return
	}
	a.lastShotOutcome = outcome
	a.lastShotPath = path
	a.lastShotReason = reason
	a.lastShotError = ""
	if err != nil {
		a.lastShotError = err.Error()
	}
}

// cancel discards the screenshot (and any in-progress text edit) without
// writing a file or sending a message, then restores the main window.
func (s *shotSession) cancel(reason string) {
	if s == nil || s.closing || s.busy {
		return
	}
	s.outcome = "canceled"
	s.closeReason = reason
	s.app.recordShotResult("canceled", "", reason, nil)
	slog.Info("screenshot canceled", "reason", reason, "origin", s.origin)
	activate := s.shouldActivateMainOnDismiss()
	if reason == "quit" || reason == "shutdown" || reason == "main-close" {
		activate = false
	}
	s.finishClose(activate)
}

// copyAndClose copies the annotated selection as both CF_DIB and PNG, closes
// the overlay, and does not create a file or send a message.
func (s *shotSession) copyAndClose() {
	if s == nil || s.closing || s.busy {
		return
	}
	s.commitTextEdit()
	if s.sel.Empty() {
		return
	}
	s.busy = true
	img, err := s.renderFinalImage()
	if err != nil {
		s.busy = false
		s.showOverlayError("复制截图失败", "暂时无法生成截图，请重试。")
		return
	}
	if err := clipboardWriteImage(img, s.hwnd); err != nil {
		s.busy = false
		s.showOverlayError("复制截图失败", "暂时无法写入剪贴板，请稍后重试。")
		return
	}
	s.outcome = "copied"
	s.closeReason = "copy"
	s.app.recordShotResult("copied", "", "copy", nil)
	s.lastSavedPath = ""
	s.lastSentPath = ""
	s.busy = false
	slog.Info("screenshot copied to clipboard", "width", img.Rect.Dx(), "height", img.Rect.Dy())
	s.finishClose(s.shouldActivateMainOnDismiss())
}

// handleSaveButton renders the annotated selection and opens the native
// Windows Save dialog. Saving never sends a message. On success the overlay
// closes; on failure it stays open so the user can retry.
func (s *shotSession) handleSaveButton() {
	if s == nil || s.closing || s.busy || s.modal {
		return
	}
	s.commitTextEdit()
	if s.sel.Empty() {
		return
	}
	s.busy = true
	img, err := s.renderFinalImage()
	if err != nil {
		s.busy = false
		s.showOverlayError("保存截图失败", "暂时无法生成截图，请重试。")
		return
	}
	s.busy = false
	s.modal = true
	s.hoverBtn = ""
	s.invalidate()
	if s.mouseDown {
		win.ReleaseCapture()
		s.mouseDown = false
	}
	path, ok := s.pickSavePath()
	if !ok {
		s.modal = false
		s.reactivate()
		s.invalidate()
		return
	}
	if err := saveShotPNG(path, img); err != nil {
		s.modal = false
		s.reactivate()
		s.showOverlayError("保存截图失败", "无法写入所选位置：\r\n"+err.Error())
		return
	}
	s.lastSavedPath = path
	s.outcome = "saved"
	s.closeReason = "save"
	s.app.recordShotResult("saved", path, "save", nil)
	s.modal = false
	slog.Info("screenshot saved", "path", path, "width", img.Rect.Dx(), "height", img.Rect.Dy())
	s.finishClose(s.shouldActivateMainOnDismiss())
}

// finishSend is Enter / ✓ / double-click inside the selection. The annotated
// PNG is written to <dataDir>/screenshots with a unique name and staged in the
// composer of the selected friend as a preview; the real transfer only happens
// when the user clicks 发送 (or presses Enter) in the input box.
func (s *shotSession) finishSend() {
	if s == nil || s.closing || s.busy || s.modal {
		return
	}
	s.commitTextEdit()
	if s.phase != shotPhaseSelected || s.sel.Empty() {
		return
	}
	s.busy = true
	img, err := s.renderFinalImage()
	if err != nil {
		s.busy = false
		s.showOverlayError("保存截图失败", "暂时无法生成截图，请重试。")
		return
	}
	app := s.app
	dir := app.shotDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.busy = false
		s.showOverlayError("保存截图失败", "无法创建本地截图目录：\r\n"+err.Error())
		return
	}
	path := shotUniquePath(dir, time.Now())
	if err := saveShotPNG(path, img); err != nil {
		s.busy = false
		s.showOverlayError("保存截图失败", "无法保存截图文件：\r\n"+err.Error())
		return
	}
	s.lastSavedPath = path
	s.lastSentPath = ""
	peer := s.peerID
	wasVisible := s.wasVisible
	s.outcome = "pending"
	s.closeReason = "confirm"
	app.recordShotResult("pending", path, "confirm", nil)
	s.busy = false
	slog.Info("screenshot staged for composer", "path", path, "width", img.Rect.Dx(), "height", img.Rect.Dy(), "peer", peer)

	// Close the overlay and bring the chat back before staging the attachment
	// so the preview is visible immediately. Hidden-in-tray sessions stay hidden.
	s.finishClose(wasVisible)

	// The selected friend could theoretically disappear while the overlay was
	// open (or the service may be shutting down). Never lose the image: fall
	// back to the clipboard and a restrained notification.
	if peer == "" || app.selectedPeer != peer || !shotAppPeerAvailable(app, peer) {
		if err := clipboardWriteImage(img, app.mw.Handle()); err != nil {
			slog.Warn("screenshot saved but clipboard fallback failed", "err", err)
		}
		app.notifyShotHint("截图已保存", "当前没有选中的好友，截图已保存到本地并复制到剪贴板。")
		app.recordShotResult("saved-copied", path, "no-peer", nil)
		app.refreshData(false)
		app.invalidateAll()
		return
	}
	app.stagePendingShot(peer, path)
}

func shotUTF16Multi(parts ...string) []uint16 {
	out := make([]uint16, 0, 128)
	for _, p := range parts {
		for _, r := range p {
			if r == 0 {
				continue
			}
			if r <= 0xFFFF {
				out = append(out, uint16(r))
			} else {
				r -= 0x10000
				out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
			}
		}
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

// showOverlayError shows a modal warning owned by the overlay (so it is not
// hidden behind the topmost capture window) and restores overlay focus.
func (s *shotSession) showOverlayError(title, text string) {
	if s == nil || s.closing {
		return
	}
	wasModal := s.modal
	s.modal = true
	tPtr, _ := windows.UTF16PtrFromString(title)
	mPtr, _ := windows.UTF16PtrFromString(text)
	if s.hwnd != 0 {
		procShotMessageBoxW.Call(uintptr(s.hwnd), uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), 0x00000030) // MB_OK | MB_ICONWARNING
	}
	s.modal = wasModal
	if !s.closing {
		s.reactivate()
		s.invalidate()
	}
}

// notifyShotHint is the restrained, non-modal feedback path: a tray balloon
// when available, and a normal message box only if the tray icon is missing.
// Success sends with XChat visible intentionally show no dialog at all — the
// new image card in the chat is the feedback.
func (a *App) notifyShotHint(title, message string) {
	if a == nil {
		return
	}
	slog.Info("screenshot notice", "title", title, "message", message)
	if a.notify != nil {
		// Info hints are not message notifications: clicking them should only
		// restore the window, never open a previously notified chat.
		a.notificationPeer = ""
		_ = a.notify.ShowInfo(title, message)
		return
	}
	if a.mw != nil {
		walk.MsgBox(a.mw, title, message, walk.MsgBoxOK|walk.MsgBoxIconInformation)
	}
}

// closeShotForMainClose is called from App.onClosing so a full-screen overlay
// can never survive its owner being hidden/closed (for example by automation
// or session shutdown). It skips foreground restoration.
func (a *App) closeShotForMainClose() {
	if a == nil || a.shot == nil {
		return
	}
	a.shot.cancel("main-close")
}

// abortShotForQuit is called from App.quit before the main window is closed.
func (a *App) abortShotForQuit() {
	if a == nil || a.shot == nil {
		return
	}
	a.shot.cancel("quit")
}
