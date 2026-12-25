package ui

import (
	"unicode"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// XChat's colour system is a pair of VS Code-inspired editor themes:
//
//	Dark+  — editor #1E1E1E, sidebar #252526, activity rail #181818,
//	         neutral greys and the familiar VS Code blue (#007ACC).
//	Light+ — editor #FFFFFF, sidebar #F3F3F3, light rail #F8F8F8,
//	         grey borders and the same blue accent.
//
// Every painted pixel and native control colour reads these tokens, so a
// theme switch is a single palette swap plus invalidation (see applyPalette).
// All coordinates in custom painting are logical 96-DPI units.

type themeColors struct {
	title, text, textSub, textMute, textFaint walk.Color

	canvas, pane, field, fieldHi, hover, selBg, selLine, divider, hairline walk.Color

	accent, accentHover, accentPressed, accentText, accentSoft, accentSofter, accentLine, accentWave walk.Color
	textSel                                                                                          walk.Color

	online, offline, danger, warning walk.Color

	rail, railHover, railActive, railText, railIcon walk.Color

	bubbleIn, bubbleOut, cardBorder, cardBorderOut, fileTile, trackIn, trackOut, thumb walk.Color

	avatarBg, avatarInk, avatarDarkBg, avatarDarkInk walk.Color

	toggleOff, sendDisabled, knob walk.Color
}

func rgb(hex uint32) walk.Color {
	return walk.RGB(uint8(hex>>16), uint8(hex>>8), uint8(hex))
}

var darkPlus = themeColors{
	title: rgb(0xF3F3F3), text: rgb(0xCCCCCC), textSub: rgb(0xA6A6A6), textMute: rgb(0x8A8A8A), textFaint: rgb(0x6E6E6E),

	canvas: rgb(0x1E1E1E), pane: rgb(0x252526), field: rgb(0x252526), fieldHi: rgb(0x303134), hover: rgb(0x2A2D2E),
	selBg: rgb(0x04395E), selLine: rgb(0x007ACC), divider: rgb(0x3C3C3C), hairline: rgb(0x2B2B2B),

	accent: rgb(0x007ACC), accentHover: rgb(0x1C97EA), accentPressed: rgb(0x0068A8), accentText: rgb(0x3794FF),
	accentSoft: rgb(0x153D57), accentSofter: rgb(0x1A2E3D), accentLine: rgb(0x1E5B7E), accentWave: rgb(0x3FA9E3),
	textSel: rgb(0x2D6091),

	online: rgb(0x89D185), offline: rgb(0x707070), danger: rgb(0xF14C4C), warning: rgb(0xCCA700),

	rail: rgb(0x181818), railHover: rgb(0x2A2D2E), railActive: rgb(0x2F2F33), railText: rgb(0xFFFFFF), railIcon: rgb(0x8A8A8A),

	bubbleIn: rgb(0x2A2D2E), bubbleOut: rgb(0x0E3B5C), cardBorder: rgb(0x3C3C3C), cardBorderOut: rgb(0x1D5A7D),
	fileTile: rgb(0x2D2D30), trackIn: rgb(0x444444), trackOut: rgb(0x1D5A7D), thumb: rgb(0x4F4F4F),

	avatarBg: rgb(0x363B41), avatarInk: rgb(0xE6EAEF), avatarDarkBg: rgb(0x2D2D30), avatarDarkInk: rgb(0xD4D4D4),

	toggleOff: rgb(0x3C3C3C), sendDisabled: rgb(0x2D2D30), knob: rgb(0xFFFFFF),
}

var lightPlus = themeColors{
	title: rgb(0x1F1F1F), text: rgb(0x333333), textSub: rgb(0x616161), textMute: rgb(0x717171), textFaint: rgb(0x9A9A9A),

	canvas: rgb(0xFFFFFF), pane: rgb(0xF3F3F3), field: rgb(0xFFFFFF), fieldHi: rgb(0xEEEEEE), hover: rgb(0xE8E8E8),
	selBg: rgb(0xD8EAFA), selLine: rgb(0x007ACC), divider: rgb(0xCECECE), hairline: rgb(0xE5E5E5),

	accent: rgb(0x007ACC), accentHover: rgb(0x006BB3), accentPressed: rgb(0x005A9C), accentText: rgb(0x0066B8),
	accentSoft: rgb(0xDCEEFB), accentSofter: rgb(0xF1F8FD), accentLine: rgb(0xA9D2EE), accentWave: rgb(0x64ACE1),
	textSel: rgb(0x9BCBFF),

	online: rgb(0x388A34), offline: rgb(0x9C9C9C), danger: rgb(0xC72E0F), warning: rgb(0xBF8803),

	rail: rgb(0xF8F8F8), railHover: rgb(0xE8E8E8), railActive: rgb(0xE3EEF8), railText: rgb(0x1F1F1F), railIcon: rgb(0x6F6F6F),

	bubbleIn: rgb(0xF3F3F3), bubbleOut: rgb(0xD9EBFA), cardBorder: rgb(0xCECECE), cardBorderOut: rgb(0xA9D2EE),
	fileTile: rgb(0xF3F3F3), trackIn: rgb(0xE5E5E5), trackOut: rgb(0xB6D8EF), thumb: rgb(0xC4C4C4),

	avatarBg: rgb(0xE7EBF0), avatarInk: rgb(0x3E4A57), avatarDarkBg: rgb(0xDFE5EC), avatarDarkInk: rgb(0x42505F),

	toggleOff: rgb(0xCECECE), sendDisabled: rgb(0xE5E5E5), knob: rgb(0xFFFFFF),
}

// Live tokens read by every painter. applyPalette keeps them in sync with the
// active theme; they are only mutated on the UI thread.
var (
	colTitle         walk.Color
	colText          walk.Color
	colTextSub       walk.Color
	colTextMute      walk.Color
	colTextFaint     walk.Color
	colCanvas        walk.Color
	colPane          walk.Color
	colField         walk.Color
	colFieldHi       walk.Color
	colHover         walk.Color
	colSelBg         walk.Color
	colSelLine       walk.Color
	colDivider       walk.Color
	colHairline      walk.Color
	colAccent        walk.Color
	colAccentHover   walk.Color
	colAccentPressed walk.Color
	colAccentText    walk.Color
	colAccentSoft    walk.Color
	colAccentSofter  walk.Color
	colAccentLine    walk.Color
	colAccentWave    walk.Color
	colTextSel       walk.Color
	colOnline        walk.Color
	colOffline       walk.Color
	colDanger        walk.Color
	colWarning       walk.Color
	colRail          walk.Color
	colRailHover     walk.Color
	colRailActive    walk.Color
	colRailText      walk.Color
	colRailIcon      walk.Color
	colBubbleIn      walk.Color
	colBubbleOut     walk.Color
	colCardBorder    walk.Color
	colCardBorderOut walk.Color
	colFileTile      walk.Color
	colTrackIn       walk.Color
	colTrackOut      walk.Color
	colThumb         walk.Color
	colAvatarBg      walk.Color
	colAvatarInk     walk.Color
	colAvatarDarkBg  walk.Color
	colAvatarDarkInk walk.Color
	colToggleOff     walk.Color
	colSendDisabled  walk.Color
	colKnob          walk.Color

	activeThemeName = model.ThemeDark
)

func init() {
	applyPalette(model.ThemeDark)
}

// applyPalette makes name ("dark" or "light", normalized) the active palette.
// It only updates the colour tokens; window invalidation / native control
// colours are handled by App.applyTheme.
func applyPalette(name string) {
	name = model.NormalizeTheme(name)
	t := darkPlus
	if name == model.ThemeLight {
		t = lightPlus
	}
	activeThemeName = name

	colTitle, colText, colTextSub, colTextMute, colTextFaint = t.title, t.text, t.textSub, t.textMute, t.textFaint
	colCanvas, colPane, colField, colFieldHi = t.canvas, t.pane, t.field, t.fieldHi
	colHover, colSelBg, colSelLine, colDivider, colHairline = t.hover, t.selBg, t.selLine, t.divider, t.hairline
	colAccent, colAccentHover, colAccentPressed, colAccentText = t.accent, t.accentHover, t.accentPressed, t.accentText
	colAccentSoft, colAccentSofter, colAccentLine, colAccentWave = t.accentSoft, t.accentSofter, t.accentLine, t.accentWave
	colTextSel = t.textSel
	colOnline, colOffline, colDanger, colWarning = t.online, t.offline, t.danger, t.warning
	colRail, colRailHover, colRailActive, colRailText, colRailIcon = t.rail, t.railHover, t.railActive, t.railText, t.railIcon
	colBubbleIn, colBubbleOut, colCardBorder, colCardBorderOut = t.bubbleIn, t.bubbleOut, t.cardBorder, t.cardBorderOut
	colFileTile, colTrackIn, colTrackOut, colThumb = t.fileTile, t.trackIn, t.trackOut, t.thumb
	colAvatarBg, colAvatarInk, colAvatarDarkBg, colAvatarDarkInk = t.avatarBg, t.avatarInk, t.avatarDarkBg, t.avatarDarkInk
	colToggleOff, colSendDisabled, colKnob = t.toggleOff, t.sendDisabled, t.knob
}

// Core layout geometry (logical 96-DPI pixels).
const (
	railWidth = 62
	convWidth = 300
)

// uiFonts is the complete type scale. Text uses Microsoft YaHei UI, icons use
// the single Segoe MDL2 Assets family, and the wordmark uses Segoe UI Bold.
type uiFonts struct {
	body        *walk.Font // 10pt chat text, list names
	bodyBold    *walk.Font // 10pt
	small       *walk.Font // 9pt secondary text
	smallBold   *walk.Font // 9pt button labels
	tiny        *walk.Font // 8pt captions, timestamps
	tinyBold    *walk.Font // 8pt badges
	title       *walk.Font // 14pt bold pane title
	heading     *walk.Font // 13pt bold chat header
	section     *walk.Font // 10pt bold dialog section
	dialogTitle *walk.Font // 17pt bold dialog title
	display     *walk.Font // 21pt hero headline
	wordmark    *walk.Font // 26pt bold "XChat" brand wordmark

	iconTiny *walk.Font // 8pt
	iconSm   *walk.Font // 9pt
	icon     *walk.Font // 11pt
	iconMd   *walk.Font // 12pt
	iconLg   *walk.Font // 14pt
	railIcon *walk.Font // 16pt left navigation rail glyphs
	iconXl   *walk.Font // 18pt
	iconHero *walk.Font // 24pt

	avatarSm *walk.Font // 9pt bold
	avatarMd *walk.Font // 11pt bold
	avatarLg *walk.Font // 14pt bold

	// Segoe UI Emoji carries the emoji glyphs Microsoft YaHei UI lacks.
	// Both are best-effort: nil falls back to the body font.
	emoji   *walk.Font // 10pt chat bubble emoji
	emojiLg *walk.Font // 14pt emoji picker cells
}

func newFonts() (*uiFonts, error) {
	f := &uiFonts{}
	type spec struct {
		dst    **walk.Font
		family string
		size   int
		style  walk.FontStyle
	}
	text := []spec{
		{&f.body, "Microsoft YaHei UI", 10, 0},
		{&f.bodyBold, "Microsoft YaHei UI", 10, walk.FontBold},
		{&f.small, "Microsoft YaHei UI", 9, 0},
		{&f.smallBold, "Microsoft YaHei UI", 9, walk.FontBold},
		{&f.tiny, "Microsoft YaHei UI", 8, 0},
		{&f.tinyBold, "Microsoft YaHei UI", 8, walk.FontBold},
		{&f.title, "Microsoft YaHei UI", 14, walk.FontBold},
		{&f.heading, "Microsoft YaHei UI", 13, walk.FontBold},
		{&f.section, "Microsoft YaHei UI", 10, walk.FontBold},
		{&f.dialogTitle, "Microsoft YaHei UI", 17, walk.FontBold},
		{&f.display, "Microsoft YaHei UI", 21, 0},
		{&f.wordmark, "Segoe UI", 26, walk.FontBold},
		{&f.avatarSm, "Microsoft YaHei UI", 9, walk.FontBold},
		{&f.avatarMd, "Microsoft YaHei UI", 11, walk.FontBold},
		{&f.avatarLg, "Microsoft YaHei UI", 14, walk.FontBold},
	}
	for _, s := range text {
		font, err := walk.NewFont(s.family, s.size, s.style)
		if err != nil {
			f.dispose()
			return nil, err
		}
		*s.dst = font
	}
	icons := []spec{
		{&f.iconTiny, "Segoe MDL2 Assets", 8, 0},
		{&f.iconSm, "Segoe MDL2 Assets", 9, 0},
		{&f.icon, "Segoe MDL2 Assets", 11, 0},
		{&f.iconMd, "Segoe MDL2 Assets", 12, 0},
		{&f.iconLg, "Segoe MDL2 Assets", 14, 0},
		{&f.railIcon, "Segoe MDL2 Assets", 16, 0},
		{&f.iconXl, "Segoe MDL2 Assets", 18, 0},
		{&f.iconHero, "Segoe MDL2 Assets", 24, 0},
	}
	for _, s := range icons {
		font, err := walk.NewFont(s.family, s.size, s.style)
		if err != nil {
			f.dispose()
			return nil, err
		}
		*s.dst = font
	}
	// Emoji fonts are optional: older Windows builds without Segoe UI Emoji keep
	// working with the body font as a fallback.
	if font, err := walk.NewFont("Segoe UI Emoji", 10, 0); err == nil {
		f.emoji = font
	}
	if font, err := walk.NewFont("Segoe UI Emoji", 16, 0); err == nil {
		f.emojiLg = font
	}
	return f, nil
}

func (f *uiFonts) dispose() {
	if f == nil {
		return
	}
	for _, font := range []*walk.Font{
		f.body, f.bodyBold, f.small, f.smallBold, f.tiny, f.tinyBold,
		f.title, f.heading, f.section, f.dialogTitle, f.display, f.wordmark,
		f.iconTiny, f.iconSm, f.icon, f.iconMd, f.iconLg, f.railIcon, f.iconXl, f.iconHero,
		f.avatarSm, f.avatarMd, f.avatarLg,
		f.emoji, f.emojiLg,
	} {
		if font != nil {
			font.Dispose()
		}
	}
}

// uiBrushes is a tiny colour-keyed cache so paint code can speak in design
// tokens (colAccent, colField, …) instead of juggling brush fields. It is only
// touched on the UI thread and disposed together with the window.
type uiBrushes struct {
	cache map[walk.Color]*walk.SolidColorBrush
}

func newBrushes() (*uiBrushes, error) {
	return &uiBrushes{cache: make(map[walk.Color]*walk.SolidColorBrush)}, nil
}

func (b *uiBrushes) get(c walk.Color) *walk.SolidColorBrush {
	if b == nil {
		return nil
	}
	if br, ok := b.cache[c]; ok {
		return br
	}
	br, err := walk.NewSolidColorBrush(c)
	if err != nil {
		return nil
	}
	b.cache[c] = br
	return br
}

func (b *uiBrushes) dispose() {
	if b == nil {
		return
	}
	for _, br := range b.cache {
		if br != nil {
			br.Dispose()
		}
	}
	b.cache = map[walk.Color]*walk.SolidColorBrush{}
}

func avatarInitial(name string) string {
	for _, r := range name {
		if unicode.IsSpace(r) {
			continue
		}
		return string(unicode.ToUpper(r))
	}
	return "?"
}

func displayWidthTruncate(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
