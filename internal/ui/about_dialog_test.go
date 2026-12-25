package ui

import (
	"strings"
	"testing"

	"github.com/lxn/walk"
)

func TestAboutDialogGeometry(t *testing.T) {
	client := walk.Rectangle{X: 0, Y: 0, Width: aboutClientW, Height: aboutClientH}
	versionCard := aboutVersionCardRect()
	pathsCard := aboutPathsCardRect()
	copyBtn, closeBtn := aboutFooterButtons()

	for name, r := range map[string]walk.Rectangle{
		"version card": versionCard,
		"paths card":   pathsCard,
		"copy button":  copyBtn,
		"close button": closeBtn,
	} {
		if r.Width <= 0 || r.Height <= 0 {
			t.Fatalf("%s has empty bounds: %+v", name, r)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.Width > client.Width || r.Y+r.Height > client.Height {
			t.Fatalf("%s %+v lies outside About client %+v", name, r, client)
		}
	}
	if versionCard.Y+versionCard.Height >= pathsCard.Y {
		t.Fatalf("version card %+v overlaps paths card %+v", versionCard, pathsCard)
	}
	if pathsCard.Y+pathsCard.Height >= copyBtn.Y {
		t.Fatalf("paths card %+v overlaps footer buttons at y=%d", pathsCard, copyBtn.Y)
	}
	if copyBtn.X+copyBtn.Width >= closeBtn.X {
		t.Fatalf("copy button %+v overlaps close button %+v", copyBtn, closeBtn)
	}
	// Both footer buttons share the baseline and stay inside the padded area.
	if copyBtn.Y != closeBtn.Y || copyBtn.X < aboutPad || closeBtn.X+closeBtn.Width > aboutClientW-aboutPad {
		t.Fatalf("footer buttons are misaligned: copy=%+v close=%+v", copyBtn, closeBtn)
	}
}

func TestAboutFormatting(t *testing.T) {
	if got := formatAboutBuildTime("2026-12-22T11:30:45+08:00"); got != "2026-12-22 11:30" {
		t.Fatalf("formatAboutBuildTime(RFC3339) = %q", got)
	}
	if got := formatAboutBuildTime(""); !strings.Contains(got, "开发构建") {
		t.Fatalf("formatAboutBuildTime(empty) = %q, want a dev-build label", got)
	}
	if got := formatAboutBuildTime("custom"); got != "custom" {
		t.Fatalf("formatAboutBuildTime(fallback) = %q", got)
	}
	rt := formatAboutRuntime()
	if !strings.Contains(rt, "Windows") || !strings.Contains(rt, "Go ") || !strings.Contains(rt, "amd64") {
		t.Fatalf("formatAboutRuntime() = %q, want Windows / arch / Go version", rt)
	}

	info := aboutInfo{
		Version:   "1.2.3",
		BuildTime: "2026-12-22 11:30",
		Runtime:   "Windows · amd64 · Go 1.27.4",
		DataDir:   `C:\Users\me\AppData\Roaming\XChat`,
		ExePath:   `D:\Apps\XChat\XChat.exe`,
	}
	text := info.clipboardText()
	for _, want := range []string{"XChat 1.2.3", "构建时间：2026-12-22 11:30", "运行环境：Windows · amd64 · Go 1.27.4", info.DataDir, info.ExePath} {
		if !strings.Contains(text, want) {
			t.Errorf("clipboard text missing %q:\n%s", want, text)
		}
	}
}

func TestAboutDefaultDataDirDisplay(t *testing.T) {
	t.Setenv("APPDATA", `C:\Users\demo\AppData\Roaming`)
	if got := aboutDataDirDisplay(`C:\Users\demo\AppData\Roaming\XChat`); got != `%APPDATA%\XChat` {
		t.Fatalf("default data dir display = %q, want %%APPDATA%%\\XChat", got)
	}
	if got := aboutDataDirDisplay(`D:\portable\XChatData`); got != `D:\portable\XChatData` {
		t.Fatalf("custom data dir display = %q, want the full path", got)
	}
	if got := aboutDataDirDisplay(""); got != "" {
		t.Fatalf("empty data dir display = %q", got)
	}
}

func TestSettingsUtilityRowsFitRail(t *testing.T) {
	const h = settingsClientH
	navBottom := 92 + len(settingsNavItems)*48
	about := settingsAboutRect(h)
	noteY := h - 44
	if about.Y < navBottom {
		t.Fatalf("about row y=%d overlaps preference nav items ending at %d", about.Y, navBottom)
	}
	if about.Y+about.Height > noteY {
		t.Fatalf("about row %+v overlaps the bottom note at y=%d", about, noteY)
	}
	if about.X < 0 || about.X+about.Width > settingsNavW {
		t.Fatalf("about row %+v overflows the navigation rail", about)
	}
}

func TestGeneralNavUsesSlidersNotPowerIcon(t *testing.T) {
	// The General rail item must not reuse the power glyph: next to 通用 a power
	// symbol reads like shutdown/exit, while the old rail exit button is gone.
	found := false
	for _, item := range settingsNavItems {
		if item.id != "nav-general" {
			continue
		}
		found = true
		if item.icon != glyphGeneral {
			t.Fatalf("nav-general icon = %q, want sliders glyph %q", item.icon, glyphGeneral)
		}
		if item.icon == glyphPower {
			t.Fatalf("nav-general must not use the power glyph %q", glyphPower)
		}
	}
	if !found {
		t.Fatal("nav-general item not found")
	}
	if glyphGeneral == glyphPower || glyphGeneral == "" {
		t.Fatalf("invalid general icon %q", glyphGeneral)
	}
}
