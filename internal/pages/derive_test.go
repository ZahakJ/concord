package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestDerivationVectors checks every derivation against fixed vectors that
// testdata/vectors.py computes on its own, from hmac, hashlib and the
// cryptography package, not from this code.
func TestDerivationVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	h := func(k string) []byte {
		b, err := hex.DecodeString(v[k].(string))
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		return b
	}
	O, P := [KeySize]byte(h("O")), [KeySize]byte(h("P"))
	ring, e := Ring(v["ring"].(float64)), uint32(v["epoch"].(float64))
	T := Removed{}
	T[ContactID(fill(1))] = 1
	T[ContactID(fill(2))] = 2
	T[ContactID(fill(3))] = 0 // absent and zero are the same

	pubOf := func(k ed25519.PrivateKey) []byte { return k.Public().(ed25519.PublicKey) }
	tHash := T.Hash()
	th := HeadOf(O, ring, e, tHash)
	S := RingSecret(O, ring, e, tHash)
	door := SlotOf(pubOf(DoorSigner(O, ring)))
	room := SlotOf(pubOf(RoomSigner(O, ring, e, tHash)))
	ver := uint64(v["version"].(float64))
	// The member set is the vector door's: contacts 02..02 (pair key 60..7f)
	// and 03..03 (pair key P), listed here out of order. The lower id has the
	// higher key, so the vectors pin that M is sorted by id, not by key.
	var p3 [KeySize]byte
	for i := range p3 {
		p3[i] = byte(96 + i)
	}
	mHash := MembersHash([]Member{{ContactID(fill(3)), P}, {ContactID(fill(2)), p3}})
	mh := MembersHeadOf(O, ring, e, tHash, ver, mHash)
	mEmpty := MembersHash(nil)
	mkid := MemberKeyID(P)
	tag := RowTag(P, door, e, th, mh, ver)
	rk := RowKey(P, door, e, th, mh, ver)
	rkey, nkey, oseal := RoomKey(S), NoticeKey(S), OwnerSealKey(O)
	emptyHash := Removed{}.Hash()

	frames := PairFrames{
		Mode: ModeLink,
		KID:  []byte("kid-8byt"), ScannerNonce: rep('s', 16), IssuerNonce: rep('i', 16),
		IssuerPeer: "issuer-peer", ScannerPeer: "scanner-peer",
		EncapKey: rep('E', 1184), ScannerX: rep('X', 32), Ciphertext: rep('C', 1088), IssuerX: rep('Y', 32),
	}
	pair := PairKey(frames, [32]byte(h("kem")), [32]byte(h("x25519")), [16]byte(h("code_secret")))

	for name, got := range map[string][]byte{
		"removed_empty_hash": emptyHash[:],
		"removed_hash":       tHash[:],
		"removed_head":       th[:],
		"ring_secret":        S[:],
		"room_pub":           pubOf(RoomSigner(O, ring, e, tHash)),
		"room_slot":          room[:],
		"door_pub":           pubOf(DoorSigner(O, ring)),
		"door_slot":          door[:],
		"allocation_pub":     pubOf(AllocationSigner(O, h("store"))),
		"blob_pub":           pubOf(BlobSigner(O)),
		"owner_pub":          pubOf(OwnerSigner(O)),
		"owner_seal":         oseal[:],
		"room_key":           rkey[:],
		"notice_key":         nkey[:],
		"member_key_id":      mkid[:],
		"members_empty_hash": mEmpty[:],
		"members_hash":       mHash[:],
		"members_head":       mh[:],
		"row_tag":            tag[:],
		"row_key":            rk[:],
		"filler_0":           filler(O, ring, e, tHash, mHash, ver, 0),
		"pair_key":           pair[:],
	} {
		if want := hex.EncodeToString(h(name)); hex.EncodeToString(got) != want {
			t.Errorf("%s = %x, want %s", name, got, want)
		}
	}
}

