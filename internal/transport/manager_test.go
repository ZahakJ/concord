package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"sync"
	"testing"
	"time"
)

// fakeMLS stands in for the exporter and for MLS's verdict.
type fakeMLS struct {
	mu      sync.Mutex
	epochs  map[string]uint64
	secrets map[string]map[uint64][]byte
	exports int
}

func newFakeMLS() *fakeMLS {
	return &fakeMLS{epochs: map[string]uint64{}, secrets: map[string]map[uint64][]byte{}}
}

// share makes two fakes hold the same group state, as two members do.
func (f *fakeMLS) share(o *fakeMLS) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.epochs, o.secrets = f.epochs, f.secrets
}

func (f *fakeMLS) advance(group string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.epochs[group]++
	if f.secrets[group] == nil {
		f.secrets[group] = map[uint64][]byte{}
	}
	s := make([]byte, ExportLen)
	_, _ = rand.Read(s)
	f.secrets[group][f.epochs[group]] = s
}

func (f *fakeMLS) src(group []byte) (uint64, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exports++
	e := f.epochs[string(group)]
	return e, f.secrets[string(group)][e], nil
}

// payload is a fake MLS message: 8 bytes of epoch, then a body.
func payload(epoch uint64, body string) []byte {
	return append(binary.BigEndian.AppendUint64(nil, epoch), body...)
}

func epochOf(p []byte) (uint64, error) {
	if len(p) < 8 {
		return 0, ErrMalformed
	}
	return binary.BigEndian.Uint64(p), nil
}

// member is one device's Manager with a file link on, recording what it
// accepted and what it republished.
type member struct {
	m         *Manager
	mu        sync.Mutex
	accepted  [][]byte
	published [][]byte
	refuse    func([]byte) bool
}

const (
	grp     = "guild-group"
	chTopic = "channel-topic"
	ctlKind = "control-topic"
)

func newMember(t *testing.T, f *fakeMLS, dir string, links ...Transport) *member {
	t.Helper()
	me := &member{}
	me.m = NewManager(dir, f.src)
	me.m.SetHooks(Hooks{
		Accept: func(topic string, kind Kind, group []byte, p []byte) bool {
			me.mu.Lock()
			defer me.mu.Unlock()
			if me.refuse != nil && me.refuse(p) {
				return false
			}
			me.accepted = append(me.accepted, p)
			return true
		},
		Publish: func(topic string, p []byte) {
			me.mu.Lock()
			me.published = append(me.published, p)
			me.mu.Unlock()
			me.m.Send(topic, p) // what PubSub's tee would do
		},
		EpochOf: epochOf,
	})
	me.m.Register(FileLink{})
	for _, l := range links {
		me.m.Register(l)
	}
	me.m.Carry(chTopic, []byte(grp), KindMessage)
	me.m.Carry(ctlKind, []byte(grp), KindCommit)
	me.m.Start(context.Background())
	if err := me.m.SetEnabled("file", true); err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		if err := me.m.SetEnabled(l.Name(), true); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(me.m.Close)
	return me
}

func (me *member) counts() (int, int) {
	me.mu.Lock()
	defer me.mu.Unlock()
	return len(me.accepted), len(me.published)
}

func carry(t *testing.T, from, to *member) [][]byte {
	t.Helper()
	frames, err := from.m.Export("file")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range frames {
		to.m.Receive("file", f)
	}
	return frames
}

func TestFileCarriesAMessageOnceAndRepublishesIt(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp)
	g := newFakeMLS()
	f.share(g)
	a := newMember(t, f, t.TempDir())
	b := newMember(t, g, t.TempDir())

	msg := payload(1, "hello across the stick")
	a.m.Send(chTopic, msg)
	frames := carry(t, a, b)
	for _, fr := range frames {
		if bytes.Contains(fr, msg[8:]) {
			t.Fatal("the MLS ciphertext travels unsealed")
		}
	}
	for _, fr := range frames { // the same file read twice
		b.m.Receive("file", fr)
	}
	if acc, pub := b.counts(); acc != 1 || pub != 1 {
		t.Fatalf("accepted %d, republished %d; want 1 and 1", acc, pub)
	}
	// The republish must not land back in b's own outbox.
	if out, _ := b.m.Export("file"); len(out) != 0 {
		t.Fatalf("a message taken from the link went back out on it (%d frames)", len(out))
	}
	// And a's own message carried back to it is not news.
	a.m.Receive("file", frames[0])
	if acc, _ := a.counts(); acc != 0 {
		t.Fatal("a device took its own message back as new")
	}
}

