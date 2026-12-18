package store

import (
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/panel"
)

// The volatile lane at rest (docs/CHANNEL-PANELS.md §11, decision 4). A data
// cell (panel.IsData) is written to disk at most once every PanelDataWriteGap
// per register, and on Close. Between writes the newest cell is held here,
// and every read of the panel's cells (PanelCell, PanelCells, PanelTriples)
// sees it in place of the row on disk. A metric pushed every five seconds
// thus costs one small write every thirty, not six.
//
// What is held here is always a newer write of a register that has a row on
// disk: the first write of a register goes to disk at once. So the set of
// registers, their order and every cascade are the disk's, and a register
// whose row is gone (its anchor deleted, its author pruned) is not read from
// here; the entry is dropped when next met.

// PanelDataWriteGap is the least time between two disk writes of one data
// register.
var PanelDataWriteGap = 30 * time.Second

// panelDataFlushEvery is how often due entries are looked for.
const panelDataFlushEvery = 5 * time.Second

type volatileCell struct {
	c   panel.Cell
	tie []byte
}

type panelVolatile struct {
	mu    sync.Mutex
	cells map[panel.Key]volatileCell
	wrote map[panel.Key]time.Time // last disk write of a data register
}

func (v *panelVolatile) init() {
	if v.cells == nil {
		v.cells = map[panel.Key]volatileCell{}
		v.wrote = map[panel.Key]time.Time{}
	}
}

// heldVolatile returns the newer cell held in memory for k, if any. The
// caller has the disk row in hand: without one, the entry is stale.
func (s *Store) heldVolatile(k panel.Key) (volatileCell, bool) {
	s.pvol.mu.Lock()
	defer s.pvol.mu.Unlock()
	e, ok := s.pvol.cells[k]
	return e, ok
}

// volatileOf copies the cells held for one panel. Readers take it before
// they open a query, so no reader holds a pooled connection while it waits
// for pvol.mu: the lock order is pvol.mu, then the database, everywhere.
func (s *Store) volatileOf(panelID string) map[panel.Key]volatileCell {
	s.pvol.mu.Lock()
	defer s.pvol.mu.Unlock()
	var out map[panel.Key]volatileCell
	for k, e := range s.pvol.cells {
		if k.Panel == panelID {
			if out == nil {
				out = map[panel.Key]volatileCell{}
			}
			out[k] = e
		}
	}
	return out
}

// PanelDataPending reports how many data cells are held in memory, not yet
// on disk. For tests and diagnostics.
func (s *Store) PanelDataPending() int {
	s.pvol.mu.Lock()
	defer s.pvol.mu.Unlock()
	return len(s.pvol.cells)
}

// FlushPanelData writes the data cells held in memory to disk: those whose
// register was last written PanelDataWriteGap ago or more, or every one when
// all is set, in one transaction. It returns how many rows it wrote. The
// lock order is pvol.mu, then the database, as in PutPanelCell and
// DropPanelRegisters.
func (s *Store) FlushPanelData(all bool) int {
	now := time.Now()
	s.pvol.mu.Lock()
	defer s.pvol.mu.Unlock()
	// Forget the write times that no longer hold anything back, before this
	// pass stamps new ones.
	for k, t := range s.pvol.wrote {
		if _, held := s.pvol.cells[k]; !held && now.Sub(t) >= PanelDataWriteGap {
			delete(s.pvol.wrote, k)
		}
	}
	var due []panel.Key
	for k := range s.pvol.cells {
		if all || now.Sub(s.pvol.wrote[k]) >= PanelDataWriteGap {
			due = append(due, k)
		}
	}
	if len(due) == 0 {
		return 0
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0 // kept, and tried again at the next pass
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	wrote := map[panel.Key]bool{}
	for _, k := range due {
		ok, err := s.writeVolatile(tx, s.pvol.cells[k])
		if err != nil {
			return 0
		}
		wrote[k] = ok
	}
	if tx.Commit() != nil {
		return 0
	}
	n := 0
	for _, k := range due {
		delete(s.pvol.cells, k)
		if wrote[k] {
			s.pvol.wrote[k] = now
			n++
		}
	}
	return n
}

// writeVolatile puts a held cell over its row on disk, if the row and its
// anchor are still there. The held cell is always the newer: every write of
// the register goes through PutPanelCell, under pvol.mu, and a write to disk
// drops the entry. The caller holds pvol.mu.
func (s *Store) writeVolatile(q querier, e volatileCell) (bool, error) {
	c := e.c
	enc, nonce, err := s.sealBytes(c.Body)
	if err != nil {
		return false, err
	}
	res, err := q.Exec(`UPDATE panel_cells SET rev = ?, kind = ?, at = ?, body_enc = ?, nonce = ?, sig = ?, tie = ?
		WHERE panel_id = ? AND author = ? AND slot = ?
		  AND EXISTS (SELECT 1 FROM messages WHERE id = ? AND deleted = 0)`,
		int64(c.Rev), c.Kind, c.At, enc, nonce, c.Sig, nilIfEmpty(e.tie),
		c.Panel, c.Author, int64(c.Slot), c.Panel)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// panelDataFlushLoop writes due data cells every few seconds, and all of
// them when the store closes.
func (s *Store) panelDataFlushLoop() {
	defer s.bg.Done()
	t := time.NewTicker(panelDataFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-s.closing:
			s.FlushPanelData(true)
			return
		case <-t.C:
			s.FlushPanelData(false)
		}
	}
}

// PanelRowCounts is how many register rows and kept versions a panel has on
// disk. For tests and diagnostics.
func (s *Store) PanelRowCounts(panelID string) (cells, versions int, err error) {
	if err = s.rd().QueryRow(`SELECT COUNT(*) FROM panel_cells WHERE panel_id = ?`, panelID).Scan(&cells); err != nil {
		return
	}
	err = s.rd().QueryRow(`SELECT COUNT(*) FROM panel_cell_versions WHERE panel_id = ?`, panelID).Scan(&versions)
	return
}