// Every derivation answers to every one of its inputs.
func TestDerivationsSeparate(t *testing.T) {
	O := fill(9)
	T := Removed{ContactID(fill(1)): 1}
	base := RingSecret(O, RingPage, 3, T.Hash())
	for name, s := range map[string][32]byte{
		"other owner": RingSecret(fill(8), RingPage, 3, T.Hash()),
		"other ring":  RingSecret(O, RingCard, 3, T.Hash()),
		"other epoch": RingSecret(O, RingPage, 4, T.Hash()),
		"other T":     RingSecret(O, RingPage, 3, Removed{ContactID(fill(1)): 2}.Hash()),
		"empty T":     RingSecret(O, RingPage, 3, Removed{}.Hash()),
	} {
		if s == base {
			t.Errorf("%s: same ring secret", name)
		}
	}
	if RoomKey(base) == NoticeKey(base) {
		t.Fatal("room and notice keys agree")
	}
	if SlotOf(DoorSigner(O, RingCard).Public().(ed25519.PublicKey)) == SlotOf(DoorSigner(O, RingPage).Public().(ed25519.PublicKey)) {
		t.Fatal("the two rings share a door")
	}
}

func fill(b byte) (k [KeySize]byte) { return [KeySize]byte(rep(b, 32)) }

func rep(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

// loadVectors reads testdata/vectors.json, which vectors.py writes.
func loadVectors(t *testing.T) (map[string]any, func(string) []byte) {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v, func(k string) []byte {
		b, err := hex.DecodeString(v[k].(string))
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		return b
	}
}

// TestDoorFixedBytes builds one door from fixed inputs and checks its
// SHA-256 against the door vectors.py builds on its own (its own HChaCha20,
// the cryptography package's ChaCha20-Poly1305 and Ed25519). A change to the
// layout, the row order, a label, the notice nonce or any associated data
// breaks it.
func TestDoorFixedBytes(t *testing.T) {
	v, h := loadVectors(t)
	O := [KeySize]byte(h("O"))
	T := Removed{ContactID(fill(1)): 1, ContactID(fill(2)): 2}
	mem := []Member{{ID: ContactID(fill(1)), Pair: newKey()}} // shut out: no row
	for _, m := range v["door_members"].([]any) {
		pair := m.([]any)
		id, _ := hex.DecodeString(pair[0].(string))
		p, _ := hex.DecodeString(pair[1].(string))
		mem = append(mem, Member{ID: ContactID(id), Pair: [KeySize]byte(p)})
	}
	notes := [32]byte(rep(0x33, 32))
	b, err := BuildDoor(DoorInput{
		Owner: O, Ring: Ring(v["ring"].(float64)), Epoch: uint32(v["epoch"].(float64)), Removed: T,
		Members: mem, Version: uint64(v["version"].(float64)), Expiry: uint32(v["door_expiry"].(float64)),
		Notice: h("door_notice"), Notes: &notes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != int(v["door_size"].(float64)) {
		t.Fatalf("door is %d bytes, want %v", len(b), v["door_size"])
	}
	if got := sha256.Sum256(b); hex.EncodeToString(got[:]) != v["door_sha256"] {
		t.Fatalf("door sha256 = %x, want %s", got, v["door_sha256"])
	}
	if got := b[len(b)-ed25519.SignatureSize-noticeSize:][:NonceSize]; !bytes.Equal(got, h("notice_nonce")) {
		t.Fatalf("notice nonce = %x, want %x", got, h("notice_nonce"))
	}
}

// TestCodeVectors checks KID and both proofs against vectors.py.
func TestCodeVectors(t *testing.T) {
	_, h := loadVectors(t)
	secret := h("code_secret")
	s, i := rep('s', 16), rep('i', 16)
	if got := KID(secret); !bytes.Equal(got, h("kid")) {
		t.Errorf("KID = %x", got)
	}
	if got := IssuerProof(secret, ModeLink, s, i, "issuer-peer", "scanner-peer"); !bytes.Equal(got, h("issuer_proof")) {
		t.Errorf("issuer proof = %x", got)
	}
	if got := ScannerProof(secret, ModeLink, s, i, "issuer-peer", "scanner-peer"); !bytes.Equal(got, h("scanner_proof")) {
		t.Errorf("scanner proof = %x", got)
	}
}

// TestPairKeyBindsEveryFrameField: change any one field of either frame,
// or any secret, and P changes.
func TestPairKeyBindsEveryFrameField(t *testing.T) {
	base := PairFrames{
		Mode: ModeLink, KID: []byte("kid-8byt"), ScannerNonce: rep('s', 16), IssuerNonce: rep('i', 16),
		IssuerPeer: "issuer-peer", ScannerPeer: "scanner-peer",
		EncapKey: rep('E', 1184), ScannerX: rep('X', 32), Ciphertext: rep('C', 1088), IssuerX: rep('Y', 32),
	}
	kem, x, code := fill(0x0a), fill(0x0b), [SecretSize]byte(rep(0x40, SecretSize))
	want := PairKey(base, kem, x, code)
	flip := func(b []byte) []byte { c := bytes.Clone(b); c[len(c)-1] ^= 1; return c }
	for name, f := range map[string]func(*PairFrames){
		"kid":           func(p *PairFrames) { p.KID = flip(p.KID) },
		"mode":          func(p *PairFrames) { p.Mode = ModeMeet },
		"scanner nonce": func(p *PairFrames) { p.ScannerNonce = flip(p.ScannerNonce) },
		"issuer nonce":  func(p *PairFrames) { p.IssuerNonce = flip(p.IssuerNonce) },
		"issuer peer":   func(p *PairFrames) { p.IssuerPeer += "x" },
		"scanner peer":  func(p *PairFrames) { p.ScannerPeer += "x" },
		"encap key":     func(p *PairFrames) { p.EncapKey = flip(p.EncapKey) },
		"scanner x":     func(p *PairFrames) { p.ScannerX = flip(p.ScannerX) },
		"ciphertext":    func(p *PairFrames) { p.Ciphertext = flip(p.Ciphertext) },
		"issuer x":      func(p *PairFrames) { p.IssuerX = flip(p.IssuerX) },
		"peers swapped": func(p *PairFrames) { p.IssuerPeer, p.ScannerPeer = p.ScannerPeer, p.IssuerPeer },
	} {
		fr := base
		f(&fr)
		if PairKey(fr, kem, x, code) == want {
			t.Errorf("%s: same pair key", name)
		}
	}
	flipK := func(k [KeySize]byte) [KeySize]byte { k[KeySize-1] ^= 1; return k }
	flipC := code
	flipC[SecretSize-1] ^= 1
	if PairKey(base, flipK(kem), x, code) == want || PairKey(base, kem, flipK(x), code) == want ||
		PairKey(base, kem, x, flipC) == want {
		t.Error("a secret does not change the pair key")
	}
}

// TestLabelsPrefixFree: labels are not length-prefixed in the HKDF info, so
// no "concord page" string in the package may be a prefix of another.
func TestLabelsPrefixFree(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && strings.HasPrefix(s, "concord page ") {
					set[s] = true
				}
			}
			return true
		})
	}
	if len(set) < 15 {
		t.Fatalf("found only %d labels", len(set))
	}
	for a := range set {
		for b := range set {
			if a != b && strings.HasPrefix(b, a) {
				t.Errorf("label %q is a prefix of %q", a, b)
			}
		}
	}
}

