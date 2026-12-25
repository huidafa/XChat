package ui

import (
	"fmt"
	"strings"

	"github.com/lxn/walk"
)

// settings_ui.go paints the settings window: a clean left navigation rail
// (general / files / network / history / reset, plus the 关于 XChat action
// at the bottom), a calm right content pane, a fixed footer, plus the
// structured IPv4 popup and the restyled clear-history confirmation. Profile
// editing intentionally lives in its own compact dialog reached from the
// avatar; Settings is the single home for app/network preferences. All controls
// remain hand-painted while text fields stay native for IME reliability.

const (
	settingsClientW    = 760
	settingsClientH    = 600
	settingsNavW       = 196
	settingsContentX   = 228
	settingsContentW   = 500
	settingsContentTop = 88
	settingsFooterY    = 536

	glyphHistory = "\uE81C" // Segoe MDL2 Assets: History
	glyphInfo    = "\uE946" // Segoe MDL2 Assets: Info
	glyphGeneral = "\uE9E9" // Segoe MDL2 Assets: Equalizer (sliders for general preferences)
	glyphReset   = "\uE72C" // Segoe MDL2 Assets: Refresh (factory reset)
)

const (
	secGeneral = "general"
	secFiles   = "files"
	secNetwork = "network"
	secHistory = "history"
	secReset   = "reset"
)

type settingsNavItem struct {
	id, label, icon string
}

var settingsNavItems = []settingsNavItem{
	{"nav-general", "通用", glyphGeneral},
	{"nav-files", "文件接收", glyphFolder},
	{"nav-network", "好友与网段", glyphGlobe},
	{"nav-history", "聊天记录", glyphHistory},
	{"nav-reset", "重置", glyphReset},
}

func settingsSectionTitle(section string) string {
	switch section {
	case secFiles:
		return "文件接收"
	case secNetwork:
		return "好友与网段"
	case secHistory:
		return "聊天记录"
	case secReset:
		return "重置"
	default:
		return "通用"
	}
}

func settingsNavRect(i int) walk.Rectangle {
	return walk.Rectangle{X: 14, Y: 92 + i*48, Width: settingsNavW - 28, Height: 42}
}

// settingsAboutRect is the quiet utility row pinned to the bottom of the rail,
// below the preference sections: 关于 XChat + the running version.
func settingsAboutRect(h int) walk.Rectangle {
	return walk.Rectangle{X: 14, Y: h - 104, Width: settingsNavW - 28, Height: 42}
}

func settingsFooterButtons(w, h int) (cancel, save walk.Rectangle) {
	save = walk.Rectangle{X: w - 32 - 92, Y: h - 50, Width: 92, Height: 34}
	cancel = walk.Rectangle{X: save.X - 10 - 80, Y: save.Y, Width: 80, Height: 34}
	return
}

// settingsFooterActions returns the footer buttons for a section. The
// draft-less history and reset pages show a single 关闭 in the right-hand
// primary slot so it lines up with 保存 on the other sections instead of
// floating in the middle of the footer.
func settingsFooterActions(section string, w, h int) []uiButton {
	cancel, save := settingsFooterButtons(w, h)
	if section == secHistory || section == secReset {
		return []uiButton{{id: "cancel", rect: save, label: "关闭", kind: btnTonal}}
	}
	return []uiButton{
		{id: "cancel", rect: cancel, label: "取消", kind: btnTonal},
		{id: "save", rect: save, label: "保存", kind: btnPrimary},
	}
}

func settingsFilesCardRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX, Y: settingsContentTop, Width: settingsContentW, Height: 232}
}

func settingsHistoryCardRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX, Y: settingsContentTop, Width: settingsContentW, Height: 136}
}

func settingsResetCardRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX, Y: settingsContentTop, Width: settingsContentW, Height: 136}
}

func settingsDirRects() (field, edit, browse, openDir walk.Rectangle) {
	card := settingsFilesCardRect()
	field = walk.Rectangle{X: card.X + 22, Y: card.Y + 116, Width: 284, Height: 42}
	edit = insetRect(field, 12, 9, 12, 9)
	browse = walk.Rectangle{X: field.X + field.Width + 10, Y: field.Y, Width: 76, Height: 42}
	openDir = walk.Rectangle{X: browse.X + browse.Width + 10, Y: field.Y, Width: 76, Height: 42}
	return
}

// settingsFilesClearRect is the 清空文件… button below the save-location row.
func settingsFilesClearRect() walk.Rectangle {
	card := settingsFilesCardRect()
	return walk.Rectangle{X: card.X + card.Width - 22 - 112, Y: card.Y + 186, Width: 112, Height: 34}
}

func settingsStartupCardRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX, Y: settingsContentTop, Width: settingsContentW, Height: 86}
}

func settingsPortCardRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX, Y: settingsContentTop + 86 + 14, Width: settingsContentW, Height: 118}
}

// settingsPortFieldRects returns the painted plate and native EDIT bounds for 通用 → 默认端口.
// The port is at most five digits, so the field stays compact instead of
// spanning a wide 150px box.
func settingsPortFieldRects() (field, edit walk.Rectangle) {
	card := settingsPortCardRect()
	field = walk.Rectangle{X: card.X + 22, Y: card.Y + 68, Width: 92, Height: 34}
	edit = insetRect(field, 10, 6, 10, 6)
	return
}

const (
	seedTableHeaderH = 40
	seedTableRowH    = 44
	seedTableRows    = 5
)

func settingsSeedTableRect(visibleRows int) walk.Rectangle {
	if visibleRows < 1 {
		visibleRows = 1
	}
	if visibleRows > seedTableRows {
		visibleRows = seedTableRows
	}
	return walk.Rectangle{X: settingsContentX, Y: settingsContentTop, Width: settingsContentW, Height: seedTableHeaderH + visibleRows*seedTableRowH + 6}
}

func settingsAddSeedRect() walk.Rectangle {
	return walk.Rectangle{X: settingsContentX + settingsContentW - 16 - 112, Y: settingsContentTop + 6, Width: 112, Height: 28}
}

func settingsClearButtonRect() walk.Rectangle {
	card := settingsHistoryCardRect()
	return walk.Rectangle{X: card.X + 22, Y: card.Y + 82, Width: 150, Height: 34}
}

// settingsPaintState is the volatile view state needed by the painter.
type settingsPaintState struct {
	section    string
	startup    bool
	startupErr string
	portEdit   *walk.LineEdit
	portErr    string
	auto       bool
	seeds      []string
	seedScroll int
	seedErr    string
	ip         *ipPaintState
	ipEdits    *ipEditControls
	port       int
	// 文件接收页：当前下载目录的统计与清空错误提示。
	dirUsageFiles int
	dirUsageDirs  int
	dirUsageBytes int64
	dirUsageReady bool
	filesErr      string
}

// ipEditControls groups the native IPv4 input boxes so the painter can show
// the focus ring per octet and the dialog can show/hide the right ones.
type ipEditControls struct {
	start [4]*walk.LineEdit
	end   [4]*walk.LineEdit
	port  *walk.LineEdit
}

// ipPaintState describes the IP popup's painted state. The actual digits live
// in native edits; mode and error text are held here.
type ipPaintState struct {
	editing bool
	index   int    // -1 = add, >= 0 = edit row
	mode    string // "single" or "range"
	errText string
	title   string
	confirm string
}

type ipGeometry struct {
	card                  walk.Rectangle
	title, subtitle       walk.Rectangle
	modeBox               walk.Rectangle
	modeSingle, modeRange walk.Rectangle
	startLabel            walk.Rectangle
	start                 [4]walk.Rectangle
	startEdit             [4]walk.Rectangle
	portLabel             walk.Rectangle
	port                  walk.Rectangle
	portEdit              walk.Rectangle
	endLabel              walk.Rectangle
	end                   [4]walk.Rectangle
	endEdit               [4]walk.Rectangle
	errorRect             walk.Rectangle
	ruleY                 int
	footerHint            walk.Rectangle
	cancelBtn, confirmBtn walk.Rectangle
}

