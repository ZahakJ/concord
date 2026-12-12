package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// peekRoomService is a Service that knows one ordinary guild with a voice
// room "room", a DM "dmroom", a group DM "grouproom" and a meeting
// "meetroom", and nothing else: enough for the gate, which reads no network.
func peekRoomService() *Service {
	s := &Service{
		guilds: map[string]*domain.Guild{
			"g":    {ID: "g", Channels: []domain.Channel{{ID: "room", Type: "voice"}, {ID: "text", Type: "text"}}},
			"dm":   {ID: "dm", Kind: "dm", Channels: []domain.Channel{{ID: "dmroom", Type: "voice"}}},
			"grp":  {ID: "grp", Kind: "group", Channels: []domain.Channel{{ID: "grouproom", Type: "voice"}}},
			"meet": {ID: "meet", Kind: "meeting", Channels: []domain.Channel{{ID: "meetroom", Type: "voice"}}},
		},
		channelToGuild: map[string]string{"room": "g", "text": "g", "dmroom": "dm", "grouproom": "grp", "meetroom": "meet"},
		voiceRooms:     map[string]context.CancelFunc{},
	}
	return s
}

func peekBlob(ch, t string) []byte {
	return []byte(fmt.Sprintf(`{"peek":%q,"t":%q,"n":"x","sdp":"v=0"}`, ch, t))
}

// gate runs a blob through the same two steps the signal handler does, minus
// the membership check: its shape, then the gate.
func gate(s *Service, from peer.ID, data []byte) bool {
	ch, kind, typ := signalShape(data)
	if ch == "" {
		return false
	}
	return s.signalGate(from, ch, kind, typ, data)
}

// 1. A peek blob is its own kind, read as strictly as the others.
func TestSignalShapeReadsPeeksStrictly(t *testing.T) {
	ch, kind, typ := signalShape([]byte(`{"peek":"room","t":"want","n":"1","kind":"screen"}`))
	if ch != "room" || kind != "peek" || typ != "want" {
		t.Fatalf("signalShape(peek want) = %q %q %q", ch, kind, typ)
	}
	for _, typ := range []string{"want", "offer", "answer", "ice", "tier", "deny", "bye"} {
		if _, k, got := signalShape(peekBlob("room", typ)); k != "peek" || got != typ {
			t.Errorf("t=%s read as %q %q", typ, k, got)
		}
	}
	if ch, kind, _ := signalShape([]byte(`{"channelId":"room","s":"x"}`)); ch != "room" || kind != "mesh" {
		t.Errorf("mesh blob read as %q %q", ch, kind)
	}
	if ch, kind, _ := signalShape([]byte(`{"decline":"room"}`)); ch != "room" || kind != "decline" {
		t.Errorf("decline read as %q %q", ch, kind)
	}
	// A mesh blob with a t of any shape is still a mesh blob: only a peek's
	// t is read. That keeps the mesh path exactly as it was.
	if ch, kind, _ := signalShape([]byte(`{"channelId":"room","t":7}`)); ch != "room" || kind != "mesh" {
		t.Errorf("mesh blob with a t read as %q %q", ch, kind)
	}
	bad := []string{
		`{"peek":"room","channelId":"room","t":"want"}`,
		`{"peek":"room","decline":"room","t":"want"}`,
		`{"PEEK":"room","t":"want"}`,
		`{"Peek":"room","t":"want"}`,
		`{"peek":"room","PEEK":"other","t":"want"}`,
		`{"peek":"room","peek":"room","t":"want"}`,
		`{"peek":"room","t":"want","t":"offer"}`,
		`{"peek":"room","t":"want","T":"offer"}`,
		`{"peek":"room","t":"hello"}`,
		`{"peek":"room","t":"Offer"}`,
		`{"peek":"room","t":""}`,
		`{"peek":"room","t":7}`,
		`{"peek":"room","t":["offer"]}`,
		`{"peek":"room","t":null}`,
		`{"peek":"room"}`,
		`{"peek":"","t":"want"}`,
		`{"peek":7,"t":"want"}`,
		`{"channelId":"room","Peek":"x"}`,
		`{"peek":"room","t":"want"} x`,
	}
	for _, b := range bad {
		if ch, kind, typ := signalShape([]byte(b)); ch != "" || kind != "" || typ != "" {
			t.Errorf("signalShape(%s) = %q %q %q, want it refused", b, ch, kind, typ)
		}
	}
	// signalChannel, which the mesh path has always used, never names a
	// channel for a peek blob.
	if got := signalChannel(peekBlob("room", "offer")); got != "" {
		t.Errorf("signalChannel(peek) = %q", got)
	}
}

