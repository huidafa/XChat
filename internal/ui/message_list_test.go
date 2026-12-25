package ui

import (
	"testing"

	"qingchat/internal/core"
	"qingchat/internal/model"
)

func TestMessageListOnlyContainsConversationsWithHistory(t *testing.T) {
	peers := []core.PeerView{
		{ID: "has-history", Name: "阿岚", Online: false},
		{ID: "no-history", Name: "小北", Online: true},
	}
	msgs := map[string][]*model.ChatMessage{
		"has-history": {
			{ID: "m1", PeerID: "has-history", Direction: model.DirectionIn, Kind: model.KindText, Text: "你好，周末见", Timestamp: 1000},
		},
		"no-history": {},
	}
	a := &App{
		railTab:        "messages",
		peers:          peers,
		messagesByPeer: msgs,
	}

	// 消息列表只显示真正有聊天记录的会话，即使另一个联系人正在在线。
	a.rebuildFilteredList()
	if len(a.filtered) != 1 || a.filtered[0].ID != "has-history" {
		t.Fatalf("messages list = %+v, want only has-history conversation", a.filtered)
	}

	// 通讯录仍然显示全部联系人，并按在线优先排序。
	a.railTab = "contacts"
	a.rebuildFilteredList()
	if len(a.filtered) != 2 || a.filtered[0].ID != "no-history" || a.filtered[1].ID != "has-history" {
		t.Fatalf("contacts list = %+v, want both contacts online-first", a.filtered)
	}

	// 消息搜索不能把没有聊天记录的联系人（即使按昵称匹配）带回来。
	a.railTab = "messages"
	a.searchQuery = "小北"
	a.rebuildFilteredList()
	if len(a.filtered) != 0 {
		t.Fatalf("searching a chatless contact in 消息 returned rows: %+v", a.filtered)
	}
	// 匹配昵称或消息预览的有记录会话仍能搜到。
	for _, q := range []string{"阿岚", "周末"} {
		a.searchQuery = q
		a.rebuildFilteredList()
		if len(a.filtered) != 1 || a.filtered[0].ID != "has-history" {
			t.Fatalf("search %q in 消息 = %+v, want has-history", q, a.filtered)
		}
	}

	// 没有任何聊天记录时消息列表为空（由视图绘制“还没有聊天记录”空态）。
	a.searchQuery = ""
	a.messagesByPeer = map[string][]*model.ChatMessage{"no-history": {}}
	a.rebuildFilteredList()
	if len(a.filtered) != 0 {
		t.Fatalf("messages list should be empty without any history, got %+v", a.filtered)
	}
}
