package ui

import (
	"strings"
	"testing"

	"qingchat/internal/feiq"
)

func TestShouldPromptFeiqStartup(t *testing.T) {
	if (&App{}).shouldPromptFeiqStartup() {
		t.Fatal("nil adapter must not prompt")
	}
	// Default disabled + never muted -> prompt.
	stub := &stubFeiqCompat{status: feiq.Status{Enabled: false, Port: 1425}}
	if !(&App{feiq: stub}).shouldPromptFeiqStartup() {
		t.Fatal("disabled, unmuted adapter should prompt")
	}
	// Already enabled -> never prompt.
	stub = &stubFeiqCompat{status: feiq.Status{Enabled: true, Running: true, Port: 1425}}
	if (&App{feiq: stub}).shouldPromptFeiqStartup() {
		t.Fatal("enabled adapter must not prompt")
	}
	// Enabled but failed to bind still counts as enabled -> startup notice, not prompt.
	stub = &stubFeiqCompat{status: feiq.Status{Enabled: true, LastError: "端口被占用"}}
	if (&App{feiq: stub}).shouldPromptFeiqStartup() {
		t.Fatal("enabled-but-failed adapter must not show enable prompt")
	}
	// User chose 不再提示 -> suppressed even while disabled.
	stub = &stubFeiqCompat{promptMuted: true, status: feiq.Status{Enabled: false}}
	if (&App{feiq: stub}).shouldPromptFeiqStartup() {
		t.Fatal("muted adapter must not prompt")
	}
}

func TestFeiqPromptFooterGeometry(t *testing.T) {
	cancel, mute, confirm := feiqPromptFooterButtons()
	if !(cancel.X < mute.X && mute.X+mute.Width < confirm.X) {
		t.Fatalf("button order/overlap wrong: cancel=%+v mute=%+v confirm=%+v", cancel, mute, confirm)
	}
	if confirm.X+confirm.Width != feiqPromptClientW-confirmPad {
		t.Fatalf("confirm right edge = %d, want %d", confirm.X+confirm.Width, feiqPromptClientW-confirmPad)
	}
	if cancel.Y != confirm.Y || mute.Y != confirm.Y || cancel.Height != 34 {
		t.Fatalf("button row misaligned: cancel=%+v mute=%+v confirm=%+v", cancel, mute, confirm)
	}
	if mute.X-(cancel.X+cancel.Width) != 10 || confirm.X-(mute.X+mute.Width) != 10 {
		t.Fatalf("button gaps wrong: cancel=%+v mute=%+v confirm=%+v", cancel, mute, confirm)
	}
}

func TestFeiqPromptTextsAndAutomationOptIn(t *testing.T) {
	if !strings.Contains(feiqPromptHeading, "飞秋兼容") {
		t.Fatalf("heading = %q", feiqPromptHeading)
	}
	for _, want := range []string{"确定", "不再提示", "飞秋兼容"} {
		if !strings.Contains(feiqPromptDetail, want) {
			t.Errorf("detail misses %q: %q", want, feiqPromptDetail)
		}
	}
	t.Setenv("QINGCHAT_UI_SCRIPT", "")
	t.Setenv("QINGCHAT_UI_SCRIPT_FILE", "")
	t.Setenv("QINGCHAT_SNAPSHOT", "")
	t.Setenv(testFeiqPromptEnv, "")
	if feiqPromptAutomationSkip() {
		t.Fatal("non-automation launch must not skip prompt")
	}
	t.Setenv("QINGCHAT_UI_SCRIPT_FILE", "script.txt")
	if !feiqPromptAutomationSkip() {
		t.Fatal("automation without opt-in must skip prompt")
	}
	t.Setenv(testFeiqPromptEnv, "1")
	if feiqPromptAutomationSkip() {
		t.Fatal("automation with opt-in must not skip prompt")
	}
}
