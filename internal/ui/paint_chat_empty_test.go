package ui

import "testing"

func TestChatEmptyLayoutDoesNotOverlap(t *testing.T) {
	for _, size := range [][2]int{{360, 400}, {420, 531}, {600, 700}, {300, 260}} {
		w, h := size[0], size[1]
		avatar, title, hint := chatEmptyLayout(w, h)
		if avatar.Width != 52 || avatar.Height != 52 {
			t.Fatalf("%dx%d: avatar size = %dx%d, want 52x52", w, h, avatar.Width, avatar.Height)
		}
		if avatar.Y < chatHeaderH+16 {
			t.Fatalf("%dx%d: avatar top %d intrudes into the header", w, h, avatar.Y)
		}
		if title.Y < avatar.Y+avatar.Height+8 {
			t.Fatalf("%dx%d: title %+v overlaps avatar %+v (want >= 8px gap)", w, h, title, avatar)
		}
		if hint.Y < title.Y+title.Height {
			t.Fatalf("%dx%d: hint %+v overlaps title %+v", w, h, hint, title)
		}
		if title.X < avatar.X && title.Width != w {
			t.Fatalf("%dx%d: title must span the full width for centering: %+v", w, h, title)
		}
	}

	// The block is vertically centred below the header on a normal viewport.
	avatar, title, hint := chatEmptyLayout(420, 531)
	blockTop, blockBottom := avatar.Y, hint.Y+hint.Height
	wantCenter := chatHeaderH + (531-chatHeaderH)/2
	gotCenter := (blockTop + blockBottom) / 2
	if diff := gotCenter - wantCenter; diff < -1 || diff > 1 {
		t.Fatalf("empty conversation block center = %d, want %d (±1)", gotCenter, wantCenter)
	}
	if title.Y <= avatar.Y {
		t.Fatalf("title must be below avatar: title=%+v avatar=%+v", title, avatar)
	}
}