// A copy MLS refused marks nothing and is not republished, so a premature or
// forged copy cannot shadow the real one.
func TestOnlyWhatMLSAcceptedIsMarkedAndRepublished(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp)
	g := newFakeMLS()
	f.share(g)
	a := newMember(t, f, t.TempDir())
	b := newMember(t, g, t.TempDir())
	refusing := true
	b.refuse = func([]byte) bool { return refusing }

	a.m.Send(chTopic, payload(1, "not yet"))
	frames := carry(t, a, b)
	if acc, pub := b.counts(); acc != 0 || pub != 0 {
		t.Fatalf("refused copy: accepted %d, republished %d", acc, pub)
	}
	refusing = false
	for _, fr := range frames { // read again at once: remembered as refused
		b.m.Receive("file", fr)
	}
	if acc, _ := b.counts(); acc != 0 {
		t.Fatal("a copy MLS just refused went back to MLS at once")
	}
	later := time.Now().Add(refusedFor + time.Minute)
	b.m.now = func() time.Time { return later }
	for _, fr := range frames {
		b.m.Receive("file", fr)
	}
	if acc, pub := b.counts(); acc != 1 || pub != 1 {
		t.Fatalf("after MLS can take it: accepted %d, republished %d; want 1 and 1", acc, pub)
	}
}

// The deduplication set is on disk and outlives the seven-day window: a
// restart does not reopen a replay, and an entry is kept until its bundle
// could no longer pass the day check.
func TestReplayIsRefusedAcrossRestartAndWindow(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp)
	g := newFakeMLS()
	f.share(g)
	dir := t.TempDir()
	a := newMember(t, f, t.TempDir())
	b := newMember(t, g, dir)

	a.m.Send(chTopic, payload(1, "once"))
	frames := carry(t, a, b)
	b.m.Close()

	start := time.Now()
	for _, after := range []time.Duration{0, MaxAgeDays * 24 * time.Hour} {
		b2 := newMember(t, g, dir)
		b2.m.now = func() time.Time { return start.Add(after) }
		b2.m.seen = newSeenSet(b2.m.seen.path, Today(b2.m.now()))
		for _, fr := range frames {
			b2.m.Receive("file", fr)
		}
		if acc, _ := b2.counts(); acc != 0 {
			t.Fatalf("%v later, after a restart, the replay was accepted", after)
		}
		b2.m.Close()
	}

	// Past the window the day check refuses it, whatever the set holds.
	b3 := newMember(t, g, t.TempDir())
	b3.m.now = func() time.Time { return start.Add((MaxAgeDays + 1) * 24 * time.Hour) }
	for _, fr := range frames {
		b3.m.Receive("file", fr)
	}
	if acc, _ := b3.counts(); acc != 0 {
		t.Fatal("a bundle past its window was accepted")
	}
	if seenKeep <= MaxAgeDays+1 {
		t.Fatal("the set forgets a bundle before its day stops passing")
	}
}

func TestSeenSetIsBounded(t *testing.T) {
	dir := t.TempDir()
	s := newSeenSet(dir+"/seen", 20000)
	for i := range seenCap + 100 {
		var id [16]byte
		binary.BigEndian.PutUint32(id[:], uint32(i))
		s.mark(id, 20000-uint16(i%5), 20000)
	}
	if len(s.ids) > seenCap {
		t.Fatalf("set holds %d, cap %d", len(s.ids), seenCap)
	}
	again := newSeenSet(dir+"/seen", 20000)
	if len(again.ids) == 0 || len(again.ids) > seenCap {
		t.Fatalf("reloaded set holds %d", len(again.ids))
	}
}

