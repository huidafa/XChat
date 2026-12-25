//go:build windows

package core

import (
	"strings"
	"testing"
)

func TestRevealCmdLineQuotesOnlyPath(t *testing.T) {
	path := `C:\Users\demo\Downloads\XChat\report (1).zip`
	line := revealCmdLine(path)
	want := `explorer.exe /select,"` + path + `"`
	if line != want {
		t.Fatalf("revealCmdLine = %q, want %q", line, want)
	}
	if strings.Contains(line, `"/select,`) {
		t.Fatalf("whole /select argument must not be quoted: %q", line)
	}
}
