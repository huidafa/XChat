package ui

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Native Save dialog via the modern Windows Common Item Dialog
// (IFileSaveDialog). The legacy GetSaveFileNameW compatibility shim proved
// unreliable about lpstrInitialDir on this Windows build (it intermittently
// opened in Documents instead of <dataDir>/screenshots). IFileDialog::SetFolder
// is explicit and reliable, gives the same modern Explorer-style dialog as
// WeChat/VS Code, and still leaves the final path choice to the user.
//
// All calls are raw COM vtable calls (no CGO); walk has already initialized
// OLE/COM in STA mode on the UI thread.

type shotGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	procShotCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	procShotSHCreateItem     = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")

	shotCLSIDFileSaveDialog = shotGUID{0xC0B4E2F3, 0xBA21, 0x4773, [8]byte{0x8D, 0xBA, 0x33, 0x5E, 0xC9, 0x46, 0xEB, 0x8B}}
	shotIIDIFileSaveDialog  = shotGUID{0x84BCCD23, 0x5FDE, 0x4CDB, [8]byte{0xAE, 0xA4, 0xAF, 0x64, 0xB8, 0x3D, 0x78, 0xAB}}
	shotIIDIShellItem       = shotGUID{0x43826D1E, 0xE718, 0x42EE, [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

// IFileDialog / IModalWindow vtable slots (IUnknown is 0..2).
const (
	shotIFileDialogShow                = 3
	shotIFileDialogSetFileTypes        = 4
	shotIFileDialogSetFileTypeIndex    = 5
	shotIFileDialogSetOptions          = 9
	shotIFileDialogGetOptions          = 10
	shotIFileDialogSetFolder           = 12
	shotIFileDialogSetFileName         = 15
	shotIFileDialogSetTitle            = 17
	shotIFileDialogGetResult           = 20
	shotIFileDialogSetDefaultExtension = 22
	shotIShellItemGetDisplayName       = 5
	shotCOMReleaseSlot                 = 2
	shotSIGDNFilesysPath               = 0x80058000
	shotCLSCTXInprocServer             = 0x1
	shotFOSOverwritePrompt             = 0x00000002
	shotFOSNoChangeDir                 = 0x00000008
	shotFOSForceFileSystem             = 0x00000040
	shotFOSPathMustExist               = 0x00000800
	shotFOSNoReadOnlyReturn            = 0x00008000
	shotHRESULTFromWin32ErrorCancelled = 0x800704C7
)

type shotFilterSpec struct {
	Name *uint16
	Spec *uint16
}

func shotCOM(obj unsafe.Pointer, slot int, args ...uintptr) uintptr {
	if obj == nil {
		return 0x80004003 // E_POINTER
	}
	vtbl := *(*unsafe.Pointer)(obj)
	if vtbl == nil {
		return 0x80004003
	}
	slotPtr := unsafe.Add(vtbl, uintptr(slot)*unsafe.Sizeof(uintptr(0)))
	fn := *(*unsafe.Pointer)(slotPtr)
	if fn == nil {
		return 0x80004003
	}
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(obj))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(uintptr(fn), all...)
	return r
}

func shotCOMRelease(obj unsafe.Pointer) {
	if obj != nil {
		shotCOM(obj, shotCOMReleaseSlot)
	}
}

func shotHRFailed(hr uintptr) bool { return int32(hr) < 0 }

// pickSavePathModern opens IFileSaveDialog with the screenshots folder and
// the generated default filename preselected. It returns (path, accepted,
// error). A non-nil error means the modern dialog could not be created before
// it was shown, letting the caller fall back to the legacy dialog.
func (s *shotSession) pickSavePathModern(dir, baseName string) (string, bool, error) {
	var dlg unsafe.Pointer
	hr, _, _ := procShotCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&shotCLSIDFileSaveDialog)),
		0,
		shotCLSCTXInprocServer,
		uintptr(unsafe.Pointer(&shotIIDIFileSaveDialog)),
		uintptr(unsafe.Pointer(&dlg)),
	)
	if shotHRFailed(hr) || dlg == nil {
		return "", false, fmt.Errorf("CoCreateInstance(FileSaveDialog) hr=0x%08X", uint32(hr))
	}
	defer shotCOMRelease(dlg)

	// Initial folder (IShellItem for <dataDir>/screenshots).
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", false, err
	}
	var folder unsafe.Pointer
	hr, _, _ = procShotSHCreateItem.Call(
		uintptr(unsafe.Pointer(dirPtr)),
		0,
		uintptr(unsafe.Pointer(&shotIIDIShellItem)),
		uintptr(unsafe.Pointer(&folder)),
	)
	runtime.KeepAlive(dirPtr)
	if shotHRFailed(hr) || folder == nil {
		return "", false, fmt.Errorf("SHCreateItemFromParsingName(%q) hr=0x%08X", dir, uint32(hr))
	}
	defer shotCOMRelease(folder)

	// Looks: title, PNG filter, default filename/extension.
	titlePtr, _ := windows.UTF16PtrFromString(shotSaveTitle)
	namePtr, _ := windows.UTF16PtrFromString(baseName)
	extPtr, _ := windows.UTF16PtrFromString("png")
	f1Name, _ := windows.UTF16PtrFromString("PNG 图片 (*.png)")
	f1Spec, _ := windows.UTF16PtrFromString("*.png")
	f2Name, _ := windows.UTF16PtrFromString("所有文件 (*.*)")
	f2Spec, _ := windows.UTF16PtrFromString("*.*")
	specs := []shotFilterSpec{
		{Name: f1Name, Spec: f1Spec},
		{Name: f2Name, Spec: f2Spec},
	}

	ok := true
	if shotHRFailed(shotCOM(dlg, shotIFileDialogSetTitle, uintptr(unsafe.Pointer(titlePtr)))) {
		ok = false
	}
	if ok && shotHRFailed(shotCOM(dlg, shotIFileDialogSetFileTypes, 2, uintptr(unsafe.Pointer(&specs[0])))) {
		ok = false
	}
	if ok && shotHRFailed(shotCOM(dlg, shotIFileDialogSetFileTypeIndex, 1)) {
		ok = false
	}
	if ok && shotHRFailed(shotCOM(dlg, shotIFileDialogSetFolder, uintptr(folder))) {
		ok = false
	}
	if ok && shotHRFailed(shotCOM(dlg, shotIFileDialogSetFileName, uintptr(unsafe.Pointer(namePtr)))) {
		ok = false
	}
	if ok && shotHRFailed(shotCOM(dlg, shotIFileDialogSetDefaultExtension, uintptr(unsafe.Pointer(extPtr)))) {
		ok = false
	}
	if ok {
		var opts uint32
		if shotHRFailed(shotCOM(dlg, shotIFileDialogGetOptions, uintptr(unsafe.Pointer(&opts)))) {
			opts = 0
		}
		opts |= shotFOSOverwritePrompt | shotFOSNoChangeDir | shotFOSForceFileSystem | shotFOSPathMustExist | shotFOSNoReadOnlyReturn
		if shotHRFailed(shotCOM(dlg, shotIFileDialogSetOptions, uintptr(opts))) {
			ok = false
		}
	}
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(namePtr)
	runtime.KeepAlive(extPtr)
	runtime.KeepAlive(specs)
	runtime.KeepAlive(f1Name)
	runtime.KeepAlive(f1Spec)
	runtime.KeepAlive(f2Name)
	runtime.KeepAlive(f2Spec)
	if !ok {
		return "", false, errors.New("IFileSaveDialog setup failed")
	}

	// Modal native dialog owned by the topmost overlay. While it is open,
	// s.modal keeps our WM_ACTIVATE handler from treating the dialog's
	// foreground change as Alt+Tab away from the screenshot.
	hr = shotCOM(dlg, shotIFileDialogShow, uintptr(s.hwnd))
	if shotHRFailed(hr) {
		if uint32(hr) != shotHRESULTFromWin32ErrorCancelled {
			slog.Debug("screenshot save dialog closed", "hr", fmt.Sprintf("0x%08X", uint32(hr)))
		}
		return "", false, nil
	}
	var item unsafe.Pointer
	hr = shotCOM(dlg, shotIFileDialogGetResult, uintptr(unsafe.Pointer(&item)))
	if shotHRFailed(hr) || item == nil {
		return "", false, errors.New("save dialog returned no file")
	}
	defer shotCOMRelease(item)
	var psz unsafe.Pointer
	hr = shotCOM(item, shotIShellItemGetDisplayName, shotSIGDNFilesysPath, uintptr(unsafe.Pointer(&psz)))
	if shotHRFailed(hr) || psz == nil {
		return "", false, errors.New("save dialog result has no filesystem path")
	}
	path := windows.UTF16PtrToString((*uint16)(psz))
	windows.CoTaskMemFree(psz)
	if path == "" {
		return "", false, nil
	}
	return path, true, nil
}

