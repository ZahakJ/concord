package pages

// Codes and their proofs, from Khwarizmi's branch social-1215
// (internal/pages/code.go, 09651340), kept as SOCIAL §3.7 and §11.2 say: the
// code as the only way in, used once, with "met" for a code shown in person.
// Changed: the challenge size is ChallengeSize (NonceSize is the seal's).

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/compactcode"
)

// A code is what one person shows another to connect: a one-time secret and
// how to reach the device that minted it. Scanned from a screen, tapped across
// by NFC, or sent as a link, it is the same string.

// SecretSize is the length of a code's secret: 128 bits, used once.
const SecretSize = 16

// codePrefix marks the format, so a code is never mistaken for an invite or a
// device-link code (which carry their own prefixes).
const codePrefix = "CP1"

// Mode is how a code is meant to be handed over.
type Mode byte

const (
	// ModeMeet is shown in person. It lives for two minutes, and redeeming it
	// marks both people as having met: each has proof the other's key belongs
	// to the person in front of them.
	ModeMeet Mode = 1
	// ModeLink is sent over some other channel. It lives for a day and leaves
	// both sides "not met", because nothing shows who was at the other end of
	// that channel.
	ModeLink Mode = 2
)

// TTL is how long a code of this mode can be redeemed.
func (m Mode) TTL() time.Duration {
	if m == ModeMeet {
		return 2 * time.Minute
	}
	return 24 * time.Hour
}

func (m Mode) valid() bool { return m == ModeMeet || m == ModeLink }

// skew is how far a scanner lets its own clock disagree with the issuer's
// before calling a code expired without asking. The issuer's clock decides;
// this only spares a pointless dial for a code that is long dead.
const skew = 10 * time.Minute

// Code is a decoded code.
type Code struct {
	Mode      Mode
	Secret    []byte
	PeerID    string   // the issuing device
	Addrs     []string // where to dial it
	Bootstrap []string // rendezvous nodes, for the relayed path
	CreatedAt int64    // unix seconds, by the issuer's clock
}

var (
	ErrCodeBad     = errors.New("pages: that is not a valid code")
	ErrCodeExpired = errors.New("pages: that code has expired")
	ErrCodeUsed    = errors.New("pages: that code has already been used")
)

// NewCode mints a code for a device reachable at addrs.
func NewCode(mode Mode, peerID string, addrs, bootstrap []string, now time.Time) (*Code, error) {
	if !mode.valid() {
		return nil, errors.New("pages: unknown code mode")
	}
	secret := make([]byte, SecretSize)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return &Code{Mode: mode, Secret: secret, PeerID: peerID, Addrs: addrs, Bootstrap: bootstrap, CreatedAt: now.Unix()}, nil
}

// Encode renders the code as a short string, laid out like the other codes in
// this codebase: binary peer id and addresses, relay paths left out and derived
// again from the rendezvous list on the other side.
func (c *Code) Encode() string {
	boot := compactcode.DedupeCap(c.Bootstrap, compactcode.MaxAddrs)
	kept, circuits := compactcode.ElideCircuits(c.Addrs, boot)
	addrs := compactcode.DedupeCap(compactcode.RankAddrs(kept), compactcode.MaxAddrs)
	b := make([]byte, 0, 192)
	b = append(b, byte(c.Mode))
	b = append(b, c.Secret...)
	b = compactcode.AppendPeerID(b, c.PeerID)
	b = binary.AppendUvarint(b, uint64(c.CreatedAt))
	b = compactcode.AppendAddrs(b, addrs)
	b = compactcode.AppendAddrs(b, boot)
	b = binary.AppendUvarint(b, circuits)
	return codePrefix + base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCode parses a code. One that is clearly past its life is refused here;
// one that is merely close is left for the issuer to judge.
func DecodeCode(s string, now time.Time) (*Code, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), codePrefix)
	if !ok {
		return nil, ErrCodeBad
	}
	raw, err := decodeB64(rest)
	if err != nil {
		return nil, ErrCodeBad
	}
	r := compactcode.NewReader(raw)
	c := &Code{}
	c.Mode = Mode(r.Byte())
	c.Secret = r.Take(SecretSize)
	c.PeerID = r.PeerID()
	c.CreatedAt = int64(r.Uvarint())
	c.Addrs = r.Addrs()
	c.Bootstrap = r.Addrs()
	circuits := r.Uvarint()
	if r.Err() != nil || r.More() || !c.Mode.valid() || len(c.Secret) != SecretSize || c.PeerID == "" {
		return nil, ErrCodeBad
	}
	c.Addrs = compactcode.RestoreCircuits(c.Addrs, c.Bootstrap, circuits)
	made := time.Unix(c.CreatedAt, 0)
	if made.After(now.Add(skew)) {
		return nil, ErrCodeBad // made in the future: it would never expire
	}
	if now.After(made.Add(c.Mode.TTL() + skew)) {
		return nil, ErrCodeExpired
	}
	return c, nil
}

// KID names a code without giving its secret away, so the device that minted
// it can find which one a scanner means.
func KID(secret []byte) []byte {
	sum := sha256.Sum256(append([]byte("concord-page-code-id\x00"), secret...))
	return sum[:8]
}

// The two sides prove they hold the secret under different labels, so one
// side's proof can never be played back as the other's.
const (
	roleIssuer  = "concord-page-issuer"
	roleScanner = "concord-page-scanner"
)

// proof is an HMAC under the code's secret over a role and a list of parts,
// each length-prefixed so no two different lists produce the same input.
func proof(secret []byte, role string, parts ...[]byte) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(role))
	m.Write([]byte{0})
	var n [4]byte
	for _, p := range parts {
		binary.BigEndian.PutUint32(n[:], uint32(len(p)))
		m.Write(n[:])
		m.Write(p)
	}
	return m.Sum(nil)
}

// IssuerProof is what the minting device answers a scanner's challenge with.
// It covers the code's mode, both nonces and both device ids, so it is good
// for this one exchange between these two devices and nothing else. The mode
// is the issuer's own record of what it minted, so a scanner that decoded a
// different byte (a link code shown as "met") fails here (review F2).
func IssuerProof(secret []byte, mode Mode, scannerNonce, issuerNonce []byte, issuerPeer, scannerPeer string) []byte {
	return proof(secret, roleIssuer, []byte{byte(mode)}, scannerNonce, issuerNonce, []byte(issuerPeer), []byte(scannerPeer))
}

// ScannerProof is what the scanner sends once the issuer has proved itself.
// mode is the byte the scanner decoded from the code.
func ScannerProof(secret []byte, mode Mode, scannerNonce, issuerNonce []byte, issuerPeer, scannerPeer string) []byte {
	return proof(secret, roleScanner, []byte{byte(mode)}, scannerNonce, issuerNonce, []byte(issuerPeer), []byte(scannerPeer))
}

// ProofEqual compares two proofs in constant time.
func ProofEqual(a, b []byte) bool {
	return len(a) == sha256.Size && subtle.ConstantTimeCompare(a, b) == 1
}

// ChallengeSize is the length of a challenge nonce.
const ChallengeSize = 16

// Challenge returns a fresh challenge.
func Challenge() ([]byte, error) {
	n := make([]byte, ChallengeSize)
	_, err := rand.Read(n)
	return n, err
}