func ipGeometryFor(w, h int) ipGeometry {
	var g ipGeometry
	g.card = walk.Rectangle{X: (w - 540) / 2, Y: (h - 420) / 2, Width: 540, Height: 420}
	cx, cy := g.card.X, g.card.Y
	g.title = walk.Rectangle{X: cx + 30, Y: cy + 20, Width: 480, Height: 34}
	g.subtitle = walk.Rectangle{X: cx + 30, Y: cy + 58, Width: 480, Height: 20}
	g.modeBox = walk.Rectangle{X: cx + 30, Y: cy + 94, Width: 232, Height: 36}
	g.modeSingle = walk.Rectangle{X: cx + 34, Y: cy + 98, Width: 110, Height: 28}
	g.modeRange = walk.Rectangle{X: cx + 146, Y: cy + 98, Width: 112, Height: 28}

	boxW, boxH, gap := 58, 44, 18
	startX := cx + 30
	for i := 0; i < 4; i++ {
		x := startX + i*(boxW+gap)
		g.start[i] = walk.Rectangle{X: x, Y: cy + 170, Width: boxW, Height: boxH}
		g.startEdit[i] = insetRect(g.start[i], 10, 10, 10, 10)
		g.end[i] = walk.Rectangle{X: x, Y: cy + 246, Width: boxW, Height: boxH}
		g.endEdit[i] = insetRect(g.end[i], 10, 10, 10, 10)
	}
	g.startLabel = walk.Rectangle{X: cx + 30, Y: cy + 146, Width: 240, Height: 20}
	g.endLabel = walk.Rectangle{X: cx + 30, Y: cy + 222, Width: 240, Height: 20}
	g.portLabel = walk.Rectangle{X: cx + 352, Y: cy + 146, Width: 150, Height: 20}
	g.port = walk.Rectangle{X: cx + 352, Y: cy + 170, Width: 84, Height: 44}
	g.portEdit = insetRect(g.port, 10, 10, 10, 10)
	g.errorRect = walk.Rectangle{X: cx + 30, Y: cy + 304, Width: 480, Height: 34}
	g.ruleY = cy + 348
	g.footerHint = walk.Rectangle{X: cx + 30, Y: cy + 366, Width: 260, Height: 34}
	g.cancelBtn = walk.Rectangle{X: cx + 314, Y: cy + 366, Width: 84, Height: 34}
	g.confirmBtn = walk.Rectangle{X: cx + 408, Y: cy + 366, Width: 104, Height: 34}
	return g
}

// paintSettings renders the full settings surface for the current section.
func (a *App) paintSettings(canvas *walk.Canvas, u *dialogUI, w, h int, st settingsPaintState, dir *walk.LineEdit) {
	_ = canvas.FillRectangle(a.brush(colCanvas), a.rect(0, 0, w, h))
	u.resetButtons()
	if st.ip != nil && st.ip.editing {
		a.paintIPEntry(canvas, u, ipGeometryFor(w, h), st.ip, st.ipEdits, st.port)
		return
	}

	a.paintSettingsNav(canvas, u, w, h, st.section)

	// Right pane: title, then the selected section.
	drawText(canvas, settingsSectionTitle(st.section), a.fonts.heading, colTitle, a.rect(settingsContentX, 24, settingsContentW, 30), tfLeftVC)

	switch st.section {
	case secGeneral:
		a.paintSettingsGeneral(canvas, u, st)
	case secFiles:
		a.paintSettingsFiles(canvas, u, st, dir)
	case secNetwork:
		a.paintSettingsNetwork(canvas, u, st)
	case secHistory:
		a.paintSettingsHistory(canvas, u)
	case secReset:
		a.paintSettingsReset(canvas, u)
	default:
		a.paintSettingsGeneral(canvas, u, st)
	}

	// Footer: hairline on the right pane only; left rail keeps its own quiet
	// bottom note. Buttons are pinned bottom-right in every section. The
	// history and reset sections have no configuration draft (their actions
	// carry their own confirmations), so they show only 关闭 instead of 取消/保存.
	fillRect(canvas, a.brush(colHairline), settingsNavW, settingsFooterY, w-settingsNavW, 1)
	u.addButtons(settingsFooterActions(st.section, w, h)...)
	u.paintButtons(canvas)
}

func (a *App) paintSettingsNav(canvas *walk.Canvas, u *dialogUI, w, h int, section string) {
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, settingsNavW, h))
	fillRect(canvas, a.brush(colHairline), settingsNavW, 0, 1, h)
	drawText(canvas, "设置", a.fonts.dialogTitle, colTitle, a.rect(28, 24, 140, 32), tfLeftVC)

	for i, item := range settingsNavItems {
		sec := strings.TrimPrefix(item.id, "nav-")
		r := settingsNavRect(i)
		active := sec == section
		hover := u.hover == item.id
		bg := walk.Color(0)
		fg, iconFg := colTextSub, colTextMute
		if active {
			bg = colAccentSoft
			fg, iconFg = colAccentText, colAccentText
		} else if hover {
			bg = colHover
			fg, iconFg = colTitle, colTextSub
		}
		if bg != 0 {
			fillRound(canvas, a.brush(bg), r.X, r.Y, r.Width, r.Height, 9)
		}
		drawText(canvas, item.icon, a.fonts.icon, iconFg, a.rect(r.X+12, r.Y, 20, r.Height), tfCenter)
		font := a.fonts.body
		if active {
			font = a.fonts.bodyBold
		}
		drawText(canvas, item.label, font, fg, a.rect(r.X+40, r.Y, r.Width-48, r.Height), tfLeftVC)
		u.addButtons(uiButton{id: item.id, rect: r, kind: btnHitOnly})
	}

	// Utility action pinned at the bottom: opens the 关于 XChat dialog. It is an
	// action, not a preference section, so it has no selected state of its own;
	// the version is visible without opening anything.
	aboutR := settingsAboutRect(h)
	aboutHover := u.hover == "nav-about" || u.pressed == "nav-about"
	if aboutHover {
		fillRound(canvas, a.brush(colHover), aboutR.X, aboutR.Y, aboutR.Width, aboutR.Height, 9)
	}
	drawText(canvas, glyphInfo, a.fonts.icon, colTextMute, a.rect(aboutR.X+12, aboutR.Y, 20, aboutR.Height), tfCenter)
	drawText(canvas, "关于 XChat", a.fonts.body, colTextSub, a.rect(aboutR.X+40, aboutR.Y, aboutR.Width-96, aboutR.Height), tfLeftVC|tfEllipsis)
	drawText(canvas, "v"+a.version, a.fonts.tiny, colTextMute, a.rect(aboutR.X+aboutR.Width-56, aboutR.Y, 48, aboutR.Height), tfRightVC|tfEllipsis)
	u.addButtons(uiButton{id: "nav-about", rect: aboutR, kind: btnHitOnly})
}

