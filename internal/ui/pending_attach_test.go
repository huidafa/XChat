package ui

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestPendingPreviewLayoutHasTopRightRemoveTargets(t *testing.T) {
	a := &App{
		selectedPeer: "peer",
		pendingAttach: []pendingAttachment{
			{peer: "peer", path: `C:\tmp\first.txt`},
			{peer: "peer", path: `C:\tmp\second.txt`},
		},
	}
	items, _, overflow := a.pendingPreviewLayout(400)
	if len(items) != 2 || overflow != 0 {
		t.Fatalf("layout = items:%d overflow:%d, want 2/0", len(items), overflow)
	}
	for i, it := range items {
		if it.card.Y != pendingTopY || it.card.Height != pendingChipH {
			t.Fatalf("item %d card = %+v", i, it.card)
		}
		if it.card.Width != 150 {
			t.Fatalf("item %d width = %d, want 150", i, it.card.Width)
		}
		if i == 0 && it.card.X != 0 {
			t.Fatalf("first card X = %d, want 0", it.card.X)
		}
		if i > 0 {
			wantX := items[i-1].card.X + items[i-1].card.Width + pendingGap
			if it.card.X != wantX {
				t.Fatalf("item %d X = %d, want %d", i, it.card.X, wantX)
			}
		}
		// The small × badge is centred exactly on the card's top-right corner.
		if got, want := it.removeBtn.X+it.removeBtn.Width/2, it.card.X+it.card.Width; got != want {
			t.Fatalf("item %d badge centre X = %d, want %d", i, got, want)
		}
		if got, want := it.removeBtn.Y+it.removeBtn.Height/2, it.card.Y; got != want {
			t.Fatalf("item %d badge centre Y = %d, want %d", i, got, want)
		}
		if it.removeBtn.Width != pendingRemoveD || it.removeBtn.Height != pendingRemoveD {
			t.Fatalf("item %d badge size = %dx%d, want %d", i, it.removeBtn.Width, it.removeBtn.Height, pendingRemoveD)
		}
		if it.removeBtn.Y < 0 {
			t.Fatalf("item %d badge clipped at top: %+v", i, it.removeBtn)
		}
		if it.remove.Width != pendingRemoveHit || it.remove.Height != pendingRemoveHit {
			t.Fatalf("item %d hit size = %dx%d, want %d", i, it.remove.Width, it.remove.Height, pendingRemoveHit)
		}
		// Hit target stays inside the visible bar and contains the badge centre.
		if it.remove.X < 0 || it.remove.Y < 0 || it.remove.X+it.remove.Width > 400 || it.remove.Y+it.remove.Height > pendingTopY+pendingChipH {
			t.Fatalf("item %d hit rect %+v outside visible strip", i, it.remove)
		}
		cx := it.removeBtn.X + it.removeBtn.Width/2
		cy := it.removeBtn.Y + it.removeBtn.Height/2
		got, ok := a.pendingRemoveAt(400, cx, cy)
		if !ok || got.path != it.pending.path {
			t.Fatalf("pendingRemoveAt(%d,%d) = %+v, %v; want %q", cx, cy, got, ok, it.pending.path)
		}
		// The middle of the card is not a remove target.
		mx := it.card.X + it.card.Width/2
		my := it.card.Y + it.card.Height/2
		if got, ok := a.pendingRemoveAt(400, mx, my); ok {
			t.Fatalf("card body point hit remove target %+v", got)
		}
	}
}

func TestPendingPreviewLayoutClipsAndOverflows(t *testing.T) {
	a := &App{
		selectedPeer: "peer",
		pendingAttach: []pendingAttachment{
			{peer: "peer", path: `C:\tmp\a.txt`},
			{peer: "peer", path: `C:\tmp\b.txt`},
			{peer: "peer", path: `C:\tmp\c.txt`},
		},
	}
	// Second card is truncated to fill the remaining width; third overflows.
	items, overflowX, overflow := a.pendingPreviewLayout(300)
	if len(items) != 2 || overflow != 1 || overflowX != 300 {
		t.Fatalf("layout = items:%d overflowX:%d overflow:%d, want 2/300/1", len(items), overflowX, overflow)
	}
	if items[1].card.Width != 138 {
		t.Fatalf("clipped second card width = %d, want 138", items[1].card.Width)
	}
	if items[1].card.X+items[1].card.Width+pendingRemoveR != 300 {
		t.Fatalf("clipped card corner badge must stay inside bar: card=%+v", items[1].card)
	}
	cx := items[1].removeBtn.X + items[1].removeBtn.Width/2
	cy := items[1].removeBtn.Y + items[1].removeBtn.Height/2
	if got, ok := a.pendingRemoveAt(300, cx, cy); !ok || got.path != `C:\tmp\b.txt` {
		t.Fatalf("clipped card remove hit = %+v, %v", got, ok)
	}
	// Too narrow for a second card: both remaining items are summarized as +N.
	items2, overflowX2, overflow2 := a.pendingPreviewLayout(160)
	if len(items2) != 1 || overflow2 != 2 || overflowX2 != 156 {
		t.Fatalf("narrow layout = items:%d overflowX:%d overflow:%d, want 1/156/2", len(items2), overflowX2, overflow2)
	}
	if _, ok := a.pendingRemoveAt(160, overflowX2+10, pendingTopY+10); ok {
		t.Fatal("overflow +N must not act as a remove target")
	}
}

