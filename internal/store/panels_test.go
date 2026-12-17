package store

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

const (
	pGuild = "0123456789abcdef0123456789abcdef"
	pChan  = "chan-1"
)

func pKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func pCell(k ed25519.PrivateKey, panelID string, slot uint16, rev uint64, body string) panel.Cell {
	return panel.Sign(k, pGuild, pChan, panel.Cell{
		Panel: panelID, Author: []byte(k.Public().(ed25519.PublicKey)), Slot: slot, Rev: rev,
		Kind: panel.KindItem, At: int64(rev) * 1000, Body: []byte(body),
	})
}

func beatsIn(c panel.Cell) func(panel.Cell) bool {
	return func(held panel.Cell) bool { return panel.Beats(pGuild, pChan, c, held) }
}

func anchor(t *testing.T, s *Store, ch string) domain.Message {
	t.Helper()
	m, _ := domain.NewMessage(ch, []byte("owner-key"), "Panel: Projects.\n"+panel.Marker)
	if _, err := s.SaveMessage(m); err != nil {
		t.Fatal(err)
	}
	return m
}

func put(t *testing.T, s *Store, c panel.Cell) bool {
	t.Helper()
	ok, err := s.PutPanelCell(c, panel.Tie(pGuild, pChan, c), beatsIn(c))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func panelRows(t *testing.T, s *Store, id string) (cells, versions int) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM panel_cells WHERE panel_id = ?`, id).Scan(&cells); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM panel_cell_versions WHERE panel_id = ?`, id).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	return
}

// The body read back is the bytes that were written, whatever they are, and
// the cell still verifies.
func TestPanelCellBodyIsByteIdentical(t *testing.T) {
	s, _ := openTestStore(t)
	a := anchor(t, s, pChan)
	k := pKey(1)
	body := "{ \"t\" : \"<b>&amp;</b>\" ,\n \"x\":\"‮\" }"
	c := pCell(k, a.ID, 16, 1, body)
	if !put(t, s, c) {
		t.Fatal("first write not stored")
	}
	got, ok, err := s.PanelCell(a.ID, c.Author, 16)
	if err != nil || !ok {
		t.Fatalf("PanelCell: %v %v", ok, err)
	}
	if string(got.Body) != body || !bytes.Equal(got.Sig, c.Sig) || !panel.Verify(pGuild, pChan, got) {
		t.Fatalf("read back %q", got.Body)
	}
	// A cleared register reads back as an empty body that still verifies.
	cl := pCell(k, a.ID, 16, 2, "")
	put(t, s, cl)
	got, _, _ = s.PanelCell(a.ID, c.Author, 16)
	if len(got.Body) != 0 || !panel.Verify(pGuild, pChan, got) {
		t.Fatalf("cleared cell reads back as %q", got.Body)
	}
}

// A lower revision does not overwrite a higher one, and an equal one is
// decided by the hash.
func TestPanelCellLowerRevisionLoses(t *testing.T) {
	s, _ := openTestStore(t)
	a := anchor(t, s, pChan)
	k := pKey(2)
	put(t, s, pCell(k, a.ID, 16, 5, `{"t":"five"}`))
	if put(t, s, pCell(k, a.ID, 16, 4, `{"t":"four"}`)) {
		t.Fatal("a lower revision was written")
	}
	if put(t, s, pCell(k, a.ID, 16, 5, `{"t":"five"}`)) {
		t.Fatal("the same cell was written twice")
	}
	got, _, _ := s.PanelCell(a.ID, []byte(k.Public().(ed25519.PublicKey)), 16)
	if got.Rev != 5 {
		t.Fatalf("held rev %d", got.Rev)
	}
}

// No cell is stored for an anchor that is not held, or is deleted.
func TestPanelCellNeedsALiveAnchor(t *testing.T) {
	s, _ := openTestStore(t)
	k := pKey(3)
	if put(t, s, pCell(k, "no-such-anchor", 16, 1, "{}")) {
		t.Fatal("a cell was stored for an anchor that is not held")
	}
	a := anchor(t, s, pChan)
	if _, _, err := s.MarkDeleted(a.ID, a.Sender, false); err != nil {
		t.Fatal(err)
	}
	if put(t, s, pCell(k, a.ID, 16, 1, "{}")) {
		t.Fatal("a cell was stored for a deleted anchor")
	}
}

// Versions cap at eight, keeping the first and the last.
func TestPanelVersionsCapAtEight(t *testing.T) {
	s, _ := openTestStore(t)
	a := anchor(t, s, pChan)
	k := pKey(4)
	for rev := uint64(1); rev <= 20; rev++ {
		put(t, s, pCell(k, a.ID, 16, rev, fmt.Sprintf(`{"t":"v%d"}`, rev)))
	}
	vs, err := s.PanelVersions(a.ID, []byte(k.Public().(ed25519.PublicKey)), 16)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != panel.MaxVersions {
		t.Fatalf("%d versions kept", len(vs))
	}
	if string(vs[0].Body) != `{"t":"v1"}` || string(vs[len(vs)-1].Body) != `{"t":"v19"}` {
		t.Fatalf("first %s, last %s", vs[0].Body, vs[len(vs)-1].Body)
	}
	// Data kinds keep no versions.
	d := pCell(k, a.ID, 17, 1, `{"v":1}`)
	d.Kind = "num"
	d = panel.Sign(k, pGuild, pChan, d)
	put(t, s, d)
	d2 := d
	d2.Rev, d2.Body = 2, []byte(`{"v":2}`)
	d2 = panel.Sign(k, pGuild, pChan, d2)
	put(t, s, d2)
	if vs, _ := s.PanelVersions(a.ID, d.Author, 17); len(vs) != 0 {
		t.Fatalf("a data cell kept %d versions", len(vs))
	}
}