// 2. Watcher -> member types pass only once the watcher's peek has been
// heard, and only while this node is in the room.
func TestPeekWatcherTypesNeedTheirPeekAndOurRoom(t *testing.T) {
	s := peekRoomService()
	w := peer.ID("watcher")
	s.voiceRooms["room"] = func() {}
	for _, typ := range []string{"want", "answer", "tier", "ice", "bye"} {
		if gate(s, w, peekBlob("room", typ)) {
			t.Fatalf("%s passed before any peek was heard", typ)
		}
	}
	s.noteVoiceRoom(w, "room", "peek")
	for _, typ := range []string{"want", "answer", "tier", "ice", "bye"} {
		if !gate(s, w, peekBlob("room", typ)) {
			t.Fatalf("%s from a heard watcher did not pass", typ)
		}
	}
	delete(s.voiceRooms, "room")
	for _, typ := range []string{"want", "answer", "tier", "ice", "bye"} {
		if gate(s, w, peekBlob("room", typ)) {
			t.Fatalf("%s passed to a node that is not in the room", typ)
		}
	}
	// Unpeek takes it away again.
	s.voiceRooms["room"] = func() {}
	s.noteVoiceRoom(w, "room", "unpeek")
	if gate(s, w, peekBlob("room", "want")) {
		t.Fatal("want passed after unpeek")
	}
}

// A want that lands just ahead of its peek is held and handed up with it.
func TestPeekWantHeldForItsPeek(t *testing.T) {
	s := peekRoomService()
	w := peer.ID("watcher")
	s.voiceRooms["room"] = func() {}
	if gate(s, w, peekBlob("room", "want")) {
		t.Fatal("want passed before its peek")
	}
	if got := s.noteVoiceRoom(w, "room", "join"); len(got) != 0 {
		t.Fatalf("a join released %d peek blobs", len(got))
	}
	// (the join above made it a member; start over with a fresh watcher)
	w2 := peer.ID("watcher2")
	gate(s, w2, peekBlob("room", "want"))
	got := s.noteVoiceRoom(w2, "room", "peek")
	if len(got) != 1 || !strings.Contains(string(got[0]), `"want"`) {
		t.Fatalf("peek released %d blobs, want the held want", len(got))
	}
}

// 3. A watcher's peek offer is dropped, always.
func TestPeekOfferFromAWatcherIsDropped(t *testing.T) {
	s := peekRoomService()
	w := peer.ID("watcher")
	s.voiceRooms["room"] = func() {}
	s.noteVoiceRoom(w, "room", "peek")
	for _, typ := range []string{"offer", "deny"} {
		if gate(s, w, peekBlob("room", typ)) {
			t.Fatalf("a watcher's %s passed", typ)
		}
	}
	// Even to a node that is itself peeking.
	s.voicePeeks = map[string]*voicePeek{"room": {renewed: time.Now(), cancel: func() {}}}
	delete(s.voiceRooms, "room")
	if gate(s, w, peekBlob("room", "offer")) {
		t.Fatal("a watcher's offer passed to another watcher")
	}
}

