package store

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

func TestMailboxPinOneWay(t *testing.T) {
	s, _ := openTestStore(t)
	dev, keys, adv := []byte("device-1"), []byte("keys-A"), []byte("advert-A")
	if n, err := s.PinMailboxDevice(dev, "ACCT", keys, adv); err != nil || !n {
		t.Fatal(n, err)
	}
	if n, err := s.PinMailboxDevice(dev, "ACCT", keys, adv); err != nil || n {
		t.Fatal("re-pin with the same keys:", n, err)
	}
	// Different keys for a pinned device: refused, pin unchanged.
	if _, err := s.PinMailboxDevice(dev, "ACCT", []byte("keys-B"), []byte("advert-B")); !errors.Is(err, ErrPinChanged) {
		t.Fatal("changed keys accepted:", err)
	}
	// Another account naming the same device key gets its own pin and does
	// not touch this one (device keys are public).
	if n, err := s.PinMailboxDevice(dev, "OTHER", []byte("keys-M"), adv); err != nil || !n {
		t.Fatal(n, err)
	}
	pins, err := s.MailboxPins()
	if err != nil || len(pins) != 2 {
		t.Fatal(pins, err)
	}
	for _, p := range pins {
		if p.Account == "ACCT" && !bytes.Equal(p.Keys, keys) {
			t.Fatal("ACCT pin changed")
		}
	}
	// One account cannot make us store without bound.
	for i := 0; i < MaxPinsPerAccount+4; i++ {
		_, err = s.PinMailboxDevice([]byte{byte(i), 'x'}, "SPAM", keys, adv)
	}
	if !errors.Is(err, ErrTooManyPins) {
		t.Fatal("no per-account bound:", err)
	}
}

