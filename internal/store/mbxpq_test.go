package store

import (
	"bytes"
	"errors"
	"sync"
	"testing"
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

func TestRefusedEnvelopesKept(t *testing.T) {
	s, _ := openTestStore(t)
	r := RefusedEnvelope{Device: []byte("d"), Account: "A", GroupID: []byte("g"), Envelope: []byte("env"), Plaintext: []byte("secret words"), Reason: "classical"}
	if err := s.KeepRefusedEnvelope(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.RefusedEnvelopes()
	if err != nil || len(got) != 1 || string(got[0].Plaintext) != "secret words" || string(got[0].Envelope) != "env" || got[0].Reason != "classical" {
		t.Fatal(got, err)
	}
	// Sealed at rest: the plaintext is not in the row as written.
	var raw []byte
	if err := s.db.QueryRow(`SELECT plaintext FROM mbx_refused`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("secret words")) {
		t.Fatal("refused plaintext stored in the clear")
	}
}
