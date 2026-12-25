package core

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qingchat/internal/identity"
	"qingchat/internal/model"
	"qingchat/internal/protocol"
)

// TestPeerConnNameConcurrentAccess exercises profile-name updates racing with
// Peers()/name() reads. Run with -race in CI to detect regressions; it also
// guards basic functional consistency.
func TestPeerConnNameConcurrentAccess(t *testing.T) {
	svc := startNodeWithVerifyTimeout(t, "Alice", 200*time.Millisecond)
	pc := &peerConn{nodeID: newID(), remoteAddr: "10.0.0.9:24256", remoteName: "Initial"}
	pc.verified.Store(true)
	if _, err := svc.store.UpsertContact(model.Peer{
		ID: pc.nodeID, Name: "Initial", PublicKey: identity.EncodePublicKey(svc.id.Public),
		Addr: pc.remoteAddr, LastSeen: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatalf("seed contact: %v", err)
	}
	svc.mu.Lock()
	svc.conns[pc.nodeID] = pc
	svc.mu.Unlock()
	// Remove the lightweight fake conn before t.Cleanup calls svc.Stop(),
	// otherwise Stop would try to close its nil QUIC connection.
	defer func() {
		svc.mu.Lock()
		if svc.conns[pc.nodeID] == pc {
			delete(svc.conns, pc.nodeID)
		}
		svc.mu.Unlock()
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			svc.handleProfile(pc, &protocol.Envelope{Type: protocol.TypeProfile, Name: fmt.Sprintf("Name-%d", i)})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			peers := svc.Peers()
			if len(peers) == 0 || peers[0].Name == "" {
				t.Errorf("Peers() did not report the live peer name: %+v", peers)
				return
			}
			if got := pc.name(); len(got) == 0 {
				t.Errorf("pc.name() returned empty after initialization")
				return
			}
		}
	}()
	wg.Wait()
	if got := pc.name(); len(got) == 0 {
		t.Fatalf("final peer name is empty")
	}
}

// TestServiceStopRejectsLateTrackedWork hammers goTracked while Stop runs to
// ensure WaitGroup.Add never races with Wait and late work is rejected.
func TestServiceStopRejectsLateTrackedWork(t *testing.T) {
	svc := startNodeWithVerifyTimeout(t, "Alice", 200*time.Millisecond)

	var launchers sync.WaitGroup
	for i := 0; i < 8; i++ {
		launchers.Add(1)
		go func() {
			defer launchers.Done()
			for j := 0; j < 300; j++ {
				svc.goTracked(func() { time.Sleep(time.Millisecond) })
			}
		}()
	}
	time.Sleep(2 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		svc.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Service.Stop hung while concurrent goTracked calls were running")
	}
	launchers.Wait()
	svc.Stop()

	var ran atomic.Bool
	svc.goTracked(func() { ran.Store(true) })
	time.Sleep(20 * time.Millisecond)
	if ran.Load() {
		t.Fatal("goTracked launched work after Stop returned")
	}

	// The wgClosed gate must reject work even while ctx is still alive, not
	// merely piggyback on the later context cancellation.
	svc2 := startNodeWithVerifyTimeout(t, "Bob", 200*time.Millisecond)
	svc2.wgMu.Lock()
	svc2.wgClosed = true
	svc2.wgMu.Unlock()
	var gateRan atomic.Bool
	svc2.goTracked(func() { gateRan.Store(true) })
	time.Sleep(20 * time.Millisecond)
	if gateRan.Load() {
		t.Fatal("goTracked accepted work after the shutdown gate closed (before ctx cancel)")
	}
	if svc2.ctx.Err() != nil {
		t.Fatal("test setup error: ctx was already canceled")
	}
}
