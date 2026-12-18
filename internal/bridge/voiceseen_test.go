package bridge

import (
	"testing"
	"time"
)

// A page loaded in the middle of a call asks the node who is in it, and gets
// the answer without waiting for a heartbeat.
func TestVoiceRostersListsWhatTheNodeHeard(t *testing.T) {
	b := slotBridge(t)
	three := 3
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: "room", Action: "join", Links: &three}, "me")
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: "room", Action: "join"}, "me")
	got := b.VoiceRosters()
	if len(got) != 1 || got[0].ChannelID != "room" || got[0].From != "peerA" || got[0].Fingerprint != "fprA" {
		t.Fatalf("rosters = %+v", got)
	}
	if got[0].Links == nil || *got[0].Links != 3 {
		t.Fatalf("a heartbeat without a link count dropped the one already known: %+v", got[0])
	}
	if got[0].Ours {
		t.Fatal("a call none of our devices was in is marked ours")
	}
	b.noteVoiceSeen(VoicePresence{From: "peerA", ChannelID: "room", Action: "leave"}, "me")
	if got := b.VoiceRosters(); len(got) != 0 {
		t.Fatalf("a peer that left is still listed: %+v", got)
	}
	// Local-only notices are not presence.
	b.noteVoiceSeen(VoicePresence{ChannelID: "room", Action: "held", Target: "tab"}, "me")
	if got := b.VoiceRosters(); len(got) != 0 {
		t.Fatalf("a held notice was listed: %+v", got)
	}
}

func TestVoiceRostersForgetsAQuietPeer(t *testing.T) {
	prev := voiceSeenTTL.Swap(int64(30 * time.Millisecond))
	t.Cleanup(func() { voiceSeenTTL.Store(prev) })
	b := slotBridge(t)
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: "room", Action: "join"}, "me")
	deadline := time.Now().Add(2 * time.Second)
	for len(b.VoiceRosters()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("a peer that went quiet is still listed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The call this node was in is "ours" for as long as somebody is still in it:
// the reloaded page goes back to it and does not ring. Once the room has
// emptied the next call there is a new one.
func TestVoiceRostersMarksACallThisNodeWasIn(t *testing.T) {
	b, ch := roomBridge(t, "tab-1")
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: ch, Action: "join"}, "me")
	if err := b.LeaveVoiceBecause(ch, "unload"); err != nil {
		t.Fatal(err)
	}
	got := b.VoiceRosters()
	if len(got) != 1 || !got[0].Ours {
		t.Fatalf("the call this node just left is not marked ours: %+v", got)
	}
	b.noteVoiceSeen(VoicePresence{From: "peerA", ChannelID: ch, Action: "leave"}, "me")
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: ch, Action: "join"}, "me")
	if got := b.VoiceRosters(); len(got) != 1 || got[0].Ours {
		t.Fatalf("a new call in an emptied room is still marked ours: %+v", got)
	}
	// Another device of this account that sits in the room connected to
	// nobody does not: there is no page behind it.
	zero, one := 0, 1
	b.noteVoiceSeen(VoicePresence{From: "phone", Fingerprint: "me", ChannelID: ch, Action: "join", Links: &zero}, "me")
	for _, e := range b.VoiceRosters() {
		if e.Ours {
			t.Fatalf("a device of ours with no connection made the call ours: %+v", e)
		}
	}
	// One that is connected does.
	b.noteVoiceSeen(VoicePresence{From: "phone", Fingerprint: "me", ChannelID: ch, Action: "join", Links: &one}, "me")
	for _, e := range b.VoiceRosters() {
		if !e.Ours {
			t.Fatalf("a call our other device is in is not marked ours: %+v", e)
		}
	}
}

// A call this node placed and gave up on, with nobody in it, must not make
// the other person's next call into that room one we do not ring for.
func TestACallNobodyAnsweredDoesNotSilenceTheNextRing(t *testing.T) {
	b, ch := roomBridge(t, "tab-1")
	if err := b.LeaveVoiceBecause(ch, ""); err != nil {
		t.Fatal(err)
	}
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: ch, Action: "join"}, "me")
	if got := b.VoiceRosters(); len(got) != 1 || got[0].Ours {
		t.Fatalf("rosters = %+v", got)
	}
}

