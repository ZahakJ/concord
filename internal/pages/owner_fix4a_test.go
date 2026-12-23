package pages

import (
	"bytes"
	"testing"
)

// TestOwnerHashes (fix round 4a, M2): an item's hash and the card's are
// OwnerHashSize bytes or absent, a gone item has none, and both come back
// as they were built. A body without them is the slice-4 encoding.
func TestOwnerHashes(t *testing.T) {
	h := bytes.Repeat([]byte{7}, OwnerHashSize)
	for name, b := range map[string]OwnerBody{
		"short hash":      {Items: []OwnerItem{{ID: "a", Rev: 1, Hash: h[:4]}}},
		"long hash":       {Items: []OwnerItem{{ID: "a", Rev: 1, Hash: append(h, 1)}}},
		"hash on gone":    {Items: []OwnerItem{{ID: "a", Rev: 1, Gone: true, Hash: h}}},
		"short card hash": {Card: 1, CardHash: h[:7]},
	} {
		if _, err := BuildOwner(OwnerInput{Owner: newKey(), Body: b}); err == nil {
			t.Errorf("%s: built", name)
		}
	}
	O := newKey()
	in := OwnerBody{Card: 5, CardHash: h, Items: []OwnerItem{{ID: "a", Rev: 2, Hash: h}, {ID: "b", Rev: 3, Gone: true}}}
	head, err := BuildOwner(OwnerInput{Owner: O, Version: 1, Expiry: 300, Body: in})
	if err != nil {
		t.Fatal(err)
	}
	o, err := ParseOwner(head, OwnerSlot(O))
	if err != nil {
		t.Fatal(err)
	}
	got, err := o.Open(O)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.CardHash, h) || !bytes.Equal(got.Items[0].Hash, h) || got.Items[1].Hash != nil {
		t.Fatalf("hashes not kept: %+v", got)
	}
	if _, err := parseOwnerBody([]byte(`{"card":1}`)); err != nil {
		t.Fatal("a body without hashes refused:", err)
	}
}