func nameOr(name, fallback string) string {
	if strings.TrimSpace(name) == "" {
		return fallback
	}
	return name
}

// paintSettingsGeneral is the 通用 section: the default connection port and
// the per-user Windows sign-in switch. The startup row is a whole-row hit
// target; the port is a native EDIT. Both changes apply only on 保存; a changed
// port triggers an automatic restart after saving.
func (a *App) paintSettingsGeneral(canvas *walk.Canvas, u *dialogUI, st settingsPaintState) {
	// ---- 开机启动 -----------------------------------------------------------
	startupCard := settingsStartupCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), startupCard.X, startupCard.Y, startupCard.Width, startupCard.Height, 12)
	drawText(canvas, "开机启动", a.fonts.bodyBold, colTitle, a.rect(startupCard.X+22, startupCard.Y+18, 260, 22), tfLeftVC)
	sub, subColor := "登录 Windows 后自动启动", colTextMute
	if st.startupErr != "" {
		sub, subColor = st.startupErr, colDanger
	}
	drawText(canvas, sub, a.fonts.small, subColor,
		a.rect(startupCard.X+22, startupCard.Y+42, startupCard.Width-120, 20), tfLeftVC|tfEllipsis)
	toggle := walk.Rectangle{X: startupCard.X + startupCard.Width - 22 - 38, Y: startupCard.Y + 26, Width: 38, Height: 22}
	a.drawToggleSwitch(canvas, toggle.X, toggle.Y, st.startup, u.hover == "startup")
	hit := walk.Rectangle{X: startupCard.X + 10, Y: startupCard.Y + 8, Width: startupCard.Width - 20, Height: startupCard.Height - 16}
	u.addButtons(uiButton{id: "startup", rect: hit, kind: btnHitOnly})

	// ---- 默认端口 -----------------------------------------------------------
	portCard := settingsPortCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), portCard.X, portCard.Y, portCard.Width, portCard.Height, 12)
	drawText(canvas, "默认端口", a.fonts.bodyBold, colTitle, a.rect(portCard.X+22, portCard.Y+18, 260, 22), tfLeftVC)
	drawText(canvas, "修改并保存后会自动重启 XChat", a.fonts.small, colTextMute,
		a.rect(portCard.X+22, portCard.Y+42, 360, 20), tfLeftVC)
	field, _ := settingsPortFieldRects()
	a.drawInputPlate(canvas, field, controlFocused(st.portEdit))
	if st.portErr != "" {
		drawText(canvas, st.portErr, a.fonts.small, colDanger,
			a.rect(settingsContentX, portCard.Y+portCard.Height+8, settingsContentW, 22), tfLeftVC|tfEllipsis)
	}
	a.paintFeiqCompatSettingsCard(canvas, u)
}

