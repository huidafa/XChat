package feiq

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
)

func TestIncomingFileFollowsAutoAcceptSetting(t *testing.T) {
	cases := []struct {
		name     string
		auto     bool
		dir      func(saveDir string) string
		wantDone bool
	}{
		{name: "auto accept on", auto: true, dir: func(d string) string { return d }, wantDone: true},
		{name: "auto accept off", auto: false, dir: func(d string) string { return d }, wantDone: false},
		{name: "auto accept on but blank dir", auto: true, dir: func(string) string { return "  " }, wantDone: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := newMockPeer(t, "127.0.0.1")
			dir := t.TempDir()
			saveDir := t.TempDir()
			auto, save := tc.auto, tc.dir(saveDir)
			e, err := New(Options{
				DataDir:         dir,
				Logger:          testLogger(),
				MAC:             testMAC,
				Nickname:        testNickname,
				Targets:         func() []string { return []string{mock.target()} },
				AutoAcceptFiles: func() (bool, string) { return auto, save },
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			tuneEngine(e)
			t.Cleanup(e.Stop)
			port := freePort(t)
			if err := e.ApplyConfig(Config{Enabled: true, Port: port}); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			mock.handshake(t, e, port, "飞秋同事", mockHost)

			payload := patternBytes(40_000, 55)
			var ch <-chan acceptFileServe
			if tc.wantDone {
				ch = mock.serveFileAsync(payload, serveOpts{chunk: 8 * 1024})
			}
			msgs := incomingFileOffer(t, mock, e, port, "9101", "[文件] 自动接收.bin",
				wireFileItem("0", "自动接收.bin", int64(len(payload)), 1700000000, FileAttrRegular))
			if len(msgs) != 1 {
				t.Fatalf("offer produced %d messages, want 1", len(msgs))
			}
			msgID := msgs[0].ID

			if !tc.wantDone {
				time.Sleep(80 * time.Millisecond)
				m := findMessage(t, e, msgID)
				if m.File == nil || m.File.Status != model.FilePendingAccept {
					t.Fatalf("file status = %+v, want pending_accept", m.File)
				}
				mock.expectNoTCP(t, 120*time.Millisecond)
				return
			}

			done := waitMessage(t, e, msgID, 6*time.Second, "auto-accepted file done", func(m *model.ChatMessage) bool {
				return m.File != nil && m.File.Status == model.FileDone
			})
			res := <-ch
			if res.err != nil {
				t.Fatalf("mock serve: %v", res.err)
			}
			if res.req == nil || res.req.packetID != "9101" || res.req.fileID != "0" || res.req.offset != 0 {
				t.Fatalf("auto-accept GETFILEDATA request = %+v", res.req)
			}
			if done.File.Bytes != int64(len(payload)) || done.File.Error != "" {
				t.Fatalf("auto-accepted file state = %+v", done.File)
			}
			if filepath.Dir(done.File.SavedPath) != saveDir {
				t.Fatalf("saved path %q is not in configured download dir %q", done.File.SavedPath, saveDir)
			}
			if !bytes.Equal(readTestFile(t, done.File.SavedPath), payload) {
				t.Fatal("auto-accepted file bytes differ from payload")
			}
		})
	}
}