// pickSavePath is the single entry used by the Save button, Ctrl+S and
// automation. It prefers IFileSaveDialog and falls back to GetSaveFileNameW
// only if COM setup fails before a dialog is shown.
func (s *shotSession) pickSavePath() (string, bool) {
	dir := s.app.shotDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.showOverlayError("保存截图失败", "无法创建截图目录：\r\n"+err.Error())
		return "", false
	}
	baseName := filepath.Base(shotUniquePath(dir, time.Now()))
	path, accepted, err := s.pickSavePathModern(dir, baseName)
	if err == nil {
		if !accepted {
			return "", false
		}
		path = shotEnsurePNGExt(path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		return path, true
	}
	slog.Warn("modern save dialog unavailable; falling back", "err", err)
	return s.pickSavePathLegacy(dir, baseName)
}

// pickSavePathLegacy is the GetSaveFileNameW fallback kept for environments
// where COM/IFileSaveDialog setup fails before the dialog is shown.
func (s *shotSession) pickSavePathLegacy(dir, baseName string) (string, bool) {
	candidate := filepath.Join(dir, baseName)
	if _, err := os.Stat(candidate); err == nil {
		candidate = shotUniquePath(dir, time.Now())
		baseName = filepath.Base(candidate)
	}
	buf := make([]uint16, 32768)
	u, _ := windows.UTF16FromString(baseName)
	copy(buf, u)
	title := make([]uint16, 256)
	uTitle, _ := windows.UTF16FromString(baseName)
	copy(title, uTitle)

	filter := shotUTF16Multi("PNG 图片 (*.png)", "*.png", "所有文件 (*.*)", "*.*")
	initDir, _ := windows.UTF16PtrFromString(dir)
	titlePtr, _ := windows.UTF16PtrFromString(shotSaveTitle)
	defExt, _ := windows.UTF16PtrFromString("png")
	ofn := win.OPENFILENAME{
		LStructSize:     uint32(unsafe.Sizeof(win.OPENFILENAME{})),
		HwndOwner:       0,
		LpstrFilter:     &filter[0],
		NFilterIndex:    1,
		LpstrFile:       &buf[0],
		NMaxFile:        uint32(len(buf)),
		LpstrFileTitle:  &title[0],
		NMaxFileTitle:   uint32(len(title)),
		LpstrInitialDir: initDir,
		LpstrTitle:      titlePtr,
		Flags:           win.OFN_EXPLORER | win.OFN_OVERWRITEPROMPT | win.OFN_PATHMUSTEXIST | win.OFN_NOCHANGEDIR | win.OFN_HIDEREADONLY,
		LpstrDefExt:     defExt,
	}
	accepted := win.GetSaveFileName(&ofn)
	runtime.KeepAlive(initDir)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(defExt)
	runtime.KeepAlive(filter)
	runtime.KeepAlive(title)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(&ofn)
	if !accepted {
		return "", false
	}
	path := windows.UTF16ToString(buf)
	if path == "" {
		return "", false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return shotEnsurePNGExt(path), true
}
