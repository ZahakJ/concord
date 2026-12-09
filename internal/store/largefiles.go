package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Large files (file token v2, internal/filecrypt): the chunks live as
// ciphertext in files under the data directory (internal/chunkstore), never
// here. This table holds one row per file: its size, how many chunks are
// verified, its state and whether this device sent or received it. What ties
// a file to messages is the blob index (blobrefs.go): a v2 token names its
// file id where a v1 token names its blob id, so a file is released, banned
// and kept by exactly the rules a blob is. ReleaseBlobs deletes the row of a
// file it bans; the caller removes the chunks from disk, and a sweep at start
// removes any on disk without a row.

// LargeFileState is where a file's chunks are.
type LargeFileState int

const (
	// LargeFilePartial: some chunks verified, not all.
	LargeFilePartial LargeFileState = 0
	// LargeFileComplete: every chunk verified on this device.
	LargeFileComplete LargeFileState = 1
	// LargeFileStaged: sealed here and not yet sent (the composer's
	// "Preparing" is done, the message has not gone).
	LargeFileStaged LargeFileState = 2
)

// LargeFileRole says how the file came to this device.
type LargeFileRole int

const (
	LargeFileReceived LargeFileRole = 0
	LargeFileSent     LargeFileRole = 1
)

// LargeFileRow is one large file's row.
type LargeFileRow struct {
	ID      string
	Size    int64 // plaintext bytes
	Chunks  int64
	Have    int64 // chunks verified on disk
	State   LargeFileState
	Role    LargeFileRole
	Created int64 // unix nanoseconds
	Used    int64 // unix nanoseconds, the last read or write
}

func (s *Store) migrateLargeFiles() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS large_files (
  file_id TEXT PRIMARY KEY,
  size    INTEGER NOT NULL,
  chunks  INTEGER NOT NULL,
  have    INTEGER NOT NULL DEFAULT 0,
  state   INTEGER NOT NULL DEFAULT 0,
  role    INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL,
  used    INTEGER NOT NULL
)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// ErrBanned is returned for a file this device removed with its message and
// will not hold again.
var ErrBanned = errors.New("store: removed from this device")

// AddLargeFile adds a file's row. A file already held keeps its row; a banned
// one is refused.
func (s *Store) AddLargeFile(r LargeFileRow) error {
	now := time.Now().UnixNano()
	if r.State == LargeFilePartial && r.Have >= r.Chunks && r.Chunks > 0 {
		r.State = LargeFileComplete
	}
	res, err := s.db.Exec(`INSERT INTO large_files (file_id, size, chunks, have, state, role, created, used)
		SELECT ?, ?, ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM banned_blobs WHERE blob_id = ?)
		ON CONFLICT(file_id) DO NOTHING`,
		r.ID, r.Size, r.Chunks, r.Have, int(r.State), int(r.Role), now, now, r.ID)
	if err != nil {
		return fmt.Errorf("store: add large file: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 && s.BlobBanned(r.ID) {
		return ErrBanned
	}
	return nil
}

const largeFileCols = `file_id, size, chunks, have, state, role, created, used`

func scanLargeFile(sc interface{ Scan(...any) error }) (LargeFileRow, error) {
	var r LargeFileRow
	var state, role int
	err := sc.Scan(&r.ID, &r.Size, &r.Chunks, &r.Have, &state, &role, &r.Created, &r.Used)
	r.State, r.Role = LargeFileState(state), LargeFileRole(role)
	return r, err
}

// LargeFile returns a file's row.
func (s *Store) LargeFile(id string) (LargeFileRow, bool, error) {
	r, err := scanLargeFile(s.rd().QueryRow(`SELECT `+largeFileCols+` FROM large_files WHERE file_id = ?`, id))
	if err == sql.ErrNoRows {
		return LargeFileRow{}, false, nil
	}
	if err != nil {
		return LargeFileRow{}, false, err
	}
	return r, true, nil
}

// LargeFiles returns every row.
func (s *Store) LargeFiles() ([]LargeFileRow, error) {
	return s.largeFilesWhere(`ORDER BY used`)
}

func (s *Store) largeFilesWhere(tail string, args ...any) ([]LargeFileRow, error) {
	rows, err := s.rd().Query(`SELECT `+largeFileCols+` FROM large_files `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LargeFileRow
	for rows.Next() {
		r, err := scanLargeFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetLargeFileHave records how many chunks are verified. A staged file
// stays staged; any other becomes complete once it has every chunk.
func (s *Store) SetLargeFileHave(id string, have int64) error {
	_, err := s.db.Exec(`UPDATE large_files SET have = ?1, used = ?2,
		state = CASE WHEN state = ?3 THEN state WHEN ?1 >= chunks THEN ?4 ELSE ?5 END
		WHERE file_id = ?6`, have, time.Now().UnixNano(), int(LargeFileStaged), int(LargeFileComplete), int(LargeFilePartial), id)
	if err != nil {
		return fmt.Errorf("store: large file progress: %w", err)
	}
	return nil
}

// MarkLargeFileSent turns a staged file into one this device sent.
func (s *Store) MarkLargeFileSent(id string) error {
	_, err := s.db.Exec(`UPDATE large_files SET state = ?, role = ?, used = ? WHERE file_id = ?`,
		int(LargeFileComplete), int(LargeFileSent), time.Now().UnixNano(), id)
	return err
}

// TouchLargeFile moves a file's recency to now.
func (s *Store) TouchLargeFile(id string) {
	_, _ = s.db.Exec(`UPDATE large_files SET used = ? WHERE file_id = ?`, time.Now().UnixNano(), id)
}

// DeleteLargeFile deletes a file's row (eviction, or a staged file never
// sent). It does not ban: an evicted file may be fetched again.
func (s *Store) DeleteLargeFile(id string) error {
	_, err := s.db.Exec(`DELETE FROM large_files WHERE file_id = ?`, id)
	return err
}

// LargeFileBytes is the plaintext size of every file held, staged ones
// included: what the large-file ceiling is measured against.
func (s *Store) LargeFileBytes() (int64, error) {
	var n int64
	err := s.rd().QueryRow(`SELECT coalesce(sum(size), 0) FROM large_files`).Scan(&n)
	return n, err
}

// LargeFileEvictable lists the complete files, least recently used first,
// leaving out those busy reports (a transfer in progress). Partial and
// staged files are never evicted.
func (s *Store) LargeFileEvictable(busy func(id string) bool) ([]LargeFileRow, error) {
	rows, err := s.largeFilesWhere(`WHERE state = ? ORDER BY used`, int(LargeFileComplete))
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if busy == nil || !busy(r.ID) {
			out = append(out, r)
		}
	}
	return out, nil
}
