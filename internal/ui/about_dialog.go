package ui

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// about_dialog.go implements the dedicated 关于 XChat dialog, reached from the
// bottom of the Settings navigation rail (关于 XChat). It records the app
// version, build timestamp, runtime, data directory and executable location,
// and can copy that information to the clipboard.
const (
	aboutClientW = 540
	aboutClientH = 492
	aboutPad     = 36

	aboutVersionCardY = 112
	aboutVersionCardH = 150
	aboutPathsCardY   = 276
	aboutPathsCardH   = 100
)

// aboutInfo is the version/build information recorded by build.ps1 and the
// running process. Pure formatters below are unit tested.
type aboutInfo struct {
	Version        string
	BuildTime      string
	Runtime        string
	DataDir        string
	DataDirDisplay string
	ExePath        string
}

// aboutDataDirDisplay keeps the default per-user data directory readable in
// the dialog (e.g. %APPDATA%\XChat) while 复制版本信息 records the full path.
func aboutDataDirDisplay(full string) string {
	full = strings.TrimSpace(full)
	if full == "" {
		return full
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		if strings.EqualFold(filepath.Clean(full), filepath.Clean(filepath.Join(base, "XChat"))) {
			return `%APPDATA%\XChat`
		}
	}
	return full
}

func aboutVersionCardRect() walk.Rectangle {
	return walk.Rectangle{X: aboutPad, Y: aboutVersionCardY, Width: aboutClientW - 2*aboutPad, Height: aboutVersionCardH}
}

func aboutPathsCardRect() walk.Rectangle {
	return walk.Rectangle{X: aboutPad, Y: aboutPathsCardY, Width: aboutClientW - 2*aboutPad, Height: aboutPathsCardH}
}

func aboutFooterButtons() (copyInfo, closeBtn walk.Rectangle) {
	closeBtn = walk.Rectangle{X: aboutClientW - aboutPad - 84, Y: aboutClientH - 46, Width: 84, Height: 34}
	copyInfo = walk.Rectangle{X: closeBtn.X - 10 - 132, Y: closeBtn.Y, Width: 132, Height: 34}
	return
}

// formatAboutBuildTime turns the RFC3339 build timestamp written by build.ps1
// into a compact local display value. Direct `go build` runs have no stamp.
func formatAboutBuildTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "开发构建（未记录构建时间）"
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Format("2006-01-02 15:04")
	}
	return raw
}

func formatAboutRuntime() string {
	osName := runtime.GOOS
	if osName == "windows" {
		osName = "Windows"
	}
	goVersion := strings.TrimPrefix(runtime.Version(), "go")
	return fmt.Sprintf("%s · %s · Go %s", osName, runtime.GOARCH, goVersion)
}

func (a *App) aboutInfo() aboutInfo {
	version := strings.TrimSpace(a.version)
	if version == "" {
		version = "0.1.0"
	}
	dataDir := strings.TrimSpace(a.dataDir)
	if dataDir == "" {
		dataDir = "未提供"
	}
	exe := currentExecutablePath()
	if exe == "" {
		exe = "未知"
	}
	return aboutInfo{
		Version:        version,
		BuildTime:      formatAboutBuildTime(a.buildTime),
		Runtime:        formatAboutRuntime(),
		DataDir:        dataDir,
		DataDirDisplay: aboutDataDirDisplay(dataDir),
		ExePath:        exe,
	}
}

// clipboardText is the diagnostic block copied by 复制版本信息.
func (i aboutInfo) clipboardText() string {
	return fmt.Sprintf("XChat %s\r\n构建时间：%s\r\n运行环境：%s\r\n数据目录：%s\r\n程序位置：%s\r\n",
		i.Version, i.BuildTime, i.Runtime, i.DataDir, i.ExePath)
}

