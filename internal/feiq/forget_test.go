package feiq

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForgetOfflinePeerRemovesPeerAndHistory(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "feiq-compat")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"id":"feiqm-1","peer_id":"feiq:127.0.0.9","sender_id":"feiq:127.0.0.9","direction":"in","kind":"text","text":"hello","ts":1000}`
	if err := os.WriteFile(filepath.Join(base, "history.jsonl"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newTestEngine(t, dir, nil)
	// Snapshot hides data while the adapter is disabled; enable the view
	// without opening sockets for this in-memory test.
	e.mu.Lock()
	e.cfg.Enabled = true
	e.mu.Unlock()
	if p := snapshotPeer(e, "feiq:127.0.0.9"); p == nil || p.Online {
		t.Fatalf("history peer = %+v, want offline peer", p)
	}
	if _, err := e.ForgetOfflinePeer("not-a-peer"); err == nil {
		t.Fatal("ForgetOfflinePeer accepted an invalid peer id")
	}

	// An online peer is refused, matching the offline-friend deletion rule.
	e.mu.Lock()
	e.running = true
	e.peers["127.0.0.9"].online = true
	e.mu.Unlock()
	if _, err := e.ForgetOfflinePeer("feiq:127.0.0.9"); err == nil {
		t.Fatal("ForgetOfflinePeer must refuse an online peer")
	}
	e.mu.Lock()
	e.peers["127.0.0.9"].online = false
	e.running = false
	e.mu.Unlock()

	n, err := e.ForgetOfflinePeer("feiq:127.0.0.9")
	if err != nil || n != 1 {
		t.Fatalf("ForgetOfflinePeer = (%d,%v), want (1,nil)", n, err)
	}
	snap := e.Snapshot()
	if len(snap.Peers) != 0 || len(snap.Messages) != 0 {
		t.Fatalf("after forget peers=%+v messages=%d, want empty", snap.Peers, len(snap.Messages))
	}
}
