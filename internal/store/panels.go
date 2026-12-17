package store

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/secretbox"

	"github.com/ZahakJ/concord/internal/panel"
)

// Channel panels (docs/CHANNEL-PANELS.md §6.2). One row per register: the
// cell a device holds for (panel, author, slot). The body is sealed whole
// with the store key, a fresh nonce per write, and read back as the exact
// bytes that arrived, so the author's signature stays true on every re-serve.
// In the clear: the panel id, the author's key, the slot, the revision, the
// kind and the author's time, the class of fact the messages table already
// exposes.
//
// When an item cell is replaced the body it replaces is kept, sealed, up to
// panel.MaxVersions per register, the first and the last always kept.
//
// Cells live and die with their anchor: every path that tombstones or removes
// a message row removes the cells and versions of the panel it anchors, in
// the same transaction (dropRemnants, the prune, the channel and guild drops).

func (s *Store) migratePanels() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS panel_cells (
  panel_id TEXT NOT NULL,
  author   BLOB NOT NULL,
  slot     INTEGER NOT NULL,
  rev      INTEGER NOT NULL,
  kind     TEXT NOT NULL,
  at       INTEGER NOT NULL,
  body_enc BLOB NOT NULL,
  nonce    BLOB NOT NULL,
  sig      BLOB NOT NULL,
  PRIMARY KEY (panel_id, author, slot)
);
CREATE TABLE IF NOT EXISTS panel_cell_versions (
  seq      INTEGER PRIMARY KEY AUTOINCREMENT,
  panel_id TEXT NOT NULL,
  author   BLOB NOT NULL,
  slot     INTEGER NOT NULL,
  body_enc BLOB NOT NULL,
  nonce    BLOB NOT NULL,
  at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_panel_cell_versions ON panel_cell_versions(panel_id, author, slot, seq)`); err != nil {
		return fmt.Errorf("store: migrate panels: %w", err)
	}
	// tie: panel.Tie of the cell held, so a sync digest is built without
	// opening a body. NULL on a row written before the column; the caller
	// then opens the cells instead.
	if _, err := s.db.Exec(`ALTER TABLE panel_cells ADD COLUMN tie BLOB`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("store: migrate panels: %w", err)
	}
	return nil
}

func (s *Store) sealBytes(plain []byte) (enc, nonce []byte, err error) {
	var n [nonceSize]byte
	if _, err := rand.Read(n[:]); err != nil {
		return nil, nil, err
	}
	return secretbox.Seal(nil, plain, &n, &s.key), n[:], nil
}

func (s *Store) openBytes(enc, nonceB []byte) ([]byte, error) {
	if len(nonceB) != nonceSize {
		return nil, fmt.Errorf("store: bad nonce length %d", len(nonceB))
	}
	var n [nonceSize]byte
	copy(n[:], nonceB)
	plain, ok := secretbox.Open(nil, enc, &n, &s.key)
	if !ok {
		return nil, fmt.Errorf("store: panel cell decryption failed")
	}
	if len(plain) == 0 {
		return nil, nil
	}
	return plain, nil
}

const panelCellCols = `panel_id, author, slot, rev, kind, at, body_enc, nonce, sig`

func (s *Store) scanPanelCell(sc interface{ Scan(...any) error }) (panel.Cell, error) {
	var c panel.Cell
	var slot int64
	var rev int64
	var enc, nonce []byte
	if err := sc.Scan(&c.Panel, &c.Author, &slot, &rev, &c.Kind, &c.At, &enc, &nonce, &c.Sig); err != nil {
		return panel.Cell{}, err
	}
	c.Slot, c.Rev = uint16(slot), uint64(rev)
	body, err := s.openBytes(enc, nonce)
	if err != nil {
		return panel.Cell{}, err
	}
	c.Body = body
	return c, nil
}

// PanelCell returns the cell held in one register.
func (s *Store) PanelCell(panelID string, author []byte, slot uint16) (panel.Cell, bool, error) {
	c, ok, err := s.panelCellQ(s.rd(), panelID, author, slot)
	if err != nil || !ok {
		return c, ok, err
	}
	if e, held := s.heldVolatile(panel.KeyOf(c)); held {
		return e.c, true, nil
	}
	return c, true, nil
}

func (s *Store) panelCellQ(q querier, panelID string, author []byte, slot uint16) (panel.Cell, bool, error) {
	c, err := s.scanPanelCell(q.QueryRow(`SELECT `+panelCellCols+` FROM panel_cells WHERE panel_id = ? AND author = ? AND slot = ?`, panelID, author, int64(slot)))
	if err == sql.ErrNoRows {
		return panel.Cell{}, false, nil
	}
	if err != nil {
		return panel.Cell{}, false, err
	}
	return c, true, nil
}

// PutPanelCell folds c into its register: it is written when the register is
// empty or when beats says c replaces the held cell (panel.Beats, which needs
// the guild and channel the caller knows). The read and the write are one
// transaction, so two arrivals for one register cannot both win. It reports
// whether c was written.
//
// It writes only to a register whose anchor this device holds, live, in the
// table of messages: a cell for a row that is gone, or never was, would sit
// outside every cascade.
func (s *Store) PutPanelCell(c panel.Cell, tie []byte, beats func(held panel.Cell) bool) (bool, error) {
	// Every write of a register passes here, one at a time, so the cell held
	// in memory (panelvolatile.go) and the row on disk never race.
	s.pvol.mu.Lock()
	defer s.pvol.mu.Unlock()
	s.pvol.init()
	k := panel.KeyOf(c)
	ov, hasOv := s.pvol.cells[k]
	if panel.IsData(c.Kind) && time.Since(s.pvol.wrote[k]) < PanelDataWriteGap {
		// The register was written to disk a moment ago: hold this one in
		// memory, over a row that must still be there.
		var live int
		if err := s.rd().QueryRow(`SELECT COUNT(*) FROM messages WHERE id = ? AND deleted = 0`, c.Panel).Scan(&live); err != nil {
			return false, err
		}
		if live == 0 {
			return false, nil
		}
		held, ok, err := s.panelCellQ(s.rd(), c.Panel, c.Author, c.Slot)
		if err != nil {
			return false, err
		}
		if ok {
			if hasOv {
				held = ov.c
			}
			if !beats(held) {
				return false, nil
			}
			s.pvol.cells[k] = volatileCell{c: c, tie: append([]byte(nil), tie...)}
			return true, nil
		}
		// No row: the first write of the register goes to disk.
		delete(s.pvol.cells, k)
		hasOv = false
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var live int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM messages WHERE id = ? AND deleted = 0`, c.Panel).Scan(&live); err != nil {
		return false, err
	}
	if live == 0 {
		return false, nil
	}
	held, ok, err := s.panelCellQ(tx, c.Panel, c.Author, c.Slot)
	if err != nil {
		return false, err
	}
	if ok && hasOv {
		held = ov.c
	}
	if ok && !beats(held) {
		return false, nil
	}
	enc, nonce, err := s.sealBytes(c.Body)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`INSERT INTO panel_cells (`+panelCellCols+`, tie) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (panel_id, author, slot) DO UPDATE SET rev = excluded.rev, kind = excluded.kind, at = excluded.at,
		  body_enc = excluded.body_enc, nonce = excluded.nonce, sig = excluded.sig, tie = excluded.tie`,
		c.Panel, c.Author, int64(c.Slot), int64(c.Rev), c.Kind, c.At, enc, nonce, c.Sig, nilIfEmpty(tie)); err != nil {
		return false, err
	}
	// Data cells keep no versions (§11): the window is the history.
	if ok && held.Kind == panel.KindItem && len(held.Body) > 0 && !bytes.Equal(held.Body, c.Body) {
		if err := s.keepPanelVersion(tx, held); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	delete(s.pvol.cells, k)
	if panel.IsData(c.Kind) {
		s.pvol.wrote[k] = time.Now()
	} else {
		delete(s.pvol.wrote, k)
	}
	return true, nil
}