func (a *App) showAboutDialog(owner walk.Form) {
	if a.mw == nil {
		return
	}
	if owner == nil {
		owner = a.mw
	}
	a.closeRecallMenu()
	a.closeAvatarMenu()

	// Settings may already be the active modal dialog. Remember its interaction
	// state so the About dialog can restore it when closed (the About dialog is
	// simply another modal above Settings, not a replacement).
	prevDialog, prevUI, prevAuto := a.activeDialog, a.activeDialogUI, a.settingsAuto
	info := a.aboutInfo()
	copied := false
	copyErr := ""

	var (
		dlg  *walk.Dialog
		body *walk.CustomWidget
	)
	u := &dialogUI{app: a}

	dlg, err := walk.NewDialogWithFixedSize(owner)
	if err != nil {
		walk.MsgBox(a.mw, "打开关于失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	defer dlg.Dispose()
	a.activeDialog = dlg
	a.activeDialogUI = u
	a.settingsAuto = nil
	defer func() {
		a.activeDialog = prevDialog
		a.activeDialogUI = prevUI
		a.settingsAuto = prevAuto
	}()
	_ = dlg.SetTitle("关于 - XChat")
	_ = dlg.SetIcon(a.icon)
	setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
	dlg.SetSuspended(true)

	paint := func(canvas *walk.Canvas, update walk.Rectangle) error {
		if body == nil {
			return nil
		}
		b := body.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return nil
		}
		a.paintAboutDialog(canvas, u, b.Width, b.Height, info, copied, copyErr)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		walk.MsgBox(a.mw, "打开关于失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	body.SetPaintMode(walk.PaintBuffered)
	body.SetInvalidatesOnResize(true)
	u.body = body

	restyle := func() {
		dlg.SetBackground(newBgBrush(colPane))
		setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
		if body != nil {
			_ = body.Invalidate()
		}
	}
	u.restyle = restyle

	closed := false
	closeDialog := func() {
		if closed {
			return
		}
		closed = true
		dlg.Cancel()
	}
	copyInfo := func() {
		if err := walk.Clipboard().SetText(info.clipboardText()); err != nil {
			copyErr = "复制失败，请稍后重试。"
			copied = false
			slog.Warn("about: copy version info failed", "err", err)
		} else {
			copied = true
			copyErr = ""
		}
		if body != nil {
			_ = body.Invalidate()
		}
	}

	u.onAction = func(id string) {
		switch id {
		case "about-copy":
			copyInfo()
		case "about-close":
			closeDialog()
		}
	}

	// A hidden cancel button lets IsDialogMessage turn Esc into a close, matching
	// the profile and settings dialogs. Enter also closes this read-only window.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(closeDialog)
		}
	}
	// A hidden default button makes IsDialogMessage translate Enter into a
	// close command; there is no text field here, so Enter should just dismiss
	// the read-only About card.
	if defaultButton, dbErr := walk.NewPushButton(dlg); dbErr == nil {
		defaultButton.SetVisible(false)
		if err := dlg.SetDefaultButton(defaultButton); err == nil {
			defaultButton.Clicked().Attach(closeDialog)
		}
	}
	dlg.KeyDown().Attach(func(key walk.Key) {
		if key == walk.KeyEscape || key == walk.KeyReturn {
			closeDialog()
		}
	})

	finishDialogLayout(dlg, body)
	u.attach()
	fitDialogClientSize(dlg, aboutClientW, aboutClientH)
	restyle()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() { _ = dlg.SetFocus() })

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		switch cmd {
		case "about-state":
			return fmt.Sprintf("about-state: version=%q buildTime=%q runtime=%q dataDir=%q dataDirDisplay=%q exePath=%q copied=%v copyErr=%q",
				info.Version, info.BuildTime, info.Runtime, info.DataDir, info.DataDirDisplay, info.ExePath, copied, copyErr), true
		case "about-copy":
			copyInfo()
			return fmt.Sprintf("about-copy: copied=%v copyErr=%q", copied, copyErr), true
		case "about-close":
			closeDialog()
			return "about-close", true
		default:
			return "", false
		}
	}

	dlg.Run()
}

