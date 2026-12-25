package ui

import (
	"strings"
	"testing"

	"github.com/lxn/walk"
)

func TestConfirmDialogGeometry(t *testing.T) {
	client := walk.Rectangle{X: 0, Y: 0, Width: confirmClientW, Height: confirmClientH}
	cancel, confirm := confirmFooterButtons()
	for name, r := range map[string]walk.Rectangle{"cancel": cancel, "confirm": confirm} {
		if r.Width <= 0 || r.Height <= 0 {
			t.Fatalf("%s button has empty bounds: %+v", name, r)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.Width > client.Width || r.Y+r.Height > client.Height {
			t.Fatalf("%s button %+v lies outside confirm client %+v", name, r, client)
		}
	}
	if cancel.X+cancel.Width >= confirm.X {
		t.Fatalf("cancel %+v overlaps confirm %+v", cancel, confirm)
	}
	if confirm.X+confirm.Width > confirmClientW-confirmPad+2 {
		t.Fatalf("confirm button overflows right padding: %+v", confirm)
	}
	if cancel.Y != confirm.Y {
		t.Fatalf("footer buttons are misaligned: cancel=%+v confirm=%+v", cancel, confirm)
	}
	if confirm.Y <= confirmClientH-66 {
		t.Fatalf("buttons overlap footer rule at y=%d", confirmClientH-66)
	}
}

func TestDeleteConfirmationCopy(t *testing.T) {
	chat := conversationDeleteSpec("张三", 12)
	if chat.WindowTitle != "删除聊天记录 - XChat" || chat.Heading != "删除聊天记录" {
		t.Fatalf("unexpected chat confirm titles: %+v", chat)
	}
	if !strings.Contains(chat.Message, "张三") || !strings.Contains(chat.Message, "全部聊天记录") {
		t.Fatalf("chat confirm message missing peer/history: %q", chat.Message)
	}
	if !strings.Contains(chat.Detail, "12") || !strings.Contains(chat.Detail, "好友会保留") {
		t.Fatalf("chat confirm detail = %q", chat.Detail)
	}
	if !strings.Contains(chat.Warning, "无法恢复") || chat.ConfirmLabel != "删除聊天记录" {
		t.Fatalf("chat confirm warning/label = %q / %q", chat.Warning, chat.ConfirmLabel)
	}

	offline := offlineContactDeleteSpec("李四", 3)
	if offline.WindowTitle != "删除好友 - XChat" || offline.Heading != "删除好友" {
		t.Fatalf("unexpected offline-contact titles: %+v", offline)
	}
	if !strings.Contains(offline.Message, "李四") || !strings.Contains(offline.Message, "离线好友") {
		t.Fatalf("contact confirm message = %q", offline.Message)
	}
	for _, want := range []string{"3 条", "聊天记录", "一并删除", "下次上线", "自动重新出现"} {
		if !strings.Contains(offline.Detail, want) {
			t.Errorf("contact confirm detail missing %q: %q", want, offline.Detail)
		}
	}
	if !strings.Contains(offline.Warning, "无法恢复") || offline.ConfirmLabel != "删除好友" {
		t.Fatalf("contact confirm warning/label = %q / %q", offline.Warning, offline.ConfirmLabel)
	}

	none := offlineContactDeleteSpec("王五", 0)
	if !strings.Contains(none.Detail, "如果当前还有聊天记录，也会一并删除") {
		t.Fatalf("no-history contact detail = %q, want explicit chat-record warning", none.Detail)
	}
	if strings.Contains(none.Detail, "0 条") {
		t.Fatalf("zero-history detail should not say 0 条: %q", none.Detail)
	}
}

func TestConfirmButtonKindsAreDangerAndCancel(t *testing.T) {
	cancel, confirm := confirmFooterButtons()
	if cancel.Width >= confirm.Width {
		t.Fatalf("danger label button should be wider: cancel=%+v confirm=%+v", cancel, confirm)
	}
}