func TestPendingPreviewLayoutImageThumbnailHasRemoveTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tiny.png")
	// Valid 1x1 transparent PNG.
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{
		selectedPeer:  "peer",
		shotThumbs:    newShotThumbCache(),
		pendingAttach: []pendingAttachment{{peer: "peer", path: path, isShot: true}},
	}
	defer a.shotThumbs.clear()
	items, _, overflow := a.pendingPreviewLayout(400)
	if len(items) != 1 || overflow != 0 || items[0].thumb == nil {
		t.Fatalf("image layout = items:%d overflow:%d thumbNil:%v", len(items), overflow, len(items) == 1 && items[0].thumb == nil)
	}
	if items[0].card.Width < 28 || items[0].card.Width > 120 {
		t.Fatalf("image card width = %d out of range", items[0].card.Width)
	}
	cx := items[0].removeBtn.X + items[0].removeBtn.Width/2
	cy := items[0].removeBtn.Y + items[0].removeBtn.Height/2
	if got, ok := a.pendingRemoveAt(400, cx, cy); !ok || got.path != path || !got.isShot {
		t.Fatalf("image remove hit = %+v, %v", got, ok)
	}
	if !a.removePendingAttachment(items[0].pending) {
		t.Fatal("removePendingAttachment returned false")
	}
	if len(a.pendingForSelected()) != 0 {
		t.Fatalf("pending after remove = %+v", a.pendingForSelected())
	}
}

func TestRemovePendingAttachmentKeepsOthersAndClearsHover(t *testing.T) {
	a := &App{
		selectedPeer: "peer",
		pendingAttach: []pendingAttachment{
			{peer: "peer", path: `C:\tmp\a.txt`},
			{peer: "other", path: `C:\tmp\other.txt`},
			{peer: "peer", path: `C:\tmp\b.txt`},
			{peer: "peer", path: `C:\tmp\shot.png`, isShot: true},
		},
		pendingHoverRemove: `C:\tmp\b.txt`,
		hoverInput:         1,
		inputTooltip:       "移除",
	}
	if !a.removePendingAttachment(pendingAttachment{peer: "peer", path: `C:\tmp\b.txt`}) {
		t.Fatal("remove existing pending failed")
	}
	got := a.pendingForSelected()
	if len(got) != 2 || got[0].path != `C:\tmp\a.txt` || got[1].path != `C:\tmp\shot.png` {
		t.Fatalf("pending after removing middle = %+v", got)
	}
	if a.pendingHoverRemove != "" || a.hoverInput != 0 || a.inputTooltip != "" {
		t.Fatalf("hover state not cleared: remove=%q input=%d tip=%q", a.pendingHoverRemove, a.hoverInput, a.inputTooltip)
	}
	// The other conversation's staged file is untouched.
	if len(a.pendingAttach) != 3 {
		t.Fatalf("total pendingAttach = %d, want 3", len(a.pendingAttach))
	}
	// Removing a missing item is a no-op.
	if a.removePendingAttachment(pendingAttachment{peer: "peer", path: `C:\tmp\b.txt`}) {
		t.Fatal("removing missing item returned true")
	}
	if !a.removePendingAttachment(pendingAttachment{peer: "peer", path: `C:\tmp\shot.png`, isShot: true}) {
		t.Fatal("remove shot failed")
	}
	got = a.pendingForSelected()
	if len(got) != 1 || got[0].path != `C:\tmp\a.txt` {
		t.Fatalf("pending after removing shot = %+v", got)
	}
}

func TestPendingRemoveHitTargetsStayInsideActionBar(t *testing.T) {
	a := &App{selectedPeer: "peer"}
	for i := 0; i < 8; i++ {
		a.pendingAttach = append(a.pendingAttach, pendingAttachment{peer: "peer", path: `C:\tmp\file.txt`})
	}
	for _, barW := range []int{120, 180, 260, 420, 800} {
		items, _, _ := a.pendingPreviewLayout(barW)
		for _, it := range items {
			if it.remove.X < 0 || it.remove.Y < 0 || it.remove.X+it.remove.Width > barW {
				t.Fatalf("barW=%d item remove rect %+v outside visible strip", barW, it.remove)
			}
			if it.remove.Y+it.remove.Height > pendingTopY+pendingChipH {
				t.Fatalf("barW=%d item remove rect %+v too tall", barW, it.remove)
			}
			if it.removeBtn.X < 0 || it.removeBtn.X+it.removeBtn.Width > barW || it.removeBtn.Y < 0 {
				t.Fatalf("barW=%d badge %+v clipped", barW, it.removeBtn)
			}
			if it.card.X < 0 || it.card.X+it.card.Width+pendingRemoveR > barW {
				t.Fatalf("barW=%d card %+v leaves no room for corner badge", barW, it.card)
			}
		}
	}
}
