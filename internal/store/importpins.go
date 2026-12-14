package store

import (
	"fmt"
	"strings"
	"time"
)

// Import pins: the guild each picture an import sealed on this device belongs
// to.
//
// The device that imports an archive pins its pictures (the attachments
// table's pinned column), and records here the guild the archive was
// imported into. Such a picture is passed on only to members of that guild
// (BlobServeScope). A pin made before the guild was recorded has no row here
// until ScopeImportPins gives it one, and is passed on to nobody meanwhile.

func (s *Store) migrateImportPins() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS import_pins (
  guild_id TEXT NOT NULL,
  blob_id  TEXT NOT NULL,
  PRIMARY KEY (guild_id, blob_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_import_pins_blob ON import_pins(blob_id);
CREATE INDEX IF NOT EXISTS idx_attachments_budget ON attachments(pinned, size, blob_id);
CREATE INDEX IF NOT EXISTS idx_attachments_lru ON attachments(pinned, last_used)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// PinImportedBlob pins blobID, a picture an import into guildID sealed on
// this device, and records the guild. A blob this device does not hold is
// left alone. An empty guildID pins without recording a guild.
func (s *Store) PinImportedBlob(guildID, blobID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	res, err := tx.Exec(`UPDATE attachments SET pinned = 1 WHERE blob_id = ?`, blobID)
	if err != nil {
		return fmt.Errorf("store: pin imported blob: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// The picture is not here to pin: never stored, or already evicted.
		// Silence here once hid an import losing all but its first gigabyte.
		return fmt.Errorf("store: pin imported blob: %s is not stored", blobID)
	}
	if guildID == "" {
		return tx.Commit()
	}
	if _, err := tx.Exec(`INSERT INTO import_pins (guild_id, blob_id) VALUES (?, ?) ON CONFLICT DO NOTHING`,
		guildID, blobID); err != nil {
		return fmt.Errorf("store: pin imported blob: %w", err)
	}
	return tx.Commit()
}

// UnscopedPins returns the pinned blobs that have neither an import's guild
// nor an archive reader's pin recorded: the pins an import made before the
// guild was recorded.
func (s *Store) UnscopedPins() (map[string]bool, error) {
	rows, err := s.rd().Query(`SELECT blob_id FROM attachments a WHERE a.pinned = 1
		AND NOT EXISTS (SELECT 1 FROM import_pins p WHERE p.blob_id = a.blob_id)
		AND NOT EXISTS (SELECT 1 FROM chronicle_pins c WHERE c.blob_id = a.blob_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ScopeImportPins records guildID for each of ids that is pinned and that no
// archive reader pinned: the caller passes the pictures of guildID's archives
// among the pins UnscopedPins returned, which an import made before the guild
// was recorded.
func (s *Store) ScopeImportPins(guildID string, ids []string) error {
	if guildID == "" || len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT INTO import_pins (guild_id, blob_id)
			SELECT ?1, ?2 WHERE EXISTS (SELECT 1 FROM attachments WHERE blob_id = ?2 AND pinned = 1)
			AND NOT EXISTS (SELECT 1 FROM chronicle_pins WHERE blob_id = ?2)
			ON CONFLICT DO NOTHING`, guildID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ErrBlobBanned is a blob this device refuses to store (ReleaseBlobs).
var ErrBlobBanned = fmt.Errorf("store: blob is banned on this device")

// SaveImportedBlob stores a picture an import sealed, pinned and recorded for
// its guild in one transaction, so it is never for a moment an evictable
// cache entry. It is not counted against the attachment cache (see
// evictAttachments) and runs no eviction: an importer's archive is not a
// cache. Storing a blob already held only pins it.
func (s *Store) SaveImportedBlob(guildID, blobID string, ct []byte) error {
	if err := s.failAt(OpSaveAttachment); err != nil {
		return fmt.Errorf("store: save imported blob: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	now := time.Now().UnixNano()
	res, err := tx.Exec(
		`INSERT INTO attachments (blob_id, ct, size, created, last_used, pinned)
		 SELECT ?, ?, ?, ?, ?, 1 WHERE NOT EXISTS (SELECT 1 FROM banned_blobs WHERE blob_id = ?)
		 ON CONFLICT(blob_id) DO UPDATE SET pinned = 1`,
		blobID, ct, len(ct), now, now, blobID)
	if err != nil {
		return fmt.Errorf("store: save imported blob: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrBlobBanned
	}
	if guildID != "" {
		if _, err := tx.Exec(`INSERT INTO import_pins (guild_id, blob_id) VALUES (?, ?) ON CONFLICT DO NOTHING`,
			guildID, blobID); err != nil {
			return fmt.Errorf("store: save imported blob: %w", err)
		}
	}
	return tx.Commit()
}

// BlobsStored reports how many of ids are stored on this device. An import
// checks every picture it sealed against it, so its result says what is
// actually held rather than what was written.
func (s *Store) BlobsStored(ids []string) (int, error) {
	n := 0
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		q := "SELECT COUNT(*) FROM attachments WHERE blob_id IN (?" + strings.Repeat(",?", len(chunk)-1) + ")"
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		var c int
		if err := s.rd().QueryRow(q, args...).Scan(&c); err != nil {
			return 0, err
		}
		n += c
	}
	return n, nil
}

// Path is the database file.
func (s *Store) Path() string { return s.path }

// SetAttachmentCapForTest lowers the attachment cache cap and returns the
// function that restores it. Tests only: the cap is 1 GiB, which no test can
// fill.
func SetAttachmentCapForTest(n int64) (restore func()) {
	old := maxAttachmentStore
	maxAttachmentStore = n
	return func() { maxAttachmentStore = old }
}

// ReleaseImportPinsOf is for an archive replaced by a new import into the
// same guild: drop is the files the replaced archive's pages named that the
// new archive does not. It takes back guildID's import pins on exactly those
// blobs, and deletes each that nothing else keeps: no other guild's import
// pin, no reader's archive pin, no held message, no scheduled send, no guild
// GIF pack. Other import pins of the guild (a link's picture, a mirrored
// Discord file) are never in drop and are untouched. Nothing is banned: this
// is not a removal, and a later import may store the same picture again.
//
// A held message is known by the blob index, so nothing is released while
// the index is incomplete (ErrBlobRefsIncomplete); the caller retries. It
// returns the deleted ids.
func (s *Store) ReleaseImportPinsOf(guildID string, drop []string) ([]string, error) {
	if len(drop) == 0 {
		return nil, nil
	}
	if !s.BlobRefsComplete() {
		return nil, ErrBlobRefsIncomplete
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var queued map[string]bool
	var deleted []string
	for _, id := range drop {
		res, err := tx.Exec(`DELETE FROM import_pins WHERE guild_id = ? AND blob_id = ?`, guildID, id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue // not this guild's import pin: not the release's to touch
		}
		var kept int
		if err := tx.QueryRow(`SELECT
			EXISTS (SELECT 1 FROM import_pins WHERE blob_id = ?1)
			OR EXISTS (SELECT 1 FROM chronicle_pins WHERE blob_id = ?1)
			OR EXISTS (SELECT 1 FROM blob_refs WHERE blob_id = ?1)
			OR EXISTS (SELECT 1 FROM guild_gifs WHERE id = ?1)`, id).Scan(&kept); err != nil {
			return nil, err
		}
		if kept != 0 {
			continue
		}
		if queued == nil {
			if queued, err = s.queuedBlobIDs(tx); err != nil {
				return nil, err
			}
		}
		if queued[id] {
			if _, err := tx.Exec(`UPDATE attachments SET pinned = 0 WHERE blob_id = ?`, id); err != nil {
				return nil, err
			}
			continue
		}
		if _, err := tx.Exec(`DELETE FROM attachments WHERE blob_id = ?`, id); err != nil {
			return nil, err
		}
		deleted = append(deleted, id)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return deleted, nil
}

// AttachmentCount is how many blobs this device holds.
func (s *Store) AttachmentCount() (int, error) {
	var n int
	err := s.rd().QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&n)
	return n, err
}
