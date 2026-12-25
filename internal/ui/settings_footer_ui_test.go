package ui

import "testing"

func TestSettingsFooterActionsGeometry(t *testing.T) {
	cancel, save := settingsFooterButtons(settingsClientW, settingsClientH)
	if save.X+save.Width != settingsClientW-32 {
		t.Fatalf("primary footer slot is not right-aligned: save=%+v", save)
	}
	if cancel.Y != save.Y || cancel.Height != save.Height || cancel.X+cancel.Width >= save.X {
		t.Fatalf("footer slots overlap or misaligned: cancel=%+v save=%+v", cancel, save)
	}
	if save.Y <= settingsFooterY {
		t.Fatalf("footer buttons %+v overlap footer rule at y=%d", save, settingsFooterY)
	}
	if save.Y+save.Height > settingsClientH {
		t.Fatalf("footer buttons %+v overflow client height %d", save, settingsClientH)
	}

	// Draft sections keep 取消 / 保存; history and reset show only 关闭 in the
	// right-hand primary slot (not the left cancel slot).
	for _, section := range []string{secGeneral, secFiles, secNetwork} {
		actions := settingsFooterActions(section, settingsClientW, settingsClientH)
		if len(actions) != 2 || actions[0].id != "cancel" || actions[0].label != "取消" || actions[1].id != "save" || actions[1].label != "保存" {
			t.Fatalf("section %q footer = %+v, want 取消 / 保存", section, actions)
		}
		if actions[0].rect != cancel || actions[1].rect != save {
			t.Fatalf("section %q footer rects = %+v, want %+v / %+v", section, actions, cancel, save)
		}
	}
	for _, section := range []string{secHistory, secReset} {
		actions := settingsFooterActions(section, settingsClientW, settingsClientH)
		if len(actions) != 1 || actions[0].id != "cancel" || actions[0].label != "关闭" || actions[0].kind != btnTonal {
			t.Fatalf("section %q footer = %+v, want a single 关闭 button", section, actions)
		}
		if actions[0].rect != save {
			t.Fatalf("section %q 关闭 rect = %+v, want right-aligned primary slot %+v", section, actions[0].rect, save)
		}
	}
}
