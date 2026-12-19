package net

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
)

// fakeLookup is a lookupEnv with a settable clock, a connected set and a list
// of peers whose dial succeeds.
type fakeLookup struct {
	mu        sync.Mutex
	ids       []peer.ID
	connected map[peer.ID]bool
	reachable map[peer.ID]bool
	tried     []peer.ID
	clock     time.Time
}

func (f *fakeLookup) wanted() []peer.ID { return f.ids }
func (f *fakeLookup) isConnected(p peer.ID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected[p]
}
func (f *fakeLookup) findAndDial(_ context.Context, p peer.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tried = append(f.tried, p)
	if f.reachable[p] {
		f.connected[p] = true
		return nil
	}
	return errors.New("unreachable")
}
func (f *fakeLookup) now() time.Time { return f.clock }

func fakeIDs(n int) []peer.ID {
	out := make([]peer.ID, n)
	for i := range out {
		out[i] = peer.ID(fmt.Sprintf("peer-%03d", i))
	}
	return out
}

func newFake(n int) *fakeLookup {
	return &fakeLookup{ids: fakeIDs(n), connected: map[peer.ID]bool{}, reachable: map[peer.ID]bool{}, clock: time.Unix(1_800_000_000, 0)}
}

func TestLookupRoundTakesTheMostWantedFirstAndCaps(t *testing.T) {
	f := newFake(20)
	f.connected[f.ids[0]] = true
	got := lookupRoundOnce(context.Background(), f, &lookupState{})
	if len(got) != lookupsPerRound {
		t.Fatalf("round tried %d, want the cap %d", len(got), lookupsPerRound)
	}
	for i, p := range got {
		if p != f.ids[i+1] {
			t.Fatalf("round order %v: want wanted() order with the connected peer skipped", got)
		}
	}
}

func TestLookupBackoffIsKeyedOnFailedConnectsAndDoubles(t *testing.T) {
	f := newFake(1)
	st := &lookupState{}
	id := f.ids[0]
	if got := lookupRoundOnce(context.Background(), f, st); len(got) != 1 {
		t.Fatalf("first round tried %v", got)
	}
	// Still inside the first backoff: not tried.
	f.clock = f.clock.Add(lookupRound - time.Second)
	if got := lookupRoundOnce(context.Background(), f, st); len(got) != 0 {
		t.Fatalf("tried during backoff: %v", got)
	}
	// Past it: tried, fails again, and the next wait doubles.
	f.clock = f.clock.Add(2 * time.Second)
	lookupRoundOnce(context.Background(), f, st)
	if w := st.after[id].wait; w != 2*lookupRound {
		t.Fatalf("second backoff %v, want %v", w, 2*lookupRound)
	}
	// Many failures cap at the maximum.
	for range 20 {
		f.clock = f.clock.Add(lookupMaxBackoff)
		lookupRoundOnce(context.Background(), f, st)
	}
	if w := st.after[id].wait; w != lookupMaxBackoff {
		t.Fatalf("backoff grew to %v, want the cap %v", w, lookupMaxBackoff)
	}
	// A success clears it.
	f.reachable[id] = true
	f.clock = f.clock.Add(lookupMaxBackoff)
	lookupRoundOnce(context.Background(), f, st)
	if _, ok := st.after[id]; ok {
		t.Fatal("a successful connect left a backoff behind")
	}
}

func TestLookupResetForgetsBackoff(t *testing.T) {
	f := newFake(1)
	st := &lookupState{}
	lookupRoundOnce(context.Background(), f, st)
	st.reset()
	if got := lookupRoundOnce(context.Background(), f, st); len(got) != 1 {
		t.Fatalf("after reset tried %v", got)
	}
}

func TestUnlistedRefusesThePublicDHT(t *testing.T) {
	id, _ := identity.Generate()
	_, err := New(context.Background(), Config{Identity: id, Unlisted: true, PublicBootstrap: true})
	if err == nil {
		t.Fatal("unlisted with the public DHT was accepted")
	}
}

func TestContactSetIsNilOnAListedNode(t *testing.T) {
	n := &Host{}
	n.contacts = func() []peer.ID { return fakeIDs(2) }
	if n.contactSet() != nil {
		t.Fatal("a listed node must dial every provider")
	}
	n.unlisted = true
	n.contacts = nil
	if set := n.contactSet(); set == nil || len(set) != 0 {
		t.Fatal("an unlisted node with no lookup set yet must dial nobody")
	}
	ids := fakeIDs(2)
	n.SetContacts(func() []peer.ID { return ids[:1] }, func() []peer.ID { return ids })
	set := n.contactSet()
	if !set[ids[0]] || !set[ids[1]] || len(set) != 2 {
		t.Fatalf("contact set %v", set)
	}
}

// TestUnlistedLooksUpNoRememberedPeer: a remembered peer whose address went
// stale is looked up by id on a listed node, but an unlisted node's lookups
// must stay within its proven, paced lookup set (UNLISTED.md points 6, 7).
func TestUnlistedLooksUpNoRememberedPeer(t *testing.T) {
	if !rememberedLookupsAllowed(Config{}) {
		t.Fatal("a listed node on a private rendezvous should look remembered peers up")
	}
	if rememberedLookupsAllowed(Config{Unlisted: true}) {
		t.Fatal("an unlisted node looked up a remembered peer outside its lookup set")
	}
	if rememberedLookupsAllowed(Config{PublicBootstrap: true}) {
		t.Fatal("the public DHT must not be asked for remembered peers")
	}
}
