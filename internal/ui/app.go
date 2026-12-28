// Package ui implements XChat's Windows desktop interface with lxn/walk.
// Two VS Code-inspired themes (Dark+ and Light+) are built from one shared set
// of colour tokens; custom widgets draw with walk's Canvas (GDI) for precise
// control over colour, type and spacing, while native edits keep IME reliable.
package ui

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"qingchat/internal/core"
	"qingchat/internal/model"
)

// App owns the UI and talks to the network core only through its public API.
type App struct {
	svc     *core.Service
	feiq    FeiqCompat
	mw      *walk.MainWindow
	icon    *walk.Icon
	notify  *walk.NotifyIcon
	trayOK  bool // tray icon was created and shown; only then may closing hide to tray
	fonts   *uiFonts
	brushes *uiBrushes

	sidebar         *walk.CustomWidget
	convList        *walk.CustomWidget
	chatView        *walk.CustomWidget
	inputBar        *walk.CustomWidget
	addSeedBtn      *walk.CustomWidget
	headerTitle     *walk.CustomWidget
	searchIcon      *walk.CustomWidget
	searchEdit      *walk.LineEdit
	inputEdit       *walk.LineEdit
	convPane        *walk.Composite
	chatPane        *walk.Composite
	inputPane       *walk.Composite
	searchOuter     *walk.Composite
	searchInner     *walk.Composite
	searchEditWrap  *walk.Composite
	composerCard    *walk.Composite
	composerOuter   *walk.Composite
	headerPane      *walk.Composite
	searchWrapPane  *walk.Composite
	activeDialog    *walk.Dialog                         // modal dialog currently open (automation hooks)
	activeDialogUI  *dialogUI                            // self-drawn dialog interaction state (automation hooks)
	settingsAuto    func(cmd, arg string) (string, bool) // env-gated settings/profile automation (UI thread)
	theme           string                               // active UI theme: "dark" or "light"
	version         string                               // app version shown in 关于 and settings nav
	buildTime       string                               // build timestamp (ldflags, RFC3339); empty for dev builds
	dataDir         string                               // data directory shown in 关于
	focusedHwnd     uintptr                              // HWND last reported by the focus watcher
	shot            *shotSession                         // active screenshot overlay, if any
	shotThumbs      *shotThumbCache
	inputTooltip    string
	lastShotOutcome string
	lastShotPath    string
	lastShotError   string
	lastShotReason  string

	// Alt+A / Ctrl+Alt+A global screenshot hotkeys.
	shotHotkeyHWND    win.HWND
	shotHotkeyAltA    bool
	shotHotkeyCtrlAlt bool

	// Model snapshots, refreshed on the UI thread.
	self            core.SelfInfo
	peers           []core.PeerView
	peerByID        map[string]core.PeerView
	peerClient      map[string]string        // optional channel badge per display peer (Feiq compatibility)
	peerAliases     map[string][]string      // display peer ID -> raw protocol peer IDs sharing its IP
	aliasToDisplay  map[string]string        // raw protocol peer ID -> display peer ID
	rawPeerByID     map[string]core.PeerView // raw protocol peer state before IP merging
	peerChannel     map[string]string        // display peer ID -> active online channel ("xchat" / "feiq" / "")
	messagesByPeer  map[string][]*model.ChatMessage
	msgByID         map[string]*model.ChatMessage
	filtered        []core.PeerView
	selectedPeer    string
	contactSelected string // highlighted row in 通讯录 (profile pane)
	searchQuery     string
	railTab         string // "messages" or "contacts"

	// View state.
	convScroll                int
	hoverPeer                 string
	hoverSidebar              int // -1 none, 1 chat, 2 settings, 3 own avatar, 4 theme toggle, 6 contacts
	sidebarPaintCount         int // automation-only: proves click-driven sidebar repaints occur
	avatarMenuOpen            bool
	avatarMenuHover           int // 0 none, 1 profile, 2 exit
	hoverAddSeed              bool
	hoverInput                int // 0 none, 1 attach, 2 send, 3 shot, 4 emoji
	hoverFileMsg              string
	emojiOpen                 bool           // composer emoji picker is showing
	emojiHover                int            // hovered emoji cell index, -1 for none
	contactProfileActionRect  walk.Rectangle // painted 发消息 button hit rect (chatView logical coords)
	contactProfileActionHover bool
	composerHidden            bool                // inputPane hidden while the contact book or empty 消息 placeholder fills the right side
	pendingAttach             []pendingAttachment // files/screenshots staged in the composer, sent on 发送/Enter
	pendingHoverRemove        string              // pending attachment path whose top-right × is hovered
	emptySeedRect             walk.Rectangle
	emptySeedHot              bool
	chatStick                 bool
	chatScrollTop             int
	chatContentH              int
	chatViewportH             int
	hitRegions                []chatHitRegion
	chatMsgRects              []chatMsgRegion
	chatTextRects             []chatTextRegion                // painted text bubbles (selection hit-testing)
	chatLayoutCache           map[string]*chatTextLayoutCache // per-message text layout cache
	// Text selection inside one chat message bubble (see chat_selection.go).
	selMsgID               string
	selAnchor              int
	selStart               int
	selEnd                 int
	selDragging            bool
	selDragMsgID           string
	selDragLayout          *richTextLayout
	selDragOrigin          walk.Rectangle
	selDragRunes           int
	selDragStartX          int
	selDragStartY          int
	selDragMoved           bool
	selDragLink            *chatHitRegion
	lastChatClickAt        time.Time
	lastChatClickMsg       string
	lastChatClickX         int
	lastChatClickY         int
	chatMenu               *chatMenuState // painted right-click menu for a chat message (撤回 / 删除)
	convMenuOpen           bool
	convMenuPeer           string
	convMenuAction         string // "chat" (删除聊天记录) or "contact" (删除离线好友)
	convMenuRect           walk.Rectangle
	convMenuHover          bool
	transfersActive        atomic.Bool
	hiddenHintShown        bool
	feiqStartupWarned      bool // 飞秋兼容启动失败提示已显示过
	feiqStartupPromptShown bool // 启动时是否开启飞秋兼容的询问已处理
	quitting               atomic.Bool
	uiThreadID             uint32 // main UI thread id, used to post WM_QUIT reliably
	onboardingOpen         bool
	restartRequested       atomic.Bool         // saved default-port change: relaunch after Run returns
	notifiedMsgs           map[string]struct{} // incoming message IDs already evaluated for quiet unread alerts
	notifySeeded           bool                // initial history is silent; only later messages trigger alerts
	notificationPeer       string              // peer to open when an informational balloon is clicked
	notificationCount      int                 // system balloons attempted (automation diagnostics; chat messages use 0)
	lastNotifyTitle        string
	lastNotifyBody         string
	trayBadgeIcon          *walk.Icon  // red-dot variant of the tray icon
	trayBadgeOn            bool        // whether the red-dot variant is currently displayed
	trayBlinkActive        atomic.Bool // unread > 0: eventPump keeps toggling the tray icon
	flashActive            bool
	stopPump               chan struct{}
	stopOnce               sync.Once
	pumpDone               chan struct{}
	focusDone              chan struct{}
	quitWatchdogStop       chan struct{}
	quitWatchdogOnce       sync.Once
}

