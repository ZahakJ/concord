package store

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"

	"golang.org/x/crypto/nacl/secretbox"
)

// Social's local table (SOCIAL §10 slice 4; §11.2 keeps it from
// Khwarizmi's branch social-1215, internal/store/pages.go, adapted): one
// small table that holds everything a page keeps on this device (the
// page's own record, its posts, its contacts, its stores), with nothing in
// it readable without the store key, and a second of the same kind for the
// sealed pictures of this account's own posts.
//
// A row's ref is a keyed hash of its kind and id, and its body, which
// carries the kind and id again with the value, is sealed and padded to a
// round size. So the file shows how many rows there are and roughly how big
// each is, and nothing else. Both tables are WITHOUT ROWID: no row id says
// in what order rows were written.
//
// What is erased is meant to be gone from the file as well as from the
// table: the database overwrites what it frees (secure_delete, set in
// Open), and PageScrub empties the write-ahead log, which otherwise keeps
// older versions of the rows it carried. Neither reaches below the file
// system: a drive that remaps blocks keeps what it keeps.
//
// Not kept from the branch: the cache of other people's pictures (a
// reader's, slice 5) and its eviction; here a picture is this account's.

// pagePad is the bucket a sealed body is padded up to, so a row's length
// says little about the length of what is inside it.
const pagePad = 256

// pageBlobPad is the bucket a stored picture is padded up to. A page
// picture is already a multiple of 64 KiB (pages.PictureUnit).
const pageBlobPad = 4096

func (s *Store) migratePages() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS pages (
	   ref   BLOB PRIMARY KEY,
	   nonce BLOB NOT NULL,
	   body  BLOB NOT NULL
	 ) WITHOUT ROWID`); err != nil {
		return fmt.Errorf("store: migrate pages: %w", err)
	}
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS page_blobs (
	   ref   BLOB PRIMARY KEY,
	   nonce BLOB NOT NULL,
	   body  BLOB NOT NULL
	 ) WITHOUT ROWID`); err != nil {
		return fmt.Errorf("store: migrate page pictures: %w", err)
	}
	// The scrub flag lives in memory. After a crash, rows erased last time
	// may still be in the log, so empty it once at start; if that cannot
	// finish now, the next PageScrub tries again.
	if !s.checkpoint() {
		s.pageStale.Store(true)
	}
	return nil
}

// PageRow is one decoded row.
type PageRow struct {
	Kind string
	ID   string
	Body []byte
}

// pageKey derives a key for these tables from the store key, so neither
// the sealing nor the refs share key material with message bodies.
func (s *Store) pageKey(label string) (out [32]byte) {
	m := hmac.New(sha256.New, s.key[:])
	m.Write([]byte(label))
	copy(out[:], m.Sum(nil))
	return out
}

func (s *Store) pageRef(kind, id string) []byte {
	k := s.pageKey("concord-pages-ref-v1")
	m := hmac.New(sha256.New, k[:])
	m.Write([]byte(kind))
	m.Write([]byte{0})
	m.Write([]byte(id))
	return m.Sum(nil)[:16]
}

// PageOp is one write of PageWrite: a row put, or deleted when Delete is
// set.
type PageOp struct {
	Kind, ID string
	Body     []byte
	Delete   bool
}

func (s *Store) sealPage(key [32]byte, plain []byte, pad int) ([]byte, []byte, error) {
	if rem := len(plain) % pad; rem != 0 {
		plain = append(plain, make([]byte, pad-rem)...)
	}
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, nil, fmt.Errorf("store: page nonce: %w", err)
	}
	return nonce[:], secretbox.Seal(nil, plain, &nonce, &key), nil
}

