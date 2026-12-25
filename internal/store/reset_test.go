package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"qingchat/internal/model"
)

func TestResetDataFilesProducesCleanFirstRunStore(t *testing.T) {
	dir := t.TempDir()
	// Seed existing config, contacts, history, identity and a downloaded file.
	cfg := model.Config{
		Name: "自定义昵称", NicknameSet: true, Theme: model.ThemeLight, QUICPort: 25555,
		Seeds: []string{"10.22.108.1-10.22.108.255"}, StartupDefaultApplied: true,
	}
	b, _ := json.Marshal(cfg)
	for name, content := range map[string][]byte{
		"config.json":                     b,
		"contacts.json":                   []byte(`[{"id":"peer1","name":"朋友"}]`),
		"history.jsonl":                   []byte(`{"id":"m1","peer_id":"peer1","text":"hi"}` + "\n"),
		"identity.json":                   []byte(`{"seed":"AAAA"}`),
		"config.json.bad-20260101-000000": []byte(`{broken`),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dlDir := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(dlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(dlDir, "keep-me.txt")
	if err := os.WriteFile(userFile, []byte("important user download"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ResetDataFiles(dir); err != nil {
		t.Fatalf("ResetDataFiles: %v", err)
	}
	for _, name := range append([]string{}, factoryResetFiles...) {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists after reset", name)
		}
	}
	// Idempotent second call succeeds even when files are absent.
	if err := ResetDataFiles(dir); err != nil {
		t.Fatalf("second ResetDataFiles: %v", err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "important user download" {
		t.Fatalf("user downloaded file was modified or deleted: %v", err)
	}

	// Reopen store: must behave like a fresh computer first launch.
	st, err := Open(dir, testStoreLogger())
	if err != nil {
		t.Fatalf("Open after reset: %v", err)
	}
	defer st.Close()
	got := st.Config()
	if got.NicknameSet || got.Name == "自定义昵称" || got.QUICPort != model.DefaultQUICPort {
		t.Fatalf("reset config not default: %+v", got)
	}
	if got.Theme != model.ThemeDark || got.StartupDefaultApplied || len(got.Seeds) != 0 {
		t.Fatalf("reset theme/startup/seeds not default: %+v", got)
	}
	if len(st.Contacts()) != 0 || len(st.Messages()) != 0 {
		t.Fatalf("contacts/messages survived reset: contacts=%d messages=%d", len(st.Contacts()), len(st.Messages()))
	}
}
