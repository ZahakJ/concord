package store

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"testing"

	"github.com/ZahakJ/concord/internal/panel"
)

func pData(k ed25519.PrivateKey, panelID string, slot uint16, rev uint64, kind, body string) panel.Cell {
	return panel.Sign(k, pGuild, pChan, panel.Cell{
		Panel: panelID, Author: []byte(k.Public().(ed25519.PublicKey)), Slot: slot, Rev: rev,
		Kind: kind, At: int64(rev) * 1000, Body: []byte(body),
	})
}

// §11, decisions 2 and 4: a thousand pushes to one register leave one row and
// no version, reach the disk at most once per gap, are read back newest
// from memory in between, and the newest survives a restart.
func TestPanelDataIsVolatile(t *testing.T) {
	path := t.TempDir() + "/concord.db"
	key := bytes.Repeat([]byte{0x42}, 32)
	s, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	m := anchor(t, s, pChan)
	k := pKey(7)
	var diskWrites int
	var last panel.Cell
	for i := 1; i <= 1000; i++ {
		c := pData(k, m.ID, 16, uint64(i), panel.KindSeries, fmt.Sprintf(`{"t0":1765700000,"dt":5,"v":[%d]}`, i))
		before := s.PanelDataPending()
		if !put(t, s, c) {
			t.Fatalf("push %d lost the fold", i)
		}
		if s.PanelDataPending() == before && before == 0 {
			diskWrites++
		}
		last = c
	}
	if diskWrites != 1 {
		t.Errorf("%d disk writes for a thousand pushes inside one gap, want 1", diskWrites)
	}
	if cells, versions := panelRows(t, s, m.ID); cells != 1 || versions != 0 {
		t.Fatalf("%d rows, %d versions", cells, versions)
	}
	// Reads see the newest, from memory; the disk still holds the first.
	got, ok, err := s.PanelCell(m.ID, last.Author, 16)
	if err != nil || !ok || got.Rev != 1000 || !bytes.Equal(got.Body, last.Body) {
		t.Fatalf("read back rev %d, %v %v", got.Rev, ok, err)
	}
	all, _ := s.PanelCells(m.ID, nil, 0, 0)
	tr, _ := s.PanelTriples(m.ID)
	if len(all) != 1 || all[0].Rev != 1000 || len(tr) != 1 || tr[0].Rev != 1000 || !bytes.Equal(tr[0].Tie, panel.Tie(pGuild, pChan, last)) {
		t.Fatalf("cells %v triples %v", all, tr)
	}
	var diskRev int64
	if err := s.db.QueryRow(`SELECT rev FROM panel_cells WHERE panel_id = ?`, m.ID).Scan(&diskRev); err != nil || diskRev != 1 {
		t.Fatalf("disk rev %d, %v", diskRev, err)
	}
	// An older push still loses against the held one.
	if put(t, s, pData(k, m.ID, 16, 999, panel.KindSeries, `{"t0":1,"dt":5,"v":[]}`)) {
		t.Fatal("an older push replaced the newer one held in memory")
	}
	// Restart: Close writes what is held.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, ok, _ = s2.PanelCell(m.ID, last.Author, 16)
	if !ok || got.Rev != 1000 || !bytes.Equal(got.Body, last.Body) || !panel.Verify(pGuild, pChan, got) {
		t.Fatalf("after a restart: rev %d ok %v", got.Rev, ok)
	}
}

// A held cell is written once its gap has passed; an item to the same
// register goes to disk at once and replaces it; a held cell of a deleted
// anchor, or of a pruned register, is never read or written.
func TestPanelDataFlushAndCascade(t *testing.T) {
	old := PanelDataWriteGap
	defer func() { PanelDataWriteGap = old }()
	s, _ := openTestStore(t)
	m := anchor(t, s, pChan)
	k := pKey(8)
	put(t, s, pData(k, m.ID, 16, 1, panel.KindNum, `{"v":1}`))
	put(t, s, pData(k, m.ID, 16, 2, panel.KindNum, `{"v":2}`))
	if s.PanelDataPending() != 1 {
		t.Fatal("the second push was not held")
	}
	PanelDataWriteGap = 0
	if n := s.FlushPanelData(false); n != 1 || s.PanelDataPending() != 0 {
		t.Fatalf("flushed %d, pending %d", n, s.PanelDataPending())
	}
	PanelDataWriteGap = old
	var rev int64
	_ = s.db.QueryRow(`SELECT rev FROM panel_cells WHERE panel_id = ?`, m.ID).Scan(&rev)
	if rev != 2 {
		t.Fatalf("disk rev %d after the flush", rev)
	}
	// A later push is held again (the flush counts as a write), and an item
	// in the register goes straight to disk over it.
	put(t, s, pData(k, m.ID, 16, 3, panel.KindNum, `{"v":3}`))
	if s.PanelDataPending() != 1 {
		t.Fatal("not held after a flush")
	}
	put(t, s, pData(k, m.ID, 16, 4, panel.KindItem, `{"t":"now an item"}`))
	if s.PanelDataPending() != 0 {
		t.Fatal("an item left a data cell held")
	}
	if _, versions := panelRows(t, s, m.ID); versions != 0 {
		t.Fatalf("%d versions of data cells", versions)
	}
	// Pruned: gone from memory with the row.
	put(t, s, pData(k, m.ID, 17, 1, panel.KindNum, `{"v":1}`))
	put(t, s, pData(k, m.ID, 17, 2, panel.KindNum, `{"v":2}`))
	if err := s.DropPanelRegisters(m.ID, []panel.Triple{{Author: []byte(k.Public().(ed25519.PublicKey)), Slot: 17}}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PanelCell(m.ID, []byte(k.Public().(ed25519.PublicKey)), 17); ok || s.PanelDataPending() != 0 {
		t.Fatal("a pruned register is still read")
	}
	// The anchor deleted: a held cell is not read and not written.
	put(t, s, pData(k, m.ID, 18, 1, panel.KindNum, `{"v":1}`))
	put(t, s, pData(k, m.ID, 18, 2, panel.KindNum, `{"v":2}`))
	if _, ok, err := s.MarkDeleted(m.ID, m.Sender, false); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if cells, _ := s.PanelCells(m.ID, nil, 0, 0); len(cells) != 0 {
		t.Fatalf("%d cells read after the anchor went", len(cells))
	}
	if n := s.FlushPanelData(true); n != 0 {
		t.Fatalf("%d rows written for a deleted anchor", n)
	}
	if cells, _ := panelRows(t, s, m.ID); cells != 0 {
		t.Fatalf("%d rows left", cells)
	}
}
