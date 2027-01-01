package app

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/p2p/security/noise"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mailbox"
)

// quickMailTalk has the service read a mailbox in use at another pace, and
// take itself for a phone or not.
func quickMailTalk(s *Service, every time.Duration, phone bool) {
	s.mailTalkMu.Lock()
	defer s.mailTalkMu.Unlock()
	s.mailTalkPace, s.mailTalkPhone = every, phone
}

// endMailTalk takes the mailbox out of use.
func endMailTalk(s *Service) {
	s.mailTalkMu.Lock()
	defer s.mailTalkMu.Unlock()
	s.mailTalkUntil = time.Time{}
}

// quietSweep puts the service off screen and lets a sweep that was timed
// before that go by. The next is three minutes away, so what is read from here
// on was read by the loop under test.
func (r *mailRig) quietSweep(t *testing.T) {
	t.Helper()
	r.svc.SetBackground(true)
	time.Sleep(healRetryInterval + 2*time.Second)
	r.waitRead(t, 5*time.Second, "the first envelope is still there")
}

// A mailbox in use is read every few seconds, and left to the slow sweep once
// it has been quiet, however much junk is left in it meanwhile.
func TestAMailboxInUseIsReadOftenUntilItIsQuiet(t *testing.T) {
	r := newMailRig(t)
	quickMailTalk(r.svc, 300*time.Millisecond, false)
	r.quietSweep(t)

	r.svc.noteMailTalk(12 * time.Second)
	for i := 0; i < 3; i++ {
		r.put("while talking")
		r.waitRead(t, 3*time.Second, "a mailbox in use was not read")
	}
	// The node says yes to every ack here, so an envelope that counted would
	// keep the mailbox in use for mailTalkFor more.
	waitUntil(t, 15*time.Second, func() bool {
		r.put("junk")
		return !r.svc.mailTalking()
	}, "junk kept the mailbox in use: anyone can leave it there")
	time.Sleep(time.Second)
	r.put("after the silence")
	time.Sleep(2 * time.Second)
	if len(r.box.Drain(r.id())) == 0 {
		t.Fatal("a quiet mailbox is still read every few seconds")
	}
}

// An envelope that opens, sealed to us by somebody who knows our mailbox key
// and a group we are in, still counts for nothing unless MLS reads it.
func TestAnEnvelopeMLSDoesNotReadIsNotAMessage(t *testing.T) {
	r := newMailRig(t)
	g, err := r.svc.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	payload, _ := json.Marshal(mbxPayload{GroupID: g.GroupID, CT: []byte("made up")})
	env, _, ok := r.svc.mbxSealFor(r.svc.myCredential, payload)
	if !ok {
		t.Fatal("could not seal an envelope to ourselves")
	}
	if r.svc.receiveMailboxEnvelope(env) {
		t.Fatal("an envelope with made-up words in it was taken for a message")
	}
}

// A phone stops with its app off the screen, and goes on when it comes back
// while the mailbox is still in use.
func TestAPhoneReadsAMailboxInUseOnlyOnScreen(t *testing.T) {
	r := newMailRig(t)
	quickMailTalk(r.svc, 300*time.Millisecond, true)
	r.quietSweep(t)

	r.svc.noteMailTalk(time.Minute)
	r.put("off screen")
	time.Sleep(2 * time.Second)
	if len(r.box.Drain(r.id())) == 0 {
		t.Fatal("a phone off the screen read its mailbox every few seconds")
	}
	r.svc.SetBackground(false)
	r.waitRead(t, 4*time.Second, "the return left the mailbox unread")
	// The return's own read is done. The sweep after it is 20 seconds away.
	for i := 0; i < 2; i++ {
		r.put("back")
		r.waitRead(t, 3*time.Second, "back on the screen, a mailbox in use was not read")
	}
}

// A node that takes the request and never answers holds up nobody's mail on
// another.
func TestAMuteNodeDoesNotHoldUpAnother(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	mute, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Security(noise.ID, noise.New),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mute.Close() })
	asked := make(chan struct{}, 1)
	mute.SetStreamHandler(mailbox.Protocol, func(network.Stream) {
		select {
		case asked <- struct{}{}:
		default:
		}
	})
	r := newMailRig(t, mute.Addrs()[0].String()+"/p2p/"+mute.ID().String())
	waitUntil(t, 20*time.Second, func() bool { return len(r.svc.mailboxNodes()) == 2 }, "the mute node was never reached")
	quickMailTalk(r.svc, 300*time.Millisecond, false)
	r.quietSweep(t)
	r.svc.noteMailTalk(time.Minute)
	for i := 0; i < 3; i++ {
		r.put("while talking")
		r.waitRead(t, 3*time.Second, "a node that does not answer held up the other")
	}
	// Nor on a return, and the one after it: the tick does not wait for a read.
	for i := 0; i < 2; i++ {
		r.svc.SetBackground(true)
		endMailTalk(r.svc)
		r.put("while away")
		r.svc.SetBackground(false)
		r.waitRead(t, 4*time.Second, "a node that does not answer held up a return to the screen")
	}
	select {
	case <-asked:
	default:
		t.Fatal("setup: the mute node was never asked")
	}
}

