package pagestore

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

// The blind token (slice 2b; SOCIAL.md §3.3, Admission): an RSABSSA
// signature (RFC 9474, RSABSSA-SHA384-PSS-Randomized, package blindrsa) by
// the store's operator over a random nonce and a period. A device asks for
// one with `issue` and a code, and spends it with `open` of kind "token".
// The issuer sees the code and a blinded message; the store sees the token
// and never the code; nothing links the two but timing.
const (
	// VerbIssue asks for a blind signature: body = the CS2 code's bytes
	// (secret 16 ‖ key id 16 ‖ expiry 4) ‖ blinded message (the key's
	// size). Reply body: the blind signature. No key signs it; it is asked
	// for under a throwaway identity (slice 3). The store speaks first:
	// after the header it sends a reply header whose Time is its clock,
	// and the device sends the body only if that clock is its own within
	// TokenSkew (review 3a, M1).
	VerbIssue = "issue"
	// VerbTokenKey asks for the token's public key (blindrsa encoding).
	// The reply's Time is the store's clock, which the device only checks
	// against its own (fix check 2b N1; Client.TokenKey). One a minute per
	// session, from a small budget of its own, shared out by address (F2).
	VerbTokenKey = "tokenkey"

	// issueRepeat is how long `issue` answers the same code and the same
	// blinded message again, for a device whose reply was lost (review 2b
	// F5). It is held in memory only.
	issueRepeat = time.Hour

	// TokenPeriod is one period, in seconds: 35 days. A token names the
	// period it is spent in; the store takes it in that period only.
	TokenPeriod = 35 * 24 * 3600
	// TokenBits is the size of a key the store makes.
	TokenBits = 2048
	// tokenNonceLen is the token's random value.
	tokenNonceLen = 32
	// tokenFixed is a token's bytes besides the signature: period 4 ‖
	// prefix 32 ‖ nonce 32.
	tokenFixed = 4 + blindrsa.PrefixLen + tokenNonceLen

	tokenKeyFile  = "token.key"
	labelToken    = "concord store token v1\x00"
	labelTokenKey = "concord store token key v1\x00"
	labelSpent    = "concord store token spent v1\x00"
)

// Period is the token period t falls in.
func Period(t time.Time) uint32 { return uint32(t.Unix() / TokenPeriod) }

// TokenKeyID names a token key: SHA-256(label ‖ key). It is in every token
// message, so a token is for one key; its first 16 bytes are in every CS2
// code, so a device takes no other key; and it is what an operator shows
// (`store key`).
func TokenKeyID(pk *blindrsa.PublicKey) [32]byte {
	return sha256.Sum256(append([]byte(labelTokenKey), pk.Bytes()...))
}

// tokenMessage is the message a token signs (before the RFC's random
// prefix): label ‖ key id 32 ‖ SHA-256(node id) 32 ‖ period 4 ‖ nonce 32.
// The node id binds a token to one store, so a key copied to a second node
// does not spend a token twice (review 2b F8).
func tokenMessage(id [32]byte, node []byte, period uint32, nonce []byte) []byte {
	m := append([]byte(labelToken), id[:]...)
	nh := sha256.Sum256(node)
	m = append(m, nh[:]...)
	m = binary.BigEndian.AppendUint32(m, period)
	return append(m, nonce...)
}

// token is a parsed `open` credential of kind "token":
//
//	period 4 ‖ prefix 32 ‖ nonce 32 ‖ signature (the key's size)
type token struct {
	period        uint32
	prefix, nonce []byte
	sig           []byte
}

// parseToken reads a token for a key whose signatures are size bytes.
func parseToken(b []byte, size int) (token, bool) {
	if len(b) != tokenFixed+size {
		return token{}, false
	}
	return token{
		period: binary.BigEndian.Uint32(b[:4]),
		prefix: b[4 : 4+blindrsa.PrefixLen],
		nonce:  b[4+blindrsa.PrefixLen : tokenFixed],
		sig:    b[tokenFixed:],
	}, true
}

// prepared is what the signature covers: the RFC's prepared message,
// prefix ‖ tokenMessage.
func (t token) prepared(id [32]byte, node []byte) []byte {
	return append(bytes.Clone(t.prefix), tokenMessage(id, node, t.period, t.nonce)...)
}

// spentHash is what the disk keeps of a spent token: a hash, which the
// issuer, who never saw the token, cannot match to the code it took.
func spentHash(prepared []byte) []byte {
	h := sha256.Sum256(append([]byte(labelSpent), prepared...))
	return h[:]
}

// parseIssue reads an `issue` body for a key of size bytes.
func parseIssue(b []byte, size int) (code, blinded []byte, ok bool) {
	if len(b) != tokenCodeLen+size {
		return nil, nil, false
	}
	return b[:tokenCodeLen], b[tokenCodeLen:], true
}

// Tokens is a store's token key: the Admission for `open` of kind "token"
// (Config.Tokens) and the issuer for `issue`.
type Tokens struct {
	sk *blindrsa.PrivateKey
	pk *blindrsa.PublicKey
	id [32]byte
}

