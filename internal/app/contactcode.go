package app

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"

	"golang.org/x/crypto/hkdf"

	"github.com/ZahakJ/concord/internal/compactcode"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mailbox"
)

// Contact links (docs/CONTACT-LINKS.md). A contact link is a standing offer to
// receive a request: it names an account, a mailbox at most two rendezvous
// nodes hold for the link, and the key that seals a request to it. It carries
// no address of any device, so posting it publishes no IP.
//
// The code is "CC1" + base64url of, in order: a version byte; the account's
// Ed25519 key; the link id; the link's mailbox tag; the link's X25519 sealing
// key; the rendezvous addresses; a name hint; and the account's signature over
// all of the above under contactLinkLabel.

const (
	contactPrefix     = "CC1"
	contactVersion    = 1
	contactLinkLabel  = "concord-contact-link-v1"
	contactSealLabel  = "concord-contact-seal-v1"
	contactReplyLabel = "concord-contact-reply-v1"
	contactIDLen      = 16
	contactTagLen     = 16
	contactMaxNodes   = 2
	contactMaxHint    = 32
	// contactMaxCode bounds a code before it is decoded: the fields above with
	// two long DNS addresses come to well under this.
	contactMaxCode = 1200
)

// contactCode is a decoded contact link.
type contactCode struct {
	Account []byte   // Ed25519 public key of the account
	LinkID  []byte   // contactIDLen random bytes
	Tag     []byte   // contactTagLen bytes: the link mailbox's tag
	Seal    []byte   // 32-byte X25519 public key requests are sealed to
	Nodes   []string // rendezvous multiaddrs, each ending in /p2p/<id>
	Hint    string   // the owner's own name for themselves, unverified
	Sig     []byte
}

func (c contactCode) body() []byte {
	b := []byte{contactVersion}
	b = compactcode.AppendBytes(b, c.Account)
	b = compactcode.AppendBytes(b, c.LinkID)
	b = compactcode.AppendBytes(b, c.Tag)
	b = compactcode.AppendBytes(b, c.Seal)
	b = compactcode.AppendAddrs(b, c.Nodes)
	return compactcode.AppendString(b, c.Hint)
}

func contactSigned(label string, body []byte) []byte {
	return append(append([]byte(label), 0), body...)
}

func encodeContactCode(c contactCode) string {
	b := compactcode.AppendBytes(c.body(), c.Sig)
	return contactPrefix + base64.RawURLEncoding.EncodeToString(b)
}

var errBadContactCode = errors.New("app: that is not a contact link")

// decodeContactCode parses and verifies a contact link. The signature must be
// the named account's, and the account key must be one that cannot verify a
// forgery (identity.UsableAccountKey).
func decodeContactCode(code string) (contactCode, error) {
	code = strings.TrimSpace(code)
	if len(code) > contactMaxCode {
		return contactCode{}, errBadContactCode
	}
	rest, ok := strings.CutPrefix(code, contactPrefix)
	if !ok {
		return contactCode{}, errBadContactCode
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(raw) == 0 || raw[0] != contactVersion {
		return contactCode{}, errBadContactCode
	}
	r := compactcode.NewReader(raw[1:])
	c := contactCode{
		Account: r.Bytes(),
		LinkID:  r.Bytes(),
		Tag:     r.Bytes(),
		Seal:    r.Bytes(),
		Nodes:   r.Addrs(),
		Hint:    r.String(),
		Sig:     r.Bytes(),
	}
	if r.Err() != nil || r.More() ||
		len(c.Account) != ed25519.PublicKeySize || len(c.LinkID) != contactIDLen ||
		len(c.Tag) != contactTagLen || len(c.Seal) != 32 || len(c.Sig) != ed25519.SignatureSize ||
		len(c.Nodes) == 0 || len(c.Nodes) > contactMaxNodes || len(c.Hint) > contactMaxHint {
		return contactCode{}, errBadContactCode
	}
	if !identity.UsableAccountKey(c.Account) ||
		!ed25519.Verify(c.Account, contactSigned(contactLinkLabel, c.body()), c.Sig) {
		return contactCode{}, errBadContactCode
	}
	if _, err := ecdh.X25519().NewPublicKey(c.Seal); err != nil {
		return contactCode{}, errBadContactCode
	}
	return c, nil
}

// ContactCodeIn finds a CC1 code in what a person pasted or a link opened: the
// code itself, or a concord://contact?c=… link.
func ContactCodeIn(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > contactMaxCode+64 {
		return ""
	}
	if i := strings.Index(s, contactPrefix); i >= 0 {
		s = s[i:]
		if j := strings.IndexAny(s, "&#? \n\t"); j >= 0 {
			s = s[:j]
		}
		return s
	}
	return ""
}

// contactLinkURL is the link form of a code, what the QR carries.
func contactLinkURL(code string) string { return "concord://contact?c=" + code }

// contactKeys are one link's (or one reply's) derived keys: an Ed25519
// identity whose mailbox the node holds, and the X25519 key that opens what is
// sealed to it.
type contactKeys struct {
	Identity ed25519.PrivateKey
	Seal     *ecdh.PrivateKey
}

// Tag is the mailbox tag of the identity, as the node computes it.
func (k contactKeys) Tag() []byte {
	t, _ := hex.DecodeString(mailbox.MailboxID(k.Identity.Public().(ed25519.PublicKey)))
	return t
}

// deriveContactKeys derives a link's keys from the account seed and the link
// id, or a reply's from the seed and the request nonce (label tells which).
// Every device of an account holds the seed, so every device derives the same.
func deriveContactKeys(seed []byte, label string, id []byte) (contactKeys, error) {
	read := func(info string) ([]byte, error) {
		out := make([]byte, 32)
		_, err := io.ReadFull(hkdf.New(sha256.New, seed, nil, append([]byte(info+"\x00"), id...)), out)
		return out, err
	}
	is, err := read(label + "/identity")
	if err != nil {
		return contactKeys{}, err
	}
	ss, err := read(label + "/seal")
	if err != nil {
		return contactKeys{}, err
	}
	seal, err := ecdh.X25519().NewPrivateKey(ss)
	if err != nil {
		return contactKeys{}, err
	}
	return contactKeys{Identity: ed25519.NewKeyFromSeed(is), Seal: seal}, nil
}
