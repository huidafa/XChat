package ui

import (
	"strings"
	"testing"

	"qingchat/internal/core"
)

func TestContactProfileLayoutFitsAndDoesNotOverlap(t *testing.T) {
	for _, size := range [][2]int{{532, 531}, {692, 653}, {532, 420}, {420, 400}} {
		w, h := size[0], size[1]
		r := contactProfileLayout(w, h)
		if r.avatar.Width != 80 || r.avatar.Height != 80 {
			t.Fatalf("%dx%d: avatar size = %dx%d, want 80x80", w, h, r.avatar.Width, r.avatar.Height)
		}
		if r.avatar.X < 0 || r.avatar.X+r.avatar.Width > w {
			t.Fatalf("%dx%d: avatar %+v lies outside the pane", w, h, r.avatar)
		}
		if r.name.Y < r.avatar.Y+r.avatar.Height+10 {
			t.Fatalf("%dx%d: name %+v overlaps avatar %+v", w, h, r.name, r.avatar)
		}
		if r.status.Y < r.name.Y+r.name.Height {
			t.Fatalf("%dx%d: status %+v overlaps name %+v", w, h, r.status, r.name)
		}
		if r.card.Y < r.status.Y+r.status.Height+16 {
			t.Fatalf("%dx%d: card %+v crowds status %+v", w, h, r.card, r.status)
		}
		if r.card.X < 0 || r.card.X+r.card.Width > w {
			t.Fatalf("%dx%d: card %+v lies outside the pane", w, h, r.card)
		}
		for i, row := range r.rows {
			if row.X < r.card.X || row.X+row.Width > r.card.X+r.card.Width {
				t.Fatalf("%dx%d: row %d %+v lies outside card %+v", w, h, i, row, r.card)
			}
			if i > 0 && row.Y != r.rows[i-1].Y+r.rows[i-1].Height {
				t.Fatalf("%dx%d: row %d does not stack directly under row %d", w, h, i, i-1)
			}
		}
		if r.action.Y < r.card.Y+r.card.Height+16 {
			t.Fatalf("%dx%d: action %+v overlaps card %+v", w, h, r.action, r.card)
		}
		if r.action.Y+r.action.Height > h {
			t.Fatalf("%dx%d: action %+v is cut off at the bottom", w, h, r.action)
		}
		if r.action.X < 0 || r.action.X+r.action.Width > w {
			t.Fatalf("%dx%d: action %+v lies outside the pane", w, h, r.action)
		}
	}
}

func TestComposerShouldHide(t *testing.T) {
	cases := []struct {
		railTab, selected string
		want              bool
	}{
		{"messages", "", true},
		{"messages", "peer-a", false},
		{"contacts", "peer-a", true},
		{"contacts", "", true},
	}
	for _, tc := range cases {
		if got := composerShouldHide(tc.railTab, tc.selected); got != tc.want {
			t.Errorf("composerShouldHide(%q, %q) = %v, want %v", tc.railTab, tc.selected, got, tc.want)
		}
	}
}

func TestPaneLogoRectCentresOnFullPane(t *testing.T) {
	for _, size := range [][2]int{{516, 449}, {640, 549}, {400, 360}} {
		w, h := size[0], size[1]
		r := paneLogoRect(w, h)
		if r.Width != 104 || r.Height != 104 {
			t.Fatalf("%dx%d: logo size = %dx%d, want 104x104", w, h, r.Width, r.Height)
		}
		if cx := r.X + r.Width/2; cx != w/2 {
			t.Fatalf("%dx%d: logo centre x = %d, want %d", w, h, cx, w/2)
		}
		if cy := r.Y + r.Height/2; cy != (h+composerHeight)/2 {
			t.Fatalf("%dx%d: logo centre y = %d, want %d (full pane)", w, h, cy, (h+composerHeight)/2)
		}
		if r.Y < 0 || r.Y+r.Height > h {
			t.Fatalf("%dx%d: logo %+v exceeds the chat canvas", w, h, r)
		}
	}
}

func TestShortNodeID(t *testing.T) {
	if got := shortNodeID(""); got != "未知" {
		t.Fatalf("shortNodeID(\"\") = %q, want 未知", got)
	}
	if got := shortNodeID("peer-yu"); got != "peer-yu" {
		t.Fatalf("shortNodeID(short) = %q, want unchanged", got)
	}
	full := strings.Repeat("ab", 32) // 64 hex chars
	got := shortNodeID(full)
	if !strings.Contains(got, "…") || len(got) > 24 {
		t.Fatalf("shortNodeID(full) = %q, want abbreviated", got)
	}
	if !strings.HasPrefix(got, full[:12]) || !strings.HasSuffix(got, full[len(full)-8:]) {
		t.Fatalf("shortNodeID(full) = %q, want prefix/suffix preserved", got)
	}
}

func TestContactLastSeenText(t *testing.T) {
	if got := contactLastSeenText(core.PeerView{Online: true}); got != "当前在线" {
		t.Fatalf("online = %q, want 当前在线", got)
	}
	if got := contactLastSeenText(core.PeerView{Online: false, LastSeen: 0}); got != "未知" {
		t.Fatalf("no timestamp = %q, want 未知", got)
	}
	if got := contactLastSeenText(core.PeerView{Online: false, LastSeen: 1_700_000_000_000}); got == "" || got == "未知" {
		t.Fatalf("offline with timestamp = %q, want formatted time", got)
	}
}

func TestSelectContactDoesNotDisturbConversation(t *testing.T) {
	a := &App{
		railTab:      "contacts",
		selectedPeer: "peer-a",
		peerByID: map[string]core.PeerView{
			"peer-a": {ID: "peer-a", Name: "A"},
			"peer-b": {ID: "peer-b", Name: "B"},
		},
	}
	a.selectContact("peer-b")
	if a.contactSelected != "peer-b" {
		t.Fatalf("contactSelected = %q, want peer-b", a.contactSelected)
	}
	if a.selectedPeer != "peer-a" {
		t.Fatalf("selectContact moved the conversation selection to %q", a.selectedPeer)
	}
	if a.viewingPeer("peer-a") {
		t.Fatal("viewingPeer must be false while the contact book is open")
	}
	if a.markSelectedPeerRead() {
		t.Fatal("markSelectedPeerRead must not mark chats read in the contact book")
	}
}

func TestOpenChatFromContactUnknownPeerIsNoop(t *testing.T) {
	a := &App{railTab: "contacts", contactSelected: "ghost", peerByID: map[string]core.PeerView{}}
	a.openChatFromContact("ghost")
	if a.railTab != "contacts" || a.selectedPeer != "" {
		t.Fatalf("unknown peer changed state: railTab=%q selected=%q", a.railTab, a.selectedPeer)
	}
}
