package ui

import (
	"testing"

	"github.com/lxn/walk"
)

func TestOnboardingDialogGeometry(t *testing.T) {
	client := walk.Rectangle{X: 0, Y: 0, Width: onboardClientW, Height: onboardClientH}
	card := onboardCardRect()
	field, edit := onboardNameFieldRect()
	skip, save := onboardFooterButtons()

	if card.X < 0 || card.Y <= 0 || card.X+card.Width > client.Width || card.Y+card.Height > client.Height {
		t.Fatalf("onboarding card outside client: %+v", card)
	}
	if field.X < card.X || field.Y < card.Y || field.X+field.Width > card.X+card.Width || field.Y+field.Height > card.Y+card.Height {
		t.Fatalf("nickname field %+v outside card %+v", field, card)
	}
	if edit.X <= field.X || edit.Y <= field.Y || edit.X+edit.Width >= field.X+field.Width || edit.Y+edit.Height >= field.Y+field.Height {
		t.Fatalf("native nickname edit %+v not inset inside field %+v", edit, field)
	}
	if skip.X+skip.Width >= save.X {
		t.Fatalf("skip %+v overlaps primary %+v", skip, save)
	}
	for name, r := range map[string]walk.Rectangle{"skip": skip, "save": save} {
		if r.Width <= 0 || r.Height <= 0 || r.X < 0 || r.Y < 0 || r.X+r.Width > client.Width || r.Y+r.Height > client.Height {
			t.Fatalf("%s button outside onboarding client: %+v", name, r)
		}
	}
	if save.Y <= onboardClientH-64 {
		t.Fatalf("onboarding buttons overlap footer rule at y=%d", onboardClientH-64)
	}
}
