package pagestore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

// Admission is the one place an `open` is let in or refused: it checks a
// credential and spends it, inside the transaction that makes the
// allocation, so a refused open spends nothing and a spent credential makes
// exactly one allocation.
//
// There are two. Admission by the operator's code (codeAdmission) is the
// one a store runs while Config.Token is off. The blind token (RFC 9474,
// token.go) is the Admission with Kind "token", given as Config.Tokens and
// switched on by Config.Token (CONCORD_STORE_TOKEN=1); with it on, a code
// buys a token at `issue` and opens nothing itself.
type Admission interface {
	// Kind is the Request.Kind this admission answers.
	Kind() string
	// Admit checks cred and spends it in tx, or returns an error and spends
	// nothing.
	// node is the store's node id, which a token names (review 2b F8).
	Admit(tx *sql.Tx, cred, node []byte, now time.Time) error
}

// ErrNotAdmitted is any refused credential.
var ErrNotAdmitted = errors.New("pagestore: not admitted")

const (
	codePrefix    = "CS1-"
	codeSecretLen = 16
	labelCode     = "concord store code v1\x00"

	// A code for a store whose token is on (review 2b F1, F9): "CS2-",
	// then secret 16 ‖ the first 16 bytes of the token key's id ‖ the
	// code's expiry, unix seconds, 4. The device takes the key id from the
	// code and refuses any other key (Client.TokenKey), and knows from the
	// code how long it has to buy its token; `issue` refuses after it.
	codePrefix2  = "CS2-"
	codeKeyIDLen = 16
	tokenCodeLen = codeSecretLen + codeKeyIDLen + 4
)

var codeEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// codeHash is what the disk keeps of a code: never the code itself, and
// never which allocation it opened.
func codeHash(secret []byte) []byte {
	h := sha256.New()
	h.Write([]byte(labelCode))
	h.Write(secret)
	return h.Sum(nil)
}

// codeBytes reads "CS1-XXXX-…" or "CS2-XXXX-…" (any case, dashes and spaces
// ignored after the prefix) back to its bytes: the 16-byte secret of a CS1
// code, the tokenCodeLen bytes of a CS2 code.
func codeBytes(s string) ([]byte, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	want := 0
	switch {
	case strings.HasPrefix(s, codePrefix):
		want = codeSecretLen
	case strings.HasPrefix(s, codePrefix2):
		want = tokenCodeLen
	default:
		return nil, false
	}
	s = strings.NewReplacer("-", "", " ", "").Replace(s[len(codePrefix):])
	b, err := codeEnc.DecodeString(s)
	if err != nil || len(b) != want {
		return nil, false
	}
	return b, true
}

// decodeCode reads a code of either form back to its 16-byte secret.
func decodeCode(s string) ([]byte, bool) {
	b, ok := codeBytes(s)
	if !ok {
		return nil, false
	}
	return b[:codeSecretLen], true
}

// tokenCode is a CS2 code's parts.
type tokenCode struct {
	secret  []byte
	keyID   [codeKeyIDLen]byte
	expires int64
}

func parseTokenCode(b []byte) (tokenCode, bool) {
	if len(b) != tokenCodeLen {
		return tokenCode{}, false
	}
	c := tokenCode{secret: b[:codeSecretLen], expires: int64(binary.BigEndian.Uint32(b[codeSecretLen+codeKeyIDLen:]))}
	copy(c.keyID[:], b[codeSecretLen:])
	return c, true
}

// CodeKeyID is the token key id a CS2 code names: what Client.TokenKey
// must be given, so the device takes no other key. A CS1 code names none.
func CodeKeyID(code string) ([codeKeyIDLen]byte, bool) {
	b, ok := codeBytes(code)
	if !ok || len(b) != tokenCodeLen {
		return [codeKeyIDLen]byte{}, false
	}
	c, _ := parseTokenCode(b)
	return c.keyID, true
}

// CodeExpiry is the unix second after which a CS2 code buys nothing.
func CodeExpiry(code string) (int64, bool) {
	b, ok := codeBytes(code)
	if !ok || len(b) != tokenCodeLen {
		return 0, false
	}
	c, _ := parseTokenCode(b)
	return c.expires, true
}

func encodeCode(b []byte) string {
	prefix := codePrefix
	if len(b) == tokenCodeLen {
		prefix = codePrefix2
	}
	s := codeEnc.EncodeToString(b) // 26 characters, or 58
	var parts []string
	for len(s) > 4 {
		parts = append(parts, s[:4])
		s = s[4:]
	}
	parts = append(parts, s)
	return prefix + strings.Join(parts, "-")
}

// codeAdmission admits by a code the operator minted (store code), once.
// The store then knows which person opened which allocation, as §3.3 says
// of a private build; the disk does not: a spent code is deleted, and no
// row links a code to an allocation.
type codeAdmission struct{}

func (codeAdmission) Kind() string { return "code" }

func (codeAdmission) Admit(tx *sql.Tx, cred, _ []byte, now time.Time) error {
	secret, ok := decodeCode(string(cred))
	if !ok {
		return ErrNotAdmitted
	}
	return spendCode(tx, secret, now)
}

// spendCode spends an unexpired code's secret in tx, or refuses. Both doors
// take a code: `open` while the token is off, `issue` while it is on.
func spendCode(tx *sql.Tx, secret []byte, now time.Time) error {
	if len(secret) != codeSecretLen {
		return ErrNotAdmitted
	}
	return oneRow(tx.Exec(`DELETE FROM code WHERE hash = ? AND expires > ?`, codeHash(secret), now.Unix()))
}

// spendTokenCode spends a CS2 code at `issue`: its secret, with the expiry
// it carries, which must be the one the store minted it with and not past.
func spendTokenCode(tx *sql.Tx, c tokenCode, now time.Time) error {
	return oneRow(tx.Exec(`DELETE FROM code WHERE hash = ? AND expires = ? AND expires > ?`, codeHash(c.secret), c.expires, now.Unix()))
}

func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotAdmitted
	}
	return nil
}

// NewCode mints an admission code, good once and for 30 days. The operator
// hands it to a person (`concord --node store code`). With the token on it
// is a CS2 code: it names the token key and carries its expiry.
func (s *Store) NewCode() (string, error) {
	secret := make([]byte, codeSecretLen)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	expires := s.now().Unix() + codeLifetime
	out := secret
	if s.tokens != nil {
		out = append(bytes.Clone(secret), s.tokens.id[:codeKeyIDLen]...)
		out = binary.BigEndian.AppendUint32(out, uint32(expires))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`INSERT INTO code (hash, expires) VALUES (?, ?)`, codeHash(secret), expires); err != nil {
		return "", err
	}
	s.wrote()
	return encodeCode(out), nil
}
