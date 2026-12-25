package ui

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestFactoryResetConfirmSpecFitsDialogAndWarnsAboutScanData(t *testing.T) {
	spec := factoryResetConfirmSpec()
	if !strings.Contains(spec.Warning, "扫描数据") || !strings.Contains(spec.Warning, "丢失") {
		t.Fatalf("factory reset warning must explicitly mention losing scan data: %q", spec.Warning)
	}
	if spec.ConfirmLabel != "确认恢复出厂" {
		t.Fatalf("unexpected confirm label: %q", spec.ConfirmLabel)
	}
	if utf8.RuneCountInString(spec.Message) > 56 {
		t.Fatalf("Message too long for 2 lines (%d runes): %q", utf8.RuneCountInString(spec.Message), spec.Message)
	}
	if utf8.RuneCountInString(spec.Detail) > 32 {
		t.Fatalf("Detail too long for 1 line (%d runes): %q", utf8.RuneCountInString(spec.Detail), spec.Detail)
	}
	// Warning drawn with smallBold (12px) in width contentW-24 = 404px.
	warnW := 0
	for _, r := range spec.Warning {
		if unicode.Is(unicode.Han, r) || r == '！' || r == '：' {
			warnW += 12
		} else {
			warnW += 7
		}
	}
	if warnW > 396 {
		t.Fatalf("Warning width ~%dpx exceeds dialog box width 404px", warnW)
	}
}