// PageWrite makes a run of puts and deletes in one transaction: all of
// them land or none (one transaction per applied change, §11.2).
func (s *Store) PageWrite(ops []PageOp) error {
	if len(ops) == 0 {
		return nil
	}
	key := s.pageKey("concord-pages-seal-v1")
	type row struct{ ref, nonce, sealed []byte }
	rows := make([]row, len(ops))
	for i, op := range ops {
		rows[i].ref = s.pageRef(op.Kind, op.ID)
		if op.Delete {
			continue
		}
		plain := make([]byte, 0, len(op.Kind)+len(op.ID)+len(op.Body)+16+pagePad)
		plain = binary.AppendUvarint(plain, uint64(len(op.Kind)))
		plain = append(plain, op.Kind...)
		plain = binary.AppendUvarint(plain, uint64(len(op.ID)))
		plain = append(plain, op.ID...)
		plain = binary.AppendUvarint(plain, uint64(len(op.Body)))
		plain = append(plain, op.Body...)
		var err error
		if rows[i].nonce, rows[i].sealed, err = s.sealPage(key, plain, pagePad); err != nil {
			return err
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: page write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for i, op := range ops {
		if op.Delete {
			_, err = tx.Exec(`DELETE FROM pages WHERE ref = ?`, rows[i].ref)
		} else {
			_, err = tx.Exec(
				`INSERT INTO pages (ref, nonce, body) VALUES (?, ?, ?)
				 ON CONFLICT(ref) DO UPDATE SET nonce=excluded.nonce, body=excluded.body`,
				rows[i].ref, rows[i].nonce, rows[i].sealed)
		}
		if err != nil {
			return fmt.Errorf("store: page write: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: page write: %w", err)
	}
	s.pageStale.Store(true) // it may have replaced or removed a row
	return nil
}

// PageScrub empties the write-ahead log if anything of a page was replaced
// or deleted since it was last emptied, so that no earlier version of a row
// is left in it. It reports whether the log is clean; with a reader in the
// way it is tried again at the next call, and the store's own checkpoint
// retries start at once, so an erase is not left in the log until the
// next page call, which may never come (fix round 4a, L8).
func (s *Store) PageScrub() bool {
	if !s.pageStale.Swap(false) {
		return true
	}
	if !s.checkpoint() {
		s.pageStale.Store(true)
		s.retryCheckpoint()
		return false
	}
	return true
}

// PageRows returns every row, opened. A row that does not open is an
// error rather than a silent gap: the caller would otherwise start from a
// state that quietly lacks, say, the record of an epoch.
func (s *Store) PageRows() ([]PageRow, error) {
	rows, err := s.db.Query(`SELECT ref, nonce, body FROM pages`)
	if err != nil {
		return nil, fmt.Errorf("store: page rows: %w", err)
	}
	defer rows.Close()
	key := s.pageKey("concord-pages-seal-v1")
	var out []PageRow
	for rows.Next() {
		var refB, nonceB, sealed []byte
		if err := rows.Scan(&refB, &nonceB, &sealed); err != nil {
			return nil, fmt.Errorf("store: page rows: %w", err)
		}
		if len(nonceB) != nonceSize {
			return nil, fmt.Errorf("store: page row has a bad nonce")
		}
		var nonce [nonceSize]byte
		copy(nonce[:], nonceB)
		plain, ok := secretbox.Open(nil, sealed, &nonce, &key)
		if !ok {
			return nil, fmt.Errorf("store: page row does not open (wrong key or damaged database)")
		}
		row, ok := parsePageRow(plain)
		if !ok {
			return nil, fmt.Errorf("store: page row is malformed")
		}
		// The body names its own row. One copied under another ref is not
		// what its ref says it is.
		if !hmac.Equal(refB, s.pageRef(row.Kind, row.ID)) {
			return nil, fmt.Errorf("store: page row is not the one its place says (damaged or tampered database)")
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func parsePageRow(plain []byte) (PageRow, bool) {
	next := func() ([]byte, bool) {
		n, w := binary.Uvarint(plain)
		if w <= 0 || n > uint64(len(plain)-w) {
			return nil, false
		}
		field := plain[w : w+int(n)]
		plain = plain[w+int(n):]
		return field, true
	}
	kind, ok := next()
	if !ok {
		return PageRow{}, false
	}
	id, ok := next()
	if !ok {
		return PageRow{}, false
	}
	body, ok := next()
	if !ok {
		return PageRow{}, false
	}
	return PageRow{Kind: string(kind), ID: string(id), Body: append([]byte(nil), body...)}, true
}

// PageBlobPut stores one of this account's page pictures under its id (the
// hash that names the sealed blob). The blob is already sealed under the
// picture's own key; it is sealed again here, so the file gives no way to
// match it against a copy held elsewhere (a store's).
func (s *Store) PageBlobPut(id string, blob []byte) error {
	plain := make([]byte, 0, len(blob)+binary.MaxVarintLen64+pageBlobPad)
	plain = binary.AppendUvarint(plain, uint64(len(blob)))
	plain = append(plain, blob...)
	nonce, sealed, err := s.sealPage(s.pageKey("concord-pages-blob-v1"), plain, pageBlobPad)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO page_blobs (ref, nonce, body) VALUES (?, ?, ?) ON CONFLICT(ref) DO NOTHING`,
		s.pageRef("blob", id), nonce, sealed); err != nil {
		return fmt.Errorf("store: page picture put: %w", err)
	}
	return nil
}

// PageBlobGet returns a stored picture.
func (s *Store) PageBlobGet(id string) ([]byte, bool, error) {
	var nonceB, sealed []byte
	err := s.rd().QueryRow(`SELECT nonce, body FROM page_blobs WHERE ref = ?`, s.pageRef("blob", id)).Scan(&nonceB, &sealed)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: page picture get: %w", err)
	}
	if len(nonceB) != nonceSize {
		return nil, false, fmt.Errorf("store: page picture has a bad nonce")
	}
	var nonce [nonceSize]byte
	copy(nonce[:], nonceB)
	key := s.pageKey("concord-pages-blob-v1")
	plain, ok := secretbox.Open(nil, sealed, &nonce, &key)
	if !ok {
		return nil, false, fmt.Errorf("store: page picture does not open (wrong key or damaged database)")
	}
	n, w := binary.Uvarint(plain)
	if w <= 0 || n > uint64(len(plain)-w) {
		return nil, false, fmt.Errorf("store: page picture is malformed")
	}
	return plain[w : w+int(n)], true, nil
}

// PageBlobsKeep removes every stored picture whose id is not in keep, and
// returns how many went. It is how an erased post's pictures, and any left
// behind by an interrupted erase, are found: the caller knows every picture
// a kept post names.
func (s *Store) PageBlobsKeep(keep []string) (int, error) {
	want := make(map[string]bool, len(keep))
	for _, id := range keep {
		want[string(s.pageRef("blob", id))] = true
	}
	rows, err := s.db.Query(`SELECT ref FROM page_blobs`)
	if err != nil {
		return 0, fmt.Errorf("store: page pictures: %w", err)
	}
	var loose [][]byte
	for rows.Next() {
		var ref []byte
		if err := rows.Scan(&ref); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: page pictures: %w", err)
		}
		if !want[string(ref)] {
			loose = append(loose, ref)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("store: page pictures: %w", err)
	}
	for _, ref := range loose {
		if _, err := s.db.Exec(`DELETE FROM page_blobs WHERE ref = ?`, ref); err != nil {
			return 0, fmt.Errorf("store: page picture delete: %w", err)
		}
		s.pageStale.Store(true)
	}
	return len(loose), nil
}
