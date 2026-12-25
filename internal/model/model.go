// Package model contains the data types shared by the network core, the
// persistent store and the Windows UI.
package model

import "strings"

// Message directions.
const (
	DirectionOut = "out"
	DirectionIn  = "in"
)

// Message kinds.
const (
	KindText = "text"
	KindFile = "file"
)

// Text message delivery states.
const (
	TextPending   = "pending"
	TextDelivered = "delivered"
	TextRead      = "read"
	TextFailed    = "failed"
)

// File transfer states. Outgoing and incoming messages share the status field;
// some states are only meaningful on one side.
const (
	FilePreparing     = "preparing"      // sender: hashing/preparing the local file
	FileWaiting       = "waiting"        // sender: waiting for peer online / a retry
	FileOffering      = "offering"       // sender: offer sent, waiting for accept
	FileTransferring  = "transferring"   // sender: streaming bytes
	FileVerifying     = "verifying"      // sender: bytes sent, waiting for receiver confirmation
	FilePendingAccept = "pending_accept" // receiver: manual accept required
	FileAccepted      = "accepted"       // receiver: user accepted, waiting for peer to offer
	FileReceiving     = "receiving"      // receiver: actively receiving
	FileWaitingData   = "waiting_data"   // receiver: accepted, waiting for sender to resume
	FileDone          = "done"
	FileFailed        = "failed"
	FileCancelled     = "cancelled"
)

// FileInfo describes a file attached to a chat message.
type FileInfo struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256,omitempty"`
	SourcePath string `json:"source_path,omitempty"` // sender's local file
	SavedPath  string `json:"saved_path,omitempty"`  // receiver's completed file
	Status     string `json:"status"`
	Bytes      int64  `json:"bytes,omitempty"` // current progress in bytes
	Error      string `json:"error,omitempty"`
	ModTime    int64  `json:"mod_time,omitempty"` // milliseconds since Unix epoch
}

// ChatMessage is one entry in a conversation with a peer.
type ChatMessage struct {
	ID        string    `json:"id"`
	PeerID    string    `json:"peer_id"`
	SenderID  string    `json:"sender_id"`
	Direction string    `json:"direction"`
	Kind      string    `json:"kind"`
	Text      string    `json:"text,omitempty"`
	File      *FileInfo `json:"file,omitempty"`
	Timestamp int64     `json:"ts"` // milliseconds since Unix epoch
	Status    string    `json:"status,omitempty"`
	Read      bool      `json:"read,omitempty"`
	// Recalled marks a delivered message that was withdrawn by its sender.
	// The original text and file metadata are erased from memory and from the
	// compacted history log; only this tombstone remains in the conversation.
	Recalled bool `json:"recalled,omitempty"`
}

// Clone returns a deep copy of the message.
func (m *ChatMessage) Clone() *ChatMessage {
	if m == nil {
		return nil
	}
	c := *m
	if m.File != nil {
		f := *m.File
		c.File = &f
	}
	return &c
}

// Peer is a permanently remembered contact.
type Peer struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key,omitempty"` // base64 raw Ed25519 public key
	Addr      string `json:"addr,omitempty"`       // last known QUIC endpoint (ip:port)
	LastSeen  int64  `json:"last_seen,omitempty"`  // milliseconds since Unix epoch
}

// Config is the persisted application configuration.
type Config struct {
	Name string `json:"name"`
	// NicknameSet records that the user explicitly chose a nickname (first-run
	// setup or 个人资料). It is separate from Name because a fresh install
	// starts with the computer name as a placeholder and must still prompt.
	NicknameSet     bool     `json:"nickname_set,omitempty"`
	Seeds           []string `json:"seeds"`
	AutoAcceptFiles bool     `json:"auto_accept_files"`
	DownloadDir     string   `json:"download_dir"`
	QUICPort        int      `json:"quic_port"`
	DiscoveryPort   int      `json:"discovery_port"`
	Theme           string   `json:"theme"`
	// StartupDefaultApplied records that launch-at-startup has either been
	// enabled by the first-run default or explicitly saved by the user in
	// Settings. Once true, later launches never turn the Run entry back on.
	StartupDefaultApplied bool `json:"startup_default_applied,omitempty"`
}

// UI colour themes. Unknown or empty values normalize to the dark theme.
const (
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// NormalizeTheme maps arbitrary input onto the supported theme identifiers.
func NormalizeTheme(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case ThemeLight:
		return ThemeLight
	default:
		return ThemeDark
	}
}

// Default ports used by XChat.
const (
	DefaultQUICPort      = 24256
	DefaultDiscoveryPort = 24255
)