// Options are the optional application facts the UI shows in 关于 and the
// startup choices applied while building the main window.
type Options struct {
	Version     string
	BuildTime   string
	DataDir     string
	StartHidden bool // -autostart: begin in the notification area (no main window flash)
	Feiq        FeiqCompat
}

// NewApp builds the main window and tray icon with default options. Call Run to
// enter the message loop.
func NewApp(svc *core.Service) (*App, error) {
	return NewAppWithOptions(svc, Options{})
}

// NewAppWithOptions builds the main window and tray icon with explicit build
// and launch options.
func NewAppWithOptions(svc *core.Service, opts Options) (*App, error) {
	// walk swallows panics raised inside window procedures and republishes them
	// here; log them so teardown-anomaly panics are never silent.
	walk.App().Panicking().Attach(func(err error) {
		slog.Error("walk callback panic recovered", "err", err)
	})
	fonts, err := newFonts()
	if err != nil {
		return nil, fmt.Errorf("创建字体失败: %w", err)
	}
	brushes, err := newBrushes()
	if err != nil {
		fonts.dispose()
		return nil, fmt.Errorf("创建画刷失败: %w", err)
	}
	a := &App{
		svc:              svc,
		feiq:             opts.Feiq,
		uiThreadID:       win.GetCurrentThreadId(),
		fonts:            fonts,
		brushes:          brushes,
		peerByID:         make(map[string]core.PeerView),
		peerAliases:      make(map[string][]string),
		aliasToDisplay:   make(map[string]string),
		rawPeerByID:      make(map[string]core.PeerView),
		peerChannel:      make(map[string]string),
		messagesByPeer:   make(map[string][]*model.ChatMessage),
		msgByID:          make(map[string]*model.ChatMessage),
		hoverSidebar:     -1,
		railTab:          "messages",
		chatStick:        true,
		stopPump:         make(chan struct{}),
		pumpDone:         make(chan struct{}),
		focusDone:        make(chan struct{}),
		quitWatchdogStop: make(chan struct{}),
		notifiedMsgs:     make(map[string]struct{}),
		shotThumbs:       newShotThumbCache(),
	}
	if strings.TrimSpace(opts.Version) == "" {
		opts.Version = "0.1.0"
	}
	a.version = strings.TrimSpace(opts.Version)
	a.buildTime = strings.TrimSpace(opts.BuildTime)
	a.dataDir = strings.TrimSpace(opts.DataDir)
	// The stored theme must be active before declarative widgets build their
	// static brushes, otherwise a Light+ start would inherit Dark+ surfaces.
	a.theme = model.NormalizeTheme(svc.Self().Theme)
	applyPalette(a.theme)
	img, err := makeAppImage(64)
	if err != nil {
		fonts.dispose()
		brushes.dispose()
		return nil, err
	}
	icon, err := walk.NewIconFromImage(img)
	if err != nil {
		fonts.dispose()
		brushes.dispose()
		return nil, fmt.Errorf("创建图标失败: %w", err)
	}
	a.icon = icon
	if badgeImg, badgeErr := makeTrayBadgeImage(); badgeErr == nil {
		if badgeIcon, iconErr := walk.NewIconFromImage(badgeImg); iconErr == nil {
			a.trayBadgeIcon = badgeIcon
		} else {
			slog.Warn("tray unread badge icon unavailable", "err", iconErr)
		}
	} else {
		slog.Warn("tray unread badge image unavailable", "err", badgeErr)
	}

	mwErr := (MainWindow{
		AssignTo:   &a.mw,
		Title:      "XChat",
		Visible:    !opts.StartHidden,
		Size:       Size{Width: 1060, Height: 720},
		MinSize:    Size{Width: 900, Height: 600},
		Background: SolidColorBrush{Color: colCanvas},
		Layout:     HBox{MarginsZero: true, SpacingZero: true},
		Children: []Widget{
			// 1) Deep ink brand rail.
			CustomWidget{
				AssignTo:            &a.sidebar,
				MinSize:             Size{Width: railWidth},
				MaxSize:             Size{Width: railWidth},
				PaintMode:           PaintBuffered,
				InvalidatesOnResize: true,
				Paint:               a.paintSidebar,
				OnMouseDown:         a.onSidebarMouseDown,
				OnMouseMove:         a.onSidebarMouseMove,
			},
			// 2) Porcelain conversation column.
			Composite{
				AssignTo:   &a.convPane,
				MinSize:    Size{Width: convWidth},
				MaxSize:    Size{Width: convWidth},
				Background: SolidColorBrush{Color: colPane},
				Layout:     VBox{MarginsZero: true, SpacingZero: true},
				Children: []Widget{
					// WeChat-like top row: just the search field and the add-friend
					// plate. The active rail icon already says whether this column
					// shows messages or the contact book, so no title row is needed.
					Composite{
						AssignTo:   &a.headerPane,
						MinSize:    Size{Height: 62},
						MaxSize:    Size{Height: 62},
						Background: SolidColorBrush{Color: colPane},
						Layout:     HBox{Margins: Margins{Left: 16, Top: 16, Right: 16, Bottom: 12}, Spacing: 8},
						Children: []Widget{
							Composite{
								AssignTo:      &a.searchOuter,
								StretchFactor: 1000,
								MinSize:       Size{Height: 34},
								MaxSize:       Size{Height: 34},
								Background:    SolidColorBrush{Color: colDivider},
								Layout:        HBox{Margins: Margins{Left: 1, Top: 1, Right: 1, Bottom: 1}, Spacing: 0},
								Children: []Widget{
									Composite{
										AssignTo:      &a.searchInner,
										StretchFactor: 1,
										Background:    SolidColorBrush{Color: colCanvas},
										Layout:        HBox{Margins: Margins{Left: 8, Top: 0, Right: 8, Bottom: 0}, Spacing: 6},
										Children: []Widget{
											CustomWidget{
												AssignTo:            &a.searchIcon,
												MinSize:             Size{Width: 18, Height: 30},
												MaxSize:             Size{Width: 18, Height: 30},
												PaintMode:           PaintBuffered,
												InvalidatesOnResize: true,
												Paint:               a.paintSearchIcon,
											},
											// Wrap the native EDIT in a VBox with a top margin so its text /
											// cue banner sits visually centered in the 34px search box (the
											// single-line EDIT draws text near the top and walk stretches it
											// to fill the full row height).
											Composite{
												AssignTo:      &a.searchEditWrap,
												StretchFactor: 1000,
												Background:    SolidColorBrush{Color: colCanvas},
												Layout:        VBox{Margins: Margins{Top: 6}, Spacing: 0},
												Children: []Widget{
													LineEdit{
														AssignTo:      &a.searchEdit,
														StretchFactor: 1000,
														MaxLength:     1024,
														OnTextChanged: a.onSearchChanged,
													},
												},
											},
										},
									},
								},
							},
							CustomWidget{
								AssignTo:            &a.addSeedBtn,
								MinSize:             Size{Width: 30, Height: 30},
								MaxSize:             Size{Width: 30, Height: 30},
								PaintMode:           PaintBuffered,
								InvalidatesOnResize: true,
								Paint:               a.paintAddSeedButton,
								OnMouseDown:         a.onAddSeedMouseDown,
								OnMouseMove:         a.onAddSeedMouseMove,
								ToolTipText:         "添加好友",
							},
						},
					},
					CustomWidget{
						AssignTo:            &a.convList,
						StretchFactor:       1000,
						PaintMode:           PaintBuffered,
						InvalidatesOnResize: true,
						Paint:               a.paintConvList,
						OnMouseDown:         a.onConvMouseDown,
						OnMouseMove:         a.onConvMouseMove,
						OnMouseUp:           a.onConvMouseUp,
					},
				},
			},
			// 3) White chat canvas + composer.
			Composite{
				AssignTo:      &a.chatPane,
				StretchFactor: 1000,
				Background:    SolidColorBrush{Color: colCanvas},
				Layout:        VBox{MarginsZero: true, SpacingZero: true},
				Children: []Widget{
					CustomWidget{
						AssignTo:            &a.chatView,
						StretchFactor:       1000,
						PaintMode:           PaintBuffered,
						InvalidatesOnResize: true,
						Paint:               a.paintChatView,
						OnMouseDown:         a.onChatMouseDown,
						OnMouseMove:         a.onChatMouseMove,
						OnMouseUp:           a.onChatMouseUp,
					},
					// Composer: a 1px bordered rounded field holding the native edit and
					// the painted action row. The outer composite supplies the border
					// colour (divider at rest, VS Code blue while the edit has focus).
					Composite{
						AssignTo:   &a.inputPane,
						MinSize:    Size{Height: composerHeight},
						MaxSize:    Size{Height: composerHeight},
						Background: SolidColorBrush{Color: colCanvas},
						Layout:     VBox{Margins: Margins{Left: 8, Top: 6, Right: 8, Bottom: 6}, Spacing: 0},
						Children: []Widget{
							Composite{
								AssignTo:      &a.composerOuter,
								StretchFactor: 1000,
								Background:    SolidColorBrush{Color: colDivider},
								Layout:        VBox{Margins: Margins{Left: 1, Top: 1, Right: 1, Bottom: 1}, Spacing: 0},
								Children: []Widget{
									Composite{
										AssignTo:      &a.composerCard,
										StretchFactor: 1000,
										Background:    SolidColorBrush{Color: colField},
										Layout:        VBox{Margins: Margins{Left: 16, Top: 8, Right: 16, Bottom: 4}, Spacing: 0},
										Children: []Widget{
											LineEdit{
												AssignTo:      &a.inputEdit,
												StretchFactor: 1,
												MinSize:       Size{Height: 26},
												MaxSize:       Size{Height: 26},
												OnKeyDown:     a.onInputKeyDown,
												OnTextChanged: a.onInputChanged,
											},
											CustomWidget{
												AssignTo:            &a.inputBar,
												StretchFactor:       1000,
												PaintMode:           PaintBuffered,
												InvalidatesOnResize: true,
												Paint:               a.paintInputBar,
												OnMouseDown:         a.onInputBarMouseDown,
												OnMouseMove:         a.onInputBarMouseMove,
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}).Create()
	if mwErr != nil {
		icon.Dispose()
		fonts.dispose()
		brushes.dispose()
		return nil, mwErr
	}
	_ = a.mw.SetIcon(a.icon)
	a.updateConvListTooltip()
	a.mw.Closing().Attach(a.onClosing)
	a.mw.Activating().Attach(func() {
		if !a.quitting.Load() {
			// Bringing the window forward (taskbar/tray/alt-tab) is the moment
			// the selected conversation becomes visible again: stop the
			// taskbar flash and mark only that conversation read.
			a.stopTaskbarFlash()
			a.markSelectedPeerRead()
			a.refreshData(false)
			a.invalidateAll()
		}
	})
	a.mw.Deactivating().Attach(func() {
		a.closeChatMenu()
		a.closeAvatarMenu()
		a.closeConvRowMenu()
		a.closeEmojiPicker()
	})
	a.convList.MouseWheel().Attach(a.onConvMouseWheel)
	a.chatView.MouseWheel().Attach(a.onChatMouseWheel)
	a.mw.KeyDown().Attach(func(key walk.Key) {
		if key == walk.KeyEscape {
			if a.emojiOpen {
				a.closeEmojiPicker()
				return
			}
			if a.avatarMenuOpen {
				a.closeAvatarMenu()
				return
			}
			if a.chatMenu != nil {
				a.closeChatMenu()
			}
			if a.convMenuOpen {
				a.closeConvRowMenu()
			}
		}
	})
	a.mw.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		a.closeAvatarMenu()
	})
	// The main loop's IsDialogMessage consumes Escape before a focused edit
	// receives WM_KEYDOWN, so register Escape as a walk shortcut (checked by
	// FormBase.handleKeyDown before IsDialogMessage). It closes the account
	// popover / recall menu first and otherwise clears an active search, as
	// before. Modal settings dialogs have their own Escape handling.
	escAction := walk.NewAction()
	_ = escAction.SetShortcut(walk.Shortcut{Key: walk.KeyEscape})
	escAction.Triggered().Attach(func() {
		if a.emojiOpen {
			a.closeEmojiPicker()
			return
		}
		if a.avatarMenuOpen {
			a.closeAvatarMenu()
			return
		}
		if a.chatMenu != nil {
			a.closeChatMenu()
			return
		}
		if a.convMenuOpen {
			a.closeConvRowMenu()
			return
		}
		if a.searchEdit != nil && win.GetFocus() == a.searchEdit.Handle() && a.searchEdit.Text() != "" {
			_ = a.searchEdit.SetText("")
			a.onSearchChanged()
		}
	})
	_ = a.mw.ShortcutActions().Add(escAction)

	// Native edits: strip the classic client edge and tint them to match the
	// painted surfaces they sit on (search field / composer card).
	a.searchEdit.SetFont(a.fonts.small)
	a.searchEdit.SetTextColor(colText)
	a.searchEdit.SetBackground(newBgBrush(colCanvas))
	_ = a.searchEdit.SetCueBanner("搜索好友或消息")
	flattenEdit(a.searchEdit.Handle())
	a.searchEdit.KeyDown().Attach(func(key walk.Key) {
		a.closeChatMenu()
		a.closeAvatarMenu()
		if key == walk.KeyEscape && a.searchEdit.Text() != "" {
			_ = a.searchEdit.SetText("")
			a.onSearchChanged()
		}
	})
	a.searchEdit.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		a.closeAvatarMenu()
	})
	a.inputEdit.SetFont(a.fonts.body)
	a.inputEdit.SetTextColor(colText)
	a.inputEdit.SetBackground(newBgBrush(colField))
	_ = a.inputEdit.SetCueBanner("选择好友后开始聊天")
	_ = a.inputEdit.SetReadOnly(true)
	flattenEdit(a.inputEdit.Handle())
	a.inputEdit.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		a.closeAvatarMenu()
	})

	// Round the windows that act as cards / fields; the region is refreshed on
	// every resize so corners stay crisp at any DPI.
	a.setRoundRegion(a.searchOuter, 9)
	a.setRoundRegion(a.searchInner, 8)
	a.setRoundRegion(a.composerOuter, 15)
	a.setRoundRegion(a.composerCard, 14)
	a.restyleWindow()
	a.setupComposerDrop()

	a.setupTray()
	if opts.StartHidden {
		// -autostart (the sign-in launch) begins in the notification area so no
		// main window flashes at login. If the tray icon could not be created,
		// show the window instead of stranding an invisible background process.
		if a.trayOK && a.notify != nil {
			slog.Info("autostart: started hidden in notification area")
		} else {
			slog.Warn("autostart hidden start unavailable without tray; showing main window")
			a.mw.Show()
		}
	}
	a.setupScreenshotHotkeys()
	a.refreshData(false)
	a.invalidateAll()
	// Avoid leaving keyboard focus in the search box on first show: the cue
	// banner is only visible while the edit is unfocused on some Windows builds.
	_ = a.mw.SetFocus()
	return a, nil
}

func (a *App) setupTray() {
	if os.Getenv("QINGCHAT_DISABLE_TRAY") == "1" {
		// Automation-only hook to exercise the "no tray icon" fallback: closing
		// the main window must then exit instead of hiding invisibly.
		slog.Warn("tray icon disabled by automation test hook")
		return
	}
	ni, err := walk.NewNotifyIcon(a.mw)
	if err != nil {
		slog.Error("tray icon unavailable; closing the window will exit instead", "err", err)
		return
	}
	shown := false
	defer func() {
		if !shown {
			_ = ni.Dispose()
		}
	}()
	if err := ni.SetIcon(a.icon); err != nil {
		slog.Warn("tray icon set failed", "err", err)
	}
	_ = ni.SetToolTip("XChat（右键可退出）")
	ni.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		if button == walk.LeftButton {
			a.showMainWindow()
		}
	})
	ni.MessageClicked().Attach(func() {
		// NIN_BALLOONUSERCLICK: WeChat opens the conversation that the message
		// notification is about instead of merely focusing the window.
		a.openNotificationTarget()
	})
	openAction := walk.NewAction()
	_ = openAction.SetText("打开 XChat")
	openAction.Triggered().Attach(a.showMainWindow)
	settingsAction := walk.NewAction()
	_ = settingsAction.SetText("设置…")
	settingsAction.Triggered().Attach(func() {
		a.showMainWindow()
		a.showSettingsDialog()
	})
	exitAction := walk.NewAction()
	_ = exitAction.SetText("退出")
	exitAction.Triggered().Attach(a.quit)
	_ = ni.ContextMenu().Actions().Add(openAction)
	_ = ni.ContextMenu().Actions().Add(settingsAction)
	_ = ni.ContextMenu().Actions().Add(exitAction)
	if err := ni.SetVisible(true); err != nil {
		slog.Error("tray icon could not be shown; closing the window will exit instead", "err", err)
		return
	}
	shown = true
	a.notify = ni
	a.trayOK = true
}

// Run shows the window, enters the walk message loop and cleans up on exit.
func (a *App) Run() error {
	go a.eventPump()
	go a.focusPump()
	a.scheduleIdleFocus()
	if a.svc.NeedsNicknameSetup() {
		// First run (or a previous "稍后再说"): show the nickname window once
		// the main loop is alive. If the app was launched with -autostart and
		// has no tray-visible onboarding yet, reveal the main window so the
		// user can actually see and complete the nickname prompt.
		time.AfterFunc(150*time.Millisecond, func() {
			if a.mw == nil {
				return
			}
			a.mw.Synchronize(func() {
				if a.quitting.Load() || a.onboardingOpen || a.activeDialog != nil || !a.svc.NeedsNicknameSetup() {
					return
				}
				if !a.mw.Visible() {
					a.showMainWindow()
				}
				a.showOnboardingDialog()
			})
		})
	}
	a.scheduleFeiqStartupNotice()
	a.scheduleFeiqStartupPrompt()
	a.mw.Run()
	a.shutdown()
	return nil
}

// RestartRequested reports whether a saved default-port change needs the
// process to relaunch after the message loop has fully shut down.
func (a *App) RestartRequested() bool {
	if a == nil {
		return false
	}
	return a.restartRequested.Load()
}

// stopQuitWatchdog disarms the forced-exit watchdog once orderly shutdown
// begins, so the bounded Service.Stop (5s) and post-save auto-restart can
// always finish.
func (a *App) stopQuitWatchdog() {
	if a.quitWatchdogStop != nil {
		a.quitWatchdogOnce.Do(func() { close(a.quitWatchdogStop) })
	}
}

func (a *App) shutdown() {
	a.stopQuitWatchdog()
	if a.shot != nil {
		a.shot.closeWindow()
	}
	a.unregisterScreenshotHotkeys()
	if a.shotThumbs != nil {
		a.shotThumbs.clear()
	}
	shotMainApp = nil
	a.trayBlinkActive.Store(false)
	a.stopOnce.Do(func() { close(a.stopPump) })
	<-a.pumpDone
	if a.focusDone != nil {
		<-a.focusDone
	}
	a.svc.Stop()
	if a.notify != nil {
		_ = a.notify.Dispose()
		a.notify = nil
	}
	if a.trayBadgeIcon != nil {
		a.trayBadgeIcon.Dispose()
		a.trayBadgeIcon = nil
	}
	if a.icon != nil {
		a.icon.Dispose()
		a.icon = nil
	}
	a.fonts.dispose()
	a.brushes.dispose()
}

func (a *App) onClosing(canceled *bool, reason walk.CloseReason) {
	// A full-screen overlay must never outlive/hide behind the main window.
	a.closeShotForMainClose()
	a.closeChatMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	if a.quitting.Load() {
		return
	}
	if a.mw != nil && a.mw.Visible() {
		if !a.trayOK || a.notify == nil {
			// Without a working tray icon, hiding would strand the process with
			// no visible way to restore or quit it. Let closing really exit.
			slog.Warn("closing window exits because tray icon is unavailable")
			a.quitting.Store(true)
			a.stopOnce.Do(func() { close(a.stopPump) })
			return
		}
		*canceled = true
		a.mw.Hide()
		a.stopTaskbarFlash()
		if !a.hiddenHintShown && a.notify != nil {
			a.hiddenHintShown = true
			// This is an informational hint, not a message notification, so a
			// click on it must only restore the window (not open an old chat).
			a.notificationPeer = ""
			_ = a.notify.ShowInfo("XChat 仍在运行", "已最小化到通知区域。若任务栏右下角没有 XChat 图标，请点 ^ 展开；右键图标 → 退出。")
		}
	}
}

func (a *App) quit() {
	if a.quitting.Load() {
		return
	}
	a.abortShotForQuit()
	a.quitting.Store(true)
	slog.Info("quit requested")
	a.stopOnce.Do(func() { close(a.stopPump) })
	if a.mw != nil {
		// Close asynchronously: quit may run inside the tray context-menu
		// WndProc (notifyIconWndProc -> TrackPopupMenuEx -> Triggered). A
		// synchronous SendMessage(WM_CLOSE) there re-enters and destroys the
		// main window from inside its own tray callback, which can abort the
		// teardown halfway (window/tray gone, message loop still running).
		// Posting WM_CLOSE lets the loop dispatch it at top level cleanly.
		if hwnd := a.mw.Handle(); hwnd != 0 && win.PostMessage(hwnd, win.WM_CLOSE, 0, 0) == 0 {
			_ = a.mw.Close()
		}
	}
	// Terminate the UI thread's message loop regardless of how many nested loops
	// exist (e.g. an open modal dialog): PostMessage(WM_CLOSE) clears the main
	// window, then repeated WM_QUIT wakes GetMessage so MainWindow.Run returns
	// and shutdown() runs.
	a.scheduleQuitNudges()
	// Absolute failsafe for the message loop itself: never leave a headless
	// zombie process behind if nested loops swallow the WM_QUIT nudges. Once
	// orderly shutdown() starts, the watchdog is disarmed so teardown and the
	// auto-restart after a port change are never cut off by a bare os.Exit.
	go func() {
		timer := time.NewTimer(4 * time.Second)
		defer timer.Stop()
		select {
		case <-a.quitWatchdogStop:
			return
		case <-timer.C:
			slog.Error("quit watchdog: message loop still alive 4s after quit, forcing exit")
			os.Exit(0)
		}
	}()
}

var procPostThreadMessageW = windows.NewLazySystemDLL("user32.dll").NewProc("PostThreadMessageW")

func postThreadMessage(threadID uint32, msg uint32, wParam, lParam uintptr) bool {
	if threadID == 0 {
		return false
	}
	r, _, _ := procPostThreadMessageW.Call(uintptr(threadID), uintptr(msg), wParam, lParam)
	return r != 0
}

// scheduleQuitNudges posts WM_QUIT to the main UI thread immediately and a few
// more times shortly after, so stacked modal loops (each GetMessage consuming
// one WM_QUIT) all unwind and the app returns from Run.
func (a *App) scheduleQuitNudges() {
	tid := a.uiThreadID
	if tid == 0 {
		return
	}
	postThreadMessage(tid, win.WM_QUIT, 0, 0)
	go func() {
		for _, d := range []time.Duration{120 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond} {
			time.Sleep(d)
			postThreadMessage(tid, win.WM_QUIT, 0, 0)
		}
	}()
}

// ShowFromTray is the thread-safe entry point used by the second-instance
// control channel to restore the main window from another process.
func (a *App) ShowFromTray() {
	if a == nil || a.mw == nil {
		return
	}
	a.mw.Synchronize(a.showMainWindow)
}

func (a *App) showMainWindow() {
	if a.mw == nil {
		return
	}
	// Restores a minimised window as well as a hidden-to-tray one; the old
	// Visible()-only check left minimised windows stuck in the taskbar.
	a.restoreMainWindow()
	if !a.quitting.Load() {
		a.markSelectedPeerRead()
		a.refreshData(false)
		a.invalidateAll()
	}
	if a.selectedPeer != "" && a.inputEdit != nil && a.railTab != "contacts" {
		a.inputEdit.SetFocus()
	} else {
		a.scheduleIdleFocus()
	}
}

// scheduleIdleFocus moves keyboard focus off the search box shortly after the
// window appears so that its cue banner (placeholder) is visible. It never
// steals focus if the user has already selected a conversation.
func (a *App) scheduleIdleFocus() {
	time.AfterFunc(250*time.Millisecond, func() {
		if a.mw == nil {
			return
		}
		a.mw.Synchronize(func() {
			if a.quitting.Load() || a.selectedPeer != "" || !a.mw.Visible() || a.activeDialog != nil || a.onboardingOpen {
				return
			}
			_ = a.mw.SetFocus()
		})
	})
}

func (a *App) eventPump() {
	defer close(a.pumpDone)
	ticker := time.NewTicker(800 * time.Millisecond)
	defer ticker.Stop()
	blink := time.NewTicker(trayBlinkInterval)
	defer blink.Stop()
	for {
		select {
		case <-a.stopPump:
			return
		case ev := <-a.svc.Events():
			if a.quitting.Load() {
				return
			}
			// Every event triggers a full Snapshot refresh and the UI ignores
			// the event payload, so collapse any queued backlog into one wake.
		drain:
			for {
				select {
				case <-a.svc.Events():
				default:
					break drain
				}
			}
			evCopy := ev
			a.mw.Synchronize(func() { a.onCoreEvent(evCopy) })
		case <-a.feiqEventChan():
			if a.quitting.Load() {
				return
			}
			a.drainFeiqEvents()
			a.mw.Synchronize(func() { a.onCoreEvent(core.Event{Type: "feiq"}) })
		case <-ticker.C:
			if a.transfersActive.Load() && !a.quitting.Load() {
				a.mw.Synchronize(func() { a.onCoreEvent(core.Event{Type: "tick"}) })
			}
		case <-blink.C:
			// WeChat-style tray blink: while unread messages exist, alternate
			// the notification-area icon between normal and red-dot variants.
			if a.quitting.Load() {
				return
			}
			if a.trayBlinkActive.Load() {
				a.mw.Synchronize(a.toggleTrayBlink)
			}
		}
	}
}

func (a *App) onCoreEvent(ev core.Event) {
	if a.quitting.Load() {
		return
	}
	a.refreshData(true)
	a.invalidateAll()
}

func (a *App) invalidateAll() {
	for _, w := range []*walk.CustomWidget{a.sidebar, a.convList, a.chatView, a.inputBar, a.addSeedBtn, a.headerTitle, a.searchIcon} {
		if w != nil {
			_ = w.Invalidate()
		}
	}
}

func fileStatusActive(status string) bool {
	switch status {
	case model.FilePreparing, model.FileWaiting, model.FileOffering, model.FileTransferring, model.FileVerifying,
		model.FileAccepted, model.FileReceiving, model.FileWaitingData, model.FilePendingAccept:
		return true
	}
	return false
}

// refreshData takes a fresh core snapshot and rebuilds derived UI state.
// It must only be called on the UI thread.
func (a *App) refreshData(notify bool) {
	snap := a.svc.Snapshot()
	a.applyFeiqSnapshot(&snap)
	a.self = snap.Self
	a.peers = snap.Peers
	a.peerByID = make(map[string]core.PeerView, len(snap.Peers))
	for _, p := range snap.Peers {
		a.peerByID[p.ID] = p
	}
	a.buildMessageIndex(snap.Messages)

	// The first snapshot is the history that already existed when the app
	// started; it must not trigger balloons for old unread messages.
	if !a.notifySeeded {
		for _, m := range snap.Messages {
			if m != nil && m.ID != "" {
				a.notifiedMsgs[m.ID] = struct{}{}
			}
		}
		a.notifySeeded = true
	}

	if a.selectedPeer != "" {
		if _, ok := a.peerByID[a.selectedPeer]; !ok {
			// The merged display identity can change when a second protocol
			// appears for the same IP (e.g. FeiQ-only -> XChat identity). Keep
			// the open conversation and its staged attachments on the new ID.
			if mapped, ok := a.aliasToDisplay[a.selectedPeer]; ok {
				if _, exists := a.peerByID[mapped]; exists {
					oldPeer := a.selectedPeer
					a.selectedPeer = mapped
					for i := range a.pendingAttach {
						if a.pendingAttach[i].peer == oldPeer {
							a.pendingAttach[i].peer = mapped
						}
					}
				}
			}
		}
		if _, ok := a.peerByID[a.selectedPeer]; !ok {
			a.closeEmojiPicker()
			a.selectedPeer = ""
			a.chatStick = true
			a.chatScrollTop = 0
			if a.inputEdit != nil {
				_ = a.inputEdit.SetText("")
				_ = a.inputEdit.SetReadOnly(true)
				_ = a.inputEdit.SetCueBanner("选择好友后开始聊天")
			}
		}
	}
	if a.contactSelected != "" {
		if _, ok := a.peerByID[a.contactSelected]; !ok {
			if mapped, ok := a.aliasToDisplay[a.contactSelected]; ok {
				if _, exists := a.peerByID[mapped]; exists {
					a.contactSelected = mapped
				}
			}
		}
		if _, ok := a.peerByID[a.contactSelected]; !ok {
			a.contactSelected = ""
			a.contactProfileActionHover = false
		}
	}
	a.syncChatSelection()
	a.prunePendingAttachments()
	a.syncComposerVisibility()
	if a.chatMenu != nil {
		m := a.msgByID[a.chatMenu.msgID]
		if a.selectedPeer == "" || m == nil || a.displayPeerID(m.PeerID) != a.selectedPeer {
			a.closeChatMenu()
		} else if _, key := a.chatMenuItems(a.chatMenu.msgID); key != a.chatMenu.key {
			a.closeChatMenu()
		}
	}
	a.rebuildFilteredList()

	// Mark the open conversation read only while its chat is actually on screen:
	// main window foreground and not minimised. A minimised window is still
	// "visible" to Win32, so Visible() alone used to swallow both the unread
	// badge and the tray notification for new messages. Hidden-to-tray and
	// background windows must keep messages unread and notify instead.
	if a.selectedPeer != "" && a.viewingPeer(a.selectedPeer) {
		for _, m := range a.messagesByPeer[a.selectedPeer] {
			if m.Direction == model.DirectionIn && !m.Read && !m.Recalled {
				a.markReadCompat(a.selectedPeer)
				break
			}
		}
	}

	totalUnread := 0
	for _, m := range snap.Messages {
		if m.Direction == model.DirectionIn && !m.Read && !m.Recalled {
			// Only count peers that are actually present in the contact list.
			// A stale old-identity row may be hidden/deduped at the same
			// endpoint; its orphaned messages must not keep a ghost unread
			// count in the title or tray tooltip.
			if _, ok := a.visiblePeerID(m.PeerID); ok {
				totalUnread++
			}
		}
	}
	title := "XChat"
	if totalUnread > 0 {
		title = fmt.Sprintf("XChat (%d)", totalUnread)
	}
	if a.mw != nil {
		_ = a.mw.SetTitle(title)
	}
	if a.notify != nil {
		_ = a.notify.SetToolTip(title + "（右键可退出）")
	}
	a.setTrayUnread(totalUnread > 0)

	if notify {
		a.maybeNotify(snap.Messages)
	}
}

func (a *App) maybeNotify(messages []*model.ChatMessage) {
	if a.mw == nil {
		return
	}
	latest := pickNotification(messages, a.notifiedMsgs,
		func(peerID string) bool {
			_, ok := a.visiblePeerID(peerID)
			return ok
		},
		a.viewingPeer)
	if latest == nil {
		return
	}
	title := a.peerName(latest.PeerID)
	body := displayWidthTruncate(messagePreview(latest), 80)
	// WeChat-PC-like quiet notification: never pop a Windows tray balloon /
	// toast for chat messages. Unread state is already visible through the
	// blinking tray red-dot badge and the title / tooltip unread count
	// (refreshData); here we only record diagnostics and flash the taskbar
	// button when the window is visible but not in the foreground.
	a.notificationPeer = ""
	a.lastNotifyTitle, a.lastNotifyBody = title, body
	a.startTaskbarFlash()
}

func (a *App) peerName(peerID string) string {
	if p, ok := a.peerByID[a.displayPeerID(peerID)]; ok && p.Name != "" {
		return p.Name
	}
	if p, ok := a.peerByID[peerID]; ok && p.Name != "" {
		return p.Name
	}
	if a.svc != nil {
		if p, ok := a.svc.Store().Contact(peerID); ok && p.Name != "" {
			return p.Name
		}
	}
	return "好友"
}

// buildMessageIndex groups snapshot messages by merged display peer (all
// protocols of one IP share one timeline, stably sorted by timestamp) and
// fills the message lookup map.
func (a *App) buildMessageIndex(messages []*model.ChatMessage) {
	a.messagesByPeer = make(map[string][]*model.ChatMessage)
	a.msgByID = make(map[string]*model.ChatMessage, len(messages))
	active := false
	for _, m := range messages {
		if m == nil {
			continue
		}
		displayID := a.displayPeerID(m.PeerID)
		a.messagesByPeer[displayID] = append(a.messagesByPeer[displayID], m)
		a.msgByID[m.ID] = m
		if m.Kind == model.KindFile && m.File != nil && fileStatusActive(m.File.Status) {
			active = true
		}
	}
	for _, list := range a.messagesByPeer {
		if len(list) > 1 {
			sort.SliceStable(list, func(i, j int) bool {
				return list[i].Timestamp < list[j].Timestamp
			})
		}
	}
	a.transfersActive.Store(active)
}

func (a *App) rebuildFilteredList() {
	a.closeConvRowMenu()
	q := strings.ToLower(strings.TrimSpace(a.searchQuery))
	if a.railTab == "contacts" {
		// Contact book: every friend, online first and then by name. Search
		// matches name / address / ID only here.
		peers := make([]core.PeerView, 0, len(a.peers))
		for _, p := range a.peers {
			if q != "" {
				hay := strings.ToLower(p.Name + " " + p.Addr + " " + p.ID)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			peers = append(peers, p)
		}
		sort.SliceStable(peers, func(i, j int) bool {
			if peers[i].Online != peers[j].Online {
				return peers[i].Online
			}
			return strings.ToLower(peers[i].Name) < strings.ToLower(peers[j].Name)
		})
		a.filtered = a.filtered[:0]
		a.filtered = append(a.filtered, peers...)
		return
	}

	type row struct {
		p      core.PeerView
		hasMsg bool
		lastTS int64
	}
	rows := make([]row, 0, len(a.peers))
	for _, p := range a.peers {
		msgs := a.messagesByPeer[p.ID]
		if len(msgs) == 0 {
			// 消息 is a conversation list: contacts without any chat history
			// belong in 通讯录 only. Sending/receiving the first message adds
			// them here automatically on the next refresh.
			continue
		}
		r := row{p: p, hasMsg: true, lastTS: msgs[len(msgs)-1].Timestamp}
		if q != "" {
			hay := strings.ToLower(p.Name + " " + p.Addr + " " + p.ID)
			matched := strings.Contains(hay, q)
			if !matched {
				// Also match against message previews, not just contact info.
				for _, m := range msgs {
					if strings.Contains(strings.ToLower(messagePreview(m)), q) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, r)
	}
	sortRows := func(i, j int) bool {
		x, y := rows[i], rows[j]
		if x.hasMsg != y.hasMsg {
			return x.hasMsg
		}
		if x.hasMsg && x.lastTS != y.lastTS {
			return x.lastTS > y.lastTS
		}
		if x.p.Online != y.p.Online {
			return x.p.Online
		}
		return strings.ToLower(x.p.Name) < strings.ToLower(y.p.Name)
	}
	// Simple insertion sort is enough for a LAN contact list and keeps the
	// comparator easy to read.
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && sortRows(j, j-1); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
	a.filtered = a.filtered[:0]
	for _, r := range rows {
		a.filtered = append(a.filtered, r.p)
	}
}

func (a *App) onSearchChanged() {
	if a.searchEdit == nil {
		return
	}
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	a.searchQuery = a.searchEdit.Text()
	a.convScroll = 0
	a.rebuildFilteredList()
	if a.convList != nil {
		_ = a.convList.Invalidate()
	}
}

func (a *App) onInputChanged() {
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	if a.inputBar != nil {
		_ = a.inputBar.Invalidate()
	}
}

func (a *App) onInputKeyDown(key walk.Key) {
	a.closeRecallMenu()
	a.closeAvatarMenu()
	a.closeConvRowMenu()
	if key == walk.KeyReturn {
		a.sendCurrentText()
	}
}

func (a *App) sendCurrentText() {
	if a.selectedPeer == "" || a.inputEdit == nil || a.railTab == "contacts" {
		return
	}
	text := a.inputEdit.Text()
	plain := strings.TrimSpace(text)
	attachments := a.pendingForSelected()
	if plain == "" && len(attachments) == 0 {
		return
	}
	peer := a.selectedPeer
	if plain != "" {
		if err := a.sendTextCompat(peer, text); err != nil {
			walk.MsgBox(a.mw, "发送失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return
		}
		_ = a.inputEdit.SetText("")
	}
	if len(attachments) > 0 {
		paths := make([]string, 0, len(attachments))
		shotPath := ""
		for _, p := range attachments {
			paths = append(paths, p.path)
			if p.isShot {
				shotPath = p.path
			}
		}
		if err := a.sendFilesCompat(peer, paths); err != nil {
			if shotPath != "" {
				a.recordShotResult("send-failed", shotPath, "send", err)
			}
			slog.Warn("composer SendFiles failed", "peer", peer, "files", len(paths), "err", err)
			a.refreshData(false)
			a.invalidateAll()
			walk.MsgBox(a.mw, "发送失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return
		}
		a.dropPendingAttachmentsFor(peer)
		if shotPath != "" {
			a.recordShotResult("sent", shotPath, "send", nil)
			slog.Info("screenshot sent", "peer", peer, "path", shotPath)
		}
		slog.Info("staged attachments sent", "peer", peer, "files", len(paths))
	}
	a.chatStick = true
	a.refreshData(false)
	a.invalidateAll()
	_ = a.inputEdit.SetFocus()
}

func (a *App) selectPeer(peerID string) {
	if peerID == "" {
		return
	}
	if a.selectedPeer != peerID {
		a.closeEmojiPicker()
		a.clearTextSelection()
		a.resetChatClickTracking()
		a.selectedPeer = peerID
		a.chatStick = true
		a.chatScrollTop = 0
		if a.inputEdit != nil {
			_ = a.inputEdit.SetText("")
			_ = a.inputEdit.SetReadOnly(false)
			_ = a.inputEdit.SetCueBanner("输入消息，按 Enter 发送")
			a.inputEdit.SetFocus()
		}
	}
	a.markReadCompat(peerID)
	a.refreshData(false)
	a.invalidateAll()
}

func (a *App) attachFiles() {
	if a.selectedPeer == "" || a.railTab == "contacts" {
		return
	}
	dlg := new(walk.FileDialog)
	dlg.Title = "选择要发送的文件（可多选）"
	dlg.Filter = "所有文件 (*.*)|*.*"
	accepted, err := dlg.ShowOpenMultiple(a.mw)
	if err != nil {
		walk.MsgBox(a.mw, "选择文件失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	if !accepted || len(dlg.FilePaths) == 0 {
		return
	}
	a.addPendingFiles(dlg.FilePaths)
}

func previewText(text string) string {
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.Join(strings.Fields(text), " ")
	return text
}

func formatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit && exp < 4; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTP"[exp])
}

func formatTimeOfDay(ms int64) string {
	return time.UnixMilli(ms).Format("15:04")
}

func formatChatTime(ms int64) string {
	t := time.UnixMilli(ms)
	now := time.Now()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location())
	diff := int(today.Sub(day).Hours() / 24)
	switch {
	case diff == 0:
		return t.Format("15:04")
	case diff == 1:
		return "昨天 " + t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("01-02 15:04")
	default:
		return t.Format("2006-01-02 15:04")
	}
}

func formatListTime(ms int64) string {
	t := time.UnixMilli(ms)
	now := time.Now()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location())
	diff := int(today.Sub(day).Hours() / 24)
	switch {
	case diff == 0:
		return t.Format("15:04")
	case diff == 1:
		return "昨天"
	case t.Year() == now.Year():
		return t.Format("01/02")
	default:
		return t.Format("2006/01/02")
	}
}

func messagePreview(m *model.ChatMessage) string {
	if m == nil {
		return ""
	}
	if m.Recalled {
		return "撤回了一条消息"
	}
	if m.Kind == model.KindFile && m.File != nil {
		return "文件 · " + m.File.Name
	}
	return previewText(m.Text)
}

// lastMessage returns the newest message for a peer, if any.
func (a *App) lastMessage(peerID string) *model.ChatMessage {
	msgs := a.messagesByPeer[peerID]
	if len(msgs) == 0 {
		return nil
	}
	return msgs[len(msgs)-1]
}

func (a *App) unreadCount(peerID string) int {
	n := 0
	for _, m := range a.messagesByPeer[peerID] {
		if m.Direction == model.DirectionIn && !m.Read && !m.Recalled {
			n++
		}
	}
	return n
}

// defaultDownloadDir is used by dialogs.
func (a *App) defaultDownloadDir() string {
	return filepath.Clean(a.self.DownloadDir)
}