// Key order and resume.
func TestPanelCellsKeyOrder(t *testing.T) {
	s, _ := openTestStore(t)
	a := anchor(t, s, pChan)
	var keys []ed25519.PrivateKey
	for i := byte(0); i < 3; i++ {
		keys = append(keys, pKey(10+i))
		for slot := uint16(16); slot < 19; slot++ {
			put(t, s, pCell(keys[i], a.ID, slot, 1, "{}"))
		}
	}
	all, err := s.PanelCells(a.ID, nil, 0, 0)
	if err != nil || len(all) != 9 {
		t.Fatalf("PanelCells: %d %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if panel.OrderKey(all[i-1].Author, all[i-1].Slot) >= panel.OrderKey(all[i].Author, all[i].Slot) {
			t.Fatal("not in key order")
		}
	}
	rest, _ := s.PanelCells(a.ID, all[3].Author, all[3].Slot, 2)
	if len(rest) != 2 || !bytes.Equal(rest[0].Sig, all[4].Sig) {
		t.Fatal("resume after a key is wrong")
	}
	tr, _ := s.PanelTriples(a.ID)
	if len(tr) != 9 || panel.Digest(tr) == panel.Digest(tr[:8]) {
		t.Fatal("triples")
	}
	ids, _ := s.PanelsWithCells(pChan, 64)
	if len(ids) != 1 || ids[0] != a.ID {
		t.Fatalf("PanelsWithCells: %v", ids)
	}
}

// withPanel stores an anchor with a cell and a kept version.
func withPanel(t *testing.T, s *Store, ch string) domain.Message {
	t.Helper()
	a := anchor(t, s, ch)
	k := pKey(20)
	put(t, s, pCell(k, a.ID, 16, 1, `{"t":"first"}`))
	put(t, s, pCell(k, a.ID, 16, 2, `{"t":"second"}`))
	if c, v := panelRows(t, s, a.ID); c != 1 || v != 1 {
		t.Fatalf("setup: %d cells, %d versions", c, v)
	}
	return a
}

func noPanel(t *testing.T, s *Store, id, what string) {
	t.Helper()
	if c, v := panelRows(t, s, id); c != 0 || v != 0 {
		t.Errorf("%s: %d cells and %d versions left", what, c, v)
	}
}