func (a *App) paintSettingsFiles(canvas *walk.Canvas, u *dialogUI, st settingsPaintState, dir *walk.LineEdit) {
	card := settingsFilesCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)

	drawText(canvas, "自动接收文件", a.fonts.bodyBold, colTitle, a.rect(card.X+22, card.Y+18, 360, 22), tfLeftVC)
	drawText(canvas, "收到后自动保存；关闭后需在聊天中手动接收", a.fonts.small, colTextMute,
		a.rect(card.X+22, card.Y+42, 380, 20), tfLeftVC)
	toggle := walk.Rectangle{X: card.X + card.Width - 22 - 38, Y: card.Y + 26, Width: 38, Height: 22}
	a.drawToggleSwitch(canvas, toggle.X, toggle.Y, st.auto, u.hover == "auto")
	hit := walk.Rectangle{X: card.X + 10, Y: card.Y + 8, Width: card.Width - 20, Height: 68}
	u.addButtons(uiButton{id: "auto", rect: hit, kind: btnHitOnly})
	fillRect(canvas, a.brush(colHairline), card.X+22, card.Y+82, card.Width-44, 1)

	field, _, browse, openDir := settingsDirRects()
	drawText(canvas, "保存位置", a.fonts.smallBold, colTextSub, a.rect(field.X, card.Y+94, 200, 18), tfLeftVC)
	a.drawInputPlate(canvas, field, controlFocused(dir))
	u.addButtons(
		uiButton{id: "browse", rect: browse, label: "浏览…", kind: btnOutline},
		uiButton{id: "open-dir", rect: openDir, label: "打开目录", kind: btnOutline},
	)

	fillRect(canvas, a.brush(colHairline), card.X+22, card.Y+174, card.Width-44, 1)
	clearBtn := settingsFilesClearRect()
	if st.filesErr != "" {
		drawText(canvas, st.filesErr, a.fonts.small, colDanger,
			a.rect(card.X+22, clearBtn.Y, clearBtn.X-card.X-22-12, clearBtn.Height), tfLeftVC|tfEllipsis)
	} else {
		drawText(canvas, "当前目录大小", a.fonts.smallBold, colTextSub,
			a.rect(card.X+22, clearBtn.Y, 96, clearBtn.Height), tfLeftVC)
		sizeText, sizeColor := "计算中…", colTextMute
		if st.dirUsageReady {
			sizeText, sizeColor = formatBytes(st.dirUsageBytes), colTitle
		}
		drawText(canvas, sizeText, a.fonts.body, sizeColor,
			a.rect(card.X+122, clearBtn.Y, clearBtn.X-12-(card.X+122), clearBtn.Height), tfLeftVC|tfEllipsis)
	}
	if st.dirUsageReady && st.dirUsageFiles == 0 && st.dirUsageDirs == 0 {
		// Empty directory: keep the layout stable with a quiet disabled button.
		fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), clearBtn.X, clearBtn.Y, clearBtn.Width, clearBtn.Height, 7)
		drawText(canvas, "清空文件…", a.fonts.small, colTextMute, clearBtn, tfCenter)
	} else {
		u.addButtons(uiButton{id: "clear-files", rect: clearBtn, label: "清空文件…", kind: btnOutline})
	}
}

