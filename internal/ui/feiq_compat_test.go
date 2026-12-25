package ui

import (
	"errors"
	"reflect"
	"testing"

	"qingchat/internal/core"
	"qingchat/internal/feiq"
	"qingchat/internal/model"
)

// stubFeiqCompat is a pure UI-seam double: it never opens a socket or talks to
// a real Feiq peer.
type stubFeiqCompat struct {
	cfg         feiq.Config
	status      feiq.Status
	snapshot    feiq.Snapshot
	texts       []string
	textPeers   []string
	files       [][]string
	filePeers   []string
	accept      []string
	acceptDir   string
	retries     []string
	markReads   []string
	deletes     []string
	deleteErr   error
	nicknames   []string
	sendTextErr error
	promptMuted bool
	dismissErr  error
	dismissedN  int
}

func (s *stubFeiqCompat) Events() <-chan struct{}         { return nil }
func (s *stubFeiqCompat) Config() feiq.Config             { return s.cfg }
func (s *stubFeiqCompat) Status() feiq.Status             { return s.status }
func (s *stubFeiqCompat) Snapshot() feiq.Snapshot         { return s.snapshot }
func (s *stubFeiqCompat) ApplyConfig(c feiq.Config) error { s.cfg = c; return nil }
func (s *stubFeiqCompat) SendText(peerID, text string) (*model.ChatMessage, error) {
	s.texts = append(s.texts, text)
	s.textPeers = append(s.textPeers, peerID)
	if s.sendTextErr != nil {
		return nil, s.sendTextErr
	}
	return &model.ChatMessage{ID: "feiqm-out", PeerID: peerID, Kind: model.KindText, Text: text}, nil
}
func (s *stubFeiqCompat) SendFiles(peerID string, paths []string) ([]*model.ChatMessage, error) {
	s.files = append(s.files, append([]string(nil), paths...))
	s.filePeers = append(s.filePeers, peerID)
	return nil, nil
}
func (s *stubFeiqCompat) AcceptFile(msgID, saveDir string) error {
	s.accept = append(s.accept, msgID)
	s.acceptDir = saveDir
	return nil
}
func (s *stubFeiqCompat) RetryFile(msgID string) error {
	s.retries = append(s.retries, msgID)
	return nil
}
func (s *stubFeiqCompat) MarkRead(peerID string) { s.markReads = append(s.markReads, peerID) }
func (s *stubFeiqCompat) DeleteConversation(peerID string) (int, error) {
	if s.deleteErr != nil {
		return 0, s.deleteErr
	}
	s.deletes = append(s.deletes, peerID)
	return 3, nil
}
func (s *stubFeiqCompat) SetNickname(name string) error {
	s.nicknames = append(s.nicknames, name)
	return nil
}
func (s *stubFeiqCompat) StartupPromptDismissed() bool { return s.promptMuted }
func (s *stubFeiqCompat) DismissStartupPrompt() error {
	if s.dismissErr != nil {
		return s.dismissErr
	}
	s.promptMuted = true
	s.dismissedN++
	return nil
}
func (s *stubFeiqCompat) ResetForFactory() error {
	s.promptMuted = false
	s.status.Enabled = false
	s.cfg = feiq.DefaultConfig()
	return nil
}

func feiqTestSnapshot(enabled bool, client string) feiq.Snapshot {
	return feiq.Snapshot{
		Status: feiq.Status{Enabled: enabled, Running: enabled, Port: 1425, PeerCount: 1, OnlineCount: 1},
		Peers: []feiq.Peer{{
			ID:     "feiq:10.22.111.26",
			Name:   "飞秋同事",
			Host:   "HOST-FEIQ-01",
			Addr:   "10.22.111.26:1425",
			Online: true,
			Client: client,
		}},
		Messages: []*model.ChatMessage{{
			ID:        "feiqm-1",
			PeerID:    "feiq:10.22.111.26",
			Direction: model.DirectionIn,
			Kind:      model.KindText,
			Text:      "飞秋消息",
			Timestamp: 123,
		}},
	}
}

