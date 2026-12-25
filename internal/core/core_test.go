package core

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qingchat/internal/model"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freeUDPPort: %v", err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	_ = c.Close()
	return port
}

type testNode struct {
	t    *testing.T
	svc  *Service
	dir  string
	port int
	name string
}

func newTestNode(t *testing.T, name string, port int, seeds []string, autoAccept bool) *testNode {
	t.Helper()
	dir := t.TempDir()
	svc, err := NewService(Options{DataDir: dir, QUICPort: port, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("NewService(%s): %v", name, err)
	}
	downloads := filepath.Join(dir, "downloads")
	if err := svc.UpdateSettings(name, autoAccept, downloads, seeds); err != nil {
		t.Fatalf("UpdateSettings(%s): %v", name, err)
	}
	if err := svc.Start(); err != nil {
		t.Fatalf("Start(%s): %v", name, err)
	}
	n := &testNode{t: t, svc: svc, dir: dir, port: port, name: name}
	t.Cleanup(func() { svc.Stop() })
	return n
}

func restartTestNode(t *testing.T, n *testNode) *testNode {
	t.Helper()
	n.svc.Stop()
	svc, err := NewService(Options{DataDir: n.dir, QUICPort: n.port, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatalf("restart NewService(%s): %v", n.name, err)
	}
	if err := svc.Start(); err != nil {
		t.Fatalf("restart Start(%s): %v", n.name, err)
	}
	nn := &testNode{t: t, svc: svc, dir: n.dir, port: n.port, name: n.name}
	t.Cleanup(func() { svc.Stop() })
	return nn
}

func waitFor(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", desc)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (n *testNode) peer(id string) PeerView {
	for _, p := range n.svc.Peers() {
		if p.ID == id {
			return p
		}
	}
	return PeerView{}
}

func (n *testNode) online(id string) bool {
	return n.peer(id).Online
}

func (n *testNode) msg(id string) *model.ChatMessage {
	m, _ := n.svc.store.Message(id)
	return m
}

func waitOnline(t *testing.T, a, b *testNode) {
	t.Helper()
	aID, bID := a.svc.id.NodeID, b.svc.id.NodeID
	waitFor(t, 8*time.Second, a.name+" sees "+b.name+" online", func() bool { return a.online(bID) })
	waitFor(t, 8*time.Second, b.name+" sees "+a.name+" online", func() bool { return b.online(aID) })
}

func TestTextDeliveryReadReceiptsAndPersistence(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)

	if got := a.peer(b.svc.id.NodeID).Name; got != "Bob" {
		t.Fatalf("A sees B name %q, want Bob", got)
	}
	if got := b.peer(a.svc.id.NodeID).Name; got != "Alice" {
		t.Fatalf("B sees A name %q, want Alice", got)
	}

	sent, err := a.svc.SendText(b.svc.id.NodeID, "你好，Bob！")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Bob receives text", func() bool {
		m := b.msg(sent.ID)
		return m != nil && m.Text == "你好，Bob！" && m.Direction == model.DirectionIn
	})
	waitFor(t, 5*time.Second, "Alice sees delivered", func() bool {
		m := a.msg(sent.ID)
		return m != nil && m.Status == model.TextDelivered
	})
	if m := b.msg(sent.ID); m == nil || m.Read {
		t.Fatalf("incoming message should start unread")
	}

	b.svc.MarkRead(a.svc.id.NodeID)
	waitFor(t, 5*time.Second, "Alice sees read receipt", func() bool {
		m := a.msg(sent.ID)
		return m != nil && m.Status == model.TextRead
	})
	if m := b.msg(sent.ID); m == nil || !m.Read {
		t.Fatalf("Bob's message should be marked read")
	}

	reply, err := b.svc.SendText(a.svc.id.NodeID, "收到，Alice")
	if err != nil {
		t.Fatalf("reply SendText: %v", err)
	}
	waitFor(t, 5*time.Second, "Alice receives reply", func() bool { return a.msg(reply.ID) != nil })
	waitFor(t, 5*time.Second, "Bob reply delivered", func() bool {
		m := b.msg(reply.ID)
		return m != nil && m.Status == model.TextDelivered
	})

	// Offline queueing: stop Bob, send text, then restart Bob and nudge A.
	b.svc.Stop()
	time.Sleep(250 * time.Millisecond)
	offline, err := a.svc.SendText(b.svc.id.NodeID, "离线消息")
	if err != nil {
		t.Fatalf("offline SendText: %v", err)
	}
	if m := a.msg(offline.ID); m == nil || m.Status != model.TextPending {
		t.Fatalf("offline message should be pending, got %+v", m)
	}
	b = restartTestNode(t, b)
	a.svc.triggerDialNow(b.peer(a.svc.id.NodeID).Addr)
	if !a.online(b.svc.id.NodeID) {
		waitOnline(t, a, b)
	}
	waitFor(t, 8*time.Second, "offline text delivered after reconnect", func() bool {
		return b.msg(offline.ID) != nil && a.msg(offline.ID) != nil && a.msg(offline.ID).Status == model.TextDelivered
	})

	// Restart Alice; history and contacts must persist.
	a = restartTestNode(t, a)
	if m := a.msg(sent.ID); m == nil || m.Text != "你好，Bob！" || m.Status != model.TextRead {
		t.Fatalf("history not persisted across restart: %+v", m)
	}
	if p := a.peer(b.svc.id.NodeID); p.Name != "Bob" || p.PublicKey == "" {
		t.Fatalf("contact not persisted across restart: %+v", p)
	}
	if len(a.svc.Snapshot().Messages) < 3 {
		t.Fatalf("expected at least 3 persisted messages")
	}
}

