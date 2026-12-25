// Package feiq implements an optional, strictly unicast FeiQ/IPMsg
// compatibility channel for XChat.
//
// The adapter is deliberately isolated from XChat's own QUIC core: it keeps
// its configuration, history and temporary parts under <DataDir>/feiq-compat,
// communicates only with the IP addresses/ranges shared with XChat's
// 「好友与网段」 settings (supplied through Options.Targets), and exposes a
// small snapshot/action API for the UI. It never broadcasts, multicasts or
// scans addresses outside that list.
package feiq

import (
	"log/slog"

	"qingchat/internal/model"
)

// Public identifiers and defaults fixed by the UI contract.
const (
	DefaultPort  = 1425
	PeerIDPrefix = "feiq:"
	MsgIDPrefix  = "feiqm-"
)

// Presentation defaults.
const (
	// DefaultPeerName is shown for a peer entry whose IP could not be
	// determined (only possible for malformed history).
	DefaultPeerName = "飞秋用户"
	// FallbackNickname is used when no nickname was configured and the OS user
	// name is unavailable.
	FallbackNickname = "XChat"
)

const (
	selfID = PeerIDPrefix + "self"
)

// Config is the persisted adapter configuration. Enabled defaults to false and
// Port is the local UDP+TCP compatibility port (default 1425), which is also
// the port used to reach the shared 「好友与网段」 peers unless a target entry
// carries its own explicit port.
type Config struct {
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
}

// Peer describes one discovered FeiQ/IPMsg peer. Client is "feiq" (lbt6
// version field), "ipmsg" (standard version field) or "" before any packet was
// received.
type Peer struct {
	ID       string
	Name     string
	Host     string
	Addr     string
	LastSeen int64
	Online   bool
	Client   string
}

// Status is a point-in-time view of the adapter.
type Status struct {
	Enabled     bool
	Running     bool
	Port        int
	LastError   string
	PeerCount   int
	OnlineCount int
}

// Snapshot is the consistent view consumed by the UI.
type Snapshot struct {
	Status   Status
	Peers    []Peer
	Messages []*model.ChatMessage
}

// Options configures a new Engine.
//
// DataDir is the XChat data directory; the adapter uses <DataDir>/feiq-compat.
// Logger is optional (slog.Default() is used when nil). MAC may be a 12 hex
// digit or colon/dash separated MAC for the advertised lbt6 version field; it
// is detected from a local interface when empty. Nickname is the XChat user
// nickname used in the User header field and in BR_ENTRY/ANSENTRY extras; when
// empty, a nickname saved through SetNickname is used, then the OS user name,
// then "XChat".
//
// Targets returns the candidate peers shared with XChat's 「好友与网段」
// entries as IPv4 literals, optionally with an explicit ":port". Entries
// without a port use the adapter's configured Port. It may be nil (no peers
// can be discovered) and is called periodically while running, never under an
// internal lock.
type Options struct {
	DataDir  string
	Logger   *slog.Logger
	MAC      string
	Nickname string
	Targets  func() []string

	// AutoAcceptFiles mirrors XChat's 「自动接收文件」 setting: it returns
	// (autoAccept, downloadDir). When autoAccept is true and downloadDir is
	// non-empty, incoming FeiQ file offers are accepted and downloaded
	// immediately; otherwise they stay pending_accept until the user clicks
	// 接收. downloadDir is also where completed incoming FeiQ images/screenshots
	// are saved (falling back to the adapter's private images dir only when the
	// provider is nil or returns a blank directory). It is called without
	// holding any internal lock.
	AutoAcceptFiles func() (bool, string)
}

// DefaultConfig returns the shipped defaults (disabled, port 1425).
func DefaultConfig() Config {
	return Config{Enabled: false, Port: DefaultPort}
}

func defaultConfig() Config { return DefaultConfig() }