func TestApplyFeiqSnapshotDisabledLeavesCoreSnapshotUntouched(t *testing.T) {
	corePeer := core.PeerView{ID: "0123456789abcdef0123456789abcdef", Name: "XChat好友", Online: true}
	coreMsg := &model.ChatMessage{ID: "m1", PeerID: corePeer.ID, Kind: model.KindText, Text: "hello"}
	base := core.Snapshot{Peers: []core.PeerView{corePeer}, Messages: []*model.ChatMessage{coreMsg}}

	// No adapter wired: the feature is completely absent from the view model.
	a := &App{}
	snap := base
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != corePeer.ID || len(snap.Messages) != 1 || snap.Messages[0].ID != "m1" {
		t.Fatalf("nil adapter changed snapshot: peers=%+v messages=%d", snap.Peers, len(snap.Messages))
	}
	if len(a.peerClient) != 0 {
		t.Fatalf("nil adapter assigned badges: %v", a.peerClient)
	}

	// Disabled adapter exposes peers/messages in its own snapshot helper only
	// when enabled; even if a stray disabled snapshot carried data, the UI
	// seam must keep it out of the XChat view.
	disabledSnap := feiqTestSnapshot(true, "feiq")
	disabledSnap.Status.Enabled = false
	disabled := &stubFeiqCompat{status: disabledSnap.Status, snapshot: disabledSnap}
	a = &App{feiq: disabled}
	snap = base
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != corePeer.ID || len(snap.Messages) != 1 {
		t.Fatalf("disabled adapter leaked data into snapshot: peers=%+v messages=%d", snap.Peers, len(snap.Messages))
	}
	if len(a.peerClient) != 0 {
		t.Fatalf("disabled adapter assigned badges: %v", a.peerClient)
	}

	// Enabled but failed to bind/start: no phantom contact or history either.
	busySnap := feiqTestSnapshot(true, "feiq")
	busySnap.Status.Running = false
	busySnap.Status.LastError = "UDP 端口 1425 绑定失败"
	busy := &stubFeiqCompat{status: busySnap.Status, snapshot: busySnap}
	a = &App{feiq: busy}
	snap = base
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != corePeer.ID || len(snap.Messages) != 1 {
		t.Fatalf("failed adapter leaked data into snapshot: peers=%+v messages=%d", snap.Peers, len(snap.Messages))
	}
	if len(a.peerClient) != 0 {
		t.Fatalf("failed adapter assigned badges: %v", a.peerClient)
	}
}

func TestApplyFeiqSnapshotMergesPeerMessagesAndBadge(t *testing.T) {
	corePeer := core.PeerView{ID: "0123456789abcdef0123456789abcdef", Name: "XChat好友"}
	coreMsg := &model.ChatMessage{ID: "m1", PeerID: corePeer.ID, Kind: model.KindText, Text: "hello"}
	for _, tc := range []struct {
		client string
		want   string
	}{
		{"feiq", "飞秋"},
		{"ipmsg", "IPMsg"},
		{"", "飞秋兼容"},
	} {
		stub := &stubFeiqCompat{status: feiq.Status{Enabled: true}, snapshot: feiqTestSnapshot(true, tc.client)}
		a := &App{feiq: stub}
		snap := core.Snapshot{Peers: []core.PeerView{corePeer}, Messages: []*model.ChatMessage{coreMsg}}
		a.applyFeiqSnapshot(&snap)
		if len(snap.Peers) != 2 || snap.Peers[1].ID != "feiq:10.22.111.26" || snap.Peers[1].Name != "飞秋同事" || !snap.Peers[1].Online {
			t.Fatalf("merged peers = %+v", snap.Peers)
		}
		if len(snap.Messages) != 2 || snap.Messages[1].ID != "feiqm-1" {
			t.Fatalf("merged messages = %d", len(snap.Messages))
		}
		if got := a.peerBadge("feiq:10.22.111.26"); got != tc.want {
			t.Fatalf("client %q badge = %q, want %q", tc.client, got, tc.want)
		}
		if got := a.peerBadge(corePeer.ID); got != "" {
			t.Fatalf("XChat peer unexpectedly got badge %q", got)
		}
	}
}

