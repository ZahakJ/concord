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
// mbx_refused records classical envelopes that met the policy. Two kinds:
//   - delivered (Delivered): a classical envelope from a pinned device. The
//     message was delivered as usual; the row records only that it came
//     classical, and keeps no message.
//   - held: refused under require_pq. The row keeps the envelope and the
//     message (sealed at rest) so the owner can see it and release it.
// Rows follow the erase paths of the messages they stand beside (guild and
// channel delete, erase, purge, retention), are dropped after RefusedMaxAge,
// and the table holds at most RefusedCap rows.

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
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  at          INTEGER NOT NULL,
  device      BLOB NOT NULL,
  account     TEXT NOT NULL,
  group_id    BLOB NOT NULL,
  channel_id  TEXT NOT NULL DEFAULT '',
  message_id  TEXT NOT NULL DEFAULT '',
  sent        INTEGER NOT NULL DEFAULT 0,
  sender_cred BLOB NOT NULL DEFAULT x'',
  sender_key  BLOB NOT NULL DEFAULT x'',
  envelope    BLOB NOT NULL,
  plaintext   BLOB NOT NULL,
  reason      TEXT NOT NULL,
  delivered   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_mbx_refused_channel ON mbx_refused(channel_id);
CREATE INDEX IF NOT EXISTS idx_mbx_refused_message ON mbx_refused(message_id)`); err != nil {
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

// RefusedEnvelope is an authentic classical envelope that met the policy.
type RefusedEnvelope struct {
	ID         int64
	At         time.Time
	Device     []byte
	Account    string
	GroupID    []byte
	ChannelID  string // of the message inside, "" for a frame with no channel
	MessageID  string
	Sent       int64 // the message's send time, UnixNano, for retention
	SenderCred []byte
	SenderKey  []byte
	Envelope   []byte // held rows only
	Plaintext  []byte // held rows only: the MLS plaintext
	Reason     string
	Delivered  bool
}

// Bounds of mbx_refused.
const (
	RefusedMaxAge = 30 * 24 * time.Hour
	RefusedCap    = 200
)

// KeepRefusedEnvelope records r, first dropping rows past RefusedMaxAge and
// the oldest beyond RefusedCap. A delivered record keeps no envelope and no
// message.
func (s *Store) KeepRefusedEnvelope(r RefusedEnvelope) error {
	if err := s.failAt(OpKeepRefused); err != nil {
		return err
	}
	var sealed []byte
	env := r.Envelope
	if r.Delivered {
		env = nil
	} else {
		var err error
		if sealed, err = s.sealBlob(r.Plaintext); err != nil {
			return err
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	now := time.Now()
	if _, err := tx.Exec(`DELETE FROM mbx_refused WHERE at < ?`, now.Add(-RefusedMaxAge).UnixMilli()); err != nil {
		return fmt.Errorf("store: keep refused envelope: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM mbx_refused WHERE id NOT IN (SELECT id FROM mbx_refused ORDER BY id DESC LIMIT ?)`, RefusedCap-1); err != nil {
		return fmt.Errorf("store: keep refused envelope: %w", err)
	}
	delivered := 0
	if r.Delivered {
		delivered = 1
	}
	if _, err := tx.Exec(`INSERT INTO mbx_refused (at, device, account, group_id, channel_id, message_id, sent,
		sender_cred, sender_key, envelope, plaintext, reason, delivered) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		now.UnixMilli(), r.Device, r.Account, r.GroupID, r.ChannelID, r.MessageID, r.Sent,
		nz(r.SenderCred), nz(r.SenderKey), nz(env), nz(sealed), r.Reason, delivered); err != nil {
		return fmt.Errorf("store: keep refused envelope: %w", err)
	}
	return tx.Commit()
}

func nz(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

const refusedCols = `id, at, device, account, group_id, channel_id, message_id, sent, sender_cred, sender_key, envelope, plaintext, reason, delivered`

func (s *Store) scanRefused(sc interface{ Scan(...any) error }) (RefusedEnvelope, error) {
	var r RefusedEnvelope
	var at int64
	var sealed []byte
	var delivered int
	if err := sc.Scan(&r.ID, &at, &r.Device, &r.Account, &r.GroupID, &r.ChannelID, &r.MessageID, &r.Sent,
		&r.SenderCred, &r.SenderKey, &r.Envelope, &sealed, &r.Reason, &delivered); err != nil {
		return r, err
	}
	r.At, r.Delivered = time.UnixMilli(at), delivered == 1
	if len(sealed) > 0 {
		var err error
		if r.Plaintext, err = s.openBlob(sealed); err != nil {
			return r, err
		}
	}
	return r, nil
}

// RefusedEnvelopes lists the rows, oldest first.
func (s *Store) RefusedEnvelopes() ([]RefusedEnvelope, error) {
	rows, err := s.rd().Query(`SELECT ` + refusedCols + ` FROM mbx_refused ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: refused envelopes: %w", err)
	}
	defer rows.Close()
	var out []RefusedEnvelope
	for rows.Next() {
		r, err := s.scanRefused(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RefusedEnvelopeByID returns one row.
func (s *Store) RefusedEnvelopeByID(id int64) (RefusedEnvelope, bool, error) {
	r, err := s.scanRefused(s.rd().QueryRow(`SELECT `+refusedCols+` FROM mbx_refused WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// DeleteRefusedEnvelope removes one row.
func (s *Store) DeleteRefusedEnvelope(id int64) error {
	_, err := s.db.Exec(`DELETE FROM mbx_refused WHERE id = ?`, id)
	return err
}

// PruneRefusedEnvelopes drops rows past RefusedMaxAge.
func (s *Store) PruneRefusedEnvelopes(now time.Time) error {
	_, err := s.db.Exec(`DELETE FROM mbx_refused WHERE at < ?`, now.Add(-RefusedMaxAge).UnixMilli())
	return err
}

// refusedExec runs one erase-path deletion on mbx_refused.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func forgetRefusedTx(x execer, where string, args ...any) error {
	_, err := x.Exec(`DELETE FROM mbx_refused WHERE `+where, args...)
	return err
}

// EvictMailboxPins removes account's pins for every device not in keep, and
// reports how many went. Used when the per-account bound is reached: a pin of
// a device that is in no roster any more is stale.
func (s *Store) EvictMailboxPins(account string, keep [][]byte) (int, error) {
	s.pqMu.Lock()
	defer s.pqMu.Unlock()
	rows, err := s.db.Query(`SELECT device FROM mbx_pq_pins WHERE account = ?`, account)
	if err != nil {
		return 0, err
	}
	var drop [][]byte
	for rows.Next() {
		var d []byte
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return 0, err
		}
		kept := false
		for _, k := range keep {
			if bytes.Equal(k, d) {
				kept = true
				break
			}
		}
		if !kept {
			drop = append(drop, d)
		}
	}
	rows.Close()
	for _, d := range drop {
		if _, err := s.db.Exec(`DELETE FROM mbx_pq_pins WHERE account = ? AND device = ?`, account, d); err != nil {
			return 0, err
		}
	}
	return len(drop), nil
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
