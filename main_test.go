package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateDataDirRenamesLegacyDefault(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "QingChat")
	newDir := filepath.Join(root, "XChat")
	writeTestFile(t, filepath.Join(oldDir, "config.json"), `{"theme":"light"}`)
	writeTestFile(t, filepath.Join(oldDir, "downloads", "note.txt"), "hello")

	ok, err := migrateDataDir(oldDir, newDir)
	if err != nil || !ok {
		t.Fatalf("migrateDataDir = %v, %v; want true, nil", ok, err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("legacy directory still exists after rename")
	}
	b, err := os.ReadFile(filepath.Join(newDir, "config.json"))
	if err != nil || string(b) != `{"theme":"light"}` {
		t.Fatalf("migrated config = %q, %v", b, err)
	}
	b, err = os.ReadFile(filepath.Join(newDir, "downloads", "note.txt"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("migrated nested file = %q, %v", b, err)
	}
}

func TestMigrateDataDirNeverOverwritesNewDirectory(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "QingChat")
	newDir := filepath.Join(root, "XChat")
	writeTestFile(t, filepath.Join(oldDir, "config.json"), "old")
	writeTestFile(t, filepath.Join(newDir, "config.json"), "new")

	ok, err := migrateDataDir(oldDir, newDir)
	if err != nil || ok {
		t.Fatalf("migrateDataDir = %v, %v; want false, nil", ok, err)
	}
	if b, _ := os.ReadFile(filepath.Join(newDir, "config.json")); string(b) != "new" {
		t.Fatalf("new directory was modified: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(oldDir, "config.json")); string(b) != "old" {
		t.Fatalf("legacy directory was modified: %q", b)
	}
}

func TestMigrateDataDirNoLegacyData(t *testing.T) {
	root := t.TempDir()
	ok, err := migrateDataDir(filepath.Join(root, "QingChat"), filepath.Join(root, "XChat"))
	if err != nil || ok {
		t.Fatalf("migrateDataDir = %v, %v; want false, nil", ok, err)
	}
}

func TestCopyDirTreeFallbackPreservesContents(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "QingChat")
	newDir := filepath.Join(root, "XChat")
	writeTestFile(t, filepath.Join(oldDir, "history.jsonl"), "line1\n")
	writeTestFile(t, filepath.Join(oldDir, "sub", "file.bin"), "binary-ish")
	if err := copyDirTree(oldDir, newDir); err != nil {
		t.Fatalf("copyDirTree: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(newDir, "sub", "file.bin")); err != nil || string(b) != "binary-ish" {
		t.Fatalf("copied file = %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(oldDir, "history.jsonl")); err != nil || string(b) != "line1\n" {
		t.Fatalf("source file changed: %q, %v", b, err)
	}
}

func TestDefaultPathsUseXChatNames(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	got, err := defaultDataDirPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "XChat"); got != want {
		t.Fatalf("defaultDataDirPath = %q, want %q", got, want)
	}
	if logFileName != "xchat.log" || mutexNamePrefix != "Local\\XChat-" {
		t.Fatalf("legacy log/mutex names remain: %q %q", logFileName, mutexNamePrefix)
	}
}

func TestLogLineTimeParsesSlogAndStartupFormats(t *testing.T) {
	want := time.Date(2026, 12, 20, 8, 30, 15, 123456789, time.UTC)
	wantSec := want.Truncate(time.Second)
	cases := []struct {
		line string
		want time.Time
		ok   bool
	}{
		{"time=" + want.Format(time.RFC3339Nano) + " level=INFO msg=hi\n", want, true},
		{`time="` + want.Format(time.RFC3339Nano) + `" level=INFO msg=hi` + "\n", want, true},
		{wantSec.Format(time.RFC3339) + " level=ERROR msg=boom\n", wantSec, true},
		{"legacy line without timestamp\n", time.Time{}, false},
		{"\n", time.Time{}, false},
	}
	for _, tc := range cases {
		ts, ok := logLineTime([]byte(tc.line))
		if ok != tc.ok {
			t.Fatalf("logLineTime(%q) ok = %v, want %v", tc.line, ok, tc.ok)
		}
		if ok && !ts.Equal(tc.want) {
			t.Fatalf("logLineTime(%q) = %v, want %v", tc.line, ts, tc.want)
		}
	}
}

func TestPruneLogFileByAgeDropsExpiredLines(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	oldLine := "time=" + now.Add(-8*24*time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=old\n"
	startupOld := now.Add(-9*24*time.Hour).Format(time.RFC3339) + " level=ERROR msg=\"startup old\"\n"
	recentLine := "time=" + now.Add(-6*24*time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=recent\n"
	untimed := "legacy line without timestamp\n"
	path := filepath.Join(root, logFileName)
	writeTestFile(t, path, oldLine+startupOld+untimed+recentLine)

	kept, err := pruneLogFileByAge(path, now.Add(-logRetention))
	if err != nil {
		t.Fatalf("pruneLogFileByAge: %v", err)
	}
	if kept != 2 {
		t.Fatalf("kept = %d lines, want 2", kept)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != untimed+recentLine {
		t.Fatalf("pruned log = %q, want %q", b, untimed+recentLine)
	}
}

func TestOpenLogFilePrunesExpiredActiveAndOld(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	oldLine := "time=" + now.Add(-8*24*time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=old\n"
	recentLine := "time=" + now.Add(-time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=recent\n"
	path := filepath.Join(root, logFileName)
	writeTestFile(t, path, oldLine+recentLine)
	oldPath := path + ".old"
	writeTestFile(t, oldPath, oldLine)

	lf, err := openLogFile(root)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	defer lf.Close()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != recentLine {
		t.Fatalf("active log = %q, want %q", b, recentLine)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("fully expired .old should be removed, stat err = %v", err)
	}
}

func TestOpenLogFileTrimsMixedOldRotation(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	oldLine := "time=" + now.Add(-8*24*time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=old\n"
	recentLine := "time=" + now.Add(-2*time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=recent\n"
	path := filepath.Join(root, logFileName)
	writeTestFile(t, path, recentLine)
	oldPath := path + ".old"
	writeTestFile(t, oldPath, oldLine+recentLine)

	lf, err := openLogFile(root)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	defer lf.Close()

	b, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != recentLine {
		t.Fatalf("trimmed .old = %q, want %q", b, recentLine)
	}
}

func TestRetentionLogFilePrunesOnPeriodicWrite(t *testing.T) {
	dir := t.TempDir()
	lf, err := openLogFile(dir)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	now := time.Now()
	oldLine := "time=" + now.Add(-8*24*time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=old\n"
	recentLine := "time=" + now.Add(-time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=recent\n"
	newLine := "time=" + now.Format(time.RFC3339Nano) + " level=INFO msg=fresh\n"

	// Simulate a long-running session: the file already contains expired data
	// and the hourly prune deadline has passed before the next write.
	lf.mu.Lock()
	_ = lf.f.Close()
	lf.f = nil
	lf.mu.Unlock()
	if err := os.WriteFile(lf.path, []byte(oldLine+recentLine), 0o600); err != nil {
		t.Fatal(err)
	}
	lf.mu.Lock()
	lf.nextPrune = now.Add(-time.Second)
	lf.mu.Unlock()

	if _, err := lf.Write([]byte(newLine)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := lf.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	b, err := os.ReadFile(lf.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != recentLine+newLine {
		t.Fatalf("log after periodic prune = %q, want %q", b, recentLine+newLine)
	}
}

func TestOpenLogFileRotatesLargeLogToOld(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	line := "time=" + now.Add(-time.Hour).Format(time.RFC3339Nano) + " level=INFO msg=recent\n"
	var sb strings.Builder
	for sb.Len() <= logRotationBytes {
		sb.WriteString(line)
	}
	path := filepath.Join(root, logFileName)
	writeTestFile(t, path, sb.String())

	lf, err := openLogFile(root)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	defer lf.Close()

	st, err := os.Stat(path + ".old")
	if err != nil {
		t.Fatalf("rotated .old missing: %v", err)
	}
	if st.Size() != int64(sb.Len()) {
		t.Fatalf(".old size = %d, want %d", st.Size(), sb.Len())
	}
	st, err = os.Stat(path)
	if err != nil {
		t.Fatalf("fresh active log missing: %v", err)
	}
	if st.Size() != 0 {
		t.Fatalf("fresh active log size = %d, want 0", st.Size())
	}
}

func TestShouldApplyDefaultStartupProtectsTestsAndAutomation(t *testing.T) {
	for _, key := range []string{"QINGCHAT_TEST_STARTUP_KEY", "QINGCHAT_UI_SCRIPT", "QINGCHAT_UI_SCRIPT_FILE", "QINGCHAT_SNAPSHOT"} {
		t.Setenv(key, "")
	}
	// Running inside go test must never write the real Run key.
	if shouldApplyDefaultStartup() {
		t.Fatal("default startup allowed inside go test without test registry key")
	}

	// Isolated test Run keys explicitly opt in, even for automation.
	t.Setenv("QINGCHAT_TEST_STARTUP_KEY", `Software\XChatTest\gate-test`)
	t.Setenv("QINGCHAT_UI_SCRIPT", "settings")
	if !shouldApplyDefaultStartup() {
		t.Fatal("test registry key override should allow default startup")
	}

	// A non-test registry path override is ignored and automation still blocks.
	t.Setenv("QINGCHAT_TEST_STARTUP_KEY", `Software\Microsoft\Windows\CurrentVersion\Run`)
	if shouldApplyDefaultStartup() {
		t.Fatal("non-test Run path override bypassed the safety gate")
	}
	t.Setenv("QINGCHAT_TEST_STARTUP_KEY", "")
	t.Setenv("QINGCHAT_UI_SCRIPT", "")
	t.Setenv("QINGCHAT_SNAPSHOT", `C:\tmp\shot.png`)
	if shouldApplyDefaultStartup() {
		t.Fatal("QINGCHAT_SNAPSHOT must disable default startup")
	}
}