// 4. A watcher's mesh blob is held for a join; hearing its peek does not
// release it, hearing its join does.
func TestPeekDoesNotReleaseAMeshBlob(t *testing.T) {
	s := peekRoomService()
	w := peer.ID("watcher")
	s.voiceRooms["room"] = func() {}
	offer := []byte(`{"channelId":"room","s":"x","description":{"type":"offer","sdp":"v=0"}}`)
	if gate(s, w, offer) {
		t.Fatal("a watcher's mesh offer passed")
	}
	if got := s.noteVoiceRoom(w, "room", "peek"); len(got) != 0 {
		t.Fatalf("a peek released %d mesh blobs", len(got))
	}
	if gate(s, w, offer) {
		t.Fatal("a peeking watcher's mesh offer passed")
	}
	if got := s.noteVoiceRoom(w, "room", "join"); len(got) != 2 {
		t.Fatalf("its join released %d blobs, want the two mesh offers", len(got))
	}
}

// 5. Member -> watcher types pass only from a node heard to join, and only
// while this node is peeking that room.
func TestPeekOfferOnlyFromTheRoomToAWatcher(t *testing.T) {
	s := peekRoomService()
	m := peer.ID("member")
	if gate(s, m, peekBlob("room", "offer")) {
		t.Fatal("offer passed from a node not heard in the room")
	}
	s.noteVoiceRoom(m, "room", "join")
	if gate(s, m, peekBlob("room", "offer")) {
		t.Fatal("offer passed to a node that is not peeking")
	}
	s.voicePeeks = map[string]*voicePeek{"room": {renewed: time.Now(), cancel: func() {}}}
	for _, typ := range []string{"offer", "deny", "ice", "bye"} {
		if !gate(s, m, peekBlob("room", typ)) {
			t.Fatalf("%s from a member to a watcher did not pass", typ)
		}
	}
	// A member that has left cannot keep offering.
	s.noteVoiceRoom(m, "room", "leave")
	if gate(s, m, peekBlob("room", "offer")) {
		t.Fatal("offer passed from a node that left")
	}
	// Nor a member of another room.
	s.noteVoiceRoom(m, "other", "join")
	if gate(s, m, peekBlob("room", "offer")) {
		t.Fatal("offer passed from a node in another room")
	}
}

// 6. A node in the room cannot use the watcher types against a member.
func TestPeekWatcherTypesFromAMemberAreDropped(t *testing.T) {
	s := peekRoomService()
	m := peer.ID("member")
	s.voiceRooms["room"] = func() {}
	s.noteVoiceRoom(m, "room", "join")
	// It announces a peek as well: still a member.
	s.voicePeekers = map[string]map[peer.ID]time.Time{"room": {m: time.Now()}}
	for _, typ := range []string{"want", "answer", "tier"} {
		if gate(s, m, peekBlob("room", typ)) {
			t.Fatalf("%s from a member of the room passed", typ)
		}
	}
	if len(s.voiceHolds[m]) != 0 {
		t.Fatal("a member's watcher blob was held")
	}
}

// 7. A join from a peeking node takes it off the watchers; its later peek
// blobs are dropped.
func TestJoinEndsBeingAWatcher(t *testing.T) {
	s := peekRoomService()
	w := peer.ID("watcher")
	s.voiceRooms["room"] = func() {}
	s.noteVoiceRoom(w, "room", "peek")
	if !gate(s, w, peekBlob("room", "want")) {
		t.Fatal("want from a watcher did not pass")
	}
	s.noteVoiceRoom(w, "room", "join")
	if _, ok := s.voicePeekers["room"][w]; ok {
		t.Fatal("still recorded as a watcher after joining")
	}
	for _, typ := range []string{"want", "answer", "tier", "ice", "bye"} {
		if gate(s, w, peekBlob("room", typ)) {
			t.Fatalf("%s passed from a node that joined", typ)
		}
	}
	// A leave does not make one.
	s.noteVoiceRoom(w, "room", "leave")
	if _, ok := s.voicePeekers["room"][w]; ok {
		t.Fatal("a leave recorded a watcher")
	}
}

