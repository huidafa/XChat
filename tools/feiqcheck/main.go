// Command feiqcheck is a small, explicit opt-in field-check helper for the
// optional Feiq/IPMsg compatibility adapter. It talks only to the target
// passed on the command line (used as the shared 「好友与网段」 list); it is
// not built into XChat and never broadcasts.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qingchat/internal/feiq"
	"qingchat/internal/model"
)

func main() {
	var (
		dataDir  = flag.String("data", "", "temporary data directory (required)")
		target   = flag.String("target", "", "single shared peer IP[:port] (required, e.g. 192.168.1.20)")
		port     = flag.Int("port", feiq.DefaultPort, "local UDP+TCP compatibility port (also the peer port unless -target carries one)")
		nickname = flag.String("nickname", "XChat联调", "nickname announced to the peer")
		text     = flag.String("text", "", "one text message to send (optional)")
		file     = flag.String("file", "", "one regular file to offer (optional)")
		wait     = flag.Duration("wait", 20*time.Second, "how long to wait for an outgoing file transfer")
		settle   = flag.Duration("settle", 1500*time.Millisecond, "pause after the first response so ANSENTRY can update the peer name")
	)
	flag.Parse()
	if strings.TrimSpace(*dataDir) == "" || strings.TrimSpace(*target) == "" {
		fmt.Fprintln(os.Stderr, "-data and -target are required; this tool only talks to the explicit target")
		os.Exit(2)
	}
	targetList := []string{strings.TrimSpace(*target)}
	peerID := peerIDForTarget(targetList[0])
	abs, err := filepath.Abs(*dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve data dir:", err)
		os.Exit(1)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	eng, err := feiq.New(feiq.Options{
		DataDir:  abs,
		Logger:   logger,
		Nickname: *nickname,
		Targets:  func() []string { return targetList },
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "new engine:", err)
		os.Exit(1)
	}
	defer eng.Stop()
	if err := eng.ApplyConfig(feiq.Config{Enabled: true, Port: *port}); err != nil {
		fmt.Fprintln(os.Stderr, "enable:", err)
		os.Exit(1)
	}
	fmt.Printf("enabled target=%s peerID=%s localPort=%d\n", targetList[0], peerID, *port)
	waitUntil(6*time.Second, func() bool {
		for _, p := range eng.Snapshot().Peers {
			if p.ID == peerID && p.Online {
				return true
			}
		}
		return false
	})
	if *settle > 0 {
		time.Sleep(*settle)
	}
	st := eng.Status()
	fmt.Printf("status: running=%v port=%d peers=%d online=%d lastError=%q\n", st.Running, st.Port, st.PeerCount, st.OnlineCount, st.LastError)
	for _, p := range eng.Snapshot().Peers {
		fmt.Printf("peer: id=%s name=%q host=%q addr=%s online=%v client=%q\n", p.ID, p.Name, p.Host, p.Addr, p.Online, p.Client)
	}

	if text != nil && strings.TrimSpace(*text) != "" {
		msg, err := eng.SendText(peerID, *text)
		if err != nil {
			fmt.Println("send text error:", err)
		} else {
			waitUntil(8*time.Second, func() bool {
				for _, m := range eng.Snapshot().Messages {
					if m.ID == msg.ID {
						return m.Status == model.TextDelivered || m.Status == model.TextFailed
					}
				}
				return true
			})
			for _, m := range eng.Snapshot().Messages {
				if m.ID == msg.ID {
					fmt.Printf("text: id=%s status=%s text=%q\n", m.ID, m.Status, m.Text)
				}
			}
		}
	}
	if file != nil && strings.TrimSpace(*file) != "" {
		msgs, err := eng.SendFiles(peerID, []string{*file})
		if err != nil {
			fmt.Println("send files error:", err)
		} else {
			fmt.Printf("file offer sent: %d message(s), waiting %s for target to pull\n", len(msgs), *wait)
			deadline := time.Now().Add(*wait)
			last := ""
			for time.Now().Before(deadline) {
				for _, m := range eng.Snapshot().Messages {
					if m.File == nil {
						continue
					}
					for _, offered := range msgs {
						if m.ID == offered.ID {
							state := fmt.Sprintf("%s bytes=%d", m.File.Status, m.File.Bytes)
							if state != last {
								fmt.Printf("file: status=%s bytes=%d/%d error=%q\n", m.File.Status, m.File.Bytes, m.File.Size, m.File.Error)
								last = state
							}
							if m.File.Status == model.FileDone || m.File.Status == model.FileFailed {
								deadline = time.Now()
							}
						}
					}
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
	}
	st = eng.Status()
	fmt.Printf("final: running=%v peers=%d online=%d lastError=%q\n", st.Running, st.PeerCount, st.OnlineCount, st.LastError)
}

// peerIDForTarget derives the adapter peer id ("feiq:<IPv4>") from the same
// "IP" or "IP:port" form accepted by Options.Targets.
func peerIDForTarget(target string) string {
	host := strings.TrimSpace(target)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			host = v4.String()
		}
	}
	return feiq.PeerIDPrefix + host
}

func waitUntil(max time.Duration, ok func() bool) {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
