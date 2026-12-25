// Package identity manages the persistent self-signed Ed25519 node identity
// used both for TLS 1.3 mutual authentication inside QUIC and for signing
// discovery announcements.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	// ALPN identifies the QingChat QUIC application protocol.
	ALPN = "qingchat/1"

	identityFile = "identity.json"
)

type storedIdentity struct {
	Seed string `json:"seed"` // base64 raw 32-byte Ed25519 seed
}

// Identity is the local node's long-lived cryptographic identity.
type Identity struct {
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
	NodeID  string // hex(SHA-256(public)[:16])
	Cert    tls.Certificate
}

// DeriveNodeID returns the short stable identifier for a public key.
func DeriveNodeID(pub ed25519.PublicKey) string {
	if len(pub) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:16])
}

// EncodePublicKey encodes a public key for wire/JSON use.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.RawStdEncoding.EncodeToString(pub)
}

// DecodePublicKey decodes a wire public key and validates its length.
func DecodePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("decode public key: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid public key length")
	}
	return ed25519.PublicKey(b), nil
}

// LoadOrCreate loads the identity from dir, generating a new one on first run.
func LoadOrCreate(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	path := filepath.Join(dir, identityFile)
	var seed []byte
	if b, err := os.ReadFile(path); err == nil {
		var st storedIdentity
		if err := json.Unmarshal(b, &st); err != nil {
			return nil, fmt.Errorf("parse identity: %w", err)
		}
		seed, err = base64.RawStdEncoding.DecodeString(st.Seed)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("identity file is corrupted")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		seed = make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, fmt.Errorf("generate identity: %w", err)
		}
		st := storedIdentity{Seed: base64.RawStdEncoding.EncodeToString(seed)}
		b, _ := json.MarshalIndent(st, "", "  ")
		if err := writeFileAtomic(path, b, 0o600); err != nil {
			return nil, fmt.Errorf("save identity: %w", err)
		}
	} else {
		return nil, fmt.Errorf("read identity: %w", err)
	}

	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	nodeID := DeriveNodeID(pub)
	cert, err := makeCertificate(priv, pub, nodeID)
	if err != nil {
		return nil, err
	}
	return &Identity{Private: priv, Public: pub, NodeID: nodeID, Cert: cert}, nil
}

func makeCertificate(priv ed25519.PrivateKey, pub ed25519.PublicKey, nodeID string) (tls.Certificate, error) {
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("certificate serial: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "QingChat " + nodeID, Organization: []string{"QingChat LAN"}},
		NotBefore:             time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2055, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}, nil
}

// ParseSelfSigned checks that rawCert is a self-signed Ed25519 certificate and
// returns its public key. Certificate wall-clock validity is intentionally not
// enforced: trust comes from key pinning, and LAN machines may have bad clocks.
func ParseSelfSigned(rawCert []byte) (ed25519.PublicKey, error) {
	cert, err := x509.ParseCertificate(rawCert)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("peer certificate is not Ed25519")
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return nil, fmt.Errorf("peer certificate is not self-signed correctly: %w", err)
	}
	if cert.Subject.CommonName != "QingChat "+DeriveNodeID(pub) {
		return nil, errors.New("peer certificate common name does not match key")
	}
	return pub, nil
}

func verifyRawCerts(rawCerts [][]byte, _ [][]*x509.Certificate) error {
	if len(rawCerts) == 0 {
		return errors.New("peer did not present a certificate")
	}
	_, err := ParseSelfSigned(rawCerts[0])
	return err
}

// ServerTLSConfig returns the TLS config for the QUIC listener. Clients must
// present a self-signed Ed25519 certificate as well (mutual authentication).
func (id *Identity) ServerTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates:           []tls.Certificate{id.Cert},
		MinVersion:             tls.VersionTLS13,
		NextProtos:             []string{ALPN},
		ClientAuth:             tls.RequireAnyClientCert,
		VerifyPeerCertificate:  verifyRawCerts,
		SessionTicketsDisabled: true,
	}
}

// ClientTLSConfig returns the TLS config for dialing a peer. The peer
// certificate is verified as self-signed and its key is pinned to the node ID
// at the application layer right after the handshake.
func (id *Identity) ClientTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates:           []tls.Certificate{id.Cert},
		MinVersion:             tls.VersionTLS13,
		NextProtos:             []string{ALPN},
		ServerName:             "qingchat",
		InsecureSkipVerify:     true, // replaced by VerifyPeerCertificate + NodeID pinning
		VerifyPeerCertificate:  verifyRawCerts,
		SessionTicketsDisabled: true,
	}
}

// Sign signs msg with the node's Ed25519 private key.
func (id *Identity) Sign(msg []byte) []byte {
	return ed25519.Sign(id.Private, msg)
}

// Verify checks an Ed25519 signature.
func Verify(pub ed25519.PublicKey, msg, sig []byte) bool {
	return len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, msg, sig)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil && !os.IsPermission(err) {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	success = true
	return nil
}
