//go:build windows

package core

import (
	"path/filepath"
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

func TestOpenURLRejectsNonWebSchemes(t *testing.T) {
	for _, raw := range []string{"", "   ", "file:///C:/Windows/win.ini", "javascript:alert(1)", "mailto:a@b.c", "cmd:calc"} {
		if err := OpenURL(raw); err == nil {
			t.Fatalf("OpenURL(%q) = nil, want rejection", raw)
		}
	}
}

func TestOpenFileMissingPathReturnsError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.txt")
	if err := OpenFile(missing); err == nil {
		t.Fatal("OpenFile on a missing path must fail")
	}
}
