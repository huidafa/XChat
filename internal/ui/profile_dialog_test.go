package ui

import "testing"

func TestProfileDialogGeometry(t *testing.T) {
	card := profileCardRect()
	field, edit := profileNameFieldRect()
	if card.Width <= 0 || card.Height <= 0 {
		t.Fatalf("invalid profile card: %+v", card)
	}
	if field.X < card.X || field.Y < card.Y || field.X+field.Width > card.X+card.Width || field.Y+field.Height > card.Y+card.Height {
		t.Fatalf("name field %+v lies outside profile card %+v", field, card)
	}
	if edit.X < field.X || edit.Y < field.Y || edit.X+edit.Width > field.X+field.Width || edit.Y+edit.Height > field.Y+field.Height {
		t.Fatalf("native edit %+v lies outside field plate %+v", edit, field)
	}
	if edit.Height < 22 {
		t.Fatalf("native edit is too short for IME text: %+v", edit)
	}
}

func TestSettingsHomeAndProfileDialogAreSeparated(t *testing.T) {
	// Settings owns five app/data sections (appearance moved to the main
	// window sidebar toggle): 重置 is its own section for 恢复出厂设置 rather
	// than sharing 聊天记录 with 清空聊天记录. Profile editing lives in
	// its own dialog so "个人资料" never opens Settings. 关于 XChat is a
	// utility action pinned below the sections, not a preference section.
	if len(settingsNavItems) != 5 {
		t.Fatalf("settings nav has %d items, want 5: %+v", len(settingsNavItems), settingsNavItems)
	}
	sawReset := false
	for _, item := range settingsNavItems {
		if item.id == "nav-profile" || item.label == "个人资料" {
			t.Fatalf("profile must not be a settings section: %+v", item)
		}
		if item.id == "nav-about" || item.label == "关于 XChat" {
			t.Fatalf("about must be a utility action, not a settings section: %+v", item)
		}
		if item.id == "nav-appearance" || item.label == "外观" {
			t.Fatalf("appearance must not be a settings section anymore: %+v", item)
		}
		if item.id == "nav-reset" && item.label == "重置" {
			sawReset = true
		}
	}
	if !sawReset {
		t.Fatalf("settings nav is missing the 重置 section: %+v", settingsNavItems)
	}
	for _, want := range []string{secGeneral, secFiles, secNetwork, secHistory, secReset} {
		if got := normalizeSettingsSection(want); got != want {
			t.Errorf("normalizeSettingsSection(%q) = %q, want %q", want, got, want)
		}
	}
	for _, raw := range []string{"", "appearance", "profile", "about", "unknown"} {
		if got := normalizeSettingsSection(raw); got != secGeneral {
			t.Errorf("normalizeSettingsSection(%q) = %q, want default %q", raw, got, secGeneral)
		}
	}
}
