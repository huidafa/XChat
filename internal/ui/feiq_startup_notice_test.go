package ui

import (
	"strings"
	"testing"

	"qingchat/internal/feiq"
)

func TestFeiqStartupBroken(t *testing.T) {
	cases := []struct {
		name string
		st   feiq.Status
		want bool
	}{
		{"disabled", feiq.Status{Enabled: false, Port: 1425}, false},
		{"running", feiq.Status{Enabled: true, Running: true, Port: 1425}, false},
		{"enabled but stopped", feiq.Status{Enabled: true, Running: false, Port: 1425}, false},
		{"failed bind", feiq.Status{Enabled: true, Port: 1425, LastError: "UDP 端口 1425 无法绑定，可能本机飞秋正在运行；请先完全退出飞秋程序（包括托盘图标）后再试。"}, true},
	}
	for _, tc := range cases {
		if got := feiqStartupBroken(tc.st); got != tc.want {
			t.Errorf("%s: feiqStartupBroken = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFeiqStartupNoticeText(t *testing.T) {
	reason := "UDP 端口 1425 无法绑定，可能本机飞秋正在运行；请先完全退出飞秋程序（包括托盘图标）后再试。"
	title, body := feiqStartupNoticeText(feiq.Status{Enabled: true, Port: 1425, LastError: reason})
	if title != "飞秋兼容未能启动" {
		t.Fatalf("title = %q", title)
	}
	for _, want := range []string{"1425", "飞秋客户端", "托盘", "自动重试", "无需重启", "相同的端口"} {
		if !strings.Contains(body, want) {
			t.Errorf("notice body misses %q: %q", want, body)
		}
	}
	for _, bad := range []string{"更换端口", "换一个端口"} {
		if strings.Contains(body, bad) {
			t.Errorf("notice body must not suggest changing port: %q", body)
		}
	}
	if !strings.Contains(body, reason) {
		t.Errorf("notice body should include the engine reason: %q", body)
	}
	// A missing reason still produces a readable port message.
	_, fallback := feiqStartupNoticeText(feiq.Status{Enabled: true, Port: 2425})
	if !strings.Contains(fallback, "2425") {
		t.Fatalf("fallback notice body = %q", fallback)
	}
}

func TestUIAutomationScriptedDetection(t *testing.T) {
	t.Setenv("QINGCHAT_UI_SCRIPT", "")
	t.Setenv("QINGCHAT_UI_SCRIPT_FILE", "")
	t.Setenv("QINGCHAT_SNAPSHOT", "")
	if uiAutomationScripted() {
		t.Fatal("no automation env should report false")
	}
	t.Setenv("QINGCHAT_UI_SCRIPT_FILE", "script.txt")
	if !uiAutomationScripted() {
		t.Fatal("QINGCHAT_UI_SCRIPT_FILE should report true")
	}
	t.Setenv("QINGCHAT_UI_SCRIPT_FILE", "")
	t.Setenv("QINGCHAT_SNAPSHOT", "shot.png")
	if !uiAutomationScripted() {
		t.Fatal("QINGCHAT_SNAPSHOT should report true")
	}
}

func TestFeiqStartupNoticePartsAndDialogGeometry(t *testing.T) {
	st := feiq.Status{Enabled: true, Port: 1425, LastError: "UDP 端口 1425 无法绑定，可能本机飞秋正在运行；请先完全退出飞秋程序（包括托盘图标）后再试。"}
	title, reason, hint := feiqStartupNoticeParts(st)
	if title != feiqNoticeHeading {
		t.Fatalf("notice title = %q, want %q", title, feiqNoticeHeading)
	}
	if reason != st.LastError {
		t.Fatalf("notice reason = %q, want %q", reason, st.LastError)
	}
	for _, want := range []string{"1425", "飞秋客户端", "托盘", "自动重试", "无需重启", "相同的端口"} {
		if !strings.Contains(hint, want) {
			t.Errorf("notice hint misses %q: %q", want, hint)
		}
	}
	for _, bad := range []string{"更换端口", "换一个端口"} {
		if strings.Contains(hint, bad) {
			t.Errorf("notice hint must not suggest changing port: %q", hint)
		}
	}
	ok := feiqNoticeFooterButtons()
	if ok.X+ok.Width != feiqNoticeClientW-confirmPad {
		t.Fatalf("notice OK button right edge = %d, want %d", ok.X+ok.Width, feiqNoticeClientW-confirmPad)
	}
	if ok.Y != feiqNoticeClientH-50 || ok.Height != 34 || ok.Width <= 0 {
		t.Fatalf("notice OK button bounds = %+v", ok)
	}
	if ok.Y <= feiqNoticeClientH-66 {
		t.Fatalf("notice OK button %+v overlaps footer divider at y=%d", ok, feiqNoticeClientH-66)
	}
}