// 8. Private rooms: no PeekVoice, and the gate drops every peek blob.
func TestPrivateRoomsHaveNoPeeks(t *testing.T) {
	s := peekRoomService()
	for _, ch := range []string{"dmroom", "grouproom", "meetroom", "text", "unknown"} {
		if err := s.PeekVoice(ch); err == nil {
			t.Errorf("PeekVoice(%s) did not refuse", ch)
		}
		if s.peekableRoom(ch) {
			t.Errorf("%s counted as peekable", ch)
		}
		w, m := peer.ID("w"), peer.ID("m")
		s.voiceRooms[ch] = func() {}
		s.noteVoiceRoom(w, ch, "peek")
		s.noteVoiceRoom(m, ch, "join")
		s.voicePeeks = map[string]*voicePeek{ch: {renewed: time.Now(), cancel: func() {}}}
		for _, typ := range []string{"want", "offer", "answer", "ice", "tier", "deny", "bye"} {
			if gate(s, w, peekBlob(ch, typ)) || gate(s, m, peekBlob(ch, typ)) {
				t.Errorf("%s in %s passed the gate", typ, ch)
			}
		}
		s.voicePeeks = nil
		delete(s.voiceRooms, ch)
	}
	// A room this node is in cannot be peeked by it either.
	s.voiceRooms["room"] = func() {}
	if err := s.PeekVoice("room"); err == nil {
		t.Error("PeekVoice of a room this node is in did not refuse")
	}
}

// 11. Bounds: watchers per room, rooms with watchers, and the hold table
// shared by both kinds.
func TestPeekBounds(t *testing.T) {
	s := peekRoomService()
	for i := 0; i < voicePeekersPerRoom; i++ {
		s.noteVoiceRoom(peer.ID(fmt.Sprintf("w%d", i)), "room", "peek")
	}
	s.noteVoiceRoom(peer.ID("one-too-many"), "room", "peek")
	if n := len(s.voicePeekers["room"]); n != voicePeekersPerRoom {
		t.Fatalf("%d watchers recorded in one room, want %d", n, voicePeekersPerRoom)
	}
	if _, ok := s.voicePeekers["room"][peer.ID("one-too-many")]; ok {
		t.Fatal("the 17th watcher was recorded")
	}
	for i := 0; i < voicePeekRooms+10; i++ {
		s.noteVoiceRoom(peer.ID("x"), fmt.Sprintf("r%d", i), "peek")
	}
	if n := len(s.voicePeekers); n > voicePeekRooms {
		t.Fatalf("%d rooms with watchers, want at most %d", n, voicePeekRooms)
	}
	// The hold table, mixed kinds, many senders.
	s.voiceRooms["room"] = func() {}
	for i := 0; i < 3*voiceHoldSenders; i++ {
		p := peer.ID(fmt.Sprintf("h%d", i))
		for j := 0; j < 2*voiceHoldMax; j++ {
			gate(s, p, peekBlob("room", "want"))
			gate(s, p, []byte(`{"channelId":"room","s":"x"}`))
		}
	}
	if n := len(s.voiceHolds); n > voiceHoldSenders {
		t.Fatalf("%d senders held, want at most %d", n, voiceHoldSenders)
	}
	for p, hs := range s.voiceHolds {
		if len(hs) > voiceHoldMax {
			t.Fatalf("%d blobs held for %s, want at most %d", len(hs), p, voiceHoldMax)
		}
	}
	// A sender announcing more rooms than a person watches is ignored.
	now := time.Now()
	for i := 0; i < voicePeekRoomsPerSender; i++ {
		if !s.peekRoomsAllow("roamer", fmt.Sprintf("r%d", i), now) {
			t.Fatalf("room %d refused", i)
		}
	}
	if s.peekRoomsAllow("roamer", "one-more", now) {
		t.Fatal("a sender peeking at more rooms than allowed was let through")
	}
	if !s.peekRoomsAllow("roamer", "r0", now) {
		t.Fatal("a room already announced was refused")
	}
	if !s.peekRoomsAllow("roamer", "one-more", now.Add(voicePeekRoomsWindow+time.Second)) {
		t.Fatal("the window did not pass")
	}
}

