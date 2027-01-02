package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOwnerPinsAndDeclaredBots(t *testing.T) {
	s, _ := openTestStore(t)
	p := OwnerPin{GuildID: "g", Hash: "h1", Signer: "a", Seq: 5, Time: 9}
	if err := s.PinOwnerOp(p); err != nil {
		t.Fatal(err)
	}
	_ = s.PinOwnerOp(p) // once
	_ = s.PinOwnerOp(OwnerPin{GuildID: "g2", Hash: "h2", Signer: "b", Seq: 1, Time: 1})
	ps, err := s.OwnerPins()
	if err != nil || len(ps) != 2 {
		t.Fatalf("pins %+v, %v", ps, err)
	}
	_ = s.NoteOwnerConflict("g", 42)
	if cs, _ := s.OwnerConflicts(); cs["g"] != 42 {
		t.Fatalf("conflicts %v", cs)
	}
	_ = s.SettleOwnerConflict("g")
	ps, _ = s.OwnerPins()
	cs, _ := s.OwnerConflicts()
	settled := map[string]bool{}
	for _, p := range ps {
		settled[p.GuildID] = p.Settled
	}
	if len(cs) != 0 || !settled["g"] || settled["g2"] {
		t.Fatalf("settle: %+v %v", ps, cs)
	}
	_ = s.NoteOwnerConflict("g", 43)
	_ = s.DeleteGuildOwnerPins("g")
	ps, _ = s.OwnerPins()
	cs, _ = s.OwnerConflicts()
	if len(ps) != 1 || ps[0].GuildID != "g2" || len(cs) != 0 {
		t.Fatalf("after delete: %+v %v", ps, cs)
	}
	_ = s.SaveDeclaredBot("bot")
	_ = s.SaveDeclaredBot("bot")
	if bs, err := s.DeclaredBots(); err != nil || len(bs) != 1 || !bs["bot"] {
		t.Fatalf("declared %v, %v", bs, err)
	}
}

// A pin stored before the dethroned column opens with it empty, can be filled
// in once, and a new pin keeps the owner it names.
func TestOwnerPinsDethronedMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE owner_pins (
  guild_id  TEXT NOT NULL,
  op_hash   TEXT NOT NULL,
  signer    TEXT NOT NULL,
  seq       INTEGER NOT NULL,
  t         INTEGER NOT NULL,
  settled   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (guild_id, op_hash)
);
INSERT INTO owner_pins (guild_id, op_hash, signer, seq, t, settled) VALUES ('g', 'h1', 'heir', 7, 7, 1);`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path, make([]byte, 32))
	if err != nil {
		t.Fatalf("open an old store: %v", err)
	}
	defer s.Close()
	ps, err := s.OwnerPins()
	if err != nil || len(ps) != 1 || ps[0].Dethroned != "" || !ps[0].Settled || ps[0].Signer != "heir" {
		t.Fatalf("old pin after migration: %+v, %v", ps, err)
	}
	_ = s.SetOwnerPinDethroned("g", "h1", "founder")
	_ = s.SetOwnerPinDethroned("g", "h1", "someone else") // once only
	_ = s.PinOwnerOp(OwnerPin{GuildID: "g", Hash: "h2", Signer: "x", Seq: 9, Time: 9, Dethroned: "heir"})
	ps, _ = s.OwnerPins()
	got := map[string]string{}
	for _, p := range ps {
		got[p.Hash] = p.Dethroned
	}
	if got["h1"] != "founder" || got["h2"] != "heir" {
		t.Fatalf("dethroned: %v", got)
	}
}