func TestVoiceRostersIsBounded(t *testing.T) {
	b := slotBridge(t)
	for i := 0; i < maxSeenRooms+50; i++ {
		b.noteVoiceSeen(VoicePresence{From: "p", Fingerprint: "f", ChannelID: "room-" + string(rune('a'+i%26)) + time.Duration(i).String(), Action: "join"}, "me")
	}
	if n := len(b.VoiceRosters()); n > maxSeenRooms {
		t.Fatalf("%d rooms listed, over the bound %d", n, maxSeenRooms)
	}
}

// One room cannot grow the table without end, and a full room still keeps the
// nodes it already lists up to date.
func TestOneRoomOfTheRosterIsBounded(t *testing.T) {
	b := slotBridge(t)
	for i := 0; i < maxSeenPerRoom+40; i++ {
		b.noteVoiceSeen(VoicePresence{From: "node-" + time.Duration(i).String(), Fingerprint: "f", ChannelID: "room", Action: "join"}, "me")
	}
	if n := len(b.VoiceRosters()); n != maxSeenPerRoom {
		t.Fatalf("%d nodes listed in one room, want the bound %d", n, maxSeenPerRoom)
	}
	two := 2
	b.noteVoiceSeen(VoicePresence{From: "node-" + time.Duration(0).String(), Fingerprint: "f", ChannelID: "room", Action: "join", Links: &two}, "me")
	found := false
	for _, e := range b.VoiceRosters() {
		if e.From == "node-"+time.Duration(0).String() {
			found = e.Links != nil && *e.Links == 2
		}
	}
	if !found {
		t.Fatal("a node already listed in a full room was not updated")
	}
}

// Stale entries go when the next presence is heard, not only when a page
// asks: a room whose every listed node went quiet is empty, so a call this
// node's account was in there earlier does not make the next one "ours" (and
// unrung on a page that loads into it).
func TestAStaleRoomDoesNotKeepTheCallOurs(t *testing.T) {
	prev := voiceSeenTTL.Swap(int64(40 * time.Millisecond))
	t.Cleanup(func() { voiceSeenTTL.Store(prev) })
	b := slotBridge(t)
	one := 1
	// Our phone was in a call with A. Both go quiet without a goodbye.
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: "room", Action: "join"}, "me")
	b.noteVoiceSeen(VoicePresence{From: "phone", Fingerprint: "me", ChannelID: "room", Action: "join", Links: &one}, "me")
	time.Sleep(120 * time.Millisecond)
	// Nobody asked in between. A calls again.
	b.noteVoiceSeen(VoicePresence{From: "peerA", Fingerprint: "fprA", ChannelID: "room", Action: "join"}, "me")
	got := b.VoiceRosters()
	if len(got) != 1 || got[0].From != "peerA" {
		t.Fatalf("rosters = %+v, want only the node just heard", got)
	}
	if got[0].Ours {
		t.Fatal("a new call in a room that had gone quiet is still marked ours")
	}
}

// roomBridge is a logged-in bridge in a guild's first channel's voice room,
// its call held by the page clientID.
func roomBridge(t *testing.T, clientID string) (*Bridge, string) {
	t.Helper()
	b := slotBridge(t)
	g, err := b.CreateGuild("study")
	if err != nil || len(g.Channels) == 0 {
		t.Fatalf("guild: %v %+v", err, g)
	}
	ch := g.Channels[0].ID
	if err := b.JoinVoiceFor(ch, clientID, false); err != nil {
		t.Fatal(err)
	}
	return b, ch
}

// A signal goes to the page holding the call it is for, by the channel the
// node verified, and not to a page holding some other call of this node.
func TestASignalIsRoutedToTheHolderOfItsOwnCall(t *testing.T) {
	b, ch := roomBridge(t, "tab-1")
	g, err := b.CreateGuild("another")
	if err != nil {
		t.Fatal(err)
	}
	other := g.Channels[0].ID
	if err := b.JoinVoiceFor(other, "tab-2", false); err != nil {
		t.Fatal(err)
	}
	if got := b.VoiceSignalClients(ch); len(got) != 1 || got[0] != "tab-1" {
		t.Fatalf("a signal for the first call goes to %v, want tab-1 alone", got)
	}
	if got := b.VoiceSignalClients(other); len(got) != 1 || got[0] != "tab-2" {
		t.Fatalf("a signal for the second call goes to %v, want tab-2 alone", got)
	}
	// A room no named page holds: every page hears it, as before.
	if got := b.VoiceSignalClients("a-room-nobody-holds"); got != nil {
		t.Fatalf("a signal for an unheld room goes to %v, want every page", got)
	}
}
