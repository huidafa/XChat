package ui

import (
	"testing"

	"qingchat/internal/model"
)

func TestRecalledMessagePreviewAndUnread(t *testing.T) {
	recalledIn := &model.ChatMessage{
		ID: "old", PeerID: "p", Direction: model.DirectionIn, Kind: model.KindText,
		Text: "不应再显示的内容", Recalled: true, Read: false,
	}
	if got := messagePreview(recalledIn); got != "撤回了一条消息" {
		t.Fatalf("recalled preview = %q, want 撤回了一条消息", got)
	}
	normalIn := &model.ChatMessage{
		ID: "new", PeerID: "p", Direction: model.DirectionIn, Kind: model.KindText, Text: "正常新消息",
	}
	recalledFile := &model.ChatMessage{
		ID: "f", PeerID: "p", Direction: model.DirectionOut, Kind: model.KindFile, Recalled: true,
	}
	a := &App{messagesByPeer: map[string][]*model.ChatMessage{
		"p": {recalledIn, normalIn, recalledFile},
	}}
	if got := a.unreadCount("p"); got != 1 {
		t.Fatalf("unreadCount with recalled tombstone = %d, want 1", got)
	}
	if got := messagePreview(&model.ChatMessage{Kind: model.KindFile, File: &model.FileInfo{Name: "报告.pdf"}}); got != "文件 · 报告.pdf" {
		t.Fatalf("normal file preview = %q", got)
	}
}
