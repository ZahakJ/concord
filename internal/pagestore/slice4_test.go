package pagestore

import (
	"testing"

	"github.com/ZahakJ/concord/internal/pages"
)

// TestOwnerHeadTaken (slice 4: the store's `head` check accepts the owner
// slot's head; SOCIAL §10, slice 2a item 6's "Gap"). An owner head at its
// slot is taken at the stored version plus one and served back; one signed
// by another key, or put at another slot, is refused; a room cannot pass
// for it.
func TestOwnerHeadTaken(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	o.W = pages.OwnerSigner(o.O)
	setup(t, n, c, o)
	head := func(O [32]byte, v uint64) []byte {
		b, err := pages.BuildOwner(pages.OwnerInput{Owner: O, Version: v, Expiry: 1_900_000_000, Body: pages.OwnerBody{Card: int64(v)}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := c.PutHead(ctx(t), o.W, head(o.O, 4), 4); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.PutHead(ctx(t), o.W, head(o.O, 4), 4), CodeStale)
	if err := c.PutHead(ctx(t), o.W, head(o.O, 5), 5); err != nil {
		t.Fatal(err)
	}
	// Another account's owner head, put under this slot's key: its W.pub
	// does not hash to this slot.
	other := newOwner(t, nil)
	wantCode(t, c.PutHead(ctx(t), o.W, head(other.O, 6), 6), CodeRefused)
	// A room is not an owner head at this slot.
	wantCode(t, c.PutHead(ctx(t), o.W, o.room(t, 6), 6), CodeRefused)
	got, err := c.Get(ctx(t), pages.OwnerSlot(o.O), HeadName, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ow, err := pages.ParseOwner(got, pages.OwnerSlot(o.O))
	if err != nil || ow.Version != 5 {
		t.Fatalf("served %v", err)
	}
	if b, err := ow.Open(o.O); err != nil || b.Card != 5 {
		t.Fatalf("opened %v", err)
	}
}
