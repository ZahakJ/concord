package pagenet

import (
	"bytes"
	"errors"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pagestore"
	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

// TestTokenKeyIDKept (slice 4b; SOCIAL §10, "Required before the token
// switch"): the full 32-byte id of the token key is known from the fetch,
// is the one the code names (its first 16 bytes), stays with the token
// after the issue (the token does not carry it) until the spend, and a
// token state with no key id is damaged, not compared as nothing.
func TestTokenKeyIDKept(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if _, ok, err := w.d.TokenKeyID(); ok || err != nil {
		t.Fatalf("no way: %v %v", ok, err)
	}
	code := w.code(t)
	want16, _ := pagestore.CodeKeyID(code)
	if err := w.d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.d.TokenKeyID(); ok || err != nil {
		t.Fatalf("before the fetch: %v %v", ok, err)
	}
	toFetch(t, w.d, w.clk, o.A)
	next, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	id, ok, err := w.d.TokenKeyID()
	if !ok || err != nil || !bytes.Equal(id[:16], want16[:]) {
		t.Fatalf("after the fetch: %x %v %v", id, ok, err)
	}
	st, _ := w.d.loadState()
	pk, err := blindrsa.ParsePublicKey(st.Key)
	if err != nil || pagestore.TokenKeyID(pk) != id {
		t.Fatal("the id is not the key's")
	}
	w.clk.Set(next)
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatal(err)
	}
	st, _ = w.d.loadState()
	if st.Token == nil || st.Key != nil || !bytes.Equal(st.KeyID, id[:]) {
		t.Fatalf("after the issue the state holds %+v", st)
	}
	if again, ok, err := w.d.TokenKeyID(); !ok || err != nil || again != id {
		t.Fatalf("after the issue: %x %v %v", again, ok, err)
	}
	// A token with no key id (a state from before 4b) is damaged.
	keep := st.KeyID
	st.KeyID = nil
	if err := w.d.saveState(st); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.d.TokenKeyID(); ok || !errors.Is(err, ErrStateDamaged) {
		t.Fatalf("no key id: %v %v", ok, err)
	}
	st.KeyID = keep
	if err := w.d.saveState(st); err != nil {
		t.Fatal(err)
	}
	w.clk.Set(w.clk.Now().Add(SpendDelay))
	if _, done, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil || !done {
		t.Fatalf("spend: %v %v", done, err)
	}
	if _, ok, err := w.d.TokenKeyID(); ok || err != nil {
		t.Fatalf("after the spend: %v %v", ok, err)
	}
}

// TestTokenStepNoKeyIDRefused (fix round 4b, L4, and the review's mutant
// s): a token whose key id is missing or of the wrong length is not spent
// by TokenStep itself, nor said by TokenKeyID; the state is kept for
// CancelToken.
func TestTokenStepNoKeyIDRefused(t *testing.T) {
	for name, kid := range map[string][]byte{"none": nil, "16 bytes": bytes.Repeat([]byte{1}, 16)} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			o := newOwner(t, w.s.h.ID())
			if err := w.d.StartToken(w.code(t), nil); err != nil {
				t.Fatal(err)
			}
			toFetch(t, w.d, w.clk, o.A)
			next, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
			if err != nil {
				t.Fatal(err)
			}
			w.clk.Set(next)
			if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
				t.Fatal(err)
			}
			st, _ := w.d.loadState()
			st.KeyID = kid
			if err := w.d.saveState(st); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := w.d.TokenKeyID(); ok || !errors.Is(err, ErrStateDamaged) {
				t.Fatalf("TokenKeyID: %v %v", ok, err)
			}
			w.clk.Set(w.clk.Now().Add(SpendDelay))
			if _, done, err := w.d.TokenStep(tctx(t), o.A, 1, 2); done || !errors.Is(err, ErrStateDamaged) {
				t.Fatalf("spent: %v %v", done, err)
			}
			if st, err := w.d.loadState(); err != nil || st == nil || st.Token == nil {
				t.Fatalf("the state went: %v", err)
			}
		})
	}
}

// TestTokenKeyIDAcrossRestarts (fix round 4b; the review's box item 3):
// against a real store over loopback, the key id survives fetch, issue and
// spend with the device made again from its directory before each step,
// as after a restart.
func TestTokenKeyIDAcrossRestarts(t *testing.T) {
	clk := newClock()
	sdir, sid := newStoreDir(t)
	r := startRendezvous(t, []peer.ID{sid}, nil)
	s := startStoreAt(t, sdir, r, clk, nil)
	ddir, path := t.TempDir(), s.path(t, r)
	dev := func() *Device {
		d, err := New(ddir, path, r.list(), clk.Now)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	o := newOwner(t, s.h.ID())
	code, err := s.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	want16, _ := pagestore.CodeKeyID(code)
	if err := dev().StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, dev(), clk, o.A)
	next, _, err := dev().TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	id, ok, err := dev().TokenKeyID()
	if !ok || err != nil || !bytes.Equal(id[:16], want16[:]) {
		t.Fatalf("after the fetch and a restart: %x %v %v", id, ok, err)
	}
	clk.Set(next)
	if _, _, err := dev().TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatal(err)
	}
	if again, ok, err := dev().TokenKeyID(); !ok || err != nil || again != id {
		t.Fatalf("after the issue and a restart: %x %v %v", again, ok, err)
	}
	clk.Set(clk.Now().Add(SpendDelay))
	if _, done, err := dev().TokenStep(tctx(t), o.A, 1, 2); err != nil || !done {
		t.Fatalf("spend after a restart: %v %v", done, err)
	}
	if _, ok, err := dev().TokenKeyID(); ok || err != nil {
		t.Fatalf("after the spend: %v %v", ok, err)
	}
}
