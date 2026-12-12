package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestASignalFromAMemberOutsideTheRoomIsHeldUntilTheyJoin(t *testing.T) {
	s := &Service{}
	p := peer.ID("walker")
	offer := []byte(`{"channelId":"room","description":{"type":"offer"}}`)

	if s.signalInRoom(p, "room", offer) {
		t.Fatal("a signal from a node never heard in the room was handed up")
	}
	if got := s.noteVoiceRoom(p, "other", "join"); len(got) != 0 {
		t.Fatalf("a join to another room released %d signals for this one", len(got))
	}
	got := s.noteVoiceRoom(p, "room", "join")
	if len(got) != 1 || string(got[0]) != string(offer) {
		t.Fatalf("the join released %q, want the held offer", got)
	}
	if again := s.noteVoiceRoom(p, "room", "join"); len(again) != 0 {
		t.Fatal("a held signal was released twice")
	}
	if !s.signalInRoom(p, "room", offer) {
		t.Fatal("a signal from a node in the room was held")
	}
	if s.signalInRoom(p, "third", offer) {
		t.Fatal("being in one room let a signal through for another")
	}

	s.noteVoiceRoom(p, "room", "leave")
	if s.signalInRoom(p, "room", offer) {
		t.Fatal("a signal was handed up after the sender left")
	}
}

func TestAStaleJoinDoesNotKeepAPeerInTheRoom(t *testing.T) {
	s := &Service{}
	p := peer.ID("gone")
	s.noteVoiceRoom(p, "room", "join")
	s.voicePeers["room"][p] = time.Now().Add(-voicePeerTTL - time.Second)
	if s.signalInRoom(p, "room", []byte(`{"channelId":"room"}`)) {
		t.Fatal("a node whose heartbeat stopped still signals into the room")
	}
}

func TestADeclineNeedsNoRoom(t *testing.T) {
	s := &Service{}
	if !s.signalInRoom(peer.ID("callee"), "room", []byte(`{"decline":"room"}`)) {
		t.Fatal("a decline from a callee who never joined was held")
	}
}

func TestHeldSignalsLapseAndAreBounded(t *testing.T) {
	s := &Service{}
	p := peer.ID("late")
	s.signalInRoom(p, "room", []byte(`{"channelId":"room","n":0}`))
	s.voiceHolds[p][0].at = time.Now().Add(-voiceHoldTTL - time.Second)
	if got := s.noteVoiceRoom(p, "room", "join"); len(got) != 0 {
		t.Fatalf("a lapsed signal was released: %q", got)
	}

	q := peer.ID("flood")
	for i := 0; i < voiceHoldMax+10; i++ {
		s.signalInRoom(q, "room", []byte(fmt.Sprintf(`{"channelId":"room","n":%d}`, i)))
	}
	if n := len(s.voiceHolds[q]); n != voiceHoldMax {
		t.Fatalf("one sender holds %d signals, want at most %d", n, voiceHoldMax)
	}
	for i := 0; i < voiceHoldSenders+10; i++ {
		s.signalInRoom(peer.ID(fmt.Sprintf("n%d", i)), "room", []byte(`{"channelId":"room"}`))
	}
	if n := len(s.voiceHolds); n > voiceHoldSenders {
		t.Fatalf("%d senders held, want at most %d", n, voiceHoldSenders)
	}
	// Once they lapse, room is made for a new one.
	for _, hs := range s.voiceHolds {
		for i := range hs {
			hs[i].at = time.Now().Add(-voiceHoldTTL - time.Second)
		}
	}
	s.signalInRoom(peer.ID("fresh"), "room", []byte(`{"channelId":"room"}`))
	if len(s.voiceHolds[peer.ID("fresh")]) != 1 {
		t.Fatal("lapsed holds kept a new sender out")
	}
}
