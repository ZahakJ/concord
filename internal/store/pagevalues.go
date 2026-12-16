package store

// Page values: what the page used to keep in the browser's own storage —
// unsent drafts, failed sends, this account's interface settings — kept here
// instead, sealed under the account's data key (docs/PERSONAL-INVITES.md 12.5,
// stage S1). The browser's storage belongs to the origin, and the origin is
// served before anyone unlocks: whoever can open it can read it. A value in
// this table exists only behind the account's passphrase.
//
// The page reads the whole set once, when the account unlocks, and from then
// on writes batches of changes. The names stay in the clear, as channel and
// guild ids already are in the rest of this file; each value is sealed with
// its name inside the box, so a value moved to another name does not open.

import (
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sort"
)

// Bounds on what the page may keep. A draft is a message, and a message is
// far below a megabyte; the totals only stop a runaway page from filling the
// disk.
const (
	PageValueMaxKey   = 200
	PageValueMaxValue = 1 << 20
	PageValuesMaxRows = 20000
	PageValuesMaxSize = 64 << 20
)

var ErrPageValue = errors.New("store: page value out of bounds")

// PageValueError is ErrPageValue naming the one value at fault, so the page
// can set that value aside and still save the rest of its batch. Key is empty
// when the batch as a whole is at fault (the table's totals).
type PageValueError struct{ Key string }

func (e *PageValueError) Error() string {
	if e.Key == "" {
		return ErrPageValue.Error()
	}
	return fmt.Sprintf("%v: %q", ErrPageValue, e.Key)
}
func (e *PageValueError) Unwrap() error { return ErrPageValue }

func validPageKey(k string) bool {
	if k == "" || len(k) > PageValueMaxKey {
		return false
	}
	for i := 0; i < len(k); i++ {
		if c := k[i]; c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func (s *Store) sealPageValue(k, v string) ([]byte, error) {
	b := make([]byte, 0, len(k)+1+len(v))
	b = append(append(append(b, k...), 0), v...)
	return s.sealBlob(b)
}

func (s *Store) openPageValue(k string, enc []byte) (string, error) {
	b, err := s.openBlob(enc)
	if err != nil {
		return "", err
	}
	name, v, ok := bytes.Cut(b, []byte{0})
	if !ok || string(name) != k {
		return "", fmt.Errorf("store: page value %q is sealed under another name", k)
	}
	return string(v), nil
}

// PageValues returns every value the page has kept. One that does not open
// (sealed under another key, or under another name) is left out rather than
// failing the lot.
func (s *Store) PageValues() (map[string]string, error) {
	rows, err := s.rd().Query(`SELECT k, v FROM page_values`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k string
		var enc []byte
		if err := rows.Scan(&k, &enc); err != nil {
			return nil, err
		}
		if v, err := s.openPageValue(k, enc); err == nil {
			out[k] = v
		}
	}
	return out, rows.Err()
}

// PageValue returns one value the page has kept, and whether there is one.
// The core reads a page value only where it must act on a setting the page
// owns while no page is open (app/chatprefs.go chatMutedHere).
func (s *Store) PageValue(k string) (string, bool, error) {
	var enc []byte
	err := s.rd().QueryRow(`SELECT v FROM page_values WHERE k = ?`, k).Scan(&enc)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	v, err := s.openPageValue(k, enc)
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// WritePageValues applies one batch from the page: set, then delete, in one
// transaction. A batch that would take a name or a value past its bound, or
// the table past its totals, is refused whole.
func (s *Store) WritePageValues(set map[string]string, del []string) error {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys) // the same value is named every time
	for _, k := range keys {
		if !validPageKey(k) || len(set[k]) > PageValueMaxValue {
			return &PageValueError{Key: k}
		}
	}
	for _, k := range del {
		if !validPageKey(k) {
			return &PageValueError{Key: k}
		}
	}
	if len(set) == 0 && len(del) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for k, v := range set {
		enc, err := s.sealPageValue(k, v)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO page_values (k, v) VALUES (?, ?)
			ON CONFLICT(k) DO UPDATE SET v = excluded.v`, k, enc); err != nil {
			return err
		}
	}
	for _, k := range del {
		if _, err := tx.Exec(`DELETE FROM page_values WHERE k = ?`, k); err != nil {
			return err
		}
	}
	var n, size int64
	if err := tx.QueryRow(`SELECT count(*), coalesce(sum(length(v)), 0) FROM page_values`).Scan(&n, &size); err != nil {
		return err
	}
	if n > PageValuesMaxRows || size > PageValuesMaxSize {
		return &PageValueError{}
	}
	return tx.Commit()
}

// PageKey is the key the page seals what it keeps in its own database
// (IndexedDB) under: derived one way from the data key, so holding it reveals
// nothing else, and released only to an unlocked session.
func (s *Store) PageKey() ([]byte, error) {
	return hkdf.Key(sha256.New, s.key[:], nil, "concord page storage v1", 32)
}
