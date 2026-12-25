package ui

import "testing"

func TestUnsavedDialogButtonsFitAndDoNotOverlap(t *testing.T) {
	save, discard := unsavedFooterButtons()
	if discard.X < confirmPad {
		t.Fatalf("discard button %+v starts before left padding %d", discard, confirmPad)
	}
	if discard.X+discard.Width >= save.X {
		t.Fatalf("discard %+v overlaps save %+v", discard, save)
	}
	if save.X+save.Width > unsavedClientW-confirmPad {
		t.Fatalf("save button %+v exceeds right padding", save)
	}
	dividerY := unsavedClientH - 66
	for name, r := range map[string][4]int{
		"discard": {discard.X, discard.Y, discard.Width, discard.Height},
		"save":    {save.X, save.Y, save.Width, save.Height},
	} {
		if r[1] <= dividerY {
			t.Fatalf("%s button y=%d must sit below footer divider y=%d", name, r[1], dividerY)
		}
		if r[1]+r[3] > unsavedClientH {
			t.Fatalf("%s button bottom exceeds client height %d", name, unsavedClientH)
		}
	}
}
