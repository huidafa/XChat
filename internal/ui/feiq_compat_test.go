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
	forgets     []string
	forgetErr   error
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
func (s *stubFeiqCompat) ForgetOfflinePeer(peerID string) (int, error) {
	if s.forgetErr != nil {
		return 0, s.forgetErr
	}
	s.forgets = append(s.forgets, peerID)
	return 1, nil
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

func TestApplyFeiqSnapshotMergesSameIPIntoOneContact(t *testing.T) {
	stub := &stubFeiqCompat{status: feiq.Status{Enabled: true, Running: true}, snapshot: feiqTestSnapshot(true, "feiq")}
	a := &App{feiq: stub}
	xchatPeer := core.PeerView{ID: "xchat-peer-1", Name: "XChat好友", Addr: "10.22.111.26:24256", Online: true, LastSeen: 500}
	feiqID := "feiq:10.22.111.26"

	// Both protocols online: one XChat row, no FeiQ badge, chat uses XChat.
	snap := core.Snapshot{Peers: []core.PeerView{xchatPeer}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != xchatPeer.ID || !snap.Peers[0].Online {
		t.Fatalf("both online peers = %+v, want one online XChat peer", snap.Peers)
	}
	if got := a.peerBadge(xchatPeer.ID); got != "" {
		t.Fatalf("both online badge = %q, want none", got)
	}
	if ch, raw := a.resolveSendTarget(xchatPeer.ID); ch != channelXChat || raw != xchatPeer.ID {
		t.Fatalf("both online send target = (%s,%s), want XChat", ch, raw)
	}

	// FeiQ online, XChat offline: still the same single XChat-identity row,
	// now online with the FeiQ badge and routed over FeiQ.
	offlineXChat := xchatPeer
	offlineXChat.Online = false
	snap = core.Snapshot{Peers: []core.PeerView{offlineXChat}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != xchatPeer.ID || !snap.Peers[0].Online {
		t.Fatalf("feiq-only online peers = %+v, want one online merged XChat-identity peer", snap.Peers)
	}
	if got := a.peerBadge(xchatPeer.ID); got != "飞秋" {
		t.Fatalf("feiq-only online badge = %q, want 飞秋", got)
	}
	if got := a.peerBadge(feiqID); got != "" {
		t.Fatalf("hidden raw feiq alias still carries badge %q", got)
	}
	if ch, raw := a.resolveSendTarget(xchatPeer.ID); ch != channelFeiq || raw != feiqID {
		t.Fatalf("feiq-only send target = (%s,%s), want (%s,%s)", ch, raw, channelFeiq, feiqID)
	}
	if got := a.peerChannelOf(xchatPeer.ID); got != channelFeiq {
		t.Fatalf("active channel = %q, want feiq", got)
	}

	// Both offline: still ONE row (no duplicate offline contact for the same
	// IP), no badge, and sending falls back to the XChat offline queue.
	stub.snapshot.Peers[0].Online = false
	snap = core.Snapshot{Peers: []core.PeerView{offlineXChat}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != xchatPeer.ID || snap.Peers[0].Online {
		t.Fatalf("both offline peers = %+v, want one offline XChat-identity peer", snap.Peers)
	}
	if got := a.peerBadge(xchatPeer.ID); got != "" {
		t.Fatalf("both offline badge = %q, want none", got)
	}
	if ch, raw := a.resolveSendTarget(xchatPeer.ID); ch != channelXChat || raw != xchatPeer.ID {
		t.Fatalf("both offline send target = (%s,%s), want XChat offline queue", ch, raw)
	}

	// XChat online while FeiQ is offline still sends over XChat.
	stub.snapshot.Peers[0].Online = false
	snap = core.Snapshot{Peers: []core.PeerView{xchatPeer}}
	a.applyFeiqSnapshot(&snap)
	if ch, raw := a.resolveSendTarget(xchatPeer.ID); ch != channelXChat || raw != xchatPeer.ID {
		t.Fatalf("xchat-only online send target = (%s,%s), want XChat", ch, raw)
	}

	// Another IP with an XChat peer does not hide a FeiQ-only peer; the
	// FeiQ-only identity keeps its badge even while offline.
	ip2Feiq := feiq.Peer{ID: "feiq:10.22.111.99", Name: "纯飞秋", Addr: "10.22.111.99:1425", Online: false, Client: "feiq"}
	stub2 := &stubFeiqCompat{status: feiq.Status{Enabled: true, Running: true}, snapshot: feiq.Snapshot{
		Status: feiq.Status{Enabled: true, Running: true, PeerCount: 1},
		Peers:  []feiq.Peer{ip2Feiq},
	}}
	a2 := &App{feiq: stub2}
	snap = core.Snapshot{Peers: []core.PeerView{{ID: "xchat-peer-3", Name: "别处", Addr: "10.22.111.100:24256", Online: true}}}
	a2.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 2 || snap.Peers[1].ID != ip2Feiq.ID || snap.Peers[1].Online || a2.peerBadge(ip2Feiq.ID) != "飞秋" {
		t.Fatalf("feiq-only offline merged peers = %+v badge=%q", snap.Peers, a2.peerBadge(ip2Feiq.ID))
	}
}

func TestMergedConversationTimelineReadAndDelete(t *testing.T) {
	svc, err := core.NewService(core.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("core.NewService: %v", err)
	}
	defer svc.Stop()
	stub := &stubFeiqCompat{status: feiq.Status{Enabled: true, Running: true}}
	fs := feiqTestSnapshot(true, "feiq")
	fs.Peers[0].Online = false
	fs.Peers[0].LastSeen = 200
	fs.Messages[0].Timestamp = 2000
	stub.snapshot = fs
	a := &App{svc: svc, feiq: stub}
	xchatPeer := core.PeerView{ID: "xchat-peer-1", Name: "XChat好友", Addr: "10.22.111.26:24256", Online: false, LastSeen: 100}
	xchatMsg := &model.ChatMessage{ID: "m1", PeerID: xchatPeer.ID, Direction: model.DirectionIn, Kind: model.KindText, Text: "来自 XChat", Timestamp: 1000}
	snap := core.Snapshot{Peers: []core.PeerView{xchatPeer}, Messages: []*model.ChatMessage{xchatMsg}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != xchatPeer.ID || snap.Peers[0].Online || snap.Peers[0].LastSeen != 200 {
		t.Fatalf("merged offline peers = %+v", snap.Peers)
	}
	a.peers = snap.Peers
	a.peerByID = map[string]core.PeerView{xchatPeer.ID: snap.Peers[0]}
	a.buildMessageIndex(snap.Messages)

	msgs := a.messagesByPeer[xchatPeer.ID]
	if len(msgs) != 2 || msgs[0].ID != "m1" || msgs[1].PeerID != "feiq:10.22.111.26" {
		t.Fatalf("merged timeline = %+v, want both protocols sorted by timestamp", msgs)
	}
	if got := a.unreadCount(xchatPeer.ID); got != 2 {
		t.Fatalf("merged unreadCount = %d, want 2", got)
	}
	if got := a.peerName("feiq:10.22.111.26"); got != "XChat好友" {
		t.Fatalf("peerName(raw feiq) = %q, want merged XChat name", got)
	}
	if display, ok := a.visiblePeerID("feiq:10.22.111.26"); !ok || display != xchatPeer.ID {
		t.Fatalf("visiblePeerID(raw feiq) = (%q,%v), want %q", display, ok, xchatPeer.ID)
	}
	if got := a.displayPeerID("feiq:10.22.111.26"); got != xchatPeer.ID {
		t.Fatalf("displayPeerID(raw feiq) = %q, want %q", got, xchatPeer.ID)
	}

	// Marking the merged conversation read fans out to every alias.
	a.markReadCompat(xchatPeer.ID)
	if !reflect.DeepEqual(stub.markReads, []string{"feiq:10.22.111.26"}) {
		t.Fatalf("markReadCompat fanout = %v, want raw feiq alias", stub.markReads)
	}

	// Deleting the merged conversation removes both protocol histories.
	count, derr := a.deleteConversationCompat(xchatPeer.ID)
	if derr != nil || count != 3 {
		t.Fatalf("deleteConversationCompat = (%d,%v), want (3,nil)", count, derr)
	}
	if !reflect.DeepEqual(stub.deletes, []string{"feiq:10.22.111.26"}) {
		t.Fatalf("deleteConversationCompat feiq calls = %v", stub.deletes)
	}
}

// TestProtocolCombinationMatrix walks every online/offline combination of
// XChat and FeiQ for one IP and verifies the single visible contact, its
// online state, badge, active channel and outgoing send target.
func TestProtocolCombinationMatrix(t *testing.T) {
	const (
		xID = "xchat-peer-1"
		fID = "feiq:10.22.111.26"
	)
	xPeer := core.PeerView{ID: xID, Name: "XChat好友", Addr: "10.22.111.26:24256", LastSeen: 500}
	fPeer := feiq.Peer{ID: fID, Name: "飞秋同事", Addr: "10.22.111.26:1425", LastSeen: 100, Client: "feiq"}

	type tc struct {
		name        string
		xOnline     bool
		fOnline     bool
		wantPeerID  string
		wantOnline  bool
		wantBadge   string
		wantChannel string
		wantSendCh  string
		wantSendRaw string
	}
	cases := []tc{
		{"both online uses XChat", true, true, xID, true, "", channelXChat, channelXChat, xID},
		{"XChat online FeiQ offline", true, false, xID, true, "", channelXChat, channelXChat, xID},
		{"XChat offline FeiQ online uses FeiQ", false, true, xID, true, "飞秋", channelFeiq, channelFeiq, fID},
		{"both offline one offline row", false, false, xID, false, "", "", channelXChat, xID},
	}
	for _, c := range cases {
		tp := xPeer
		tp.Online = c.xOnline
		fp := fPeer
		fp.Online = c.fOnline
		stub := &stubFeiqCompat{
			status: feiq.Status{Enabled: true, Running: true},
			snapshot: feiq.Snapshot{
				Status: feiq.Status{Enabled: true, Running: true, PeerCount: 1},
				Peers:  []feiq.Peer{fp},
			},
		}
		a := &App{feiq: stub}
		snap := core.Snapshot{Peers: []core.PeerView{tp}}
		a.applyFeiqSnapshot(&snap)
		if len(snap.Peers) != 1 {
			t.Fatalf("%s: peers = %+v, want exactly one row", c.name, snap.Peers)
		}
		got := snap.Peers[0]
		if got.ID != c.wantPeerID || got.Online != c.wantOnline {
			t.Fatalf("%s: peer id/online = (%s,%v), want (%s,%v)", c.name, got.ID, got.Online, c.wantPeerID, c.wantOnline)
		}
		if badge := a.peerBadge(got.ID); badge != c.wantBadge {
			t.Fatalf("%s: badge = %q, want %q", c.name, badge, c.wantBadge)
		}
		if ch := a.peerChannelOf(got.ID); ch != c.wantChannel {
			t.Fatalf("%s: channel = %q, want %q", c.name, ch, c.wantChannel)
		}
		if ch, raw := a.resolveSendTarget(got.ID); ch != c.wantSendCh || raw != c.wantSendRaw {
			t.Fatalf("%s: send target = (%s,%s), want (%s,%s)", c.name, ch, raw, c.wantSendCh, c.wantSendRaw)
		}
		a.peerByID = map[string]core.PeerView{got.ID: got}
		if gotOnline := a.chatOnline(got.ID); gotOnline != c.wantOnline {
			t.Fatalf("%s: chatOnline = %v, want %v", c.name, gotOnline, c.wantOnline)
		}
		// Per-message delivery state stays protocol-specific: an XChat pending
		// message reflects XChat connectivity, not the merged peer's.
		pending := &model.ChatMessage{ID: "m-out", PeerID: xID, Direction: model.DirectionOut, Kind: model.KindText, Text: "hi", Status: model.TextPending}
		status, _ := a.textDeliveryStatus(pending)
		wantStatus := "对方离线，上线后送达"
		if c.xOnline {
			wantStatus = "发送中…"
		}
		if status != wantStatus {
			t.Fatalf("%s: pending XChat status = %q, want %q", c.name, status, wantStatus)
		}
	}

	// FeiQ-only identities (no XChat peer ever) keep FeiQ identity/badge and
	// always route to FeiQ; online follows FeiQ connectivity.
	for _, online := range []bool{true, false} {
		fp := fPeer
		fp.Online = online
		stub := &stubFeiqCompat{
			status: feiq.Status{Enabled: true, Running: true},
			snapshot: feiq.Snapshot{
				Status: feiq.Status{Enabled: true, Running: true, PeerCount: 1},
				Peers:  []feiq.Peer{fp},
			},
		}
		a := &App{feiq: stub}
		snap := core.Snapshot{}
		a.applyFeiqSnapshot(&snap)
		if len(snap.Peers) != 1 {
			t.Fatalf("feiq-only online=%v: peers = %+v, want one row", online, snap.Peers)
		}
		got := snap.Peers[0]
		if got.ID != fID || got.Online != online || a.peerBadge(got.ID) != "飞秋" {
			t.Fatalf("feiq-only online=%v: peer=%+v badge=%q", online, got, a.peerBadge(got.ID))
		}
		wantCh := ""
		if online {
			wantCh = channelFeiq
		}
		if ch := a.peerChannelOf(got.ID); ch != wantCh {
			t.Fatalf("feiq-only online=%v: channel = %q, want %q", online, ch, wantCh)
		}
		if ch, raw := a.resolveSendTarget(got.ID); ch != channelFeiq || raw != fID {
			t.Fatalf("feiq-only online=%v: send target = (%s,%s), want (%s,%s)", online, ch, raw, channelFeiq, fID)
		}
	}

	// Disabled / not-running adapter hides FeiQ peers and history entirely,
	// leaving only the XChat row (online state follows XChat).
	stub := &stubFeiqCompat{status: feiq.Status{Enabled: true, Running: false}, snapshot: feiq.Snapshot{
		Status:   feiq.Status{Enabled: true, Running: false, PeerCount: 1},
		Peers:    []feiq.Peer{{ID: fID, Name: "飞秋", Addr: "10.22.111.26:1425", Online: true}},
		Messages: []*model.ChatMessage{{ID: "feiqm-1", PeerID: fID, Kind: model.KindText, Text: "hi"}},
	}}
	a := &App{feiq: stub}
	xp := xPeer
	xp.Online = true
	snap := core.Snapshot{Peers: []core.PeerView{xp}}
	a.applyFeiqSnapshot(&snap)
	if len(snap.Peers) != 1 || snap.Peers[0].ID != xID || a.peerBadge(xID) != "" || a.peerChannelOf(xID) != channelXChat {
		t.Fatalf("adapter stopped: peers=%+v badge=%q channel=%q", snap.Peers, a.peerBadge(xID), a.peerChannelOf(xID))
	}
	if len(snap.Messages) != 0 {
		t.Fatalf("adapter stopped leaked feiq messages: %d", len(snap.Messages))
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