// 12. What a heartbeat says about peeks is sanitised.
func TestLiveAndEyesAreSanitised(t *testing.T) {
	for in, want := range map[string]string{"s": "s", "c": "c", "sc": "sc", "cs": "", "x": "", "S": "", "": "", "s\n": ""} {
		if got := sanitizeLive(in); got != want {
			t.Errorf("sanitizeLive(%q) = %q, want %q", in, got, want)
		}
	}
	good := "ABCD EFGH IJKL MNOP QRST UVWX YZ23 4567"
	eyes := []string{good, "not a fingerprint", "abcd efgh ijkl mnop qrst uvwx yz23 4567", good, "ABCD EFGH IJKL MNOP QRST UVWX YZ23 456", "ABCD EFGH IJKL MNOP QRST UVWX YZ23 4568"}
	got := sanitizeEyes(eyes)
	if len(got) != 1 || got[0] != good {
		t.Fatalf("sanitizeEyes kept %q", got)
	}
	var many []string
	for i := 0; i < 20; i++ {
		many = append(many, fmt.Sprintf("ABCD EFGH IJKL MNOP QRST UVWX YZ23 %c%c%c%c", 'A'+i, 'A', 'A', 'A'))
	}
	if n := len(sanitizeEyes(many)); n != 2*PeekMaxPerStream {
		t.Fatalf("sanitizeEyes kept %d, want %d", n, 2*PeekMaxPerStream)
	}
	s := peekRoomService()
	p := peer.ID("m")
	s.noteVoiceLive(p, "room", "bogus", []string{"junk", good})
	if live, e := s.VoicePeekInfo(p.String(), "room"); live != "" || len(e) != 1 {
		t.Fatalf("VoicePeekInfo = %q %q", live, e)
	}
}

// 13. A guest is in a meeting, which has no peeks: a peek-shaped blob is
// refused on the guest relay path both ways.
func TestGuestRelayRefusesPeeks(t *testing.T) {
	for _, b := range []string{
		`{"peek":"room","t":"offer"}`,
		`{"PEEK":"room"}`,
		`{"channelId":"room","Peek":"x"}`,
		`not json`,
	} {
		if !mentionsPeek([]byte(b)) {
			t.Errorf("mentionsPeek(%s) = false", b)
		}
	}
	if mentionsPeek([]byte(`{"channelId":"room","s":"x","description":{"peek":1}}`)) {
		t.Error("a mesh blob was taken for a peek")
	}
	s := &Service{guestByID: map[string]*guestSession{}}
	if err := s.relayToGuest("guest:nobody", []byte(`{"peek":"room","t":"offer"}`)); err != errNoGuestPeek {
		t.Error("relayToGuest sent a peek blob")
	}
}

