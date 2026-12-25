package ui

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSettingsFilesCardGeometry(t *testing.T) {
	card := settingsFilesCardRect()
	field, edit, browse, openDir := settingsDirRects()
	clear := settingsFilesClearRect()

	if card.Width <= 0 || card.Height <= 0 {
		t.Fatalf("invalid files card: %+v", card)
	}
	if card.Y+card.Height >= settingsFooterY {
		t.Fatalf("files card %+v collides with footer rule at %d", card, settingsFooterY)
	}
	checkInside := func(name string, x, y, w, h int) {
		t.Helper()
		if w <= 0 || h <= 0 || x < card.X || y < card.Y || x+w > card.X+card.Width || y+h > card.Y+card.Height {
			t.Fatalf("%s (%d,%d,%d,%d) lies outside files card %+v", name, x, y, w, h, card)
		}
	}
	checkInside("save field", field.X, field.Y, field.Width, field.Height)
	checkInside("save edit", edit.X, edit.Y, edit.Width, edit.Height)
	checkInside("browse", browse.X, browse.Y, browse.Width, browse.Height)
	checkInside("open directory", openDir.X, openDir.Y, openDir.Width, openDir.Height)
	checkInside("clear", clear.X, clear.Y, clear.Width, clear.Height)
	if edit.X < field.X || edit.Y < field.Y || edit.X+edit.Width > field.X+field.Width || edit.Y+edit.Height > field.Y+field.Height {
		t.Fatalf("native edit %+v lies outside field plate %+v", edit, field)
	}
	if field.X+field.Width >= browse.X || browse.X+browse.Width >= openDir.X || openDir.X+openDir.Width > card.X+card.Width-22+1 {
		t.Fatalf("save-location row is misaligned: field=%+v browse=%+v openDir=%+v card=%+v", field, browse, openDir, card)
	}
	if browse.Y != field.Y || browse.Height != field.Height || openDir.Y != field.Y || openDir.Height != field.Height {
		t.Fatalf("save-location buttons should match field height: field=%+v browse=%+v openDir=%+v", field, browse, openDir)
	}
	if clear.Y <= field.Y+field.Height {
		t.Fatalf("clear button %+v overlaps save-location row %+v", clear, field)
	}
	if clear.X+clear.Width > card.X+card.Width-22+1 {
		t.Fatalf("clear button overflows card right padding: clear=%+v card=%+v", clear, card)
	}
	if clear.Y+clear.Height > card.Y+card.Height-10 {
		t.Fatalf("clear button bottom margin too small: clear=%+v card=%+v", clear, card)
	}
}

func TestClearReceivedFilesConfirmCopy(t *testing.T) {
	spec := clearReceivedFilesSpec(12, 5*1024*1024)
	if spec.WindowTitle != "清空接收文件 - XChat" || spec.Heading != "清空接收文件目录？" {
		t.Fatalf("unexpected clear-files titles: %+v", spec)
	}
	if !strings.Contains(spec.Message, "12 个文件") || !strings.Contains(spec.Message, "5.0 MB") {
		t.Fatalf("clear-files message should state count and size: %q", spec.Message)
	}
	for _, want := range []string{"聊天记录", "保留", "无法再打开"} {
		if !strings.Contains(spec.Detail, want) {
			t.Errorf("clear-files detail missing %q: %q", want, spec.Detail)
		}
	}
	if !strings.Contains(spec.Warning, "无法恢复") || spec.ConfirmLabel != "清空文件" {
		t.Fatalf("clear-files warning/label = %q / %q", spec.Warning, spec.ConfirmLabel)
	}
	if n := utf8.RuneCountInString(spec.Message); n > 40 {
		t.Fatalf("clear-files Message too long for one line (%d runes): %q", n, spec.Message)
	}
	if n := utf8.RuneCountInString(spec.Detail); n > 32 {
		t.Fatalf("clear-files Detail too long for one line (%d runes): %q", n, spec.Detail)
	}
}
