package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// The move record (DISCORD-BRIDGE 14.2): admins only; counts only the rows
// drawn as mirrored; who is who from the links the rows draw; unclaimed
// names, an untaken persona among them; renames from the export's name and
// the persona records this device saw replaced; no persona id in the answer;
// and after the end, what came later is not counted.
func TestMoveRecord(t *testing.T) {
	c := newMirrorCast(t)
	if _, err := c.a.MoveRecord(mpGuild); !errors.Is(err, errMoveRecordAdmin) {
		t.Fatalf("a member read the move record: %v", err)
	}
	// A Manage guild role opens it to a member.
	c.a.mu.Lock()
	c.a.govState[mpGuild] = GuildState{
		Roles:       map[string]Role{"r": {ID: "r", Name: "Admin", Perms: PermManageGuild, Position: 1}},
		MemberRoles: map[string][]string{c.alice.Fingerprint(): {"r"}},
	}
	c.a.mu.Unlock()
	if _, err := c.a.MoveRecord(mpGuild); err != nil {
		t.Fatalf("a Manage guild member was refused: %v", err)
	}

	c.personaEverywhere(t, c.pidAlice, "alice on discord")
	c.personaEverywhere(t, c.pidNew, "Newcomer")
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	res, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 0, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !c.o.ingestLinkClaim(mpGuild, mpClaimRaw(t, c.a, res.ClaimID)) {
		t.Fatal("claim refused")
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	// Mirrored rows: two of Alice's, three of the newcomer's, and one whose
	// origin another key signed, which no client draws as mirrored.
	for i := 0; i < 2; i++ {
		c.row(t, c.o, c.pidAlice, "alice on discord")
	}
	for i := 0; i < 3; i++ {
		c.row(t, c.o, c.pidNew, "Newcomer")
	}
	in := MirrorInput{Net: "discord", Mid: "1201234567890000001", Pid: c.pidAlice, Name: "forged", T: time.Now().Add(-5 * time.Second).UnixMilli()}
	bad := mirrored(t, c.bridge, c.bob, mpRoom, in)
	if _, err := c.o.store.SaveMessage(bad); err != nil {
		t.Fatal(err)
	}
	// Alice renames on Discord; the owner's device sees the new record.
	p := Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: c.pidAlice, Seq: 2, Name: "Alice R."}
	seen := time.Now().Add(11 * time.Minute)
	if ok, err := c.o.ingestPersona(mpGuild, signPersona(t, c.bridge, p), seen); !ok || err != nil {
		t.Fatalf("the rename was refused: %v", err)
	}

	r, err := c.o.MoveRecord(mpGuild)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Mirror || r.Space != "Benzene" || r.Started != 1797120400 || r.Ended != 0 {
		t.Fatalf("the dates: %+v", r)
	}
	if len(r.Channels) != 1 || r.Channels[0].Channel != mpRoom || r.Channels[0].Messages != 5 || r.Channels[0].First == 0 {
		t.Fatalf("the channels: %+v", r.Channels)
	}
	if len(r.Claims) != 1 || r.Claims[0].Author != 0 || r.Claims[0].Member != c.alice.Fingerprint() || r.Claims[0].Linked == 0 {
		t.Fatalf("the claims: %+v", r.Claims)
	}
	if !strings.HasPrefix(r.Claims[0].Avatar, "data:image/png;base64,AAAA") {
		t.Fatalf("the claim's picture is not the archive's: %.40q", r.Claims[0].Avatar)
	}
	var newcomer, bob bool
	for _, n := range r.UnclaimedTop {
		if n.Author == 0 {
			t.Fatal("a claimed name is listed as unclaimed")
		}
		newcomer = newcomer || (n.Name == "Newcomer" && n.Messages == 3 && strings.HasPrefix(n.Avatar, "data:image/jpeg"))
		bob = bob || (n.Name == "Bob" && n.Author == 1)
	}
	if !newcomer || !bob || r.Unclaimed != len(r.UnclaimedTop) {
		t.Fatalf("the unclaimed: %d %+v", r.Unclaimed, r.UnclaimedTop)
	}
	var alice *MoveRename
	for i := range r.Renames {
		if r.Renames[i].Author == 0 {
			alice = &r.Renames[i]
		}
	}
	if alice == nil || len(alice.Names) != 3 || alice.Names[0].Name != "Alice" || alice.Names[1].Name != "alice on discord" ||
		alice.Names[2].Name != "Alice R." || alice.Names[2].At != seen.Unix() || alice.Member != c.alice.Fingerprint() {
		t.Fatalf("Alice's names: %+v", alice)
	}
	raw, _ := json.Marshal(r)
	for _, pid := range []string{c.pidAlice, c.pidNew, c.pidBob} {
		if strings.Contains(string(raw), pid) {
			t.Fatal("a persona id left the core")
		}
	}
	if strings.Contains(string(raw), "forged") {
		t.Fatal("a row no client draws as mirrored was read")
	}

	// A second read is the same; the checks are remembered.
	r2, err := c.o.MoveRecord(mpGuild)
	if err != nil || r2.Channels[0].Messages != 5 {
		t.Fatalf("the second read: %v %+v", err, r2.Channels)
	}

	// People counts what the mirror brought over: a name that writes only
	// in the old guild has its messages (walkthrough 038), and an exported
	// name's mirrored rows add to its count.
	pv, err := c.o.ChroniclePeople(mpGuild)
	if err != nil {
		t.Fatal(err)
	}
	var newRow, aliceRow *PersonRow
	for i := range pv.Names {
		switch {
		case pv.Names[i].Name == "Newcomer":
			newRow = &pv.Names[i]
		case pv.Names[i].Author == 0:
			aliceRow = &pv.Names[i]
		}
	}
	if newRow == nil || !newRow.Mirror || newRow.Messages != 3 {
		t.Fatalf("the newcomer's count: %+v", newRow)
	}
	if aliceRow == nil || aliceRow.Messages < 2 {
		t.Fatalf("Alice's count leaves out her mirrored rows: %+v", aliceRow)
	}

	// The end, dated before the rows: nothing they date later is counted.
	off := time.Now().Add(-time.Hour).Unix()
	pol := BridgePolicy{
		V: 1, Guild: mpGuild, Seq: 2, Bridge: c.bridge.PublicKey(), Net: "discord",
		Space: mgSpace, SpaceName: "Benzene", State: "off", OffAt: off,
		Rooms: []BridgeRoom{{Channel: mpRoom, Remote: mpChannel, Mode: "mirror", Since: 1797120400}},
		Auto:  "ask", Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(),
	}
	if ok, err := c.o.ingestBridgePolicy(mpGuild, signPolicy(t, c.owner, pol)); !ok || err != nil {
		t.Fatalf("the end was refused: %v", err)
	}
	r3, err := c.o.MoveRecord(mpGuild)
	if err != nil || r3.Ended != off || r3.Channels[0].Messages != 0 || len(r3.Claims) != 1 {
		t.Fatalf("after the end: %v %+v", err, r3)
	}
}

