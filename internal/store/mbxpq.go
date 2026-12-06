package store

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/nacl/secretbox"
)

// Mailbox post-quantum pins and refused envelopes (internal/app/mailbox.go).
//
// A pin records that a device advertised a hybrid mailbox key, signed by its
// account. From then on this device seals to it only in version 2 and refuses
// a classical envelope from it. A pin is never removed or replaced: an advert
// with different keys for a pinned device is refused (ErrPinChanged).
//
// A refused envelope is one that opened and whose MLS sender is authentic,
// but that policy turned away (a classical envelope from a pinned device).
// It is kept here with the message it carried, never deleted by Concord, so
// the owner can see what was refused and why.

// ErrPinChanged means a pinned device advertised different mailbox keys.
var ErrPinChanged = errors.New("store: mailbox keys differ from the pinned ones")

// ErrTooManyPins means an account already has MaxPinsPerAccount pinned
// devices. Adverts are signed by the account they name, so this bounds what
// one account can make us store.
var ErrTooManyPins = errors.New("store: too many pinned mailbox devices for one account")

// MaxPinsPerAccount bounds the pinned devices of one account.
const MaxPinsPerAccount = 16

func (s *Store) migrateMailboxPQ() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS mbx_pq_pins (
  account   TEXT NOT NULL,
  device    BLOB NOT NULL,
  keys      BLOB NOT NULL,
  advert    BLOB NOT NULL,
  pinned_at INTEGER NOT NULL,
  PRIMARY KEY (account, device)
);
CREATE TABLE IF NOT EXISTS mbx_refused (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  at        INTEGER NOT NULL,
  device    BLOB NOT NULL,
  account   TEXT NOT NULL,
  group_id  BLOB NOT NULL,
  envelope  BLOB NOT NULL,
  plaintext BLOB NOT NULL,
  reason    TEXT NOT NULL
)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// MailboxPin is one pinned device.
type MailboxPin struct {
	Device   []byte
	Account  string
	Keys     []byte // the advert's key bytes, compared on every re-advert
	Advert   []byte // the whole signed advert, passed on in our own profile
	PinnedAt time.Time
}

// PinMailboxDevice pins (account, device) to keys, under the store's pin
// lock, and reports whether the pin is new. A pin is keyed by the pair
// because a device key alone is public: an advert signed by one account that
// names another account's device must not touch that device's pin. An
// existing pin with the same keys is left as it is; one with different keys
// is not touched and ErrPinChanged returned.
func (s *Store) PinMailboxDevice(device []byte, account string, keys, advert []byte) (bool, error) {
	s.pqMu.Lock()
	defer s.pqMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var have []byte
	switch err := tx.QueryRow(`SELECT keys FROM mbx_pq_pins WHERE account = ? AND device = ?`, account, device).Scan(&have); {
	case err == nil:
		if !bytes.Equal(have, keys) {
			return false, ErrPinChanged
		}
		return false, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, fmt.Errorf("store: pin mailbox device: %w", err)
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM mbx_pq_pins WHERE account = ?`, account).Scan(&n); err != nil {
		return false, fmt.Errorf("store: pin mailbox device: %w", err)
	}
	if n >= MaxPinsPerAccount {
		return false, ErrTooManyPins
	}
	_, err = tx.Exec(`INSERT INTO mbx_pq_pins (account, device, keys, advert, pinned_at) VALUES (?, ?, ?, ?, ?)`,
		account, device, keys, advert, time.Now().UnixMilli())
	if err != nil {
		return false, fmt.Errorf("store: pin mailbox device: %w", err)
	}
	return true, tx.Commit()
}

// MailboxPins returns every pinned device.
func (s *Store) MailboxPins() ([]MailboxPin, error) {
	rows, err := s.rd().Query(`SELECT device, account, keys, advert, pinned_at FROM mbx_pq_pins`)
	if err != nil {
		return nil, fmt.Errorf("store: mailbox pins: %w", err)
	}
	defer rows.Close()
	var out []MailboxPin
	for rows.Next() {
		var p MailboxPin
		var at int64
		if err := rows.Scan(&p.Device, &p.Account, &p.Keys, &p.Advert, &at); err != nil {
			return nil, err
		}
		p.PinnedAt = time.UnixMilli(at)
		out = append(out, p)
	}
	return out, rows.Err()
}

// RefusedEnvelope is an authentic envelope that policy refused.
type RefusedEnvelope struct {
	ID        int64
	At        time.Time
	Device    []byte
	Account   string
	GroupID   []byte
	Envelope  []byte
	Plaintext []byte
	Reason    string
}

// KeepRefusedEnvelope records a refused envelope. The plaintext is the MLS
// plaintext, sealed at rest like a message body.
func (s *Store) KeepRefusedEnvelope(r RefusedEnvelope) error {
	sealed, err := s.sealBlob(r.Plaintext)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO mbx_refused (at, device, account, group_id, envelope, plaintext, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, time.Now().UnixMilli(), r.Device, r.Account, r.GroupID, r.Envelope, sealed, r.Reason)
	if err != nil {
		return fmt.Errorf("store: keep refused envelope: %w", err)
	}
	return nil
}

// RefusedEnvelopes lists every refused envelope, oldest first.
func (s *Store) RefusedEnvelopes() ([]RefusedEnvelope, error) {
	rows, err := s.rd().Query(`SELECT id, at, device, account, group_id, envelope, plaintext, reason FROM mbx_refused ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: refused envelopes: %w", err)
	}
	defer rows.Close()
	var out []RefusedEnvelope
	for rows.Next() {
		var r RefusedEnvelope
		var at int64
		var sealed []byte
		if err := rows.Scan(&r.ID, &at, &r.Device, &r.Account, &r.GroupID, &r.Envelope, &sealed, &r.Reason); err != nil {
			return nil, err
		}
		r.At = time.UnixMilli(at)
		if r.Plaintext, err = s.openBlob(sealed); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// sealBlob and openBlob keep a refused message sealed at rest under the
// store's body key, as message bodies are: nonce(24) || secretbox.
func (s *Store) sealBlob(b []byte) ([]byte, error) {
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	return secretbox.Seal(nonce[:], b, &nonce, &s.key), nil
}

func (s *Store) openBlob(b []byte) ([]byte, error) {
	if len(b) < 24 {
		return nil, errors.New("store: sealed blob too short")
	}
	var nonce [24]byte
	copy(nonce[:], b)
	out, ok := secretbox.Open(nil, b[24:], &nonce, &s.key)
	if !ok {
		return nil, errors.New("store: sealed blob does not open")
	}
	return out, nil
}
