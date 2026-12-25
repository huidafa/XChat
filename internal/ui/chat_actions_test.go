package ui

import (
	"testing"

	"qingchat/internal/model"
)

func TestChatMenuItemsOffersCopyForTextMessages(t *testing.T) {
	in := &model.ChatMessage{ID: "m-in", PeerID: "p", Direction: model.DirectionIn, Kind: model.KindText, Text: "收到的文字"}
	out := &model.ChatMessage{ID: "m-out", PeerID: "p", Direction: model.DirectionOut, Kind: model.KindText, Text: "发出的文字"}
	feiq := &model.ChatMessage{ID: "feiqm-1", PeerID: "feiq:10.0.0.2", Direction: model.DirectionIn, Kind: model.KindText, Text: "飞秋文字"}
	file := &model.ChatMessage{ID: "m-file", PeerID: "p", Kind: model.KindFile, File: &model.FileInfo{Name: "a.txt"}}
	recalled := &model.ChatMessage{ID: "m-recalled", PeerID: "p", Kind: model.KindText, Text: "已撤回", Recalled: true}
	a := &App{msgByID: map[string]*model.ChatMessage{
		in.ID: in, out.ID: out, feiq.ID: feiq, file.ID: file, recalled.ID: recalled,
	}}

	for _, id := range []string{in.ID, out.ID, feiq.ID} {
		items, key := a.chatMenuItems(id)
		if len(items) == 0 || items[0].id != "copy" {
			t.Fatalf("chatMenuItems(%q) = %+v (key %q), want 复制 first", id, items, key)
		}
	}
	for _, id := range []string{file.ID, recalled.ID, "missing"} {
		if items, _ := a.chatMenuItems(id); len(items) != 0 {
			t.Fatalf("chatMenuItems(%q) = %+v, want no actions", id, items)
		}
	}
}

func TestFileMessagePathByDirection(t *testing.T) {
	out := &model.ChatMessage{Direction: model.DirectionOut, File: &model.FileInfo{SourcePath: `C:\src\a.txt`, SavedPath: `C:\saved\a.txt`}}
	if got := fileMessagePath(out); got != `C:\src\a.txt` {
		t.Fatalf("outgoing path = %q", got)
	}
	in := &model.ChatMessage{Direction: model.DirectionIn, File: &model.FileInfo{SourcePath: `C:\src\b.txt`, SavedPath: `C:\saved\b.txt`}}
	if got := fileMessagePath(in); got != `C:\saved\b.txt` {
		t.Fatalf("incoming path = %q", got)
	}
	if got := fileMessagePath(&model.ChatMessage{}); got != "" {
		t.Fatalf("no file path = %q, want empty", got)
	}
}

func TestFileDoneSplitsOpenFileAndOpenLocation(t *testing.T) {
	a := &App{}
	for _, dir := range []string{model.DirectionIn, model.DirectionOut} {
		m := &model.ChatMessage{
			ID: "f1", PeerID: "p", Direction: dir, Kind: model.KindFile,
			File: &model.FileInfo{Name: "report.pdf", Status: model.FileDone, SavedPath: `C:\dl\report.pdf`, SourcePath: `C:\src\report.pdf`},
		}
		st := a.fileStatus(m)
		if !st.Clickable || st.Action != "open_file" {
			t.Fatalf("%s done status = %+v, want clickable open_file on the card", dir, st)
		}
		if st.LinkText != "点击打开文件位置" || st.LinkAction != "open_location" {
			t.Fatalf("%s done link = %q/%q, want 点击打开文件位置/open_location", dir, st.LinkText, st.LinkAction)
		}
		if st.Text != "已发送" && st.Text != "已接收" {
			t.Fatalf("%s done prefix = %q", dir, st.Text)
		}
	}
	// Pending cards still accept on the whole card and carry no folder link.
	pending := &model.ChatMessage{ID: "f2", PeerID: "p", Direction: model.DirectionIn, Kind: model.KindFile, File: &model.FileInfo{Status: model.FilePendingAccept}}
	if st := a.fileStatus(pending); st.Action != "accept" || st.LinkText != "" {
		t.Fatalf("pending status = %+v, want accept with no link", st)
	}
}