func (a *App) paintSettingsNetwork(canvas *walk.Canvas, u *dialogUI, st settingsPaintState) {
	visibleRows := len(st.seeds)
	if visibleRows < 1 {
		visibleRows = 1
	}
	if visibleRows > seedTableRows {
		visibleRows = seedTableRows
	}
	table := settingsSeedTableRect(visibleRows)
	if len(st.seeds) == 0 {
		table.Height = seedTableHeaderH + 120
	}
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), table.X, table.Y, table.Width, table.Height, 12)
	drawText(canvas, fmt.Sprintf("已添加地址（%d）", len(st.seeds)), a.fonts.smallBold, colTextSub,
		a.rect(table.X+16, table.Y, 240, seedTableHeaderH), tfLeftVC)
	add := settingsAddSeedRect()
	u.addButtons(uiButton{id: "seed-add", rect: add, label: "＋ 添加地址", kind: btnOutline})

	// Header rule.
	fillRect(canvas, a.brush(colHairline), table.X+1, table.Y+seedTableHeaderH-1, table.Width-2, 1)

	if len(st.seeds) == 0 {
		cy := table.Y + seedTableHeaderH + (table.Height-seedTableHeaderH)/2
		fillEllipse(canvas, a.brush(colAccentSofter), table.X+table.Width/2-24, cy-56, 48, 48)
		drawText(canvas, glyphGlobe, a.fonts.iconXl, colAccentText, a.rect(table.X+table.Width/2-24, cy-56, 48, 48), tfCenter)
		drawText(canvas, "还没有添加地址", a.fonts.bodyBold, colTitle, a.rect(table.X, cy+2, table.Width, 22), tfCenter)
		drawText(canvas, "点击右上角「添加地址」", a.fonts.small, colTextMute,
			a.rect(table.X+20, cy+26, table.Width-40, 20), tfCenter)
	} else {
		maxScroll := len(st.seeds) - seedTableRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		scroll := st.seedScroll
		if scroll > maxScroll {
			scroll = maxScroll
		}
		if scroll < 0 {
			scroll = 0
		}
		bodyTop := table.Y + seedTableHeaderH
		rightEdge := table.X + table.Width - 16
		for vi := 0; vi < visibleRows; vi++ {
			idx := scroll + vi
			if idx >= len(st.seeds) {
				break
			}
			rowY := bodyTop + vi*seedTableRowH
			info := analyzeSeed(st.seeds[idx])
			delR := walk.Rectangle{X: rightEdge - 42, Y: rowY + (seedTableRowH-28)/2, Width: 42, Height: 28}
			delHover := u.hover == fmt.Sprintf("seed-del-%d", idx)
			delDown := u.pressed == fmt.Sprintf("seed-del-%d", idx)
			u.addButtons(uiButton{id: fmt.Sprintf("seed-del-%d", idx), rect: delR, kind: btnHitOnly})
			if delHover || delDown {
				fillRound(canvas, a.brush(colHover), delR.X, delR.Y, delR.Width, delR.Height, 6)
			}
			delColor := colTextMute
			if delHover {
				delColor = colDanger
			}
			drawText(canvas, "删除", a.fonts.small, delColor, delR, tfCenter)

			editRight := delR.X - 6
			addrRight := editRight
			if info.editable {
				editR := walk.Rectangle{X: editRight - 42, Y: delR.Y, Width: 42, Height: 28}
				editHover := u.hover == fmt.Sprintf("seed-edit-%d", idx)
				editDown := u.pressed == fmt.Sprintf("seed-edit-%d", idx)
				u.addButtons(uiButton{id: fmt.Sprintf("seed-edit-%d", idx), rect: editR, kind: btnHitOnly})
				if editHover || editDown {
					fillRound(canvas, a.brush(colHover), editR.X, editR.Y, editR.Width, editR.Height, 6)
				}
				editColor := colTextSub
				if editHover {
					editColor = colAccentText
				}
				drawText(canvas, "编辑", a.fonts.small, editColor, editR, tfCenter)
				addrRight = editR.X - 6
			}

			// Kind badge + address. Legacy hostnames keep their row and can be
			// removed, but cannot be edited through the numeric IP popup.
			badge := info.badge
			badgeW := 46
			if info.kind == seedKindRange {
				badgeW = 38
			}
			badgeRect := walk.Rectangle{X: table.X + 16, Y: rowY + (seedTableRowH-22)/2, Width: badgeW, Height: 22}
			fillRound(canvas, a.brush(colFieldHi), badgeRect.X, badgeRect.Y, badgeRect.Width, badgeRect.Height, 6)
			badgeColor := colTextSub
			if info.kind == seedKindLegacy {
				badgeColor = colWarning
			}
			drawText(canvas, badge, a.fonts.tiny, badgeColor, badgeRect, tfCenter)

			addrX := badgeRect.X + badgeRect.Width + 10
			addrW := addrRight - addrX
			if addrW < 60 {
				addrW = 60
			}
			drawText(canvas, st.seeds[idx], a.fonts.body, colTitle, a.rect(addrX, rowY, addrW, seedTableRowH), tfLeftVC|tfEllipsis)
			if vi < visibleRows-1 && idx < len(st.seeds)-1 {
				fillRect(canvas, a.brush(colHairline), table.X+16, rowY+seedTableRowH-1, table.Width-32, 1)
			}
		}
		// Slim scroll thumb when there are more than five rows.
		if len(st.seeds) > seedTableRows {
			trackH := visibleRows * seedTableRowH
			thumbH := trackH * seedTableRows / len(st.seeds)
			if thumbH < 28 {
				thumbH = 28
			}
			thumbY := bodyTop + (trackH-thumbH)*scroll/maxScroll
			fillRound(canvas, a.brush(colThumb), table.X+table.Width-7, thumbY+2, 3, thumbH-4, 2)
		}
	}

	helpY := table.Y + table.Height + 16
	if st.seedErr != "" {
		drawText(canvas, st.seedErr, a.fonts.small, colDanger, a.rect(settingsContentX, helpY, settingsContentW, 20), tfLeftVC)
		helpY += 22
	}
	drawText(canvas, "自动发现同网段好友；其他网段可添加单个 IP 或 IP 段。", a.fonts.small, colTextSub,
		a.rect(settingsContentX, helpY, settingsContentW, 20), tfLeftVC)
	a.paintSettingsNetworkStatus(canvas, helpY)
}

