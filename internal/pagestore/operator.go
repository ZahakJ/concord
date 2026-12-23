package pagestore

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// The operator's verbs (SOCIAL.md §6.5). They work on the disk directly, so
// `concord --node store rm` acts on a running node: the node reads the disk
// for every request.

var errID = errors.New("pagestore: give the 32-character hex id that `store list` shows")

func hexID(s string) ([]byte, error) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 16 {
		return nil, errID
	}
	return b, nil
}

// Remove deletes an allocation and everything in it, and refuses its key
// and its slots' keys from then on. A writer who proves it holds one of
// those keys is told CodeRemoved; nobody else is told anything.
func (s *Store) Remove(allocHex string) error {
	id, err := hexID(allocHex)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	if tx.QueryRow(`SELECT 1 FROM alloc WHERE id = ?`, id).Scan(&one) != nil {
		return fmt.Errorf("pagestore: no allocation %s", allocHex)
	}
	for _, q := range []string{
		`INSERT OR IGNORE INTO removed (id) SELECT id FROM slot WHERE alloc = ?`,
		`INSERT OR IGNORE INTO removed (id) VALUES (?)`,
		`DELETE FROM obj WHERE slot IN (SELECT id FROM slot WHERE alloc = ?)`,
		`DELETE FROM slot WHERE alloc = ?`,
		`DELETE FROM alloc WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.wrote()
	s.erased()
	return nil
}

// Block refuses a ciphertext hash (hex SHA-256 of the object), now and
// later: every object with it is deleted and no put of it is taken.
func (s *Store) Block(hashHex string) error {
	h, err := hex.DecodeString(strings.TrimSpace(hashHex))
	if err != nil || len(h) != 32 {
		return errors.New("pagestore: give the 64-character hex SHA-256 of the object")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO blocked (hash) VALUES (?)`, h); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM obj WHERE hash = ?`, h); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE slot SET hhash = NULL WHERE hhash IS NOT NULL AND NOT EXISTS (SELECT 1 FROM obj WHERE obj.slot = slot.id AND obj.name = 'head')`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.wrote()
	s.erased()
	return nil
}

// Find names the allocation that holds a slot (32 hex characters) or an
// object (the 64-character hex SHA-256 a report names), for `store rm`.
func (s *Store) Find(what string) ([]string, error) {
	b, err := hex.DecodeString(strings.TrimSpace(what))
	if err != nil || (len(b) != 16 && len(b) != 32) {
		return nil, errors.New("pagestore: give a 32-character slot id or a 64-character object hash")
	}
	q := `SELECT DISTINCT alloc FROM slot WHERE id = ?`
	if len(b) == 32 {
		q = `SELECT DISTINCT slot.alloc FROM obj JOIN slot ON slot.id = obj.slot WHERE obj.hash = ?`
	}
	rows, err := s.db.Query(q, b)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, hex.EncodeToString(id))
	}
	return out, rows.Err()
}

// AllocInfo is one line of `store list`.
type AllocInfo struct {
	ID      string
	Slots   int
	Bytes   int64
	Touched int64
}

// List shows every allocation: its id, live slots, bytes (as counted
// against its 16 MiB, row costs included) and last touch.
func (s *Store) List() ([]AllocInfo, error) {
	rows, err := s.db.Query(`SELECT alloc.id, alloc.touched,
		(SELECT COUNT(*) FROM slot WHERE slot.alloc = alloc.id AND slot.dropped = 0),
		(SELECT COALESCE(SUM(obj.size + ?), 0) FROM obj JOIN slot ON slot.id = obj.slot WHERE slot.alloc = alloc.id)
			+ ? * (SELECT COUNT(*) FROM slot WHERE slot.alloc = alloc.id)
		FROM alloc ORDER BY alloc.touched DESC`, rowCost, rowCost)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AllocInfo
	for rows.Next() {
		var id []byte
		var a AllocInfo
		if err := rows.Scan(&id, &a.Touched, &a.Slots, &a.Bytes); err != nil {
			return nil, err
		}
		a.ID = hex.EncodeToString(id)
		out = append(out, a)
	}
	return out, rows.Err()
}