// Deleting, expiring, tombstoning by sync, pruning and dropping the channel
// or guild of an anchor leave no cell and no version.
func TestPanelGoesWithItsAnchor(t *testing.T) {
	s, _ := openTestStore(t)

	a := withPanel(t, s, pChan)
	if _, ok, err := s.MarkDeleted(a.ID, a.Sender, false); err != nil || !ok {
		t.Fatal(err)
	}
	noPanel(t, s, a.ID, "delete")

	a = withPanel(t, s, pChan)
	if _, ok, err := s.MarkDisappeared(a.ID); err != nil || !ok {
		t.Fatal(err)
	}
	noPanel(t, s, a.ID, "expiry")

	a = withPanel(t, s, pChan)
	dead := a
	dead.Content, dead.Deleted, dead.Updated = "", true, time.Now().Add(time.Hour)
	if changed, err := s.UpsertSyncedMessage(dead, "self", true); err != nil || !changed {
		t.Fatalf("synced tombstone: %v %v", changed, err)
	}
	noPanel(t, s, a.ID, "synced tombstone")

	a = withPanel(t, s, pChan)
	if _, err := s.PruneMessagesBefore([]string{pChan}, time.Now().Add(time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	noPanel(t, s, a.ID, "prune")

	a = withPanel(t, s, "chan-2")
	if err := s.DeleteChannel("chan-2"); err != nil {
		t.Fatal(err)
	}
	noPanel(t, s, a.ID, "channel drop")
}

// What a deleted panel leaves is zeroed in the file (secure_delete), and the
// file never holds an item's text in the clear.
func TestPanelLeavesNoSealedCopyAndNoClearText(t *testing.T) {
	s, path := openTestStore(t)
	const title = "Quarterly launch plan, codename Halcyon"
	var anchors []domain.Message
	var sealed [][]byte
	for i := 0; i < 20; i++ {
		a := anchor(t, s, pChan)
		anchors = append(anchors, a)
		k := pKey(byte(30 + i))
		for rev := uint64(1); rev <= 3; rev++ {
			put(t, s, pCell(k, a.ID, 16, rev, fmt.Sprintf(`{"t":"%s %d"}`, title, rev)))
		}
	}
	s.CheckpointDeletes()
	rows, err := s.db.Query(`SELECT body_enc FROM panel_cells UNION ALL SELECT body_enc FROM panel_cell_versions`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var b []byte
		_ = rows.Scan(&b)
		sealed = append(sealed, b)
	}
	rows.Close()
	if len(sealed) != 60 {
		t.Fatalf("%d sealed bodies", len(sealed))
	}
	for _, f := range []string{path, path + "-wal"} {
		b, _ := os.ReadFile(f)
		if bytes.Contains(b, []byte("Halcyon")) {
			t.Fatalf("%s holds an item title in the clear", f)
		}
	}
	if left := sealedLeft(t, path, sealed); left != len(sealed) {
		t.Fatalf("scan found %d of %d before the delete", left, len(sealed))
	}
	for _, a := range anchors {
		if _, _, err := s.MarkDeleted(a.ID, a.Sender, false); err != nil {
			t.Fatal(err)
		}
	}
	s.CheckpointDeletes()
	if left := sealedLeft(t, path, sealed); left != 0 {
		t.Fatalf("%d sealed panel bodies left in the file after the anchors were deleted", left)
	}
}

// PanelsWithCells is asked of every channel on every sync pass. It must find
// its panels from the cells, by anchor id, and never by reading the channel's
// messages through.
func TestPanelsWithCellsDoesNotScanMessages(t *testing.T) {
	s, _ := openTestStore(t)
	a := anchor(t, s, pChan)
	b := anchor(t, s, pChan)
	other := anchor(t, s, "chan-2")
	bare := anchor(t, s, pChan)
	k := pKey(1)
	for _, id := range []string{a.ID, b.ID, other.ID} {
		c := pCell(k, id, 16, 1, `{"t":"x"}`)
		if ok, err := s.PutPanelCell(c, nil, beatsIn(c)); err != nil || !ok {
			t.Fatalf("put: %v %v", ok, err)
		}
	}
	ids, err := s.PanelsWithCells(pChan, 64)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if len(ids) != 2 || !got[a.ID] || !got[b.ID] || got[other.ID] || got[bare.ID] {
		t.Fatalf("panels with cells in the channel: %v", ids)
	}
	if ids, _ := s.PanelsWithCells(pChan, 1); len(ids) != 1 {
		t.Fatalf("limit 1 gave %d", len(ids))
	}
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT m.id FROM (SELECT DISTINCT panel_id FROM panel_cells) p
		CROSS JOIN messages m ON m.id = p.panel_id
		WHERE m.channel_id = ? AND m.deleted = 0
		ORDER BY m.pinned DESC, m.sent DESC LIMIT ?`, pChan, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if strings.Contains(plan, "SCAN m") || !strings.Contains(plan, "SEARCH m USING") {
		t.Fatalf("the query reads the messages table through:\n%s", plan)
	}
}

// PanelsWithCellsPerAuthor keeps at most perAuthor anchors of each sender,
// takes every author's newest before anyone's second within the limit, and
// skips deleted anchors.
func TestPanelsWithCellsPerAuthor(t *testing.T) {
	s, _ := openTestStore(t)
	base := time.Now().Add(-time.Hour)
	mk := func(sender string, at time.Duration) string {
		m, _ := domain.NewMessage(pChan, []byte(sender), "x panel — update Concord to see it live.\n"+panel.Marker)
		m.Sent = base.Add(at)
		if _, err := s.SaveMessage(m); err != nil {
			t.Fatal(err)
		}
		c := pCell(pKey(1), m.ID, 16, 1, `{"t":"x"}`)
		if ok, err := s.PutPanelCell(c, nil, beatsIn(c)); err != nil || !ok {
			t.Fatalf("put: %v %v", ok, err)
		}
		return m.ID
	}
	curator := mk("curator", 0) // the oldest anchor of all
	var flood []string
	for i := 0; i < 5; i++ {
		flood = append(flood, mk("flooder", time.Duration(i+1)*time.Minute))
	}
	other := mk("other", 30*time.Minute)
	ids, err := s.PanelsWithCellsPerAuthor(pChan, 3, 64)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if len(ids) != 5 || !got[curator] || !got[other] || got[flood[0]] || got[flood[1]] || !got[flood[4]] {
		t.Fatalf("per author: %v", ids)
	}
	// A limit of 3 holds each author's newest, the oldest curator's too.
	ids, _ = s.PanelsWithCellsPerAuthor(pChan, 3, 3)
	got = map[string]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if len(ids) != 3 || !got[curator] || !got[other] || !got[flood[4]] {
		t.Fatalf("limit 3: %v", ids)
	}
	if _, _, err := s.MarkDeleted(other, []byte("other"), false); err != nil {
		t.Fatal(err)
	}
	ids, _ = s.PanelsWithCellsPerAuthor(pChan, 3, 64)
	for _, id := range ids {
		if id == other {
			t.Fatal("a deleted anchor was read")
		}
	}
}