// paintAboutDialog draws the self-contained About card. The layout mirrors the
// settings language: pane background, canvas cards with hairline borders, a
// restrained blue accent and the same footer button shapes.
func (a *App) paintAboutDialog(canvas *walk.Canvas, u *dialogUI, w, h int, info aboutInfo, copied bool, copyErr string) {
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, w, h))
	u.resetButtons()

	// Header: brand tile, wordmark, tagline and a small version badge.
	a.drawBrandTile(canvas, aboutPad, 26, 64, 14)
	drawText(canvas, "XChat", a.fonts.wordmark, colTitle, a.rect(aboutPad+82, 22, 220, 44), tfLeftVC)
	drawText(canvas, "和身边的人，直接聊。", a.fonts.small, colTextSub, a.rect(aboutPad+84, 66, 260, 20), tfLeftVC)
	badge := walk.Rectangle{X: w - aboutPad - 104, Y: 38, Width: 104, Height: 28}
	fillRound(canvas, a.brush(colAccentSoft), badge.X, badge.Y, badge.Width, badge.Height, 14)
	drawText(canvas, "版本 "+info.Version, a.fonts.smallBold, colAccentText, badge, tfCenter)

	// Version / build / runtime card.
	card := aboutVersionCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)
	rows := []struct {
		label, value string
	}{
		{"版本", info.Version},
		{"构建时间", info.BuildTime},
		{"运行环境", info.Runtime},
	}
	for i, row := range rows {
		rowY := card.Y + 7 + i*44
		drawText(canvas, row.label, a.fonts.smallBold, colTextSub, a.rect(card.X+22, rowY, 86, 42), tfLeftVC)
		drawText(canvas, row.value, a.fonts.body, colTitle, a.rect(card.X+118, rowY, card.Width-140, 42), tfLeftVC|tfEllipsis)
		if i < len(rows)-1 {
			fillRect(canvas, a.brush(colHairline), card.X+22, rowY+43, card.Width-44, 1)
		}
	}

	// Data directory / executable path card. Long paths are ellipsised on the
	// surface but copied in full by 复制版本信息.
	paths := aboutPathsCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), paths.X, paths.Y, paths.Width, paths.Height, 12)
	pathRows := []struct {
		label, value string
	}{
		{"数据目录", info.DataDirDisplay},
		{"程序位置", info.ExePath},
	}
	for i, row := range pathRows {
		rowY := paths.Y + 5 + i*44
		drawText(canvas, row.label, a.fonts.smallBold, colTextSub, a.rect(paths.X+22, rowY, 86, 42), tfLeftVC)
		drawText(canvas, row.value, a.fonts.small, colText, a.rect(paths.X+118, rowY, paths.Width-140, 42), tfLeftVC|tfEllipsis)
		if i < len(pathRows)-1 {
			fillRect(canvas, a.brush(colHairline), paths.X+22, rowY+43, paths.Width-44, 1)
		}
	}

	// Quiet copyright / open-source notes.
	copyright := fmt.Sprintf("© %d XChat", time.Now().Year())
	drawText(canvas, copyright+" · 使用 Go、quic-go、lxn/walk 等开源组件构建。", a.fonts.tiny, colTextMute,
		a.rect(aboutPad, 386, w-2*aboutPad, 18), tfLeftVC|tfEllipsis)
	drawText(canvas, "第三方组件版权归各自作者所有。聊天记录只保存在这台电脑上，不经过任何中心服务器。", a.fonts.tiny, colTextMute,
		a.rect(aboutPad, 406, w-2*aboutPad, 18), tfLeftVC|tfEllipsis)

	// Footer.
	fillRect(canvas, a.brush(colHairline), aboutPad, h-58, w-2*aboutPad, 1)
	copyBtn, closeBtn := aboutFooterButtons()
	u.addButtons(
		uiButton{id: "about-copy", rect: copyBtn, label: "复制版本信息", kind: btnOutline},
		uiButton{id: "about-close", rect: closeBtn, label: "关闭", kind: btnPrimary},
	)
	u.paintButtons(canvas)
	hint := "Esc 关闭"
	hintColor := colTextMute
	if copyErr != "" {
		hint, hintColor = copyErr, colDanger
	} else if copied {
		hint, hintColor = "已复制到剪贴板", colAccentText
	}
	drawText(canvas, hint, a.fonts.tiny, hintColor,
		a.rect(aboutPad, closeBtn.Y, copyBtn.X-aboutPad-12, closeBtn.Height), tfLeftVC|tfEllipsis)
}