func (a *App) paintSettingsHistory(canvas *walk.Canvas, u *dialogUI) {
	card := settingsHistoryCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)

	fillEllipse(canvas, a.brush(colDanger), card.X+22, card.Y+20, 32, 32)
	// Use a neutral glyph on the semantic-red disc.
	drawText(canvas, glyphHistory, a.fonts.iconSm, walk.RGB(255, 255, 255), a.rect(card.X+22, card.Y+20, 32, 32), tfCenter)
	drawText(canvas, "清空聊天记录", a.fonts.bodyBold, colTitle, a.rect(card.X+66, card.Y+18, 300, 22), tfLeftVC)
	drawText(canvas, "删除本机全部聊天记录，好友和已下载文件保留。", a.fonts.small, colTextSub,
		a.rect(card.X+66, card.Y+42, card.Width-88, 20), tfLeftVC)
	btn := settingsClearButtonRect()
	u.addButtons(uiButton{id: "clear-history", rect: btn, label: "清空聊天记录…", kind: btnOutline})
}

// paintSettingsReset is the 重置 section: 恢复出厂设置 is a whole-app data
// operation, so it gets its own page instead of sharing 聊天记录 with the
// narrower 清空聊天记录 action.
func (a *App) paintSettingsReset(canvas *walk.Canvas, u *dialogUI) {
	card := settingsResetCardRect()
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), card.X, card.Y, card.Width, card.Height, 12)

	fillEllipse(canvas, a.brush(colDanger), card.X+22, card.Y+20, 32, 32)
	drawText(canvas, glyphReset, a.fonts.iconSm, walk.RGB(255, 255, 255), a.rect(card.X+22, card.Y+20, 32, 32), tfCenter)
	drawText(canvas, "恢复出厂设置", a.fonts.bodyBold, colTitle, a.rect(card.X+66, card.Y+18, 300, 22), tfLeftVC)
	drawText(canvas, "清除全部聊天记录、好友、地址和设置。", a.fonts.small, colTextSub,
		a.rect(card.X+66, card.Y+42, card.Width-88, 20), tfLeftVC)

	resetBtn := walk.Rectangle{X: card.X + 22, Y: card.Y + 82, Width: 132, Height: 34}
	u.addButtons(uiButton{id: "factory-reset", rect: resetBtn, label: "恢复出厂设置…", kind: btnDanger})
	drawText(canvas, "已下载的文件会保留", a.fonts.tiny, colTextMute,
		a.rect(resetBtn.X+resetBtn.Width+14, resetBtn.Y, 200, resetBtn.Height), tfLeftVC)
}