// keepPanelVersion records a replaced item body and trims the register's
// history to panel.MaxVersions, dropping the second-oldest until it fits, so
// the first and the last survive.
func (s *Store) keepPanelVersion(q querier, held panel.Cell) error {
	enc, nonce, err := s.sealBytes(held.Body)
	if err != nil {
		return err
	}
	if _, err := q.Exec(`INSERT INTO panel_cell_versions (panel_id, author, slot, body_enc, nonce, at) VALUES (?, ?, ?, ?, ?, ?)`,
		held.Panel, held.Author, int64(held.Slot), enc, nonce, held.At); err != nil {
		return err
	}
	for {
		rows, err := q.Query(`SELECT seq FROM panel_cell_versions WHERE panel_id = ? AND author = ? AND slot = ? ORDER BY seq`, held.Panel, held.Author, int64(held.Slot))
		if err != nil {
			return err
		}
		var seqs []int64
		for rows.Next() {
			var seq int64
			if err := rows.Scan(&seq); err != nil {
				rows.Close()
				return err
			}
			seqs = append(seqs, seq)
		}
		rows.Close()
		if len(seqs) <= panel.MaxVersions {
			return nil
		}
		if _, err := q.Exec(`DELETE FROM panel_cell_versions WHERE seq = ?`, seqs[1]); err != nil {
			return err
		}
	}
}