// The time a mailbox stays in use is wall time: it does not stand still while
// the machine sleeps, and does not grow when the clock is set back.
func TestAMailboxInUseGoesByTheWallClock(t *testing.T) {
	s := &Service{mailTalkKick: make(chan struct{}, 1)}
	s.noteMailTalk(mailTalkAnswer)
	if s.mailTalkUntil != s.mailTalkUntil.Round(0) {
		t.Error("the time is kept on the clock that stops in sleep")
	}
	if !s.mailTalking() {
		t.Error("not in use when it was just noted")
	}
	s.mailTalkUntil = time.Now().Add(time.Hour) // noted before the clock went back an hour
	if s.mailTalking() {
		t.Error("in use for an hour because the clock was set back")
	}
	s.noteMailTalk(mailTalkAnswer)
	if !s.mailTalking() {
		t.Error("a message after that did not bring the mailbox into use")
	}
}

// Only a direct conversation with nobody in it connected to us has its answer
// come by mail.
func TestWhoseAnswerComesByMail(t *testing.T) {
	me, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	self, bob, eve := []byte(me.PublicKey()), bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	s := &Service{id: me, guilds: map[string]*domain.Guild{
		"dm": {ID: "dm", Kind: "dm"}, "guild": {ID: "guild"},
	}}
	on := func(keys ...[]byte) map[string]bool {
		m := map[string]bool{string(self): true}
		for _, k := range keys {
			m[string(k)] = true
		}
		return m
	}
	for _, c := range []struct {
		name   string
		guild  string
		creds  [][]byte
		online map[string]bool
		want   bool
	}{
		{"nobody else connected", "dm", [][]byte{self, bob}, on(), true},
		{"the other one connected", "dm", [][]byte{self, bob}, on(bob), false},
		{"one of two connected", "dm", [][]byte{self, bob, eve}, on(eve), false},
		{"only ourselves", "dm", [][]byte{self}, on(), false},
		{"a guild", "guild", [][]byte{self, bob}, on(), false},
		{"unknown", "", [][]byte{self, bob}, on(), false},
	} {
		if got := s.answerComesByMail(c.guild, c.creds, c.online); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// What brings a mailbox into use: a direct message left in somebody else's,
// and a real message taken out of our own. A guild message left for a member
// who is away does not, since it says nothing of an answer.
func TestWhatBringsAMailboxIntoUse(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Security(noise.ID, noise.New),
	)
	if err != nil {
		t.Fatalf("start mailbox node: %v", err)
	}
	defer h.Close()
	box := mailbox.New()
	mailbox.NewService(box).Attach(ctx, h)
	nodes := []string{h.Addrs()[0].String() + "/p2p/" + h.ID().String()}

	a := startServiceWithBootstrap(t, ctx, t.TempDir(), nodes)
	bDir := t.TempDir()
	b := startServiceWithBootstrap(t, ctx, bDir, nodes)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("JoinViaInvite: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	waitUntil(t, 20*time.Second, func() bool {
		_, ok := a.mailboxPubFor(b.Fingerprint())
		return ok && len(a.mailboxNodes()) > 0 && len(b.mailboxNodes()) > 0
	}, "A never learned B's mailbox key")
	dm, err := a.StartDM(b.Fingerprint())
	if err != nil {
		t.Fatalf("StartDM: %v", err)
	}
	waitUntil(t, 20*time.Second, func() bool {
		gs := b.Guilds()
		for _, x := range gs {
			if x.Kind == "dm" && x.ID == dm.ID {
				return true
			}
		}
		return false
	}, "B never got the conversation")

	bBox := mailbox.MailboxID(mailboxKeyOf(b.myCredential))
	_ = b.Close()
	waitUntil(t, 15*time.Second, func() bool {
		for _, p := range a.host.Peers() {
			if presenceFor(p).Fingerprint == b.Fingerprint() {
				return false
			}
		}
		return true
	}, "A still sees B as connected")
	endMailTalk(a)

	send := func(c domain.Channel, body string) {
		t.Helper()
		had := len(box.Drain(bBox))
		if _, err := a.SendMessage(c.ID, body, "", ""); err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		waitUntil(t, 10*time.Second, func() bool { return len(box.Drain(bBox)) > had }, "nothing was left in B's mailbox")
		time.Sleep(300 * time.Millisecond)
	}
	send(g.Channels[0], "to the guild")
	if a.mailTalking() {
		t.Fatal("a guild message for a member who is away brought our mailbox into use")
	}
	send(dm.Channels[0], "to B")
	waitUntil(t, 5*time.Second, a.mailTalking, "a direct message left in B's mailbox did not bring ours into use")
	left := box.Drain(bBox)

	_ = a.Close()
	b2 := startServiceWithBootstrap(t, ctx, bDir, nodes)
	waitUntil(t, 30*time.Second, func() bool { return len(box.Drain(bBox)) == 0 }, "B never read its mailbox")
	waitUntil(t, 5*time.Second, b2.mailTalking, "a message out of the mailbox did not bring it into use")

	// The same envelopes again, as a node that kept them would hand them out.
	endMailTalk(b2)
	for _, e := range left {
		if _, ok := box.Deposit(bBox, "someone", e.Data, time.Hour); !ok {
			t.Fatal("the node refused the deposit")
		}
	}
	b2.drainMailbox(h.ID())
	if len(box.Drain(bBox)) > 0 {
		t.Fatal("setup: the second copies were not read")
	}
	if b2.mailTalking() {
		t.Fatal("messages read before brought the mailbox into use")
	}
}