func TestApplyFeiqSnapshotPrefersXChatWhenSameIPOnline(t *testing.T) {
	stub := &stubFeiqCompat{status: feiq.Status{Enabled: true}, snapshot: feiqTestSnapshot(true, "feiq")}
	a := &App{feiq: stub}

	// Same IP with an online XChat peer: the FeiQ duplicate stays hidden so
	// the contact book shows only the XChat friend and chat runs over XChat.
	xchatPeer := core.PeerView{ID: "xchat-peer-1", Name: "XChat好友", Addr: "10.22.111.26:24256", Online: true}
	snap := core.Snapshot{Peers: []core.PeerView{xchatPeer}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != xchatPeer.ID {
		t.Fatalf("peers with online XChat on same IP = %+v, want only the XChat peer", snap.Peers)
	}
	if got := a.peerBadge("feiq:10.22.111.26"); got != "" {
		t.Fatalf("hidden FeiQ peer still carries badge %q", got)
	}

	// XChat offline for that address: FeiQ is the only online protocol, so its
	// peer is shown again and handles the conversation.
	offlineXChat := xchatPeer
	offlineXChat.Online = false
	snap = core.Snapshot{Peers: []core.PeerView{offlineXChat}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 2 || snap.Peers[1].ID != "feiq:10.22.111.26" {
		t.Fatalf("peers with XChat offline = %+v, want the FeiQ peer visible", snap.Peers)
	}
	if got := a.peerBadge("feiq:10.22.111.26"); got != "飞秋" {
		t.Fatalf("visible FeiQ peer badge = %q, want 飞秋", got)
	}

	// Another IP with an online XChat peer does not hide this FeiQ peer.
	other := core.PeerView{ID: "xchat-peer-2", Name: "别的同事", Addr: "10.22.111.99:24256", Online: true}
	snap = core.Snapshot{Peers: []core.PeerView{other}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 2 {
		t.Fatalf("peers with online XChat on another IP = %+v, want both peers", snap.Peers)
	}
}

func TestFeiqCompatRoutingHelpers(t *testing.T) {
	svc, err := core.NewService(core.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("core.NewService: %v", err)
	}
	defer svc.Stop()
	stub := &stubFeiqCompat{}
	a := &App{svc: svc, feiq: stub}
	peerID := "feiq:10.22.111.26"
	if !a.isFeiqPeer(peerID) || a.isFeiqPeer("0123") || !a.isFeiqMessage("feiqm-1") || a.isFeiqMessage("m1") {
		t.Fatal("Feiq ID namespace detection failed")
	}
	if err := a.sendTextCompat(peerID, "你好，飞秋"); err != nil || !reflect.DeepEqual(stub.texts, []string{"你好，飞秋"}) || !reflect.DeepEqual(stub.textPeers, []string{peerID}) {
		t.Fatalf("sendTextCompat: err=%v texts=%v peers=%v", err, stub.texts, stub.textPeers)
	}
	if err := a.sendFilesCompat(peerID, []string{"a.txt", "b.txt"}); err != nil || !reflect.DeepEqual(stub.files, [][]string{{"a.txt", "b.txt"}}) || !reflect.DeepEqual(stub.filePeers, []string{peerID}) {
		t.Fatalf("sendFilesCompat: err=%v files=%v peers=%v", err, stub.files, stub.filePeers)
	}
	a.markReadCompat(peerID)
	if !reflect.DeepEqual(stub.markReads, []string{peerID}) {
		t.Fatalf("MarkRead calls = %v, want [%s]", stub.markReads, peerID)
	}
	if err := a.acceptFileCompat("feiqm-file-1"); err != nil {
		t.Fatalf("acceptFileCompat: %v", err)
	}
	if len(stub.accept) != 1 || stub.accept[0] != "feiqm-file-1" || stub.acceptDir != svc.Self().DownloadDir {
		t.Fatalf("AcceptFile args = %v dir=%q, want msg feiqm-file-1 dir %q", stub.accept, stub.acceptDir, svc.Self().DownloadDir)
	}
	if err := a.retryFileCompat("feiqm-file-2"); err != nil || !reflect.DeepEqual(stub.retries, []string{"feiqm-file-2"}) {
		t.Fatalf("retryFileCompat: err=%v retries=%v", err, stub.retries)
	}
	n, err := a.deleteConversationCompat(peerID)
	if err != nil || n != 3 || !reflect.DeepEqual(stub.deletes, []string{peerID}) {
		t.Fatalf("deleteConversationCompat: n=%d err=%v deletes=%v", n, err, stub.deletes)
	}
	stub.deleteErr = errors.New("有文件正在传输")
	if _, err := a.deleteConversationCompat(peerID); err == nil {
		t.Fatal("deleteConversationCompat swallowed adapter error")
	}
	if err := a.setNicknameCompat("新昵称"); err != nil {
		t.Fatalf("setNicknameCompat: %v", err)
	}
	if !reflect.DeepEqual(stub.nicknames, []string{"新昵称"}) {
		t.Fatalf("adapter SetNickname calls = %v", stub.nicknames)
	}
	if got := svc.Self().Name; got != "新昵称" {
		t.Fatalf("XChat nickname = %q, want 新昵称", got)
	}
}

func TestFeiqCompatHelpersRequireEngineAndReportErrors(t *testing.T) {
	a := &App{}
	peerID, msgID := "feiq:10.22.111.26", "feiqm-1"
	if err := a.sendTextCompat(peerID, "x"); err == nil {
		t.Fatal("sendTextCompat without engine must fail")
	}
	if err := a.sendFilesCompat(peerID, []string{"x"}); err == nil {
		t.Fatal("sendFilesCompat without engine must fail")
	}
	if err := a.acceptFileCompat(msgID); err == nil {
		t.Fatal("acceptFileCompat without engine must fail")
	}
	if err := a.retryFileCompat(msgID); err == nil {
		t.Fatal("retryFileCompat without engine must fail")
	}
	if _, err := a.deleteConversationCompat(peerID); err == nil {
		t.Fatal("deleteConversationCompat without engine must fail")
	}
	stub := &stubFeiqCompat{sendTextErr: errors.New("boom")}
	a.feiq = stub
	if err := a.sendTextCompat(peerID, "x"); err == nil || !errors.Is(err, stub.sendTextErr) {
		t.Fatalf("sendTextCompat error = %v, want adapter error", err)
	}
}