// Every version gives new rows and fillers, so a door says nothing about
// which contacts were added between two versions (review finding 2).
func TestDoorRowsChangeWithVersion(t *testing.T) {
	O := newKey()
	ms := members(40)
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: Removed{}, Members: ms, Version: 1}
	a, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Version = 2
	in.Members = append(slices.Clone(ms), members(1)...) // one contact added
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	da, _ := ParseDoor(a, doorSlot(O, RingPage))
	db, _ := ParseDoor(b, doorSlot(O, RingPage))
	rows := map[string]bool{}
	for i := range len(da.rows) / RowSize {
		rows[string(da.row(i))] = true
	}
	for i := range len(db.rows) / RowSize {
		if rows[string(db.row(i))] {
			t.Fatalf("row %d is the same in both versions", i)
		}
	}
	// The old members still open the new door.
	for _, m := range ms {
		if _, ok := db.Open(m.Pair); !ok {
			t.Fatal("a member lost its row")
		}
	}
	// With the same members, the next version still shares no row, filler
	// rows included: were the version out of the fillers, 64 minus the rows
	// two versions share would be the member count (round 2 finding 3; the
	// add above changes every filler on its own, so it cannot see that).
	in.Members = ms
	aTags, aBodies, _ := rowParts(t, a, O, RingPage)
	for _, v := range []uint64{2, 1 << 40} {
		in.Version = v
		c, err := BuildDoor(in)
		if err != nil {
			t.Fatal(err)
		}
		cTags, cBodies, _ := rowParts(t, c, O, RingPage)
		sharesNone(t, "same members, next version", aTags, aBodies, cTags, cBodies)
	}
}

