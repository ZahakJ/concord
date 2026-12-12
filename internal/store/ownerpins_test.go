package store

import "testing"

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
