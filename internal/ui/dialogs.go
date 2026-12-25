package ui

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/walk"
	"github.com/lxn/win"

	"qingchat/internal/core"
	"qingchat/internal/model"
	"qingchat/internal/store"
)

func insetRect(r walk.Rectangle, left, top, right, bottom int) walk.Rectangle {
	return walk.Rectangle{X: r.X + left, Y: r.Y + top, Width: r.Width - left - right, Height: r.Height - top - bottom}
}

func normalizeSettingsSection(section string) string {
	switch section {
	case secGeneral, secFiles, secNetwork, secHistory, secReset:
		return section
	default:
		return secGeneral
	}
}

// settingsDraft is the comparable snapshot of the dialog's editable fields; the
// settings window uses it to detect unsaved changes before leaving a page.
type settingsDraft struct {
	auto    bool
	dir     string
	port    string
	startup bool
	seeds   []string
}

func settingsDraftEqual(a, b settingsDraft) bool {
	if a.auto != b.auto || a.dir != b.dir || a.port != b.port || a.startup != b.startup || len(a.seeds) != len(b.seeds) {
		return false
	}
	for i := range a.seeds {
		if a.seeds[i] != b.seeds[i] {
			return false
		}
	}
	return true
}

// mergeAutoAddedSeeds merges seeds newly persisted by background subnet
// discovery into the open Settings draft. Only entries that appeared in latest
// but not in known are considered, so rows the user deleted from the draft are
// never resurrected. New seeds are appended to both the draft and baseline so
// background additions update the table live without marking the form dirty.
func mergeAutoAddedSeeds(draft, baseline, known, latest []string, port int) (nextDraft, nextBaseline []string, changed bool) {
	nextDraft = append([]string(nil), draft...)
	nextBaseline = append([]string(nil), baseline...)
	knownSet := make(map[string]bool, len(known))
	for _, raw := range known {
		if s := strings.TrimSpace(raw); s != "" {
			knownSet[s] = true
		}
	}
	for _, raw := range latest {
		s := strings.TrimSpace(raw)
		if s == "" || knownSet[s] {
			continue
		}
		dup := false
		for _, cur := range nextDraft {
			if strings.TrimSpace(cur) == s || seedsEquivalent(cur, s, port) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		nextDraft = append(nextDraft, s)
		nextBaseline = append(nextBaseline, s)
		changed = true
	}
	return
}

// leaveChoiceForAutomation lets env-gated UI automation scripts exercise the
// unsaved-changes leave prompt without blocking on a native message box.
func leaveChoiceForAutomation() (int, bool) {
	if os.Getenv("QINGCHAT_UI_SCRIPT") == "" && os.Getenv("QINGCHAT_UI_SCRIPT_FILE") == "" && os.Getenv("QINGCHAT_SNAPSHOT") == "" {
		return 0, false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("QINGCHAT_TEST_LEAVE_CHOICE"))) {
	case "save", "yes":
		return walk.DlgCmdYes, true
	case "cancel", "stay":
		return walk.DlgCmdCancel, true
	default:
		return walk.DlgCmdNo, true
	}
}

// ===========================================================================
// Settings dialog — single home for app and network preferences.
//
// One dialog owns five sections (general / files / network / history / reset),
// plus a bottom 关于 XChat action that opens the About dialog; the
// nickname editor is intentionally a separate compact 个人资料 dialog reached
// from the avatar, so "个人资料" never opens Settings and there is only one
// Settings entry (the gear, plus the tray shortcut). Native LineEdit children
// stay over the painted surface for IME reliability. The network section shows
// a row table; adding or editing a row swaps the right surface for a
// fixed-format IPv4 popup with four numeric octet boxes (plus an optional
// port). The add-friend "+" button opens this same network section so every
// address goes through the same strict editor.
// ===========================================================================

func (a *App) showSettingsDialog() {
	a.showSettingsDialogAt(secGeneral)
}

func (a *App) showAddSeedDialog() {
	a.showSettingsDialogAt(secNetwork)
}

