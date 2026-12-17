package panel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

const (
	tGuild = "0123456789abcdef0123456789abcdef"
	tChan  = "fedcba9876543210fedcba9876543210"
	tPanel = "00112233445566778899aabbccddeeff"
)

func keyFrom(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func pub(k ed25519.PrivateKey) []byte { return []byte(k.Public().(ed25519.PublicKey)) }

func signed(k ed25519.PrivateKey, slot uint16, rev uint64, kind, body string) Cell {
	return Sign(k, tGuild, tChan, Cell{Panel: tPanel, Author: pub(k), Slot: slot, Rev: rev, Kind: kind, At: 1765700000000, Body: []byte(body)})
}

// The signing bytes are frozen with version 1. A change to the projection, to
// a field name or to the guild binding breaks every signature ever made, and
// this is the test that says so.
func TestSigningBytesGolden(t *testing.T) {
	k := keyFrom(7)
	c := signed(k, 16, 9, KindItem, `{"t":"Channel panels","st":"building"}`)
	const wantBytes = `{"v":1,"rec":"pcell","g":"g:0123456789abcdef0123456789abcdef","ch":"fedcba9876543210fedcba9876543210","p":"00112233445566778899aabbccddeeff","a":"6kpsY+KcUgq+9VB7Ey7F+ZVHdq6+vnuSQh7qaRRG0iw=","s":16,"r":9,"k":"item","at":1765700000000,"body":"` + goldenBodyHash + `"}`
	if got := string(SigningBytes(tGuild, tChan, c)); got != wantBytes {
		t.Fatalf("signing bytes changed:\n got %s\nwant %s", got, wantBytes)
	}
	if got := hex.EncodeToString(c.Sig); got != goldenSig {
		t.Fatalf("signature changed: %s", got)
	}
	if !Verify(tGuild, tChan, c) {
		t.Fatal("golden cell does not verify")
	}
	// The wire form of the cell is frozen too: short names, the body as base64.
	raw, _ := json.Marshal(c)
	if string(raw) != goldenWire {
		t.Fatalf("wire form changed: %s", raw)
	}
}

const (
	goldenBodyHash = "586840b5ad18d53bd276688c388c316770e6045dad6ebc711219ad085ac43a1f"
	goldenSig      = "1e5a4cf98ddbf4fbc767ed780d3c463c265ea887e32257ea4014036911d4a2c1cd11bbdf725bdd455679b70be05be2c5024c3ba645fec27f07d1b438f4983003"
	goldenWire     = `{"p":"00112233445566778899aabbccddeeff","a":"6kpsY+KcUgq+9VB7Ey7F+ZVHdq6+vnuSQh7qaRRG0iw=","s":16,"r":9,"k":"item","at":1765700000000,"b":"eyJ0IjoiQ2hhbm5lbCBwYW5lbHMiLCJzdCI6ImJ1aWxkaW5nIn0=","sig":"HlpM+Y3b9PvHZ+14DTxGPCZeqIfjIlfqQBQDaRHUosHNEbvfclvdRVZ5twvgW+LFAkw7pkX+wn8H0bQ49JgwAw=="}`
)

// Every field under the signature fails verification when changed, and so
// do the guild and channel the cell is checked in.
func TestTamperFailsVerification(t *testing.T) {
	k := keyFrom(1)
	c := signed(k, 16, 3, KindItem, `{"t":"x"}`)
	if !Verify(tGuild, tChan, c) {
		t.Fatal("honest cell does not verify")
	}
	other := pub(keyFrom(2))
	cases := map[string]func(Cell) (Cell, string, string){
		"panel": func(c Cell) (Cell, string, string) {
			c.Panel = "ff112233445566778899aabbccddeeff"
			return c, tGuild, tChan
		},
		"author": func(c Cell) (Cell, string, string) { c.Author = other; return c, tGuild, tChan },
		"slot":   func(c Cell) (Cell, string, string) { c.Slot = 17; return c, tGuild, tChan },
		"rev":    func(c Cell) (Cell, string, string) { c.Rev = 4; return c, tGuild, tChan },
		"kind":   func(c Cell) (Cell, string, string) { c.Kind = "num"; return c, tGuild, tChan },
		"at":     func(c Cell) (Cell, string, string) { c.At++; return c, tGuild, tChan },
		"body":   func(c Cell) (Cell, string, string) { c.Body = []byte(`{"t":"y"}`); return c, tGuild, tChan },
		"cleared": func(c Cell) (Cell, string, string) {
			c.Body = nil
			return c, tGuild, tChan
		},
		"channel": func(c Cell) (Cell, string, string) { return c, tGuild, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" },
		"guild":   func(c Cell) (Cell, string, string) { return c, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", tChan },
		"sig": func(c Cell) (Cell, string, string) {
			c.Sig = append([]byte(nil), c.Sig...)
			c.Sig[0] ^= 1
			return c, tGuild, tChan
		},
	}
	for name, mut := range cases {
		m, g, ch := mut(c)
		if Verify(g, ch, m) {
			t.Errorf("%s: a changed cell still verifies", name)
		}
	}
}

// An empty body and a missing body are the same body: clearing is a write
// whose hash is the hash of nothing, on every side.
func TestClearedBodyRoundTrips(t *testing.T) {
	k := keyFrom(3)
	c := signed(k, 16, 2, KindItem, "")
	raw, _ := json.Marshal(c)
	var back Cell
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !Verify(tGuild, tChan, back) {
		t.Fatal("a cleared cell does not verify after a round trip")
	}
}

// A body travels as the exact bytes the author signed, whatever they are:
// nothing on the way re-encodes it.
func TestBodyBytesSurviveTheWire(t *testing.T) {
	k := keyFrom(4)
	body := "{ \"t\" : \"<b>&amp;</b>\"\n}" // not compact, with characters encoding/json escapes
	c := signed(k, 16, 1, KindItem, body)
	frame, _ := json.Marshal(map[string][]Cell{"c": {c}})
	var back map[string][]Cell
	if err := json.Unmarshal(frame, &back); err != nil {
		t.Fatal(err)
	}
	got := back["c"][0]
	if string(got.Body) != body || !Verify(tGuild, tChan, got) {
		t.Fatalf("body changed on the wire: %q", got.Body)
	}
	again, _ := json.Marshal(got)
	var twice Cell
	_ = json.Unmarshal(again, &twice)
	if !Verify(tGuild, tChan, twice) {
		t.Fatal("body changed on the second hop")
	}
}

func TestEnvelopeCaps(t *testing.T) {
	k := keyFrom(5)
	if err := CheckEnvelope(signed(k, 16, 0, KindItem, "{}")); err != ErrRev {
		t.Errorf("revision 0: %v", err)
	}
	big := string(bytes.Repeat([]byte("a"), MaxItemBody+1))
	if err := CheckEnvelope(signed(k, 16, 1, KindItem, big)); err != ErrBody {
		t.Errorf("oversize item: %v", err)
	}
	if err := CheckEnvelope(signed(k, 16, 1, "num", big)); err != nil {
		t.Errorf("a 1 KiB+1 data body is within its 4 KiB cap: %v", err)
	}
	huge := string(bytes.Repeat([]byte("a"), MaxOtherBody+1))
	if err := CheckEnvelope(signed(k, 16, 1, "num", huge)); err != ErrBody {
		t.Errorf("oversize data body: %v", err)
	}
	if err := CheckEnvelope(signed(k, 16, 1, "Item", "{}")); err != ErrKind {
		t.Errorf("kind outside [a-z0-9]: %v", err)
	}
	if err := CheckEnvelope(signed(k, 16, 1, "", "{}")); err != ErrKind {
		t.Errorf("empty kind: %v", err)
	}
	c := signed(k, 16, 1, KindItem, "{}")
	c.Panel = "has space"
	if err := CheckEnvelope(c); err != ErrPanelID {
		t.Errorf("panel id with a space: %v", err)
	}
	c = signed(k, 16, 1, KindItem, "{}")
	c.Author = c.Author[:31]
	if err := CheckEnvelope(c); err != ErrAuthor {
		t.Errorf("short author key: %v", err)
	}
	// An unknown kind is accepted: admission never rejects a kind it does not know.
	if err := CheckEnvelope(signed(k, 16, 1, "sparkline2", `{"whatever":1}`)); err != nil {
		t.Errorf("unknown kind refused: %v", err)
	}
}

func TestAdmitSlots(t *testing.T) {
	owner, listed, member, mod, stranger := keyFrom(10), keyFrom(11), keyFrom(12), keyFrom(13), keyFrom(14)
	cfg := &Config{Allow: []Allow{{A: pub(listed), N: 4}}}
	env := AdmitEnv{
		Guild: tGuild, Chan: tChan, Owner: pub(owner), Config: cfg,
		IsMember:  func(a []byte) bool { return !bytes.Equal(a, pub(stranger)) },
		MayRemove: func(a []byte) bool { return bytes.Equal(a, pub(mod)) },
	}
	cases := []struct {
		name string
		c    Cell
		want error
	}{
		{"owner config", signed(owner, 0, 1, KindConfig, "{}"), nil},
		{"listed writes config", signed(listed, 0, 1, KindConfig, "{}"), ErrSlot},
		{"owner rm", signed(owner, 1, 1, KindRm, `{"rm":[]}`), nil},
		{"moderator rm", signed(mod, 1, 1, KindRm, `{"rm":[]}`), nil},
		{"member rm", signed(member, 1, 1, KindRm, `{"rm":[]}`), ErrSlot},
		{"reserved slot", signed(owner, 7, 1, KindItem, "{}"), ErrSlot},
		{"owner top slot", signed(owner, 271, 1, KindItem, "{}"), nil},
		{"owner past quota", signed(owner, 272, 1, KindItem, "{}"), ErrSlot},
		{"listed in quota", signed(listed, 19, 1, KindItem, "{}"), nil},
		{"listed past quota", signed(listed, 20, 1, KindItem, "{}"), ErrSlot},
		{"closed panel member", signed(member, 16, 1, KindItem, "{}"), ErrNotAdmitted},
		{"revision 0", signed(owner, 16, 0, KindItem, "{}"), ErrRev},
		{"unknown kind", signed(listed, 16, 1, "gizmo", "{}"), nil},
	}
	for _, tc := range cases {
		if err := Admit(env, tc.c); err != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
	// Signed by the sender's own key under somebody else's name.
	forged := signed(member, 16, 1, KindItem, "{}")
	forged.Author = pub(listed)
	if err := Admit(env, forged); err != ErrSig {
		t.Errorf("forged author: %v", err)
	}
	open := *cfg
	open.Open = true
	env.Config = &open
	if err := Admit(env, signed(member, 31, 1, KindItem, "{}")); err != nil {
		t.Errorf("open panel member at slot 31: %v", err)
	}
	if err := Admit(env, signed(member, 32, 1, KindItem, "{}")); err != ErrSlot {
		t.Errorf("open panel member at slot 32: %v", err)
	}
	if err := Admit(env, signed(stranger, 16, 1, KindItem, "{}")); err != ErrNotAdmitted {
		t.Errorf("non-member on an open panel: %v", err)
	}
}

func TestParseConfigCaps(t *testing.T) {
	k := pub(keyFrom(20))
	ok := func(c Config) bool { b, _ := json.Marshal(c); _, err := ParseConfig(b); return err == nil }
	if !ok(Config{Title: "Projects", Allow: []Allow{{A: k, N: 128}}}) {
		t.Error("a plain config refused")
	}
	if ok(Config{Allow: []Allow{{A: k, N: 257}}}) {
		t.Error("n over 256 accepted")
	}
	if ok(Config{Allow: []Allow{{A: k, N: 0}}}) {
		t.Error("n of 0 accepted")
	}
	var many []Allow
	for i := 0; i < 5; i++ {
		many = append(many, Allow{A: pub(keyFrom(byte(30 + i))), N: 256})
	}
	if ok(Config{Allow: many}) {
		t.Error("allow totalling 1,280 slots accepted")
	}
	var wide []Allow
	for i := 0; i < 33; i++ {
		wide = append(wide, Allow{A: pub(keyFrom(byte(40 + i))), N: 1})
	}
	if ok(Config{Allow: wide}) {
		t.Error("33 allow entries accepted")
	}
	if ok(Config{Title: string(bytes.Repeat([]byte("x"), 61))}) {
		t.Error("a 61-character title accepted")
	}
}

// The fold is commutative, associative and idempotent: every permutation of
// a set of cells, with duplicates, folds to the same state.
func TestFoldOrderIndependent(t *testing.T) {
	keys := []ed25519.PrivateKey{keyFrom(50), keyFrom(51), keyFrom(52)}
	var cells []Cell
	for i, k := range keys {
		for slot := uint16(16); slot < 19; slot++ {
			for rev := uint64(1); rev <= 4; rev++ {
				cells = append(cells, signed(k, slot, rev, KindItem, `{"t":"a`+string(rune('a'+i))+`"}`))
				// Same revision, different body: the hash decides.
				cells = append(cells, signed(k, slot, rev, KindItem, `{"t":"b`+string(rune('a'+int(rev)))+`"}`))
			}
		}
	}
	want := NewState(tGuild, tChan)
	for _, c := range cells {
		want.Apply(c)
	}
	rng := rand.New(rand.NewSource(1))
	for trial := 0; trial < 200; trial++ {
		batch := append([]Cell(nil), cells...)
		// Duplicates: a third of the cells again, anywhere.
		for i := 0; i < len(cells)/3; i++ {
			batch = append(batch, cells[rng.Intn(len(cells))])
		}
		rng.Shuffle(len(batch), func(i, j int) { batch[i], batch[j] = batch[j], batch[i] })
		got := NewState(tGuild, tChan)
		for _, c := range batch {
			got.Apply(c)
		}
		if len(got.Cells) != len(want.Cells) {
			t.Fatalf("trial %d: %d registers, want %d", trial, len(got.Cells), len(want.Cells))
		}
		for k, w := range want.Cells {
			if g := got.Cells[k]; !bytes.Equal(g.Sig, w.Sig) {
				t.Fatalf("trial %d: register %x/%d differs", trial, k.Author[:4], k.Slot)
			}
		}
	}
}

// Equal revisions resolve by the hash of the signing bytes, alike on both
// sides, and a cell never beats itself.
func TestEqualRevisionTieBreak(t *testing.T) {
	k := keyFrom(60)
	a := signed(k, 16, 5, KindItem, `{"t":"one"}`)
	b := signed(k, 16, 5, KindItem, `{"t":"two"}`)
	if Beats(tGuild, tChan, a, b) == Beats(tGuild, tChan, b, a) {
		t.Fatal("the tie-break is not antisymmetric")
	}
	if Beats(tGuild, tChan, a, a) {
		t.Fatal("a cell beats itself")
	}
	x, y := NewState(tGuild, tChan), NewState(tGuild, tChan)
	x.Apply(a)
	x.Apply(b)
	y.Apply(b)
	y.Apply(a)
	if !bytes.Equal(x.Cells[KeyOf(a)].Sig, y.Cells[KeyOf(a)].Sig) {
		t.Fatal("two devices resolved the same tie differently")
	}
	// No rollback: an older revision never replaces a newer one.
	older := signed(k, 16, 4, KindItem, `{"t":"zzzz"}`)
	if x.Apply(older) {
		t.Fatal("an older revision replaced a newer one")
	}
}

func TestOrderKeySortsByAuthorThenSlot(t *testing.T) {
	a := bytes.Repeat([]byte{1}, 32)
	b := bytes.Repeat([]byte{2}, 32)
	if !(OrderKey(a, 300) < OrderKey(b, 16)) || !(OrderKey(a, 16) < OrderKey(a, 300)) || !(OrderKey(a, 16) < OrderKey(a, 17)) {
		t.Fatal("order key does not sort by (author, slot)")
	}
}

func TestParseRemovals(t *testing.T) {
	k := pub(keyFrom(70))
	b, _ := json.Marshal(Removals{Rm: []Removal{{A: k, S: 16, R: 3}, {A: k, S: 0, R: 9}, {A: k[:5], S: 17, R: 1}}})
	got := ParseRemovals(b)
	if len(got) != 1 || got[0].S != 16 {
		t.Fatalf("got %+v", got)
	}
	var many Removals
	for i := 0; i < MaxRmEntries+1; i++ {
		many.Rm = append(many.Rm, Removal{A: k, S: 16, R: 1})
	}
	b, _ = json.Marshal(many)
	if ParseRemovals(b) != nil {
		t.Fatal("65 removals accepted")
	}
}

func TestRenderAuthority(t *testing.T) {
	owner, a, mod, ex := keyFrom(80), keyFrom(81), keyFrom(82), keyFrom(83)
	cfgB, _ := json.Marshal(Config{Title: "P", Allow: []Allow{{A: pub(a), N: 4}, {A: pub(ex), N: 4}}})
	rm := func(k ed25519.PrivateKey, slot uint16) Cell {
		b, _ := json.Marshal(Removals{Rm: []Removal{{A: pub(a), S: slot, R: 1}}})
		return signed(k, 1, 1, KindRm, string(b))
	}
	cells := []Cell{
		signed(owner, 0, 1, KindConfig, string(cfgB)),
		signed(a, 16, 1, KindItem, `{"t":"one","ord":2}`),
		signed(a, 17, 1, KindItem, `{"t":"two","ord":1}`),
		signed(a, 18, 1, KindItem, `{"t":"three"}`),
		signed(ex, 16, 1, KindItem, `{"t":"banned"}`),
		signed(a, 19, 1, "gizmo", `{}`),
		signed(a, 20, 1, KindItem, `{"t":"past quota"}`),
		rm(owner, 16), rm(mod, 17), rm(ex, 18),
	}
	env := ViewEnv{Owner: pub(owner),
		IsMember:  func([]byte) bool { return true },
		IsBanned:  func(k []byte) bool { return bytes.Equal(k, pub(ex)) },
		MayRemove: func(k []byte) bool { return bytes.Equal(k, pub(mod)) }}
	got := func(v View) string {
		var s []string
		for _, it := range v.Items {
			s = append(s, it.Item.T)
		}
		return strings.Join(s, ",")
	}
	v := Render(tPanel, env, cells)
	if g := got(v); g != "three" || len(v.Unknown) != 1 || v.Title != "P" {
		t.Fatalf("got %q unknown=%d", g, len(v.Unknown))
	}
	env.MayRemove = nil // the moderator is demoted
	if g := got(Render(tPanel, env, cells)); g != "three,two" {
		t.Fatalf("after demotion: %q", g)
	}
	// Any order of cells renders alike.
	rev := append([]Cell(nil), cells...)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	a1, _ := json.Marshal(Render(tPanel, env, cells))
	a2, _ := json.Marshal(Render(tPanel, env, rev))
	if !bytes.Equal(a1, a2) {
		t.Fatal("render depends on order")
	}
}

func TestParseItemCleans(t *testing.T) {
	it, ok := ParseItem([]byte(`{"t":" a‮b​c\u0007 ","st":"building","eta":"2026-13-01","l":"javascript:alert(1)","o":"Jabir"}`))
	if !ok || it.T != "abc" || it.Eta != "" || it.L != "" {
		t.Fatalf("%+v", it)
	}
	if _, ok := ParseItem([]byte(`{"t":"​"}`)); ok {
		t.Fatal("an invisible title is an item")
	}
	it, _ = ParseItem([]byte(`{"t":"x","l":"https://example.org/a","eta":"2026-12-20"}`))
	if it.L == "" || it.Eta == "" {
		t.Fatalf("%+v", it)
	}
}

// Two writes of one register at one revision digest differently, and the
// digest of a set does not depend on which of them is asked first.
func TestDigestTellsEqualRevisionsApart(t *testing.T) {
	k := keyFrom(7)
	x := signed(k, 16, 3, KindItem, `{"t":"one"}`)
	y := signed(k, 16, 3, KindItem, `{"t":"two"}`)
	if DigestOf(tGuild, tChan, []Cell{x}) == DigestOf(tGuild, tChan, []Cell{y}) {
		t.Fatal("two different writes at one revision digest alike: sync would never tell them apart")
	}
	if DigestOf(tGuild, tChan, []Cell{x}) != DigestOf(tGuild, tChan, []Cell{x}) {
		t.Fatal("the digest is not a function of the cells")
	}
}