func TestPeerExchangeAcrossSeedChain(t *testing.T) {
	portA, portB, portC := freeUDPPort(t), freeUDPPort(t), freeUDPPort(t)
	c := newTestNode(t, "Carol", portC, nil, true)
	b := newTestNode(t, "Bob", portB, []string{net.JoinHostPort("127.0.0.1", itoa(portC))}, true)
	waitOnline(t, b, c)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)
	// Alice only knows Bob from config. PEX must teach her about Carol.
	waitFor(t, 12*time.Second, "Alice discovers Carol through PEX", func() bool {
		return a.online(c.svc.id.NodeID)
	})
	waitFor(t, 12*time.Second, "Carol connects back to Alice", func() bool {
		return c.online(a.svc.id.NodeID)
	})
	m, err := a.svc.SendText(c.svc.id.NodeID, "跨种子直连")
	if err != nil {
		t.Fatalf("SendText to PEX peer: %v", err)
	}
	waitFor(t, 5*time.Second, "Carol receives PEX direct message", func() bool { return c.msg(m.ID) != nil })
	waitFor(t, 5*time.Second, "message delivered", func() bool {
		x := a.msg(m.ID)
		return x != nil && x.Status == model.TextDelivered
	})
}

func TestSignedDiscoveryAnnouncement(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	a := newTestNode(t, "Alice", portA, nil, true)
	dirB := t.TempDir()
	b, err := NewService(Options{DataDir: dirB, QUICPort: portB, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err := b.UpdateSettings("Bob", true, filepath.Join(dirB, "dl"), nil); err != nil {
		t.Fatal(err)
	}
	_, raw, err := b.buildAnnouncement(false, false)
	if err != nil {
		t.Fatalf("buildAnnouncement: %v", err)
	}
	src := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
	a.svc.handleAnnouncement(raw, src)
	// A signed beacon from an unknown node produces only a short-lived dial
	// hint, never an immediate offline contact row: the contact is added only
	// after QUIC connects and the mutual ping/pong probe succeeds. (b is not
	// listening here, so the dial cannot succeed and no contact may appear.)
	if _, ok := a.svc.store.Contact(b.id.NodeID); ok {
		t.Fatalf("announcement without bidirectional verification wrote a contact")
	}
	a.svc.mu.Lock()
	_, hinted := a.svc.pexHints[net.JoinHostPort("127.0.0.1", itoa(portB))]
	a.svc.mu.Unlock()
	if !hinted {
		t.Fatal("valid announcement did not produce a dial hint")
	}

	// Tampering with the signed payload must be rejected.
	tampered := bytes.Replace(raw, []byte(`"name":"Bob"`), []byte(`"name":"Eve"`), 1)
	if bytes.Equal(tampered, raw) {
		t.Fatal("tamper replacement did not match")
	}
	dirC := t.TempDir()
	c, err := NewService(Options{DataDir: dirC, QUICPort: freeUDPPort(t), DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	c.handleAnnouncement(tampered, src)
	if len(c.Peers()) != 0 {
		t.Fatalf("tampered announcement was accepted: %+v", c.Peers())
	}
	c.mu.Lock()
	_, tamperedHinted := c.pexHints[net.JoinHostPort("127.0.0.1", itoa(portB))]
	c.mu.Unlock()
	if tamperedHinted {
		t.Fatal("tampered announcement produced a dial hint")
	}
}

func TestLiveDiscoveryUDPTriggersDial(t *testing.T) {
	quicA, quicB, discoveryPort := freeUDPPort(t), freeUDPPort(t), freeUDPPort(t)
	dirA, dirB := t.TempDir(), t.TempDir()
	a, err := NewService(Options{DataDir: dirA, QUICPort: quicA, DiscoveryPort: discoveryPort, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.UpdateSettings("Alice", true, filepath.Join(dirA, "dl"), nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(); err != nil {
		t.Fatalf("start discovery-enabled node: %v", err)
	}
	t.Cleanup(a.Stop)

	b, err := NewService(Options{DataDir: dirB, QUICPort: quicB, DisableDiscovery: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.UpdateSettings("Bob", true, filepath.Join(dirB, "dl"), nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Stop)

	// Deliver Bob's signed announcement to Alice's real UDP discovery socket.
	_, raw, err := b.buildAnnouncement(false, false)
	if err != nil {
		t.Fatalf("buildAnnouncement: %v", err)
	}
	u, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: discoveryPort})
	if err != nil {
		t.Fatalf("dial discovery socket: %v", err)
	}
	defer u.Close()
	if _, err := u.Write(raw); err != nil {
		t.Fatalf("send discovery datagram: %v", err)
	}
	waitFor(t, 8*time.Second, "Alice discovers Bob over UDP and connects", func() bool {
		p := a.peersView(b.id.NodeID)
		return p.Online && p.Name == "Bob" && p.Addr == net.JoinHostPort("127.0.0.1", itoa(quicB))
	})
	waitFor(t, 8*time.Second, "Bob sees Alice online", func() bool {
		return b.peersView(a.id.NodeID).Online
	})
}

func (s *Service) peersView(id string) PeerView {
	for _, p := range s.Peers() {
		if p.ID == id {
			return p
		}
	}
	return PeerView{}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func waitFileDone(t *testing.T, sender, receiver *testNode, id string, timeout time.Duration) (out, in *model.ChatMessage) {
	t.Helper()
	waitFor(t, timeout, "sender file done", func() bool {
		m := sender.msg(id)
		return m != nil && m.File != nil && m.File.Status == model.FileDone
	})
	waitFor(t, timeout, "receiver file done", func() bool {
		m := receiver.msg(id)
		return m != nil && m.File != nil && m.File.Status == model.FileDone && m.File.SavedPath != ""
	})
	return sender.msg(id), receiver.msg(id)
}

func TestFileTransferWithResumeAndManualAccept(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)

	// 1) Normal multi-megabyte transfer.
	data := make([]byte, 3<<20+12345)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "报告 2026.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	wantSHA := sha256File(t, src)
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	if len(created) != 1 {
		t.Fatalf("expected 1 message, got %d", len(created))
	}
	id := created[0].ID
	out, in := waitFileDone(t, a, b, id, 20*time.Second)
	if out.File.Bytes != int64(len(data)) || in.File.Bytes != int64(len(data)) {
		t.Fatalf("progress not complete: out=%d in=%d", out.File.Bytes, in.File.Bytes)
	}
	if in.File.Name != "报告 2026.bin" {
		t.Fatalf("received name = %q", in.File.Name)
	}
	got, err := os.ReadFile(in.File.SavedPath)
	if err != nil {
		t.Fatalf("read received file: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("received content differs")
	}
	if sha256File(t, in.File.SavedPath) != wantSHA {
		t.Fatalf("received sha mismatch")
	}

	// 2) Resume from an existing partial file.
	resumeData := make([]byte, 5<<20+777)
	if _, err := rand.Read(resumeData); err != nil {
		t.Fatal(err)
	}
	resumeSrc := filepath.Join(t.TempDir(), "resume-me.bin")
	if err := os.WriteFile(resumeSrc, resumeData, 0o600); err != nil {
		t.Fatal(err)
	}
	resumeSHA := sha256File(t, resumeSrc)
	resumeID := newID()
	prefix := resumeData[:1<<20+333]
	partPath := b.svc.partPath(resumeID)
	if err := os.MkdirAll(filepath.Dir(partPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partPath, prefix, 0o600); err != nil {
		t.Fatal(err)
	}
	resumeMsg := &model.ChatMessage{
		ID: resumeID, PeerID: b.svc.id.NodeID, SenderID: a.svc.id.NodeID, Direction: model.DirectionOut, Kind: model.KindFile,
		Timestamp: time.Now().UnixMilli(),
		File:      &model.FileInfo{Name: "resume-me.bin", Size: int64(len(resumeData)), SHA256: resumeSHA, SourcePath: resumeSrc, Status: model.FileWaiting, ModTime: time.Now().UnixMilli()},
	}
	if err := a.svc.store.PutMessage(resumeMsg, true); err != nil {
		t.Fatal(err)
	}
	a.svc.maybeOfferFile(resumeID)
	out, in = waitFileDone(t, a, b, resumeID, 20*time.Second)
	gotResume, err := os.ReadFile(in.File.SavedPath)
	if err != nil {
		t.Fatalf("read resumed file: %v", err)
	}
	if !bytes.Equal(gotResume, resumeData) {
		t.Fatalf("resumed content differs")
	}
	if out.File.SHA256 != resumeSHA || in.File.SHA256 != resumeSHA {
		t.Fatalf("sha fields mismatch")
	}
	if _, err := os.Stat(partPath); !os.IsNotExist(err) {
		t.Fatalf("partial file should be removed after completion, err=%v", err)
	}

	// 3) Manual acceptance mode.
	if err := b.svc.UpdateSettings("Bob", false, filepath.Join(b.dir, "downloads"), nil); err != nil {
		t.Fatal(err)
	}
	small := []byte("small file for manual accept")
	smallPath := filepath.Join(t.TempDir(), "manual.txt")
	if err := os.WriteFile(smallPath, small, 0o600); err != nil {
		t.Fatal(err)
	}
	created, err = a.svc.SendFiles(b.svc.id.NodeID, []string{smallPath})
	if err != nil {
		t.Fatal(err)
	}
	manualID := created[0].ID
	waitFor(t, 8*time.Second, "receiver pending accept", func() bool {
		m := b.msg(manualID)
		return m != nil && m.File != nil && m.File.Status == model.FilePendingAccept
	})
	if out := a.msg(manualID); out == nil || out.File.Status != model.FileOffering {
		t.Fatalf("sender should be offering while receiver has not accepted: %+v", out)
	}
	if err := b.svc.AcceptFile(manualID); err != nil {
		t.Fatalf("AcceptFile: %v", err)
	}
	_, in = waitFileDone(t, a, b, manualID, 15*time.Second)
	gotSmall, err := os.ReadFile(in.File.SavedPath)
	if err != nil || !bytes.Equal(gotSmall, small) {
		t.Fatalf("manual accepted file content mismatch: %v", err)
	}
}

func TestFileTransferInterruptedAndResumed(t *testing.T) {
	portA, portB := freeUDPPort(t), freeUDPPort(t)
	b := newTestNode(t, "Bob", portB, nil, true)
	a := newTestNode(t, "Alice", portA, []string{net.JoinHostPort("127.0.0.1", itoa(portB))}, true)
	waitOnline(t, a, b)

	data := make([]byte, 8<<20+4321)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "interrupt-me.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	wantSHA := sha256File(t, src)

	// Slow the sender slightly so the test can cut the connection mid-stream.
	a.svc.testChunkDelay = 25 * time.Millisecond
	created, err := a.svc.SendFiles(b.svc.id.NodeID, []string{src})
	if err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	id := created[0].ID
	waitFor(t, 10*time.Second, "transfer to be in progress", func() bool {
		m := a.msg(id)
		return m != nil && m.File != nil && m.File.Status == model.FileTransferring && m.File.Bytes > 0 && m.File.Bytes < m.File.Size
	})

	// Drop the QUIC connection while bytes are in flight.
	pc := a.svc.getConn(b.svc.id.NodeID)
	if pc == nil {
		t.Fatal("expected an active connection to Bob")
	}
	pc.close()
	waitFor(t, 10*time.Second, "sender marks transfer as waiting after disconnect", func() bool {
		m := a.msg(id)
		return m != nil && m.File != nil && (m.File.Status == model.FileWaiting || m.File.Status == model.FileDone)
	})
	waitFor(t, 15*time.Second, "peers reconnect after interruption", func() bool {
		return a.online(b.svc.id.NodeID) && b.online(a.svc.id.NodeID)
	})
	a.svc.testChunkDelay = 0

	out, in := waitFileDone(t, a, b, id, 30*time.Second)
	if out.File.SHA256 != wantSHA || in.File.SHA256 != wantSHA {
		t.Fatalf("SHA-256 metadata mismatch after resume")
	}
	if in.File.Bytes != int64(len(data)) || out.File.Bytes != int64(len(data)) {
		t.Fatalf("final progress mismatch: out=%d in=%d want=%d", out.File.Bytes, in.File.Bytes, len(data))
	}
	got, err := os.ReadFile(in.File.SavedPath)
	if err != nil {
		t.Fatalf("read resumed output: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("resumed file content differs from source")
	}
	if sha256File(t, in.File.SavedPath) != wantSHA {
		t.Fatalf("resumed file SHA-256 differs from source")
	}
	// The partial file must be cleaned up after successful finalization.
	if _, err := os.Stat(b.svc.partPath(id)); !os.IsNotExist(err) {
		t.Fatalf("partial file still exists after resume completed: %v", err)
	}
}
