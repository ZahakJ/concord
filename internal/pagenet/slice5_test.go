package pagenet

import (
	"bytes"
	"errors"
	"testing"

	"github.com/ZahakJ/concord/internal/pagestore"
)

// TestTokenKeyForTheGrant (slice 5, contactKey): TokenKey says nothing
// before the fetch, gives the key the fetch took (its id is TokenKeyID's)
// until the issue, and that key, handed to another device's StartToken
// with a code of the same store, is taken without a fetch; a key whose id
// is not the code's is refused (ErrWrongKey) and starts nothing.
func TestTokenKeyForTheGrant(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if _, ok, err := w.d.TokenKey(); ok || err != nil {
		t.Fatalf("no way: %v %v", ok, err)
	}
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.d.TokenKey(); ok || err != nil {
		t.Fatalf("before the fetch: %v %v", ok, err)
	}
	toFetch(t, w.d, w.clk, o.A)
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatal(err)
	}
	key, ok, err := w.d.TokenKey()
	id, _, _ := w.d.TokenKeyID()
	if !ok || err != nil || !bytes.Equal(key, w.s.tk.Public().Bytes()) {
		t.Fatalf("after the fetch: %v %v", ok, err)
	}
	d2, err := New(t.TempDir(), w.d.Path(), w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Clone(key)
	bad[len(bad)-1] ^= 1
	if err := d2.StartToken(w.code(t), bad); err == nil {
		t.Fatal("a key that is not the code's was taken")
	}
	if _, ok, _ := d2.TokenKeyID(); ok {
		t.Fatal("a refused key started a way")
	}
	if err := d2.StartToken(w.code(t), key); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := d2.TokenKeyID(); !ok || err != nil || got != id {
		t.Fatalf("the contact's key: %v %v", ok, err)
	}
	if err := d2.CancelToken(); err != nil {
		t.Fatal(err)
	}
	other := newWorld(t)
	if err := d2.StartToken(other.code(t), key); !errors.Is(err, pagestore.ErrWrongKey) {
		t.Fatalf("another store's code with this key: %v", err)
	}
}