func (a *App) showSettingsDialogAt(section string) {
	if a.mw == nil {
		return
	}
	a.closeRecallMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	self := a.svc.Self()
	section = normalizeSettingsSection(section)
	port := self.QUICPort
	// Reflect the real per-user Run entry every time Settings opens; the toggle
	// is applied to the registry only on 保存, so 取消 never changes startup.
	startupActual, startupReadErr := launchAtStartupEnabled()
	startup := startupActual
	startupTouched := false
	startupErr := ""
	portErr := ""
	restartAfterSave := false
	factoryResetConfirmed := false
	if startupReadErr != nil {
		slog.Warn("read startup entry failed", "err", startupReadErr)
		startupErr = "无法读取当前的开机启动状态，请稍后重试。"
	}

	// ---- Mutable dialog state ------------------------------------------------
	auto := self.AutoAcceptFiles
	seeds := make([]string, 0, len(self.Seeds))
	for _, raw := range self.Seeds {
		if raw = strings.TrimSpace(raw); raw != "" {
			seeds = append(seeds, raw)
		}
	}
	baseline := settingsDraft{
		auto:    auto,
		dir:     strings.TrimSpace(self.DownloadDir),
		port:    strconv.Itoa(self.QUICPort),
		startup: startupActual,
		seeds:   append([]string(nil), seeds...),
	}
	knownPersistedSeeds := append([]string(nil), self.Seeds...)
	startupInitialErr := startupErr
	closeApproved := false
	seedScroll := 0
	seedErr := ""
	confirming := false
	confirmErr := ""
	dirUsageDir := ""
	dirUsageFiles := 0
	dirUsageDirs := 0
	dirUsageBytes := int64(0)
	dirUsageReady := false
	filesErr := ""
	usageWake := make(chan struct{}, 1)
	requestDirUsage := func() {
		select {
		case usageWake <- struct{}{}:
		default:
		}
	}
	ipEditing := false
	ipIndex := -1
	ipMode := "single"
	ipTitle := "添加地址"
	ipConfirm := "添加"
	ipErr := ""

	var (
		dlg        *walk.Dialog
		body       *walk.CustomWidget
		dirEdit    *walk.LineEdit
		portEdit   *walk.LineEdit
		ipStart    [4]*walk.LineEdit
		ipEnd      [4]*walk.LineEdit
		ipPort     *walk.LineEdit
		ipControls = &ipEditControls{}
		ipGuard    bool
	)
	u := &dialogUI{app: a}

	dlg, err := walk.NewDialogWithFixedSize(a.mw)
	if err != nil {
		walk.MsgBox(a.mw, "打开设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	defer dlg.Dispose()
	a.activeDialog = dlg
	a.activeDialogUI = u
	defer func() { a.activeDialog = nil; a.activeDialogUI = nil; a.settingsAuto = nil }()
	_ = dlg.SetTitle("设置 - XChat")
	_ = dlg.SetIcon(a.icon)
	setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
	dlg.SetSuspended(true)

	// ---- Native text fields (overlay windows over the painted body) ----------
	newEdit := func(maxLen int, cue string) (*walk.LineEdit, error) {
		e, err := walk.NewLineEdit(dlg)
		if err != nil {
			return nil, err
		}
		e.SetFont(a.fonts.body)
		e.SetTextColor(colText)
		e.SetBackground(newBgBrush(colField))
		e.SetMaxLength(maxLen)
		if cue != "" {
			setCueAlways(e, cue)
		}
		flattenEdit(e.Handle())
		e.SetVisible(false)
		return e, nil
	}
	dirEdit, err = newEdit(1024, "选择保存位置")
	if err != nil {
		return
	}
	_ = dirEdit.SetText(self.DownloadDir)
	for i := 0; i < 4; i++ {
		if ipStart[i], err = newEdit(3, ""); err != nil {
			return
		}
		_ = ipStart[i].SetTextAlignment(walk.AlignCenter)
		if ipEnd[i], err = newEdit(3, ""); err != nil {
			return
		}
		_ = ipEnd[i].SetTextAlignment(walk.AlignCenter)
	}
	if ipPort, err = newEdit(5, ""); err != nil {
		return
	}
	_ = ipPort.SetTextAlignment(walk.AlignCenter)
	if portEdit, err = newEdit(5, ""); err != nil {
		return
	}
	_ = portEdit.SetTextAlignment(walk.AlignCenter)
	_ = portEdit.SetText(strconv.Itoa(self.QUICPort))
	ipControls.start, ipControls.end, ipControls.port = ipStart, ipEnd, ipPort
	// Native EDIT ES_NUMBER guarantees that only digits can be typed or pasted.
	// Reparented walk LineEdits do not receive EN_CHANGE through TextChanged, so
	// this style (not a Go-side TextChanged filter) is the authoritative guard.
	for _, e := range append([]*walk.LineEdit{portEdit, ipPort}, append(ipStart[:], ipEnd[:]...)...) {
		hwnd := e.Handle()
		st := uint32(win.GetWindowLong(hwnd, win.GWL_STYLE))
		win.SetWindowLong(hwnd, win.GWL_STYLE, int32(st|uint32(win.ES_NUMBER)))
	}

	// Digits-only filtering for every IP octet and the port. Inputs that would
	// exceed 255 are kept as digits and rejected with an inline message on
	// confirm rather than silently rewritten.
	sanitizeDigits := func(s string, max int) string {
		var b strings.Builder
		for _, r := range s {
			if r >= '0' && r <= '9' && b.Len() < max {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	filterDigitEdit := func(e *walk.LineEdit, max int) {
		e.TextChanged().Attach(func() {
			if ipGuard || e == nil {
				return
			}
			txt := sanitizeDigits(e.Text(), max)
			if txt != e.Text() {
				ipGuard = true
				_ = e.SetText(txt)
				ipGuard = false
				e.SetTextSelection(len(txt), len(txt))
			}
			if ipErr != "" {
				ipErr = ""
				if body != nil {
					_ = body.Invalidate()
				}
			}
		})
	}
	for i := 0; i < 4; i++ {
		filterDigitEdit(ipStart[i], 3)
		filterDigitEdit(ipEnd[i], 3)
	}
	filterDigitEdit(ipPort, 5)
	portGuard := false
	portEdit.TextChanged().Attach(func() {
		if portGuard {
			return
		}
		txt := sanitizeDigits(portEdit.Text(), 5)
		if txt != portEdit.Text() {
			portGuard = true
			_ = portEdit.SetText(txt)
			portGuard = false
			portEdit.SetTextSelection(len(txt), len(txt))
		}
		if portErr != "" {
			portErr = ""
			if body != nil {
				_ = body.Invalidate()
			}
		}
	})

	paint := func(canvas *walk.Canvas, update walk.Rectangle) error {
		if body == nil {
			return nil
		}
		b := body.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return nil
		}
		if confirming {
			a.paintClearConfirm(canvas, u, b.Width, b.Height, confirmErr)
			return nil
		}
		st := settingsPaintState{
			section: section, startup: startup, startupErr: startupErr,
			portEdit: portEdit, portErr: portErr,
			auto:  auto,
			seeds: seeds, seedScroll: seedScroll,
			seedErr: seedErr, port: port,
			dirUsageFiles: dirUsageFiles, dirUsageDirs: dirUsageDirs,
			dirUsageBytes: dirUsageBytes, dirUsageReady: dirUsageReady,
			filesErr: filesErr,
		}
		if ipEditing {
			st.ip = &ipPaintState{editing: true, index: ipIndex, mode: ipMode, errText: ipErr, title: ipTitle, confirm: ipConfirm}
			st.ipEdits = ipControls
		}
		a.paintSettings(canvas, u, b.Width, b.Height, st, dirEdit)
		return nil
	}
	body, err = walk.NewCustomWidget(dlg, 0, paint)
	if err != nil {
		walk.MsgBox(a.mw, "打开设置失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	body.SetPaintMode(walk.PaintBuffered)
	body.SetInvalidatesOnResize(true)
	u.body = body

	// ---- Layout helpers -------------------------------------------------------
	layoutEdits := func() {
		if dlg == nil || body == nil {
			return
		}
		b := dlg.ClientBounds()
		if b.Width <= 0 || b.Height <= 0 {
			return
		}
		_, dirEditRect, _, _ := settingsDirRects()
		_ = dirEdit.SetBounds(dirEditRect)
		_, portEditRect := settingsPortFieldRects()
		_ = portEdit.SetBounds(portEditRect)
		g := ipGeometryFor(b.Width, b.Height)
		for i := 0; i < 4; i++ {
			_ = ipStart[i].SetBounds(g.startEdit[i])
			_ = ipEnd[i].SetBounds(g.endEdit[i])
		}
		_ = ipPort.SetBounds(g.portEdit)
	}
	updateVisibility := func() {
		showNative := !confirming && !ipEditing
		dirEdit.SetVisible(showNative && section == secFiles)
		portEdit.SetVisible(showNative && section == secGeneral)
		for i := 0; i < 4; i++ {
			ipStart[i].SetVisible(ipEditing)
			ipEnd[i].SetVisible(ipEditing && ipMode == "range")
		}
		ipPort.SetVisible(ipEditing)
		layoutEdits()
	}
	restyleDialog := func() {
		dlg.SetBackground(newBgBrush(colCanvas))
		for _, e := range append([]*walk.LineEdit{dirEdit, portEdit, ipPort}, append(ipStart[:], ipEnd[:]...)...) {
			if e != nil {
				e.SetBackground(newBgBrush(colField))
				e.SetTextColor(colText)
			}
		}
		setWindowDarkTitle(dlg.Handle(), activeThemeName == model.ThemeDark)
		if body != nil {
			_ = body.Invalidate()
		}
	}
	u.restyle = restyleDialog

	// ---- Field helpers --------------------------------------------------------
	setIPEdit := func(e *walk.LineEdit, text string) {
		ipGuard = true
		_ = e.SetText(text)
		ipGuard = false
	}
	fillIPFields := func(eds [4]*walk.LineEdit, o [4]int) {
		for i := 0; i < 4; i++ {
			setIPEdit(eds[i], strconv.Itoa(o[i]))
		}
	}
	clearIPFields := func() {
		for i := 0; i < 4; i++ {
			setIPEdit(ipStart[i], "")
			setIPEdit(ipEnd[i], "")
		}
		setIPEdit(ipPort, "")
	}
	focusIPStart := func(selectAll bool) {
		if ipStart[0] == nil {
			return
		}
		_ = ipStart[0].SetFocus()
		if selectAll {
			ipStart[0].SetTextSelection(0, len(ipStart[0].Text()))
		}
	}

	// ---- Section switching / unsaved-changes tracking -------------------------
	leaveConfirm := func() {
		confirming = false
		confirmErr = ""
		_ = dlg.SetTitle("设置 - XChat")
		updateVisibility()
		_ = body.SetFocus()
		_ = body.Invalidate()
	}
	currentDraft := func() settingsDraft {
		return settingsDraft{
			auto:    auto,
			dir:     strings.TrimSpace(dirEdit.Text()),
			port:    strings.TrimSpace(portEdit.Text()),
			startup: startup,
			seeds:   seeds,
		}
	}
	dirty := func() bool {
		return !settingsDraftEqual(currentDraft(), baseline)
	}
	resetDraft := func() {
		auto = baseline.auto
		startup = baseline.startup
		startupTouched = false
		startupErr = startupInitialErr
		portErr = ""
		seedErr = ""
		filesErr = ""
		seeds = append([]string(nil), baseline.seeds...)
		seedScroll = 0
		ipEditing = false
		ipIndex = -1
		ipErr = ""
		clearIPFields()
		_ = dirEdit.SetText(baseline.dir)
		_ = portEdit.SetText(baseline.port)
		updateVisibility()
		_ = body.Invalidate()
	}
	chooseLeave := func() int {
		if choice, ok := leaveChoiceForAutomation(); ok {
			return choice
		}
		return a.showUnsavedDialog()
	}
	// syncPersistedSeeds folds background auto-added subnets into the open
	// dialog so they appear in the address table as soon as they are saved.
	// It preserves unsaved edits and deleted rows.
	syncPersistedSeeds := func() bool {
		latest := a.svc.Store().Config().Seeds
		nextSeeds, nextBaseline, added := mergeAutoAddedSeeds(seeds, baseline.seeds, knownPersistedSeeds, latest, port)
		knownPersistedSeeds = append([]string(nil), latest...)
		if !added {
			return false
		}
		seeds = nextSeeds
		baseline.seeds = nextBaseline
		seedErr = ""
		return true
	}

	// ---- IPv4 popup -----------------------------------------------------------
	closeIPEditor := func() {
		ipEditing = false
		ipIndex = -1
		ipErr = ""
		_ = dlg.SetTitle("设置 - XChat")
		updateVisibility()
		_ = body.SetFocus()
		_ = body.Invalidate()
	}
	focusBadIPField := func(index int) {
		if index < 4 {
			_ = ipStart[index].SetFocus()
			ipStart[index].SetTextSelection(0, len(ipStart[index].Text()))
		} else if index < 8 {
			_ = ipEnd[index-4].SetFocus()
			ipEnd[index-4].SetTextSelection(0, len(ipEnd[index-4].Text()))
		} else {
			_ = ipPort.SetFocus()
			ipPort.SetTextSelection(0, len(ipPort.Text()))
		}
	}
	parseOctetEdit := func(e *walk.LineEdit) (int, bool) {
		txt := strings.TrimSpace(e.Text())
		if txt == "" || len(txt) > 3 {
			return 0, false
		}
		for _, r := range txt {
			if r < '0' || r > '9' {
				return 0, false
			}
		}
		n, err := strconv.Atoi(txt)
		if err != nil || n < 0 || n > 255 {
			return 0, false
		}
		return n, true
	}
	setIPError := func(msg string, focus int) {
		ipErr = msg
		if focus >= 0 {
			focusBadIPField(focus)
		}
		if body != nil {
			_ = body.Invalidate()
		}
	}
	confirmIPEditor := func() {
		if !ipEditing {
			return
		}
		var start, end [4]int
		for i := 0; i < 4; i++ {
			n, ok := parseOctetEdit(ipStart[i])
			if !ok {
				msg := "请检查 IP 地址：每一段必须是 0–255 的数字，且不能留空。"
				if ipMode == "range" {
					msg = "请检查起始 IP：每一段必须是 0–255 的数字，且不能留空。"
				}
				setIPError(msg, i)
				return
			}
			start[i] = n
		}
		if ipMode == "range" {
			for i := 0; i < 4; i++ {
				n, ok := parseOctetEdit(ipEnd[i])
				if !ok {
					setIPError("请检查结束 IP：每一段必须是 0–255 的数字，且不能留空。", 4+i)
					return
				}
				end[i] = n
			}
			if octetsToUint32(end) < octetsToUint32(start) {
				setIPError("结束 IP 不能小于起始 IP，请重新填写。", 4)
				return
			}
			count := uint64(octetsToUint32(end)) - uint64(octetsToUint32(start)) + 1
			if count > 1024 {
				setIPError("网段过大：单个 IP 段最多 1024 个地址。", 4)
				return
			}
		} else {
			end = start
		}
		portText := strings.TrimSpace(ipPort.Text())
		if portText != "" {
			p, err := strconv.Atoi(portText)
			if err != nil || p < 1 || p > 65535 {
				setIPError("端口范围是 1–65535，可留空使用默认端口。", 8)
				return
			}
		}
		single := ipMode != "range"
		raw := canonicalSeed(single, start, end, portText)
		if core.NormalizeSeedEntry(raw, port) == "" {
			setIPError("地址格式不正确，请检查后再试。", -1)
			return
		}
		for i, old := range seeds {
			if i == ipIndex {
				continue
			}
			if seedsEquivalent(old, raw, port) {
				setIPError("这个地址或网段已经添加过了。", -1)
				return
			}
		}
		appended := false
		if ipIndex >= 0 && ipIndex < len(seeds) {
			seeds[ipIndex] = raw
		} else {
			seeds = append(seeds, raw)
			appended = true
		}
		if appended && len(seeds) > seedTableRows {
			seedScroll = len(seeds) - seedTableRows
		}
		seedErr = ""
		closeIPEditor()
		// Put keyboard focus back on the painted body so Esc/Tab stay responsive
		// without walk auto-focusing a native edit after layout.
		_ = body.SetFocus()
	}
	openIPEditor := func(index int) {
		ipEditing = true
		ipIndex = index
		ipErr = ""
		seedErr = ""
		clearIPFields()
		if index >= 0 && index < len(seeds) {
			info := analyzeSeed(seeds[index])
			if !info.editable {
				ipEditing = false
				ipIndex = -1
				return
			}
			ipMode = "single"
			if info.kind == seedKindRange && octetsToUint32(info.start) != octetsToUint32(info.end) {
				ipMode = "range"
			}
			fillIPFields(ipStart, info.start)
			if ipMode == "range" {
				fillIPFields(ipEnd, info.end)
			}
			setIPEdit(ipPort, info.port)
			ipTitle, ipConfirm = "编辑地址", "保存"
		} else {
			ipMode = "single"
			ipTitle, ipConfirm = "添加地址", "添加"
		}
		_ = dlg.SetTitle(ipTitle + " - XChat")
		updateVisibility()
		focusIPStart(true)
		_ = body.Invalidate()
	}
	setIPMode := func(next string) {
		if next != "single" && next != "range" {
			return
		}
		if next == ipMode {
			return
		}
		if next == "range" {
			// Seamless default: copy the start address into an empty end row so
			// the user only has to adjust the last octet(s).
			allEmpty := true
			for i := 0; i < 4; i++ {
				if strings.TrimSpace(ipEnd[i].Text()) != "" {
					allEmpty = false
					break
				}
			}
			if allEmpty {
				for i := 0; i < 4; i++ {
					setIPEdit(ipEnd[i], strings.TrimSpace(ipStart[i].Text()))
				}
			}
		}
		ipMode = next
		ipErr = ""
		// The end-address edits are created up-front; explicitly show/hide them
		// when the mode changes, otherwise they stay hidden from the previous mode.
		updateVisibility()
		if body != nil {
			_ = body.Invalidate()
		}
	}
	var savedPortChanged bool
	commit := func() bool {
		savedPortChanged = false
		prevDir := strings.TrimSpace(self.DownloadDir)
		// Pick up any auto-discovered subnet persisted since the last tick so
		// saving doesn't overwrite or drop it.
		_ = syncPersistedSeeds()
		// Nickname is owned by the separate 个人资料 dialog; saving app/network
		// settings must preserve whatever name is current.
		name := strings.TrimSpace(a.svc.Self().Name)
		if name == "" {
			name = "我"
		}
		seedErr = ""
		for i, raw := range seeds {
			if core.NormalizeSeedEntry(raw, port) == "" {
				seedErr = fmt.Sprintf("第 %d 项地址格式不正确，请编辑或删除后再保存。", i+1)
				section = secNetwork
				updateVisibility()
				_ = body.SetFocus()
				_ = body.Invalidate()
				return false
			}
		}
		dir := strings.TrimSpace(dirEdit.Text())
		if dir == "" {
			section = secFiles
			updateVisibility()
			_ = dirEdit.SetFocus()
			walk.MsgBox(dlg, "保存设置失败", "请选择文件保存位置。", walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return false
		}
		portErr = ""
		newPort, portMsg := validateDefaultPort(portEdit.Text(), self.DiscoveryPort)
		if portMsg != "" {
			portErr = portMsg
			section = secGeneral
			updateVisibility()
			_ = portEdit.SetFocus()
			portEdit.SetTextSelection(0, len(portEdit.Text()))
			_ = body.Invalidate()
			return false
		}
		portChanged := newPort != self.QUICPort
		if portChanged && !portAvailable(newPort) {
			portErr = fmt.Sprintf("端口 %d 已被其他程序占用，请换一个。", newPort)
			section = secGeneral
			updateVisibility()
			_ = portEdit.SetFocus()
			portEdit.SetTextSelection(0, len(portEdit.Text()))
			_ = body.Invalidate()
			return false
		}
		// Apply the sign-in switch before touching the JSON config: if Windows
		// refuses the Run-key write, the dialog stays open and no other setting
		// has been partially saved yet. If reading the registry failed earlier,
		// only an explicit toggle attempts a write.
		if startupTouched || startupReadErr == nil {
			if err := setLaunchAtStartup(startup); err != nil {
				slog.Warn("update startup entry failed", "err", err, "enabled", startup)
				startupErr = "无法更新开机启动设置，请检查安全软件是否拦截后重试。"
				section = secGeneral
				updateVisibility()
				_ = body.SetFocus()
				_ = body.Invalidate()
				walk.MsgBox(dlg, "保存设置失败", startupErr, walk.MsgBoxOK|walk.MsgBoxIconWarning)
				return false
			}
			startupReadErr = nil
			startupTouched = false
			startupErr = ""
			startupInitialErr = ""
			MarkStartupChoiceSaved(a.svc.Store())
		}
		var saveErr error
		if portChanged {
			saveErr = a.svc.UpdateSettingsWithPort(name, auto, dir, seeds, newPort)
		} else {
			saveErr = a.svc.UpdateSettings(name, auto, dir, seeds)
		}
		if saveErr != nil {
			walk.MsgBox(dlg, "保存设置失败", saveErr.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return false
		}
		self = a.svc.Self()
		baseline = settingsDraft{
			auto:    auto,
			dir:     dir,
			port:    strconv.Itoa(newPort),
			startup: startup,
			seeds:   append([]string(nil), seeds...),
		}
		if dir != prevDir {
			dirUsageDir = ""
			dirUsageFiles, dirUsageDirs, dirUsageBytes, dirUsageReady = 0, 0, 0, false
			filesErr = ""
			requestDirUsage()
		}
		savedPortChanged = portChanged
		return true
	}
	save := func() {
		if !commit() {
			return
		}
		a.refreshData(false)
		a.invalidateAll()
		restartAfterSave = savedPortChanged
		closeApproved = true
		dlg.Accept()
	}
	cancel := func() {
		if confirming {
			leaveConfirm()
			return
		}
		if ipEditing {
			closeIPEditor()
			return
		}
		if dirty() {
			switch chooseLeave() {
			case walk.DlgCmdYes:
				save()
				return
			case walk.DlgCmdNo:
				resetDraft()
			default:
				return
			}
		}
		closeApproved = true
		dlg.Cancel()
	}
	switchSection := func(next string) {
		if confirming || ipEditing {
			return
		}
		next = normalizeSettingsSection(next)
		if next == section {
			return
		}
		if dirty() {
			switch chooseLeave() {
			case walk.DlgCmdYes:
				if !commit() {
					return
				}
				a.refreshData(false)
				a.invalidateAll()
				if savedPortChanged {
					restartAfterSave = true
					closeApproved = true
					dlg.Accept()
					return
				}
			case walk.DlgCmdNo:
				resetDraft()
			default:
				return
			}
		}
		section = next
		seedErr = ""
		if section == secFiles {
			requestDirUsage()
		}
		_ = dlg.SetTitle("设置 - XChat")
		updateVisibility()
		// Put focus on the painted body (not the dialog or the first native edit):
		// walk refocuses the first focusable descendant after layout whenever the
		// form itself holds focus, which would select the port/folder field.
		_ = body.SetFocus()
		_ = body.Invalidate()
	}
	// Closing via the title-bar X also counts as leaving the page: ask about
	// unsaved changes unless the dialog was closed programmatically after a
	// save/discard/reset confirmation.
	dlg.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		if *canceled || closeApproved || factoryResetConfirmed || restartAfterSave {
			return
		}
		if !dirty() {
			return
		}
		switch chooseLeave() {
		case walk.DlgCmdYes:
			if !commit() {
				*canceled = true
				return
			}
			a.refreshData(false)
			a.invalidateAll()
			if savedPortChanged {
				restartAfterSave = true
			}
		case walk.DlgCmdNo:
			resetDraft()
		default:
			*canceled = true
		}
	})

	// Walk's modal loop lets IsDialogMessage translate Escape into WM_COMMAND
	// IDCANCEL before the focused edit sees a key-down event. A hidden native
	// cancel button gives that command a handler, so Esc backs out of the IP
	// popup / clear confirmation or cancels the dialog from every section.
	if cancelButton, cbErr := walk.NewPushButton(dlg); cbErr == nil {
		cancelButton.SetVisible(false)
		if err := dlg.SetCancelButton(cancelButton); err == nil {
			cancelButton.Clicked().Attach(cancel)
		}
	}

	openFactoryResetConfirm := func() {
		if ipEditing || confirming {
			return
		}
		a.showConfirmDialog(factoryResetConfirmSpec(), func() {
			factoryResetConfirmed = true
			closeApproved = true
			// Cancel closes Settings without saving the current form draft; the
			// post-Run hook below performs service stop, data wipe and relaunch.
			dlg.Cancel()
		})
	}

	// ---- Action dispatch ------------------------------------------------------
	u.onAction = func(id string) {
		switch {
		case id == "nav-general" || id == "nav-files" || id == "nav-network" || id == "nav-history" || id == "nav-reset":
			switchSection(strings.TrimPrefix(id, "nav-"))
		case id == "nav-about":
			// 关于 XChat is an action, not a preference section. Queue the
			// nested modal (owner = this Settings dialog) so the click handler
			// returns immediately; closing About restores the settings state.
			a.mw.Synchronize(func() {
				// A very fast double-click (or closing Settings before the queued
				// message runs) must not open About over a disposed dialog.
				if a.activeDialog != dlg || dlg.Handle() == 0 {
					return
				}
				a.showAboutDialog(dlg)
			})
		case id == "feiq-settings":
			// Optional Feiq compatibility configuration: a separate modal so its
			// draft never enters XChat's own settings/restart flow.
			a.mw.Synchronize(func() {
				if a.activeDialog != dlg || dlg.Handle() == 0 {
					return
				}
				a.showFeiqCompatDialog(dlg)
			})
		case id == "startup":
			startup = !startup
			startupTouched = true
			startupErr = ""
			_ = body.Invalidate()
		case id == "auto":
			auto = !auto
			_ = body.Invalidate()
		case id == "browse":
			fd := new(walk.FileDialog)
			fd.Title = "选择文件保存目录"
			fd.InitialDirPath = dirEdit.Text()
			ok, err := fd.ShowBrowseFolder(dlg)
			if err != nil {
				walk.MsgBox(dlg, "选择目录失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
				return
			}
			if ok && fd.FilePath != "" {
				_ = dirEdit.SetText(fd.FilePath)
				filesErr = ""
				section = secFiles
				updateVisibility()
				_ = body.Invalidate()
			}
		case id == "open-dir":
			target := strings.TrimSpace(dirEdit.Text())
			if target == "" {
				target = strings.TrimSpace(a.svc.Self().DownloadDir)
			}
			if err := core.OpenDirectory(target); err != nil {
				filesErr = "目录不存在或无法打开，请检查保存位置。"
			} else {
				filesErr = ""
			}
			if body != nil {
				_ = body.Invalidate()
			}
		case id == "unsaved-preview":
			// Developer automation: open the painted unsaved-changes prompt
			// asynchronously so the script can inspect/snapshot/dismiss it.
			a.mw.Synchronize(func() {
				if a.activeDialog == dlg && dlg.Handle() != 0 {
					a.showUnsavedDialog()
				}
			})
		case id == "seed-add":
			openIPEditor(-1)
		case strings.HasPrefix(id, "seed-edit-"):
			idx, err := strconv.Atoi(strings.TrimPrefix(id, "seed-edit-"))
			if err == nil && idx >= 0 && idx < len(seeds) {
				openIPEditor(idx)
			}
		case strings.HasPrefix(id, "seed-del-"):
			idx, err := strconv.Atoi(strings.TrimPrefix(id, "seed-del-"))
			if err == nil && idx >= 0 && idx < len(seeds) {
				seeds = append(seeds[:idx], seeds[idx+1:]...)
				if seedScroll > len(seeds)-seedTableRows {
					seedScroll = len(seeds) - seedTableRows
				}
				if seedScroll < 0 {
					seedScroll = 0
				}
				seedErr = ""
				_ = dlg.SetFocus()
				_ = body.Invalidate()
			}
		case id == "ip-mode-single":
			setIPMode("single")
			focusIPStart(false)
			_ = body.Invalidate()
		case id == "ip-mode-range":
			setIPMode("range")
			if strings.TrimSpace(ipEnd[0].Text()) == "" && strings.TrimSpace(ipStart[0].Text()) != "" {
				focusBadIPField(4)
			}
			_ = body.Invalidate()
		case id == "ip-cancel":
			closeIPEditor()
		case id == "ip-confirm":
			confirmIPEditor()
		case id == "clear-files":
			if confirming || ipEditing {
				return
			}
			usage := a.svc.DownloadDirUsage()
			dirUsageDir = usage.Dir
			dirUsageFiles = usage.Files
			dirUsageDirs = usage.Dirs
			dirUsageBytes = usage.Bytes
			dirUsageReady = true
			filesErr = ""
			if body != nil {
				_ = body.Invalidate()
			}
			if usage.Files == 0 && usage.Dirs == 0 {
				return
			}
			a.showConfirmDialog(clearReceivedFilesSpec(usage.Files, usage.Bytes), func() {
				if err := a.svc.ClearDownloadDir(); err != nil {
					if errors.Is(err, core.ErrTransferInProgress) {
						filesErr = "有文件正在传输，请等待传输完成后再清空文件。"
					} else {
						filesErr = "清空失败，请稍后重试。"
					}
				} else {
					filesErr = ""
					dirUsageDir = usage.Dir
					dirUsageFiles, dirUsageDirs, dirUsageBytes, dirUsageReady = 0, 0, 0, true
					slog.Info("received files cleared", "dir", usage.Dir, "files", usage.Files, "bytes", usage.Bytes)
				}
				if body != nil {
					_ = body.Invalidate()
				}
				requestDirUsage()
			})
		case id == "factory-reset":
			openFactoryResetConfirm()
		case id == "clear-history":
			confirming = true
			confirmErr = ""
			_ = dlg.SetTitle("清空聊天记录 - XChat")
			updateVisibility()
			_ = dlg.SetFocus()
			_ = body.Invalidate()
		case id == "clear-cancel":
			leaveConfirm()
		case id == "clear-confirm":
			if err := a.svc.ClearHistory(); err != nil {
				if errors.Is(err, core.ErrTransferInProgress) {
					confirmErr = "有文件正在传输，请等待传输完成后再清空聊天记录。"
				} else {
					confirmErr = "清空失败，请稍后重试。"
				}
				_ = body.Invalidate()
				return
			}
			confirming = false
			a.refreshData(false)
			a.invalidateAll()
			closeApproved = true
			dlg.Accept()
		case id == "cancel":
			cancel()
		case id == "save":
			save()
		}
	}

	// ---- Wheel scrolling for the address table --------------------------------
	u.onWheel = func(x, y int, button walk.MouseButton) {
		if confirming || ipEditing || section != secNetwork {
			return
		}
		delta := walk.MouseWheelEventDelta(button)
		if delta == 0 {
			return
		}
		maxScroll := len(seeds) - seedTableRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		seedScroll -= delta / 2
		if seedScroll < 0 {
			seedScroll = 0
		}
		if seedScroll > maxScroll {
			seedScroll = maxScroll
		}
		_ = body.Invalidate()
	}

	// ---- Keyboard -------------------------------------------------------------
	lineKey := func(key walk.Key) {
		if confirming {
			if key == walk.KeyEscape {
				leaveConfirm()
			}
			return
		}
		if ipEditing {
			return
		}
		switch key {
		case walk.KeyReturn:
			save()
		case walk.KeyEscape:
			cancel()
		}
	}
	dirEdit.KeyDown().Attach(lineKey)
	portEdit.KeyDown().Attach(lineKey)
	ipKey := func(key walk.Key) {
		if !ipEditing {
			return
		}
		switch key {
		case walk.KeyReturn:
			confirmIPEditor()
		case walk.KeyEscape:
			closeIPEditor()
		default:
			if ipErr != "" {
				ipErr = ""
				if body != nil {
					_ = body.Invalidate()
				}
			}
		}
	}
	for i := 0; i < 4; i++ {
		ipStart[i].KeyDown().Attach(ipKey)
		ipEnd[i].KeyDown().Attach(ipKey)
	}
	ipPort.KeyDown().Attach(ipKey)
	dlg.KeyDown().Attach(func(key walk.Key) {
		if key != walk.KeyEscape {
			return
		}
		switch {
		case ipEditing:
			closeIPEditor()
		case confirming:
			leaveConfirm()
		default:
			cancel()
		}
	})

	// Tab traversal has to be explicit: the native edits are reparented under
	// the painted body (for themed backgrounds), so IsDialogMessage's default
	// tab order would only see direct children of the dialog and land on the
	// body. Register Tab / Shift+Tab as walk shortcuts, which FormBase checks
	// before IsDialogMessage, and cycle through the currently visible edits.
	visibleSettingsEdits := func() []*walk.LineEdit {
		if confirming {
			return nil
		}
		if ipEditing {
			list := make([]*walk.LineEdit, 0, 9)
			list = append(list, ipStart[0], ipStart[1], ipStart[2], ipStart[3])
			if ipMode == "range" {
				list = append(list, ipEnd[0], ipEnd[1], ipEnd[2], ipEnd[3])
			}
			return append(list, ipPort)
		}
		switch section {
		case secGeneral:
			return []*walk.LineEdit{portEdit}
		case secFiles:
			return []*walk.LineEdit{dirEdit}
		default:
			return nil
		}
	}
	cycleSettingsFocus := func(direction int) {
		list := visibleSettingsEdits()
		if len(list) == 0 {
			return
		}
		focus := win.GetFocus()
		idx := -1
		for i, e := range list {
			if e.Handle() == focus {
				idx = i
				break
			}
		}
		if idx < 0 {
			if direction < 0 {
				idx = 0
			} else {
				idx = -1
			}
		}
		next := (idx + direction + len(list)) % len(list)
		e := list[next]
		_ = e.SetFocus()
		e.SetTextSelection(0, len(e.Text()))
	}
	tabAction := walk.NewAction()
	_ = tabAction.SetShortcut(walk.Shortcut{Key: walk.KeyTab})
	tabAction.Triggered().Attach(func() { cycleSettingsFocus(1) })
	_ = dlg.ShortcutActions().Add(tabAction)
	shiftTabAction := walk.NewAction()
	_ = shiftTabAction.SetShortcut(walk.Shortcut{Modifiers: walk.ModShift, Key: walk.KeyTab})
	shiftTabAction.Triggered().Attach(func() { cycleSettingsFocus(-1) })
	_ = dlg.ShortcutActions().Add(shiftTabAction)
	defer func() {
		_ = tabAction.SetShortcut(walk.Shortcut{})
		_ = shiftTabAction.SetShortcut(walk.Shortcut{})
		_ = dlg.ShortcutActions().Clear()
	}()

	relayout := func() {
		layoutEdits()
		_ = body.Invalidate()
	}
	allEdits := []walk.Widget{dirEdit, portEdit}
	for i := 0; i < 4; i++ {
		allEdits = append(allEdits, ipStart[i], ipEnd[i])
	}
	allEdits = append(allEdits, ipPort)
	finishDialogLayout(dlg, body, allEdits...)
	dlg.SizeChanged().Attach(relayout)
	body.SizeChanged().Attach(relayout)
	u.attach()
	fitDialogClientSize(dlg, settingsClientW, settingsClientH)
	updateVisibility()
	dlg.SetSuspended(false)
	dlg.Starting().Attach(func() {
		// Keep initial focus on the painted body, never on the port / folder
		// edit: walk refocuses the first visible edit after layout whenever the
		// form window itself holds focus (and selects all its text).
		_ = body.SetFocus()
		dlg.Synchronize(func() {
			if dlg.Handle() != 0 && !ipEditing && !confirming {
				_ = body.SetFocus()
			}
		})
	})

	// ---- Developer automation (only via the env-gated UI script) -------------
	a.settingsAuto = func(cmd, arg string) (string, bool) {
		arg = strings.TrimSpace(arg)
		switch cmd {
		case "settings-section":
			switchSection(normalizeSettingsSection(arg))
			return "settings-section: " + section, true
		case "settings-action":
			if u.onAction != nil {
				u.onAction(strings.TrimSpace(arg))
			}
			return "settings-action: " + strings.TrimSpace(arg), true
		case "settings-field":
			field, value, _ := strings.Cut(arg, " ")
			value = strings.TrimSpace(value)
			switch field {
			case "dir":
				_ = dirEdit.SetText(value)
				filesErr = ""
			case "defaultport":
				_ = portEdit.SetText(sanitizeDigits(value, 5))
				portErr = ""
			case "port":
				setIPEdit(ipPort, sanitizeDigits(value, 5))
			default:
				for i := 0; i < 4; i++ {
					if field == fmt.Sprintf("start%d", i) {
						setIPEdit(ipStart[i], sanitizeDigits(value, 3))
					}
					if field == fmt.Sprintf("end%d", i) {
						setIPEdit(ipEnd[i], sanitizeDigits(value, 3))
					}
				}
			}
			ipErr = ""
			_ = body.Invalidate()
			return "settings-field: " + field, true
		case "settings-auto-seed":
			// Developer automation: emulate background subnet discovery
			// persisting a new seed while the settings dialog is open.
			seed := strings.TrimSpace(arg)
			if seed != "" {
				if _, err := a.svc.Store().UpdateConfig(func(c *model.Config) error {
					c.Seeds = append(c.Seeds, seed)
					return nil
				}); err != nil {
					return "settings-auto-seed: error " + err.Error(), true
				}
			}
			return "settings-auto-seed: " + seed, true
		case "settings-state":
			var ipFields []string
			for i := 0; i < 4; i++ {
				ipFields = append(ipFields, ipStart[i].Text())
			}
			for i := 0; i < 4; i++ {
				ipFields = append(ipFields, ipEnd[i].Text())
			}
			ipFields = append(ipFields, ipPort.Text())
			state := fmt.Sprintf("section=%s ipEditing=%v ipMode=%s ipErr=%q seeds=%v seedErr=%q confirming=%v auto=%v dirty=%v theme=%s",
				section, ipEditing, ipMode, ipErr, seeds, seedErr, confirming, auto, dirty(), activeThemeName)
			state += fmt.Sprintf(" ipFields=%v", ipFields)
			state += fmt.Sprintf(" startup=%v startupTouched=%v startupErr=%q", startup, startupTouched, startupErr)
			state += fmt.Sprintf(" defaultPort=%q portErr=%q", portEdit.Text(), portErr)
			state += fmt.Sprintf(" dirUsageDir=%q dirFiles=%d dirDirs=%d dirBytes=%d dirReady=%v filesErr=%q",
				dirUsageDir, dirUsageFiles, dirUsageDirs, dirUsageBytes, dirUsageReady, filesErr)
			focus := win.GetFocus()
			focusName := "other"
			switch {
			case focus == portEdit.Handle():
				focusName = "port"
			case focus == dirEdit.Handle():
				focusName = "dir"
			case focus == body.Handle():
				focusName = "body"
			case focus == dlg.Handle():
				focusName = "dialog"
			}
			for i := 0; i < 4; i++ {
				if focus == ipStart[i].Handle() || focus == ipEnd[i].Handle() {
					focusName = "ip"
				}
			}
			if focus == ipPort.Handle() {
				focusName = "ip"
			}
			state += fmt.Sprintf(" focus=%s", focusName)
			state += fmt.Sprintf(" scanLines=%q", settingsNetworkScanStatusLine(a.svc.ScanStatus(), time.Now()))
			return "settings-state: " + state, true
		case "settings-close":
			cancel()
			return "settings-close", true
		default:
			return "", false
		}
	}

	// Keep the scan status lines on 好友与网段 live (progress, ETA, next window)
	// with a 1s repaint while that section is visible. The same worker refreshes
	// the download-directory size for 文件接收 on demand and once per second
	// while that section is visible. Stopped before dlg.Dispose because this
	// defer runs before the earlier dlg.Dispose defer (LIFO).
	stopStatusRefresh := make(chan struct{})
	defer close(stopStatusRefresh)
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		refreshDirUsage := func() {
			usage := a.svc.DownloadDirUsage()
			dlg.Synchronize(func() {
				if dlg.Handle() == 0 || body == nil {
					return
				}
				if dirUsageReady && dirUsageDir == usage.Dir && dirUsageFiles == usage.Files && dirUsageDirs == usage.Dirs && dirUsageBytes == usage.Bytes {
					return
				}
				dirUsageDir = usage.Dir
				dirUsageFiles = usage.Files
				dirUsageDirs = usage.Dirs
				dirUsageBytes = usage.Bytes
				dirUsageReady = true
				_ = body.Invalidate()
			})
		}
		for {
			select {
			case <-stopStatusRefresh:
				return
			case <-usageWake:
				refreshDirUsage()
			case <-t.C:
				dlg.Synchronize(func() {
					added := syncPersistedSeeds()
					if added || (section == secNetwork && !confirming && !ipEditing) {
						_ = body.Invalidate()
					}
				})
				needUsage := false
				dlg.Synchronize(func() {
					needUsage = dlg.Handle() != 0 && !confirming && !ipEditing && section == secFiles
				})
				if needUsage {
					refreshDirUsage()
				}
			}
		}
	}()
	requestDirUsage()

	dlg.Run()

	if factoryResetConfirmed {
		dataDir := a.svc.Store().Dir()
		// Stop network listeners, scanners and close open store handles before
		// deleting files (Windows cannot remove files held open by this process).
		a.svc.Stop()
		if err := store.ResetDataFiles(dataDir); err != nil {
			slog.Error("factory reset data wipe failed", "dir", dataDir, "err", err)
			walk.MsgBox(a.mw, "恢复出厂设置失败", "部分数据文件未能删除：\r\n"+err.Error()+"\r\n\r\n程序服务已停止，请手动关闭后重新打开。", walk.MsgBoxOK|walk.MsgBoxIconWarning)
			a.quit()
			return
		}
		if a.feiq != nil {
			if ferr := a.feiq.ResetForFactory(); ferr != nil {
				// Core data is already wiped; keep going to the fresh restart.
				slog.Warn("factory reset: feiq compat settings reset failed", "err", ferr)
			}
		}
		slog.Info("factory reset wiped data, restarting XChat like first launch", "dir", dataDir)
		a.restartRequested.Store(true)
		a.quit()
		return
	}

	// Closing via the title-bar X skips cancel(): unsaved drafts are simply
	// discarded (the closing handler already offered to save them).
	a.activeDialogUI = nil
	if restartAfterSave {
		// The default-port change is persisted and the modal is closed. Run has
		// fully returned by the time main sees this flag, so the single-instance
		// mutex and listeners are released before the fresh process starts.
		a.restartRequested.Store(true)
		a.quit()
	}
}