// 9, 10, 14: over a real network. A peek announced by a member reaches the
// room's pages; one from a blocked, removed or banned account does not; it
// lapses when the page stops renewing it; and it never appears on the voice
// topic, where an older client would read it as a join.
func TestPeekPresenceOverTheNetwork(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	old := voicePeekRenew
	voicePeekRenew = 2 * time.Second
	defer func() { voicePeekRenew = old }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	c := startService(t, ctx)
	d := startService(t, ctx) // not a member: listens on the voice topic
	g, err := a.CreateGuild("peeks")
	if err != nil {
		t.Fatal(err)
	}
	lounge, err := a.CreateChannel(g.ID, "Lounge", "voice", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []*Service{b, c} {
		code, _ := a.InviteCode(g.ID)
		if _, err := x.JoinViaInvite(code); err != nil {
			t.Fatalf("join: %v", err)
		}
	}
	waitMembers(t, 30*time.Second, 3, a, b, c)
	waitUntil(t, 20*time.Second, func() bool { return b.peekableRoom(lounge.ID) && c.peekableRoom(lounge.ID) }, "members did not learn the voice room")

	// D, a stranger, listens to the raw voice topic.
	groupID, _ := a.groupForChannel(lounge.ID)
	if err := d.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	_ = d.host.Connect(ctx, c.host.AddrInfo())
	var vmu sync.Mutex
	actions := map[string]int{}
	_ = d.ps.Subscribe(ctx, domain.VoiceTopicID(groupID, lounge.ID), func(from peer.ID, data []byte) {
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		vmu.Lock()
		actions[fmt.Sprint(m["action"])]++
		vmu.Unlock()
	})

	ears := listenVoice(a, lounge.ID)
	if err := a.JoinVoice(lounge.ID); err != nil {
		t.Fatal(err)
	}
	// The stranger hears the room's own heartbeat: the topic works.
	waitUntil(t, 20*time.Second, func() bool { vmu.Lock(); defer vmu.Unlock(); return actions["join"] > 0 }, "the listener never heard the voice topic")

	// What A's page shares and whom it serves rides its join to the room.
	a.SetVoicePeekState(lounge.ID, "s", []string{c.Fingerprint(), "junk"})
	waitUntil(t, 15*time.Second, func() bool {
		live, eyes := b.VoicePeekInfo(a.PeerID(), lounge.ID)
		return live == "s" && len(eyes) == 1 && eyes[0] == c.Fingerprint()
	}, "B did not hear what A shares for peeks")

	if err := c.PeekVoice(lounge.ID); err != nil {
		t.Fatalf("PeekVoice: %v", err)
	}
	waitUntil(t, 15*time.Second, func() bool { return ears.heard(c.PeerID(), "peek") > 0 }, "A did not hear C's peek")
	if !a.isPeeker(c.host.PeerID(), lounge.ID) {
		t.Fatal("A did not record C as watching")
	}
	vmu.Lock()
	if actions["peek"] != 0 || actions["unpeek"] != 0 {
		t.Fatalf("peek presence appeared on the voice topic: %v", actions)
	}
	vmu.Unlock()
	if ears.heard(c.PeerID(), "join") != 0 {
		t.Fatal("C's peek was taken for a join")
	}

	// 10. No renewal: the core says unpeek and forgets.
	waitUntil(t, 15*time.Second, func() bool { return ears.heard(c.PeerID(), "unpeek") > 0 }, "an unrenewed peek did not lapse with unpeek")
	if c.PeekingAt(lounge.ID) {
		t.Fatal("C still peeking after the page stopped renewing")
	}
	if a.isPeeker(c.host.PeerID(), lounge.ID) {
		t.Fatal("A still records C as watching after unpeek")
	}

	// 9. Blocked: A blocks C; C's peeks reach nothing.
	if err := a.BlockUser(c.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	before := ears.heard(c.PeerID(), "peek")
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
				_ = c.PeekVoice(lounge.ID)
			}
		}
	}()
	_ = c.PeekVoice(lounge.ID)
	// B hears it (the control), A does not.
	earsB := listenVoice(b, lounge.ID)
	waitUntil(t, 15*time.Second, func() bool { return earsB.heard(c.PeerID(), "peek") > 0 }, "B did not hear C's peek")
	time.Sleep(time.Second)
	if n := ears.heard(c.PeerID(), "peek"); n != before {
		t.Fatalf("a blocked account's peek reached the page (%d)", n-before)
	}
	close(stop)
	_ = c.UnpeekVoice(lounge.ID)

	// …and a removed one: B bans C; C's peek no longer reaches B.
	if err := a.BanMember(g.ID, c.Fingerprint(), ""); err != nil {
		t.Fatalf("ban: %v", err)
	}
	waitUntil(t, 20*time.Second, func() bool { return !b.callMember(lounge.ID, c.Fingerprint()) }, "B did not learn of the ban")
	before = earsB.heard(c.PeerID(), "peek")
	// C still knows the topic; it publishes by hand.
	payload, _ := json.Marshal(voicePeekAnnounce{ChannelID: lounge.ID, Action: "peek"})
	for i := 0; i < 8; i++ {
		_ = c.ps.Publish(ctx, domain.VoicePeekTopicID(groupID), payload)
		time.Sleep(250 * time.Millisecond)
	}
	if n := earsB.heard(c.PeerID(), "peek"); n != before {
		t.Fatalf("a banned account's peek reached the page (%d)", n-before)
	}
}