// A device carries nothing for a guild it is not in: a bundle it cannot open
// is dropped, never put back on the air, and no hop count exists to spend.
func TestNoRelayByNonMembers(t *testing.T) {
	air := NewAir()
	var mu sync.Mutex
	var onAir [][]byte
	air.Drop = func(fr []byte) bool {
		mu.Lock()
		onAir = append(onAir, append([]byte(nil), fr...))
		mu.Unlock()
		return false
	}
	caps := Caps{MTU: 200, Bitrate: 20000, Mode: Live}
	f := newFakeMLS()
	f.advance(grp)
	g := newFakeMLS()
	f.share(g)
	stranger := newFakeMLS()
	stranger.advance(grp) // same group name, different secret: not a member
	a := newMember(t, f, t.TempDir(), NewMemLink(air, "sim", "sim", caps))
	b := newMember(t, g, t.TempDir(), NewMemLink(air, "sim", "sim", caps))
	c := newMember(t, stranger, t.TempDir(), NewMemLink(air, "sim", "sim", caps))

	a.m.Send(chTopic, payload(1, "for members"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if acc, _ := b.counts(); acc == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("member never received it")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	n := len(onAir)
	mu.Unlock()
	if acc, _ := c.counts(); acc != 0 {
		t.Fatal("a non-member took the bundle")
	}
	sent := 0
	for _, me := range []*member{a, b, c} {
		for _, v := range me.m.Links() {
			if v.Name == "sim" && me != a {
				if v.Sent != 0 {
					t.Fatalf("a receiver put %d frames back on the air", v.Sent)
				}
			} else if v.Name == "sim" {
				sent = v.Sent
			}
		}
	}
	if n == 0 || n != sent {
		t.Fatalf("%d frames on the air, the sender sent %d", n, sent)
	}
}

// Off, the layer does nothing: no exporter calls, no sealing.
func TestOffCostsNothing(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp)
	m := NewManager(t.TempDir(), f.src)
	m.Register(FileLink{})
	m.Carry(chTopic, []byte(grp), KindMessage)
	m.Start(context.Background())
	m.Send(chTopic, payload(1, "x"))
	m.Capture([]byte(grp))
	if f.exports != 0 {
		t.Fatalf("%d exports with every link off", f.exports)
	}
}

// A commit is sealed under the epoch it ends, rides in three exports, and a
// member who missed it is noticed when it next speaks, and sent it again.
func TestCommitsRepeatAndStrandedMembersAreNoticed(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp) // epoch 1
	stale := newFakeMLS()
	f.share(stale)
	a := newMember(t, f, t.TempDir())

	// a commits: capture before and after, as the app's engine wrapper does.
	a.m.Capture([]byte(grp))
	commit := payload(1, "commit 1->2")
	f.advance(grp) // epoch 2, for everyone who shares f
	a.m.Capture([]byte(grp))
	a.m.Send(ctlKind, commit)

	for i := range commitRepeats {
		frames, _ := a.m.Export("file")
		if len(frames) != 1 {
			t.Fatalf("export %d carried %d frames, want the commit", i, len(frames))
		}
		// Sealed under epoch 1: a member still there can open it.
		if _, err := Open(a.m.ring.Key([]byte(grp), 1), frames[0]); err != nil {
			t.Fatalf("commit not sealed under the epoch it ends: %v", err)
		}
	}
	if frames, _ := a.m.Export("file"); len(frames) != 0 {
		t.Fatalf("commit still queued after %d exports", commitRepeats)
	}

	// b is still at epoch 1 and writes: a sees it is stranded and queues
	// the commit once more.
	k1 := a.m.ring.Key([]byte(grp), 1)
	b1, _ := Seal(k1, Today(time.Now()), KindMessage, TopicRef(chTopic), payload(1, "anyone there?"))
	a.m.Receive("file", b1)
	st := a.m.Stranded()
	if len(st) != 1 || st[0].Behind != 1 || string(st[0].Group) != grp {
		t.Fatalf("stranded = %+v", st)
	}
	frames, _ := a.m.Export("file")
	if len(frames) != 1 {
		t.Fatalf("commit not queued again for the stranded member (%d frames)", len(frames))
	}
	if s, err := Open(k1, frames[0]); err != nil || s.Kind != KindCommit {
		t.Fatalf("requeued frame is not the commit: %v", err)
	}
	_ = stale
}

func TestFragmentedBundleOverALiveLink(t *testing.T) {
	air := NewAir()
	caps := Caps{MTU: 120, Bitrate: 50000, Mode: Live}
	f := newFakeMLS()
	f.advance(grp)
	g := newFakeMLS()
	f.share(g)
	a := newMember(t, f, t.TempDir(), NewMemLink(air, "sim", "sim", caps))
	b := newMember(t, g, t.TempDir(), NewMemLink(air, "sim", "sim", caps))
	body := string(bytes.Repeat([]byte("x"), 700))
	a.m.Send(chTopic, payload(1, body))
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.mu.Lock()
		ok := len(b.accepted) == 1 && string(b.accepted[0][8:]) == body
		b.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("fragmented bundle never arrived whole")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A message this device already took from gossip, carried in on a file after
// the guild moved on, is not a stranded member; and however often a stranded
// member's old-epoch bundles arrive, the commits go out again once per
// interval.
func TestStrandedIsNotFooledByGossipCopiesAndIsRateLimited(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp)
	a := newMember(t, f, t.TempDir())
	k1 := a.m.ring.Key([]byte(grp), 1)
	gossiped := payload(1, "heard over the internet")
	a.m.Accepted(gossiped)
	a.m.Capture([]byte(grp))
	a.m.Send(ctlKind, payload(1, "commit 1->2"))
	f.advance(grp)
	a.m.Capture([]byte(grp))
	_, _ = a.m.Export("file")
	_, _ = a.m.Export("file")
	_, _ = a.m.Export("file")

	b1, _ := Seal(k1, Today(time.Now()), KindMessage, TopicRef(chTopic), gossiped)
	a.m.Receive("file", b1)
	if len(a.m.Stranded()) != 0 {
		t.Fatal("a gossip copy carried late read as a stranded member")
	}
	queued := 0
	for i := range 5 {
		b, _ := Seal(k1, Today(time.Now()), KindMessage, TopicRef(chTopic), payload(1, string(rune('a'+i))))
		a.m.Receive("file", b)
		frames, _ := a.m.Export("file")
		queued += len(frames)
	}
	if len(a.m.Stranded()) != 1 {
		t.Fatal("stranded member not noticed")
	}
	if queued != 1 {
		t.Fatalf("five old-epoch bundles sent the commit out %d times, want once per interval", queued)
	}
}

func TestOversizedBundleIsRefusedUnopened(t *testing.T) {
	f := newFakeMLS()
	f.advance(grp)
	a := newMember(t, f, t.TempDir())
	k := a.m.ring.Newest([]byte(grp))
	big, _ := Seal(k, Today(time.Now()), KindMessage, TopicRef(chTopic), payload(1, string(make([]byte, maxBundleBytes))))
	a.m.Receive("file", big)
	if acc, _ := a.counts(); acc != 0 {
		t.Fatal("an oversized bundle was opened and taken")
	}
}
