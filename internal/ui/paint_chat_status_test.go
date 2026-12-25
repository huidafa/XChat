package ui

import (
	"testing"

	"github.com/lxn/walk"
)

func TestOutgoingStatusRectExpandsForShortBubble(t *testing.T) {
	// A one-character outgoing bubble (46px minimum) is narrower than the
	// offline status "对方离线，上线后送达"; the status rect must widen to the
	// left while keeping its right edge aligned with the bubble.
	bubble := walk.Rectangle{X: 460, Y: 20, Width: 46, Height: 38}
	r := outgoingStatusRect(bubble, 120, 600)
	if r.X+r.Width != bubble.X+bubble.Width {
		t.Fatalf("status right edge = %d, want bubble right %d (rect %+v)", r.X+r.Width, bubble.X+bubble.Width, r)
	}
	if r.Width < 124 {
		t.Fatalf("status rect width = %d, want >= statusWidth+4 (124)", r.Width)
	}
	if r.Y != bubble.Y+bubble.Height+3 || r.Height != 15 {
		t.Fatalf("status rect Y/height = %d/%d, want %d/15", r.Y, r.Height, bubble.Y+bubble.Height+3)
	}
	// A wide bubble keeps the status right-aligned; the invisible floor width
	// extends to the left only.
	wide := walk.Rectangle{X: 320, Y: 10, Width: 186, Height: 38}
	r = outgoingStatusRect(wide, 80, 600)
	if r != (walk.Rectangle{X: 306, Y: 51, Width: 200, Height: 15}) {
		t.Fatalf("wide bubble status rect = %+v", r)
	}
	// Clamp to the message column even if the status is huge.
	r = outgoingStatusRect(bubble, 1000, 600)
	if r.X < chatSidePad+chatAvatarSz+chatGap {
		t.Fatalf("status rect X = %d, want >= left column boundary", r.X)
	}
	if r.X+r.Width != bubble.X+bubble.Width {
		t.Fatalf("clamped status right edge = %d, want %d", r.X+r.Width, bubble.X+bubble.Width)
	}
}
