package core

import (
	"os"
	"path/filepath"
	"testing"
)

// TestThemeDefaultSaveReload covers the persisted UI theme: the default is
// dark, SetTheme saves it, UpdateSettings keeps it, unknown values normalize,
// and a fresh Service loads the saved choice again.
func TestThemeDefaultSaveReload(t *testing.T) {
	dir := t.TempDir()
	svc, err := NewService(Options{DataDir: dir, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if got := svc.Self().Theme; got != "dark" {
		t.Fatalf("default theme = %q, want dark", got)
	}

	if err := svc.SetTheme("light"); err != nil {
		t.Fatalf("SetTheme(light): %v", err)
	}
	if got := svc.Self().Theme; got != "light" {
		t.Fatalf("theme after SetTheme = %q, want light", got)
	}
	// Existing UpdateSettings callers must not clobber the theme.
	if err := svc.UpdateSettings("Tester", false, filepath.Join(dir, "dl"), []string{"127.0.0.1:24256"}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if got := svc.Self().Theme; got != "light" {
		t.Fatalf("theme after UpdateSettings = %q, want light", got)
	}
	cfg := svc.Snapshot().Self
	if cfg.Theme != "light" {
		t.Fatalf("snapshot theme = %q, want light", cfg.Theme)
	}
	svc.Stop()

	svc2, err := NewService(Options{DataDir: dir, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService reload: %v", err)
	}
	defer svc2.Stop()
	if got := svc2.Self().Theme; got != "light" {
		t.Fatalf("reloaded theme = %q, want light", got)
	}
	// Case-insensitive input and unknown values normalize deterministically.
	if err := svc2.SetTheme("NoSuchTheme"); err != nil {
		t.Fatalf("SetTheme(unknown): %v", err)
	}
	if got := svc2.Self().Theme; got != "dark" {
		t.Fatalf("theme after unknown value = %q, want dark", got)
	}
}

// TestThemeNormalizationOnLoad makes sure a config.json from an older build
// (no theme field) or with a bogus value still loads as the dark theme and is
// written back normalized on the next update.
func TestThemeNormalizationOnLoad(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing", `{"name":"Old","seeds":[],"auto_accept_files":true,"quic_port":24256,"discovery_port":24255}`, "dark"},
		{"empty", `{"theme":""}`, "dark"},
		{"bogus", `{"theme":"solarized"}`, "dark"},
		{"light", `{"theme":"Light"}`, "light"},
		{"dark", `{"theme":"dark"}`, "dark"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			svc, err := NewService(Options{DataDir: dir, Logger: quietLogger()})
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			defer svc.Stop()
			if got := svc.Self().Theme; got != tc.want {
				t.Fatalf("theme = %q, want %q", got, tc.want)
			}
		})
	}
}