// NewTokens makes the admission and issuer for a key.
func NewTokens(sk *blindrsa.PrivateKey) *Tokens {
	pk := sk.Public()
	return &Tokens{sk: sk, pk: pk, id: TokenKeyID(pk)}
}

// LoadTokens reads the token key in dir (token.key, PKCS #1, 0600), and
// makes a TokenBits key there first if there is none. The file holds one
// key and nothing else: a store has exactly one token key.
func LoadTokens(dir string) (*Tokens, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, tokenKeyFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := makeTokenKey(dir, path); err != nil {
			return nil, err
		}
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("pagestore: %s must be readable by its owner only", path)
	}
	blk, rest := pem.Decode(b)
	if blk == nil || blk.Type != "RSA PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("pagestore: %s is not one token key", path)
	}
	k, err := x509.ParsePKCS1PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("pagestore: %s: %w", path, err)
	}
	sk, err := blindrsa.NewPrivateKey(k)
	if err != nil {
		return nil, fmt.Errorf("pagestore: %s: %w", path, err)
	}
	return NewTokens(sk), nil
}

// makeTokenKey writes a new key as NodeKey writes node.key (review 2b F7):
// to a temporary file, synced, linked into place, and the directory synced,
// so a crash leaves the whole key or none. Link, not rename: a second
// process racing the first start keeps the key that got there first.
func makeTokenKey(dir, path string) error {
	k, err := rsa.GenerateKey(rand.Reader, TokenBits)
	if err != nil {
		return err
	}
	b := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	f, err := os.CreateTemp(dir, ".token.key-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := tokenKeyLink(tmp, path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// tokenKeyLink puts the new key in place; a test stands in for a crash.
var tokenKeyLink = os.Link

// Kind is "token".
func (t *Tokens) Kind() string { return "token" }

// Public is the token key's public half.
func (t *Tokens) Public() *blindrsa.PublicKey { return t.pk }

// ID is TokenKeyID of the key, in hex.
func (t *Tokens) ID() string { return hex.EncodeToString(t.id[:]) }

// Admit takes a token of this key and this node for the current period
// that was not spent in it, and spends it in tx. A period below the floor
// the GC keeps for this key (its rows are gone) is refused whatever the
// clock says (review 2b F4).
func (t *Tokens) Admit(tx *sql.Tx, cred, node []byte, now time.Time) error {
	tok, ok := parseToken(cred, t.pk.Size())
	if !ok || tok.period != Period(now) {
		return ErrNotAdmitted
	}
	prepared := tok.prepared(t.id, node)
	if blindrsa.Verify(t.pk, prepared, tok.sig) != nil {
		return ErrNotAdmitted
	}
	var floor int64
	var fkey []byte
	if err := tx.QueryRow(`SELECT period, key FROM tokenfloor WHERE k = 0`).Scan(&floor, &fkey); err != nil && err != sql.ErrNoRows {
		return err
	}
	// The floor is the key's that raised it (fix check 2b, F4): a new key
	// voids every token of the old one, so it starts again from nothing,
	// and that is the operator's way back from a clock that raised the
	// floor too far. A floor raised with no key known holds for any key.
	if fkey != nil && !bytes.Equal(fkey, t.id[:]) {
		floor = 0
	}
	// A key seen before keeps its own floor whatever key came between
	// (fix check 2b r2, I1); a key seen first is written down, so that the
	// GC raises its floor from now on, under any key.
	var kf int64
	switch err := tx.QueryRow(`SELECT period FROM keyfloor WHERE key = ?`, t.id[:]).Scan(&kf); err {
	case nil:
		floor = max(floor, kf)
	case sql.ErrNoRows:
		if _, err := tx.Exec(`INSERT INTO keyfloor (key, period) VALUES (?, 0)`, t.id[:]); err != nil {
			return err
		}
	default:
		return err
	}
	if int64(tok.period) < floor {
		return ErrNotAdmitted
	}
	res, err := tx.Exec(`INSERT INTO spent (hash, period) VALUES (?, ?) ON CONFLICT DO NOTHING`, spentHash(prepared), int64(tok.period))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotAdmitted
	}
	return nil
}

// TokenRequest is a device's side of one token, between Blind and
// Finalize. It holds the secret inverse; it is used once.
type TokenRequest struct {
	pk       *blindrsa.PublicKey
	period   uint32
	nonce    []byte
	prepared []byte
	inv      *blindrsa.Inverse
}

// NewTokenRequest prepares and blinds a token for pk, on the store whose
// node id is node, in period: the period the device means to spend it in,
// by the device's own clock (Client.TokenKey checks that the store's agrees,
// and the device draws its delay first), never a period the store names
// (fix check 2b, N1). It returns the blinded message for `issue`.
func NewTokenRequest(pk *blindrsa.PublicKey, node []byte, period uint32) (*TokenRequest, []byte, error) {
	nonce := make([]byte, tokenNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	prepared, err := blindrsa.Prepare(rand.Reader, tokenMessage(TokenKeyID(pk), node, period, nonce))
	if err != nil {
		return nil, nil, err
	}
	blinded, inv, err := blindrsa.Blind(rand.Reader, pk, prepared)
	if err != nil {
		return nil, nil, err
	}
	return &TokenRequest{pk: pk, period: period, nonce: nonce, prepared: prepared, inv: inv}, blinded, nil
}

// Finalize unblinds the issuer's blind signature, checks it, and returns
// the token: the `open` credential of kind "token".
func (r *TokenRequest) Finalize(blindSig []byte) ([]byte, error) {
	sig, err := blindrsa.Finalize(r.pk, r.prepared, blindSig, r.inv)
	if err != nil {
		return nil, err
	}
	tok := binary.BigEndian.AppendUint32(nil, r.period)
	tok = append(tok, r.prepared[:blindrsa.PrefixLen]...)
	tok = append(tok, r.nonce...)
	return append(tok, sig...), nil
}

// issued is what `issue` remembers of a code it spent, for issueRepeat:
// SHA-256 of the blinded message (a hash of a uniformly random value,
// which links nothing), the expiry the code was minted with, the answer
// itself (a blind signature, which is uniformly random to anyone without
// the device's inverse), and how many times it was given again. In memory
// only.
type issued struct {
	blinded [32]byte
	expires int64
	sig     []byte
	repeats int
	until   int64
}

// issueRepeats is how many times one code's answer is given again: enough
// for a lost reply or two, and no more (fix check 2b, N3: repeats were
// unlimited, and each was a new signature under the write lock).
const issueRepeats = 3

// issue is the `issue` verb: a code bought with one blind signature. The
// code is spent in the transaction that signs, so a refused or failed
// signature spends nothing. Every refusal is the same empty answer: the
// asker proves nothing. A code for another key, or past the expiry it
// carries, is refused. The same code with the same blinded message and
// the expiry it was minted with is answered again, the same bytes from
// memory and no new signature, up to issueRepeats times within issueRepeat
// after it was spent, so a lost reply does not burn the code (review 2b
// F5). Every answer is charged to the issue budget (egress.issue).
//
// Over the network the store first states its clock (serve, issueFirst);
// the device sends the code only if it agrees, so the clock is checked
// before anything is spent, and the request carries no clock of the
// device's (review 3a, M1).
func (s *Store) issue(body []byte, x *exchange) (Response, []byte) {
	t := s.tokens
	if t == nil {
		return refuse, nil
	}
	raw, blinded, ok := parseIssue(body, t.pk.Size())
	if !ok {
		return refuse, nil
	}
	c, _ := parseTokenCode(raw)
	now := s.now()
	if !bytes.Equal(c.keyID[:], t.id[:codeKeyIDLen]) || c.expires <= now.Unix() {
		return refuse, nil
	}
	key := string(codeHash(c.secret))
	bh := sha256.Sum256(blinded)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, r := range s.issued {
		if r.until <= now.Unix() {
			delete(s.issued, k)
		}
	}
	if r, ok := s.issued[key]; ok {
		if r.blinded != bh || r.expires != c.expires || r.repeats >= issueRepeats {
			return refuse, nil
		}
		ch, ok := s.eg.issue(now, int64(len(r.sig)))
		if !ok {
			return refuse, nil
		}
		r.repeats++
		s.issued[key] = r
		x.charge = ch
		return Response{OK: true, Body: true, Size: int64(len(r.sig))}, r.sig
	}
	ch, ok := s.eg.issue(now, int64(t.pk.Size()))
	if !ok {
		return refuse, nil
	}
	sig, ok := s.signIssue(c, blinded, now)
	if !ok {
		s.eg.refund(ch, ch.n)
		return refuse, nil
	}
	s.issued[key] = issued{blinded: bh, expires: c.expires, sig: sig, until: now.Add(issueRepeat).Unix()}
	x.charge = ch
	s.erased()
	return Response{OK: true, Body: true, Size: int64(len(sig))}, sig
}

// signIssue spends c and signs blinded in one transaction, under s.mu.
func (s *Store) signIssue(c tokenCode, blinded []byte, now time.Time) ([]byte, bool) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false
	}
	defer tx.Rollback()
	if spendTokenCode(tx, c, now) != nil {
		return nil, false
	}
	sig, err := s.tokens.sk.BlindSign(blinded)
	if err != nil {
		return nil, false
	}
	if tx.Commit() != nil {
		return nil, false
	}
	s.wrote()
	return sig, true
}

// tokenKey is the `tokenkey` verb: the public key and the store's clock.
// One a minute per session, as `heads` is, and paid from a small budget of
// its own (a thousandth of the cap), never from the heads tenth: a stranger
// who spends it stops nobody's `heads` (review 2b F2); each address key has
// its own share of it (egress.key, fix check 2b F2).
func (s *Store) tokenKey(x *exchange) (Response, []byte) {
	if s.tokens == nil {
		return refuse, nil
	}
	now := s.now()
	if !s.turn(s.keys, x.peer, now.Unix()) {
		return refuse, nil
	}
	out := s.tokens.pk.Bytes()
	ch, ok := s.eg.key(now, x.net, int64(len(out)))
	if !ok {
		return refuse, nil
	}
	x.charge = ch
	return Response{OK: true, Body: true, Size: int64(len(out)), Time: now.Unix()}, out
}
