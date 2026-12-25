// Package protocol defines the QingChat wire format: length-prefixed JSON
// frames for control and discovery messages plus signed UDP announcements.
package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// AppID identifies the application protocol.
	AppID = "qingchat/1"
	// Version is the control protocol version.
	Version = 1

	// DefaultQUICPort is the UDP port used for QUIC.
	DefaultQUICPort = 24256
	// DefaultDiscoveryPort is the UDP port used for LAN announcements.
	DefaultDiscoveryPort = 24255

	// MaxControlFrame is the maximum size of a single JSON control frame.
	MaxControlFrame = 4 << 20
	// MaxTextRunes limits chat message text length.
	MaxTextRunes = 32 * 1024
)

// Control message types carried on the persistent bidirectional stream.
const (
	TypeHello      = "hello"
	TypeHelloAck   = "hello_ack"
	TypeText       = "text"
	TypeAck        = "ack"
	TypeRead       = "read"
	TypePeers      = "peers"
	TypeProfile    = "profile"
	TypeFileOffer  = "file_offer"
	TypeFileAccept = "file_accept"
	TypeFileReject = "file_reject"
	TypeFileData   = "file_data"
	TypeFileDone   = "file_done"
	TypeFileCancel = "file_cancel"

	// Message recall (withdraw a message already delivered to the peer).
	// TypeRecall is sent by the original sender with MsgID; the receiver
	// replaces its copy with a tombstone and answers TypeRecallAck with the
	// same MsgID and OK=true. Unknown types are ignored by older builds.
	TypeRecall    = "recall"
	TypeRecallAck = "recall_ack"

	// Mutual bidirectional message-path probe. MsgID carries a random token.
	// A connection becomes a contact (and Online) only after we receive a pong
	// matching the token we sent, proving both our->peer and peer->our delivery.
	// Older builds ignore unknown frame types and therefore never complete
	// this verification.
	TypePing = "ping"
	TypePong = "pong"
)

// Envelope is the JSON control frame. Unused fields are omitted so that the
// same type serves all control messages and the file-stream header.
type Envelope struct {
	Type string `json:"t"`

	// Handshake and profile.
	Proto    int    `json:"proto,omitempty"`
	NodeID   string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	QUICPort int    `json:"port,omitempty"`

	// Chat text and receipts.
	MsgID string   `json:"mid,omitempty"` // text or ping/pong token
	Text  string   `json:"text,omitempty"`
	TS    int64    `json:"ts,omitempty"`
	IDs   []string `json:"ids,omitempty"`

	// Peer exchange.
	Peers []PeerRecord `json:"peers,omitempty"`

	// File transfer.
	TransferID  string `json:"fid,omitempty"`
	FileName    string `json:"fname,omitempty"`
	FileSize    int64  `json:"fsize,omitempty"`
	FileModTime int64  `json:"fmtime,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Offset      int64  `json:"offset,omitempty"`
	OK          bool   `json:"ok,omitempty"`
	Error       string `json:"err,omitempty"`
}

// PeerRecord is an address record exchanged by connected peers.
type PeerRecord struct {
	NodeID    string `json:"id"`
	Name      string `json:"name,omitempty"`
	PublicKey string `json:"pk,omitempty"`
	Addr      string `json:"addr"` // ip:port of the peer's QUIC listener
	LastSeen  int64  `json:"seen,omitempty"`
}

// Announcement is the signed UDP discovery beacon.
type Announcement struct {
	App       string `json:"app"`
	NodeID    string `json:"id"`
	PublicKey string `json:"pk"`
	Name      string `json:"name"`
	QUICPort  int    `json:"port"`
	Timestamp int64  `json:"ts"`
	Nonce     string `json:"nonce"`
	Reply     bool   `json:"reply,omitempty"`
	Leave     bool   `json:"leave,omitempty"`
	Sig       string `json:"sig,omitempty"`
}

const announcementPrefix = "qingchat-announce-v1\n"

// SigningBytes returns the canonical bytes covered by the announcement
// signature. The Sig field is cleared before marshalling.
func (a *Announcement) SigningBytes() ([]byte, error) {
	cp := *a
	cp.Sig = ""
	body, err := json.Marshal(&cp)
	if err != nil {
		return nil, err
	}
	return append([]byte(announcementPrefix), body...), nil
}

// WriteFrame writes one length-prefixed JSON frame.
func WriteFrame(w io.Writer, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal frame: %w", err)
	}
	if len(body) > MaxControlFrame {
		return fmt.Errorf("frame too large: %d", len(body))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	return nil
}

// ReadFrame reads one length-prefixed JSON frame into v.
func ReadFrame(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > MaxControlFrame {
		return fmt.Errorf("invalid frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	if err := json.Unmarshal(buf, v); err != nil {
		return fmt.Errorf("decode frame: %w", err)
	}
	return nil
}

// ReadFrameWithLimit is like ReadFrame but caps the frame to limit bytes. It
// is used for the first frame of a data stream so a peer cannot make the
// receiver allocate MaxControlFrame memory for a tiny header.
func ReadFrameWithLimit(r io.Reader, v any, limit uint32) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > limit {
		return fmt.Errorf("invalid frame length %d (limit %d)", n, limit)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	if err := json.Unmarshal(buf, v); err != nil {
		return fmt.Errorf("decode frame: %w", err)
	}
	return nil
}

// WithinTimestampWindow checks a millisecond timestamp against now with a
// generous window that tolerates unsynchronized LAN clocks.
func WithinTimestampWindow(ts, now int64, window time.Duration) bool {
	if ts <= 0 {
		return false
	}
	d := now - ts
	if d < 0 {
		d = -d
	}
	return d <= window.Milliseconds()
}

// Sentinel errors used by protocol validation.
var (
	ErrFrameTooLarge = errors.New("frame too large")
)