// A guild with no mirror has an empty record, not an error.
func TestMoveRecordNoMirror(t *testing.T) {
	w := newMirrorWorld(t)
	w.s.id = w.owner
	r, err := w.s.MoveRecord(mgGuild)
	if err != nil || r.Mirror || len(r.Channels) != 0 {
		t.Fatalf("%v %+v", err, r)
	}
}

// A record replaced by another key's is a takeover, not a rename: no note.
func TestMoveRecordRenameNoteNeedsSameSigner(t *testing.T) {
	c := newMirrorCast(t)
	old := signPersona(t, c.bob, Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: c.pidAlice, Seq: 1, Name: "Old"})
	c.o.notePersonaRename(mpGuild, old, c.bridge.PublicKey(), Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: c.pidAlice, Seq: 2, Name: "New"}, time.Now())
	if notes, _ := c.o.store.PersonaRenames(mpGuild); len(notes) != 0 {
		t.Fatalf("a takeover was noted as a rename: %+v", notes)
	}
	mine := signPersona(t, c.bridge, Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: c.pidAlice, Seq: 1, Name: "Old"})
	c.o.notePersonaRename(mpGuild, mine, c.bridge.PublicKey(), Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: c.pidAlice, Seq: 2, Name: "New"}, time.Now())
	if notes, _ := c.o.store.PersonaRenames(mpGuild); len(notes) != 1 || notes[0].Old != "Old" || notes[0].New != "New" {
		t.Fatalf("the rename: %+v", notes)
	}
}

// The archive is half of the move: its messages count under the channel
// here it was put in front of, beside the mirrored ones, and widen the span.
// An archive channel put in front of no channel here counts nowhere.
func TestMoveRecordCountsTheArchive(t *testing.T) {
	c := newMirrorCastMapped(t, mpRoom)
	c.row(t, c.o, c.pidAlice, "alice on discord")
	r, err := c.o.MoveRecord(mpGuild)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Channels) != 1 {
		t.Fatalf("the channels: %+v", r.Channels)
	}
	ch := r.Channels[0]
	if ch.Channel != mpRoom || ch.Archived != 30 || ch.Messages != 1 {
		t.Fatalf("the archive's share: %+v", ch)
	}
	if ch.First != 1_700_000_000_000 || ch.Last <= ch.First {
		t.Fatalf("the span leaves out the archive: %+v", ch)
	}

	c2 := newMirrorCastMapped(t, "")
	r2, err := c2.o.MoveRecord(mpGuild)
	if err != nil || len(r2.Channels) != 1 || r2.Channels[0].Archived != 0 {
		t.Fatalf("an unmapped archive was counted: %v %+v", err, r2.Channels)
	}
}