// paintIPEntry draws the fixed-format IPv4 popup. It replaces the whole
// settings surface (over the pane-tinted backdrop) and shows four numeric
// octets for a single IP or for start/end of a range, plus an optional port.
func (a *App) paintIPEntry(canvas *walk.Canvas, u *dialogUI, g ipGeometry, ip *ipPaintState, ctl *ipEditControls, defaultPort int) {
	// Soft backdrop: full window in pane tone; the modal card sits on canvas.
	_ = canvas.FillRectangle(a.brush(colPane), a.rect(0, 0, settingsClientW, settingsClientH))
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colCanvas), g.card.X, g.card.Y, g.card.Width, g.card.Height, 14)

	drawText(canvas, ip.title, a.fonts.dialogTitle, colTitle, g.title, tfLeftVC)
	drawText(canvas, "IPv4 地址，每段 0–255", a.fonts.small, colTextSub, g.subtitle, tfLeftVC)

	// Segmented mode switch.
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colField), g.modeBox.X, g.modeBox.Y, g.modeBox.Width, g.modeBox.Height, 9)
	for i, m := range []struct {
		id, label string
		r         walk.Rectangle
	}{{"ip-mode-single", "单个 IP", g.modeSingle}, {"ip-mode-range", "IP 段", g.modeRange}} {
		active := ip.mode == map[int]string{0: "single", 1: "range"}[i]
		hover := u.hover == m.id
		if active {
			fillRound(canvas, a.brush(colCanvas), m.r.X, m.r.Y, m.r.Width, m.r.Height, 7)
			fillRoundBorder(canvas, a.brush(colAccentLine), a.brush(colCanvas), m.r.X, m.r.Y, m.r.Width, m.r.Height, 7)
		} else if hover {
			fillRound(canvas, a.brush(colHover), m.r.X, m.r.Y, m.r.Width, m.r.Height, 7)
		}
		fg, font := colTextSub, a.fonts.small
		if active {
			fg, font = colAccentText, a.fonts.smallBold
		}
		drawText(canvas, m.label, font, fg, m.r, tfCenter)
		u.addButtons(uiButton{id: m.id, rect: m.r, kind: btnHitOnly})
	}

	rangeMode := ip.mode == "range"
	startLabel := "IP 地址"
	if rangeMode {
		startLabel = "起始 IP"
	}
	drawText(canvas, startLabel, a.fonts.smallBold, colTextSub, g.startLabel, tfLeftVC)
	for i := 0; i < 4; i++ {
		a.drawInputPlate(canvas, g.start[i], controlFocused(ctl.start[i]))
		if i < 3 {
			dot := walk.Rectangle{X: g.start[i].X + g.start[i].Width, Y: g.start[i].Y, Width: 18, Height: g.start[i].Height}
			drawText(canvas, ".", a.fonts.bodyBold, colTextSub, dot, tfCenter)
		}
	}
	drawText(canvas, "端口（可选）", a.fonts.smallBold, colTextSub, g.portLabel, tfLeftVC)
	a.drawInputPlate(canvas, g.port, controlFocused(ctl.port))

	if rangeMode {
		drawText(canvas, "结束 IP", a.fonts.smallBold, colTextSub, g.endLabel, tfLeftVC)
		for i := 0; i < 4; i++ {
			a.drawInputPlate(canvas, g.end[i], controlFocused(ctl.end[i]))
			if i < 3 {
				dot := walk.Rectangle{X: g.end[i].X + g.end[i].Width, Y: g.end[i].Y, Width: 18, Height: g.end[i].Height}
				drawText(canvas, ".", a.fonts.bodyBold, colTextSub, dot, tfCenter)
			}
		}
	}

	if ip.errText != "" {
		drawText(canvas, ip.errText, a.fonts.small, colDanger, g.errorRect, tfLeftVC)
	}

	fillRect(canvas, a.brush(colHairline), g.card.X+30, g.ruleY, g.card.Width-60, 1)
	u.addButtons(
		uiButton{id: "ip-cancel", rect: g.cancelBtn, label: "取消", kind: btnTonal},
		uiButton{id: "ip-confirm", rect: g.confirmBtn, label: ip.confirm, kind: btnPrimary},
	)
	u.paintButtons(canvas)
}

// paintClearConfirm is the full-window second confirmation for clearing local
// chat history. It keeps the native title-bar and drops the old brand tile,
// matching the cleaner settings language.
func (a *App) paintClearConfirm(canvas *walk.Canvas, u *dialogUI, w, h int, errText string) {
	_ = canvas.FillRectangle(a.brush(colCanvas), a.rect(0, 0, w, h))
	u.resetButtons()
	const padX = 40
	drawText(canvas, "清空聊天记录", a.fonts.dialogTitle, colTitle, a.rect(padX, 24, 420, 34), tfLeftVC)
	drawText(canvas, "将删除这台电脑上的全部聊天记录。", a.fonts.small, colTextSub,
		a.rect(padX, 62, w-2*padX, 22), tfLeftVC)

	plate := walk.Rectangle{X: padX, Y: 112, Width: w - 2*padX, Height: 86}
	if errText != "" {
		fillRoundBorder(canvas, a.brush(colDanger), a.brush(colCanvas), plate.X, plate.Y, plate.Width, plate.Height, 10)
		drawText(canvas, errText, a.fonts.small, colDanger, a.rect(plate.X+20, plate.Y, plate.Width-40, plate.Height), tfLeftVC)
	} else {
		fillRound(canvas, a.brush(colField), plate.X, plate.Y, plate.Width, plate.Height, 10)
		fillEllipse(canvas, a.brush(colDanger), plate.X+20, plate.Y+37, 12, 12)
		drawText(canvas, "此操作无法撤销；好友、设置和已下载文件会保留。", a.fonts.small, colText,
			a.rect(plate.X+44, plate.Y, plate.Width-64, plate.Height), tfLeftVC)
	}

	// Footer actions.
	fillRect(canvas, a.brush(colHairline), padX, h-64, w-2*padX, 1)
	confirm := walk.Rectangle{X: w - padX - 104, Y: h - 50, Width: 104, Height: 34}
	cancel := walk.Rectangle{X: confirm.X - 10 - 84, Y: confirm.Y, Width: 84, Height: 34}
	u.addButtons(
		uiButton{id: "clear-cancel", rect: cancel, label: "取消", kind: btnTonal},
		uiButton{id: "clear-confirm", rect: confirm, label: "清空记录", kind: btnDanger},
	)
	u.paintButtons(canvas)
}