// PanelVersion is one body an item register held before it was replaced.
type PanelVersion struct {
	Body []byte
	At   int64 // the author's time on the replaced cell, unix ms
}

// PanelVersions returns a register's kept bodies, oldest first.
func (s *Store) PanelVersions(panelID string, author []byte, slot uint16) ([]PanelVersion, error) {
	rows, err := s.rd().Query(`SELECT body_enc, nonce, at FROM panel_cell_versions WHERE panel_id = ? AND author = ? AND slot = ? ORDER BY seq`, panelID, author, int64(slot))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PanelVersion
	for rows.Next() {
		var enc, nonce []byte
		var at int64
		if err := rows.Scan(&enc, &nonce, &at); err != nil {
			return nil, err
		}
		b, err := s.openBytes(enc, nonce)
		if err != nil {
			continue
		}
		out = append(out, PanelVersion{Body: b, At: at})
	}
	return out, rows.Err()
}

// PanelCells returns every cell of a panel in key order, (author, slot), from
// just past after (panel.OrderKey of the last register already had; "" for
// the start), at most limit (0 for all).
func (s *Store) PanelCells(panelID string, afterAuthor []byte, afterSlot uint16, limit int) ([]panel.Cell, error) {
	q := `SELECT ` + panelCellCols + ` FROM panel_cells WHERE panel_id = ?`
	args := []any{panelID}
	if len(afterAuthor) > 0 {
		q += ` AND (author > ? OR (author = ? AND slot > ?))`
		args = append(args, afterAuthor, afterAuthor, int64(afterSlot))
	}
	q += ` ORDER BY author, slot`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	held := s.volatileOf(panelID)
	rows, err := s.rd().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []panel.Cell
	for rows.Next() {
		c, err := s.scanPanelCell(rows)
		if err != nil {
			return nil, err
		}
		if e, ok := held[panel.KeyOf(c)]; ok {
			c = e.c
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PanelTriples returns a panel's registers as (author, slot, rev), in key
// order, with the tie stored beside each, without opening a body. A row
// written before the tie column has none; the caller opens its cells then.
func (s *Store) PanelTriples(panelID string) ([]panel.Triple, error) {
	held := s.volatileOf(panelID)
	rows, err := s.rd().Query(`SELECT author, slot, rev, tie FROM panel_cells WHERE panel_id = ? ORDER BY author, slot`, panelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []panel.Triple
	for rows.Next() {
		var t panel.Triple
		var slot, rev int64
		if err := rows.Scan(&t.Author, &slot, &rev, &t.Tie); err != nil {
			return nil, err
		}
		t.Slot, t.Rev = uint16(slot), uint64(rev)
		if e, ok := held[panel.Key{Panel: panelID, Author: string(t.Author), Slot: t.Slot}]; ok {
			t.Rev, t.Tie = e.c.Rev, e.tie
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PanelsWithCells lists the live anchors in a channel that hold any cell,
// pinned first, then newest, at most limit.
//
// It starts from the panels that have cells, which are few, and looks each
// anchor up by its id. Started from the channel's messages it reads every
// live row of the channel to find them, and sync asks this of every channel
// of a guild on every pass, on both sides. CROSS JOIN fixes that order.
func (s *Store) PanelsWithCells(channelID string, limit int) ([]string, error) {
	rows, err := s.rd().Query(`SELECT m.id FROM (SELECT DISTINCT panel_id FROM panel_cells) p
		CROSS JOIN messages m ON m.id = p.panel_id
		WHERE m.channel_id = ? AND m.deleted = 0
		ORDER BY m.pinned DESC, m.sent DESC LIMIT ?`, channelID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PanelsWithCellsPerAuthor is PanelsWithCells with at most perAuthor anchors
// of each sender, newest first within a sender, so that one author's many
// panels cannot push everyone else's out of the limit (a dashboard's grid,
// app/dashboard.go). The limit takes every author's newest before anyone's
// second newest, and so on: no number of authors with newer anchors pushes
// another author's newest out. Pinned anchors are not preferred: a
// dashboard's are not pinned, and this order is only what is read.
func (s *Store) PanelsWithCellsPerAuthor(channelID string, perAuthor, limit int) ([]string, error) {
	rows, err := s.rd().Query(`SELECT id FROM (
		SELECT m.id AS id, m.sent AS sent,
			ROW_NUMBER() OVER (PARTITION BY m.sender ORDER BY m.sent DESC, m.id DESC) AS k
		FROM (SELECT DISTINCT panel_id FROM panel_cells) p
		CROSS JOIN messages m ON m.id = p.panel_id
		WHERE m.channel_id = ? AND m.deleted = 0)
		WHERE k <= ? ORDER BY k ASC, sent DESC, id DESC LIMIT ?`, channelID, perAuthor, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DropPanelRegisters removes the named registers of a panel, cells and kept
// versions, in one transaction. It is for cells whose author has lost its
// standing (app.prunePanel): nothing shows them and nothing serves them, so
// kept they would only accumulate.
func (s *Store) DropPanelRegisters(panelID string, regs []panel.Triple) error {
	if len(regs) == 0 {
		return nil
	}
	// pvol.mu, then the database: the one lock order (panelvolatile.go).
	s.pvol.mu.Lock()
	defer s.pvol.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, r := range regs {
		k := panel.Key{Panel: panelID, Author: string(r.Author), Slot: r.Slot}
		delete(s.pvol.cells, k)
		delete(s.pvol.wrote, k)
		if _, err := tx.Exec(`DELETE FROM panel_cell_versions WHERE panel_id = ? AND author = ? AND slot = ?`, panelID, r.Author, int64(r.Slot)); err != nil {
			return fmt.Errorf("store: drop panel register versions: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM panel_cells WHERE panel_id = ? AND author = ? AND slot = ?`, panelID, r.Author, int64(r.Slot)); err != nil {
			return fmt.Errorf("store: drop panel register: %w", err)
		}
	}
	return tx.Commit()
}

// dropPanel removes a panel's cells and kept versions: its anchor is being
// tombstoned or removed in the same transaction.
func dropPanel(q querier, panelID string) error {
	if _, err := q.Exec(`DELETE FROM panel_cell_versions WHERE panel_id = ?`, panelID); err != nil {
		return fmt.Errorf("store: drop panel versions: %w", err)
	}
	if _, err := q.Exec(`DELETE FROM panel_cells WHERE panel_id = ?`, panelID); err != nil {
		return fmt.Errorf("store: drop panel cells: %w", err)
	}
	return nil
}

// dropPanelsWhere removes the cells and versions of every panel whose anchor
// id the subquery yields, with its arguments.
func dropPanelsWhere(q querier, ids string, args ...any) error {
	if _, err := q.Exec(`DELETE FROM panel_cell_versions WHERE panel_id IN (`+ids+`)`, args...); err != nil {
		return fmt.Errorf("store: drop panel versions: %w", err)
	}
	if _, err := q.Exec(`DELETE FROM panel_cells WHERE panel_id IN (`+ids+`)`, args...); err != nil {
		return fmt.Errorf("store: drop panel cells: %w", err)
	}
	return nil
}