// Racing first pins of one device with different keys: exactly one wins and
// every other caller sees ErrPinChanged or a no-op, never a silent overwrite.
func TestMailboxPinRace(t *testing.T) {
	s, _ := openTestStore(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := []byte{byte(i % 2)}
			n, err := s.PinMailboxDevice([]byte("dev"), "ACCT", k, k)
			if err != nil && !errors.Is(err, ErrPinChanged) {
				t.Error(err)
			}
			if n {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d first pins", wins)
	}
}

func refused(ch, msg string) RefusedEnvelope {
	return RefusedEnvelope{Device: []byte("d"), Account: "A", GroupID: []byte("g"), ChannelID: ch, MessageID: msg,
		Sent: time.Now().UnixNano(), SenderCred: []byte("cred"), SenderKey: []byte("key"),
		Envelope: []byte("env"), Plaintext: []byte("secret words"), Reason: "classical"}
}

func TestRefusedEnvelopesKept(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.KeepRefusedEnvelope(refused("c1", "m1")); err != nil {
		t.Fatal(err)
	}
	got, err := s.RefusedEnvelopes()
	if err != nil || len(got) != 1 || string(got[0].Plaintext) != "secret words" || string(got[0].Envelope) != "env" ||
		got[0].Reason != "classical" || got[0].ChannelID != "c1" || got[0].MessageID != "m1" || string(got[0].SenderCred) != "cred" {
		t.Fatal(got, err)
	}
	one, ok, err := s.RefusedEnvelopeByID(got[0].ID)
	if err != nil || !ok || one.MessageID != "m1" {
		t.Fatal(one, ok, err)
	}
	// Sealed at rest: the plaintext is not in the row as written.
	var raw []byte
	if err := s.db.QueryRow(`SELECT plaintext FROM mbx_refused`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("secret words")) {
		t.Fatal("refused plaintext stored in the clear")
	}
	if err := s.DeleteRefusedEnvelope(got[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.RefusedEnvelopes(); len(got) != 0 {
		t.Fatal("delete left the row")
	}
}

// A delivered-and-recorded classical envelope keeps no message: the message
// is in the messages table and follows its rules.
func TestDeliveredRecordKeepsNoMessage(t *testing.T) {
	s, _ := openTestStore(t)
	r := refused("c1", "m1")
	r.Delivered = true
	if err := s.KeepRefusedEnvelope(r); err != nil {
		t.Fatal(err)
	}
	got, _ := s.RefusedEnvelopes()
	if len(got) != 1 || !got[0].Delivered || len(got[0].Plaintext) != 0 || len(got[0].Envelope) != 0 {
		t.Fatal("a delivered record kept the message", got)
	}
}

func refusedIDs(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	got, err := s.RefusedEnvelopes()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, r := range got {
		out[r.MessageID] = true
	}
	return out
}

// M3: a kept refused message follows every erase path of the messages it
// stands beside.
func TestRefusedFollowsErasePaths(t *testing.T) {
	s, _ := openTestStore(t)
	g := domain.NewGuild("G", []byte("group-1"), []byte("owner"))
	other := domain.Channel{ID: "other-channel", GuildID: g.ID, Name: "two"}
	g.Channels = append(g.Channels, other)
	if err := s.SaveGuild(g); err != nil {
		t.Fatal(err)
	}
	ch := g.Channels[0].ID
	keep := func(chID, msgID string, group []byte) {
		r := refused(chID, msgID)
		r.GroupID = group
		if err := s.KeepRefusedEnvelope(r); err != nil {
			t.Fatal(err)
		}
	}
	keep(ch, "erase-me", g.GroupID)
	keep(other.ID, "in-other", g.GroupID)
	keep("dm-channel", "elsewhere", []byte("group-2"))

	if err := s.EraseContent("erase-me"); err != nil {
		t.Fatal(err)
	}
	if refusedIDs(t, s)["erase-me"] {
		t.Fatal("EraseContent left the refused copy")
	}
	if err := s.DeleteChannel(other.ID); err != nil {
		t.Fatal(err)
	}
	if refusedIDs(t, s)["in-other"] {
		t.Fatal("DeleteChannel left the refused copy")
	}
	keep(ch, "in-guild", g.GroupID)
	keep("", "guild-frame", g.GroupID) // no channel: bound to the group only
	if err := s.DeleteGuild(g.ID); err != nil {
		t.Fatal(err)
	}
	ids := refusedIDs(t, s)
	if ids["in-guild"] || ids["guild-frame"] {
		t.Fatal("DeleteGuild left refused copies", ids)
	}
	if !ids["elsewhere"] {
		t.Fatal("DeleteGuild took another group's refused copy")
	}
	// Retention: the same cutoff as the channel's messages.
	r := refused("dm-channel", "old")
	r.Sent = time.Now().Add(-48 * time.Hour).UnixNano()
	_ = s.KeepRefusedEnvelope(r)
	if _, err := s.PruneMessagesBefore([]string{"dm-channel"}, time.Now().Add(-24*time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	ids = refusedIDs(t, s)
	if ids["old"] || !ids["elsewhere"] {
		t.Fatal("retention did not apply to refused copies", ids)
	}
}

// Bounded: an age limit and a cap.
func TestRefusedBounded(t *testing.T) {
	s, _ := openTestStore(t)
	old := refused("c", "aged")
	if err := s.KeepRefusedEnvelope(old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE mbx_refused SET at = ?`, time.Now().Add(-RefusedMaxAge-time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < RefusedCap+5; i++ {
		if err := s.KeepRefusedEnvelope(refused("c", fmt.Sprint("m", i))); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.RefusedEnvelopes()
	if len(got) != RefusedCap {
		t.Fatalf("%d rows kept, cap %d", len(got), RefusedCap)
	}
	ids := refusedIDs(t, s)
	if ids["aged"] || ids["m0"] || !ids[fmt.Sprint("m", RefusedCap+4)] {
		t.Fatal("bound did not drop the oldest", len(ids))
	}
}

// L3: pins of devices no longer in any roster can be evicted.
func TestEvictMailboxPins(t *testing.T) {
	s, _ := openTestStore(t)
	for _, d := range []string{"d1", "d2", "d3"} {
		if _, err := s.PinMailboxDevice([]byte(d), "ACCT", []byte("k"), []byte("a")); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = s.PinMailboxDevice([]byte("d1"), "OTHER", []byte("k"), []byte("a"))
	n, err := s.EvictMailboxPins("ACCT", [][]byte{[]byte("d2")})
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	pins, _ := s.MailboxPins()
	if len(pins) != 2 {
		t.Fatal(pins)
	}
	for _, p := range pins {
		if p.Account == "ACCT" && string(p.Device) != "d2" {
			t.Fatal("wrong pin evicted")
		}
	}
}
