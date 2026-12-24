package app

import (
	"context"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// An instant meeting past its expiry went only when a device next started:
// the sweep ran once, at startup. A device left running kept the room for
// days while one that restarted lost it at once, and a restart in the middle
// of a call that had run past the expiry took the room from under it.

func expiredMeeting(t *testing.T, s *Service) (guildID, channelID string) {
	t.Helper()
	g, _, err := s.StartMeeting()
	if err != nil {
		t.Fatalf("StartMeeting: %v", err)
	}
	s.mu.Lock()
	s.meetingLife[g.ID] = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	return g.ID, g.Channels[0].ID
}

// The running sweeper removes an expired meeting without a restart.
func TestExpiredMeetingGoesWithoutARestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	id, _ := expiredMeeting(t, s)
	live, _, _ := s.StartMeeting()

	updates := make(chan struct{}, 16)
	s.OnGuildUpdate(func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	})
	s.runMeetingSweeper(ctx, 10*time.Millisecond, 10*time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for hasGuild(s, id) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hasGuild(s, id) {
		t.Fatal("an expired meeting is still here: the sweep only runs at startup")
	}
	if !hasGuild(s, live.ID) {
		t.Fatal("a meeting that has not expired was swept")
	}
	select {
	case <-updates:
	case <-time.After(time.Second):
		t.Fatal("the sweep removed a meeting without telling the UI")
	}
}

// A meeting with a call in it stays past its expiry, whoever is in the call:
// this device, another member heard on the room's presence, or a guest.
func TestExpiredMeetingStaysWhileACallIsLive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)

	// Another member's heartbeat, heard just now.
	idA, chA := expiredMeeting(t, s)
	other, _ := peer.Decode("12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN")
	s.noteVoiceRoom(other, chA, "join")

	// This device in the call.
	idB, chB := expiredMeeting(t, s)
	if err := s.JoinVoice(chB); err != nil {
		t.Fatalf("JoinVoice: %v", err)
	}

	// A browser guest in the call.
	idC, chC := expiredMeeting(t, s)
	sess := &guestSession{id: "g1", channelID: chC, inCall: true}
	s.guestMu.Lock()
	if s.guestSessions == nil {
		s.guestSessions = map[string][]*guestSession{}
	}
	s.guestSessions[chC] = append(s.guestSessions[chC], sess)
	s.guestMu.Unlock()

	s.sweepExpiredMeetings()
	for name, id := range map[string]string{"another member": idA, "this device": idB, "a guest": idC} {
		if !hasGuild(s, id) {
			t.Fatalf("an expired meeting with %s in its call was deleted", name)
		}
	}

	// Once the calls end, the next sweep takes them.
	s.noteVoiceRoom(other, chA, "leave")
	_ = s.LeaveVoice(chB)
	// The guest leaves the meeting (a session that stays only to chat would be
	// shown out by the sweep, which this stand-in session cannot be).
	s.guestMu.Lock()
	delete(s.guestSessions, chC)
	s.guestMu.Unlock()
	s.sweepExpiredMeetings()
	for _, id := range []string{idA, idB, idC} {
		if hasGuild(s, id) {
			t.Fatal("an expired meeting whose call ended was not swept")
		}
	}
}

// A member last heard longer ago than the presence lifetime has left, however
// the leave was lost: the room is no longer held for them.
func TestStalePresenceDoesNotHoldAnExpiredMeeting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	id, ch := expiredMeeting(t, s)
	other, _ := peer.Decode("12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN")
	s.noteVoiceRoom(other, ch, "join")
	s.voiceMu.Lock()
	s.voicePeers[ch][other] = time.Now().Add(-2 * voicePeerTTL)
	s.voiceMu.Unlock()
	s.sweepExpiredMeetings()
	if hasGuild(s, id) {
		t.Fatal("a heartbeat long gone kept an expired meeting")
	}
}

// A live call holds an expired room for a day at most: a heartbeat any member
// can keep sending must not pin the room on every disk for good.
func TestALiveCallHoldsAnExpiredMeetingForADayAtMost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	id, ch := expiredMeeting(t, s)
	s.mu.Lock()
	s.meetingLife[id] = time.Now().Add(-meetingCallGrace - time.Minute)
	s.mu.Unlock()
	other, _ := peer.Decode("12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN")
	s.noteVoiceRoom(other, ch, "join")
	s.sweepExpiredMeetings()
	if hasGuild(s, id) {
		t.Fatal("a call kept a meeting a day past its expiry")
	}
}

// The sweep decided a room was empty and then deleted it, with nothing held
// between the two: a call joined in that gap lost its room from under it.
// Now a join either lands before the decision, and holds the room, or after
// it, and is refused, also once the room is gone.
func TestAJoinDuringTheSweepIsNotLost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	id, ch := expiredMeeting(t, s)
	idG, chG := expiredMeeting(t, s)
	// A stand-in with no stream: the sweep that ends the room tells it so
	// through the door and closes it, both of which must be no-ops here.
	sess := &guestSession{id: "g1", channelID: chG, gate: make(chan string, 1)}
	sess.closeOnce.Do(func() {})
	s.guestMu.Lock()
	if s.guestSessions == nil {
		s.guestSessions = map[string][]*guestSession{}
	}
	s.guestSessions[chG] = append(s.guestSessions[chG], sess)
	s.guestMu.Unlock()

	var joinErr error
	var guestIn bool
	hook := func(guildID string) {
		switch guildID {
		case id:
			joinErr = s.JoinVoice(ch)
		case idG:
			s.guestJoinCall(sess)
			guestIn = sess.callActive()
		}
	}
	testHookSweepDecided.Store(&hook)
	defer testHookSweepDecided.Store(nil)
	s.sweepExpiredMeetings()

	if joinErr == nil && !hasGuild(s, id) {
		t.Error("this device joined the call and the sweep then deleted the room")
	}
	if guestIn && !hasGuild(s, idG) {
		t.Error("a guest joined the call and the sweep then deleted the room")
	}
}