// One version names one member set (review N1). Two devices that race to the
// same version with different members write doors that share no row, so
// whoever holds both cannot see who differs; the same members at the same
// version, listed in any order, still give the same door byte for byte.
func TestDoorRowsChangeWithMembers(t *testing.T) {
	O := newKey()
	ms := members(40)
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: Removed{}, Members: ms, Version: 7, Expiry: 9}
	a, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}

	in.Members = append(slices.Clone(ms), members(1)...) // one contact more, same version
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	da, _ := ParseDoor(a, doorSlot(O, RingPage))
	db, _ := ParseDoor(b, doorSlot(O, RingPage))
	if da.Version != db.Version || da.THead != db.THead {
		t.Fatal("the two doors should differ only in their members")
	}
	if da.MHead == db.MHead {
		t.Fatal("two member sets give one members head")
	}
	rows := map[string]bool{}
	for i := range len(da.rows) / RowSize {
		rows[string(da.row(i))] = true
	}
	for i := range len(db.rows) / RowSize {
		if rows[string(db.row(i))] {
			t.Fatalf("row %d is the same in both doors", i)
		}
	}
	for _, m := range ms {
		if _, ok := db.Open(m.Pair); !ok {
			t.Fatal("a member lost its row")
		}
	}

	// A member swapped for another, same count: still no shared row.
	in.Members = append(slices.Clone(ms[1:]), members(1)...)
	c, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	dc, _ := ParseDoor(c, doorSlot(O, RingPage))
	for i := range len(dc.rows) / RowSize {
		if rows[string(dc.row(i))] {
			t.Fatalf("swap: row %d is the same in both doors", i)
		}
	}

	// Same members, same version, another order: the same bytes.
	in.Members = slices.Clone(ms)
	slices.Reverse(in.Members)
	again, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, again) {
		t.Fatal("same members and version gave another door")
	}
}

// rowParts returns the set of tags and the set of sealed bodies of a door's
// rows (real rows and fillers alike).
func rowParts(t *testing.T, b []byte, O [KeySize]byte, ring Ring) (tags, bodies map[string]bool, d *Door) {
	t.Helper()
	d, err := ParseDoor(b, doorSlot(O, ring))
	if err != nil {
		t.Fatal(err)
	}
	tags, bodies = map[string]bool{}, map[string]bool{}
	for i := range len(d.rows) / RowSize {
		r := d.row(i)
		tags[string(r[:RowTagSize])] = true
		bodies[string(r[RowTagSize:])] = true
	}
	return tags, bodies, d
}

// sharesNone fails if any tag or any sealed body of door b is also in a.
func sharesNone(t *testing.T, what string, aTags, aBodies, bTags, bBodies map[string]bool) {
	t.Helper()
	for k := range bTags {
		if aTags[k] {
			t.Fatalf("%s: a row tag is the same in both doors", what)
		}
	}
	for k := range bBodies {
		if aBodies[k] {
			t.Fatalf("%s: a sealed row body is the same in both doors", what)
		}
	}
}

// Two devices that race to one version with different members share no tag
// and no sealed body: the members head is in RowTag and in RowKey each, not
// only in the row as a whole (review N123 finding 4).
func TestDoorRaceSharesNoTagOrBody(t *testing.T) {
	O := newKey()
	ms := members(40)
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: Removed{}, Members: ms, Version: 7, Expiry: 9}
	a, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Members = append(slices.Clone(ms), members(1)...)
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	at, ab, _ := rowParts(t, a, O, RingPage)
	bt, bb, _ := rowParts(t, b, O, RingPage)
	sharesNone(t, "one more member", at, ab, bt, bb)
}

// A contact re-paired on one device and not yet on another: same ids, same
// (e, T, version), one pair key differs. The member set includes the pair
// keys, so the two doors carry different members heads and share no row,
// not 63 of 64 (review N123 finding 1).
func TestDoorRepairSharesNoRow(t *testing.T) {
	O := newKey()
	ms := members(40)
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: Removed{}, Members: ms, Version: 7, Expiry: 9}
	a, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	ms2 := slices.Clone(ms)
	ms2[5].Pair = newKey()
	in.Members = ms2
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	at, ab, da := rowParts(t, a, O, RingPage)
	bt, bb, db := rowParts(t, b, O, RingPage)
	if da.MHead == db.MHead {
		t.Fatal("a re-paired contact gives the same members head")
	}
	sharesNone(t, "re-pair", at, ab, bt, bb)
	if MembersHash(ms) == MembersHash(ms2) {
		t.Fatal("MembersHash ignores the pair keys")
	}
}

