package ui

import (
	"testing"

	"qingchat/internal/model"
)

func TestTrayBadgeImage(t *testing.T) {
	img, err := makeTrayBadgeImage()
	if err != nil {
		t.Fatalf("makeTrayBadgeImage: %v", err)
	}
	if b := img.Bounds(); b.Dx() != trayIconSize || b.Dy() != trayIconSize {
		t.Fatalf("badge bounds = %v, want %d×%d", b, trayIconSize, trayIconSize)
	}
	// The dot itself must be unmistakably red, not the blue brand mark.
	r, g, bl, a := img.At(int(trayBadgeCenterX), int(trayBadgeCenterY)).RGBA()
	if a>>8 != 0xFF {
		t.Fatalf("badge centre alpha = %d, want opaque", a>>8)
	}
	if !(r>>8 > 200 && g>>8 < 120 && bl>>8 < 120) {
		t.Fatalf("badge centre = rgba(%d,%d,%d,%d), want red dot", r>>8, g>>8, bl>>8, a>>8)
	}
	// The white ring at the top of the dot keeps it legible on a dark taskbar.
	r, g, bl, a = img.At(int(trayBadgeCenterX), 0).RGBA()
	if !(r>>8 > 200 && g>>8 > 200 && bl>>8 > 200 && a>>8 > 200) {
		t.Fatalf("badge ring = rgba(%d,%d,%d,%d), want white", r>>8, g>>8, bl>>8, a>>8)
	}
	// The underlying app mark must remain present outside the badge.
	_, _, _, a = img.At(8, 54).RGBA()
	if a>>8 == 0 {
		t.Fatalf("badge image lost the base app mark at bottom-left")
	}
}

func TestPickNotificationUsesMessageIDsNotPeerClock(t *testing.T) {
	msg := func(id, peer, dir string, ts int64, read, recalled bool) *model.ChatMessage {
		return &model.ChatMessage{ID: id, PeerID: peer, Direction: dir, Timestamp: ts, Read: read, Recalled: recalled}
	}
	messages := []*model.ChatMessage{
		msg("m1", "A", model.DirectionIn, 100, false, false),
		msg("m2", "B", model.DirectionIn, 200, false, false),
		msg("m3-read", "C", model.DirectionIn, 300, true, false),
		msg("m4-out", "A", model.DirectionOut, 400, false, false),
		msg("m5-recalled", "A", model.DirectionIn, 500, false, true),
		msg("m6-unknown", "Z", model.DirectionIn, 600, false, false),
		msg("m7-viewed", "D", model.DirectionIn, 700, false, false),
		// A peer whose clock is far in the future must not make the same
		// message notify on every subsequent refresh.
		msg("m8-future", "A", model.DirectionIn, 9_999_999_999_999, false, false),
		msg("m9-older", "B", model.DirectionIn, 150, false, false),
	}
	known := func(peer string) bool { return peer == "A" || peer == "B" || peer == "C" || peer == "D" }
	seen := map[string]struct{}{}
	got := pickNotification(messages, seen, known, func(peer string) bool { return peer == "D" })
	if got == nil || got.ID != "m8-future" {
		t.Fatalf("first pick = %+v, want newest unread, non-viewed m8-future", got)
	}
	// All incoming messages, including read/viewed/unknown, are consumed.
	for _, id := range []string{"m1", "m2", "m3-read", "m6-unknown", "m7-viewed", "m8-future", "m9-older"} {
		if _, ok := seen[id]; !ok {
			t.Errorf("message %s not marked handled", id)
		}
	}
	if _, ok := seen["m4-out"]; ok {
		t.Errorf("outgoing message should not enter notification bookkeeping")
	}
	if again := pickNotification(messages, seen, known, func(string) bool { return false }); again != nil {
		t.Fatalf("second pick = %+v, want nil (must not repeat for a future peer clock)", again)
	}

	// While A is actively being viewed, its unread message is consumed
	// silently and the newest notification-worthy message is chosen.
	seen2 := map[string]struct{}{}
	got = pickNotification(messages, seen2, known, func(peer string) bool { return peer == "A" || peer == "D" })
	if got == nil || got.ID != "m2" {
		t.Fatalf("viewed-A pick = %+v, want m2 (newest non-viewed B message)", got)
	}
}