// The two branches of a fork (one e, two T, one version) carry different
// members heads even when their audiences are the same, so the members head
// does not show whether a fork changes who is in (review N123 finding 2).
func TestMembersHeadBoundToRemoved(t *testing.T) {
	O := newKey()
	ms := members(40)
	heads := map[[THashSize]byte]string{}
	doors := map[string][]byte{}
	for name, T := range map[string]Removed{
		"empty":           {},
		"let back":        {ms[3].ID: 2}, // nobody out, as in "empty"
		"shut out":        {ms[3].ID: 1},
		"stranger let in": {ContactID(fill(9)): 2},
	} {
		b, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: T, Members: ms, Version: 7, Expiry: 9})
		if err != nil {
			t.Fatal(err)
		}
		d, err := ParseDoor(b, doorSlot(O, RingPage))
		if err != nil {
			t.Fatal(err)
		}
		if prev, ok := heads[d.MHead]; ok {
			t.Fatalf("T %q and T %q give one members head", prev, name)
		}
		heads[d.MHead] = name
		doors[name] = b
	}
	// No two branches share a row, filler rows included. "empty", "let back"
	// and "stranger let in" have the same members, so were T out of the
	// fillers they would share every filler and show the member count
	// (round 2 finding 3).
	for an, a := range doors {
		aTags, aBodies, _ := rowParts(t, a, O, RingPage)
		for bn, b := range doors {
			if an == bn {
				continue
			}
			bTags, bBodies, _ := rowParts(t, b, O, RingPage)
			sharesNone(t, "T "+an+" against T "+bn, aTags, aBodies, bTags, bBodies)
		}
	}
}

// The members head is new with every owner, ring, epoch, T and version, and
// is keyed by O: nobody without O can recompute it from a guess at the
// members (review N123 finding 4). Checked through BuildDoor and directly.
func TestMembersHeadSeparatesEveryInput(t *testing.T) {
	O, O2 := newKey(), newKey()
	ms := members(5)
	base := DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: Removed{}, Members: ms, Version: 7, Expiry: 9}
	variants := map[string]DoorInput{"base": base}
	v := base
	v.Owner = O2
	variants["owner"] = v
	v = base
	v.Ring = RingCard
	variants["ring"] = v
	v = base
	v.Epoch = 4
	variants["epoch"] = v
	v = base
	v.Version = 8
	variants["version"] = v
	v = base
	v.Removed = Removed{ContactID(fill(9)): 2}
	variants["T"] = v
	heads := map[[THashSize]byte]string{}
	for name, in := range variants {
		b, err := BuildDoor(in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		d, err := ParseDoor(b, doorSlot(in.Owner, in.Ring))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if prev, ok := heads[d.MHead]; ok {
			t.Fatalf("%s and %s give one members head", prev, name)
		}
		heads[d.MHead] = name
	}

	// The owner can recompute its own head; a guess under any other key,
	// or the unkeyed hash, does not match.
	b, _ := BuildDoor(base)
	d, _ := ParseDoor(b, doorSlot(O, RingPage))
	mHash, tHash := MembersHash(ms), Removed{}.Hash()
	if MembersHeadOf(O, RingPage, 3, tHash, 7, mHash) != d.MHead {
		t.Fatal("the owner cannot recompute its own members head")
	}
	for _, k := range [][KeySize]byte{{}, O2} {
		if MembersHeadOf(k, RingPage, 3, tHash, 7, mHash) == d.MHead {
			t.Fatal("the members head does not depend on O")
		}
	}
	if [THashSize]byte(mHash[:THashSize]) == d.MHead {
		t.Fatal("the members head is the unkeyed members hash")
	}
}

// A contact shut out in T has no row and is not in the member set: a door
// built with it listed is the door built without it, byte for byte (review
// N123 finding 4).
func TestShutOutNotInMembers(t *testing.T) {
	O := newKey()
	ms := members(10)
	T := Removed{ms[0].ID: 1}
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: T, Members: ms, Version: 7, Expiry: 9}
	a, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Members = ms[1:]
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("a shut-out contact changes the door")
	}
}
