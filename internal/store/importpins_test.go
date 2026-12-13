package store

import (
	"fmt"
	"reflect"
	"testing"
)

// A picture an import pinned is in the scope of the guild it was imported
// into, and of no other. A pin with no guild recorded is in no guild's scope
// until ScopeImportPins records one, which it does only for a pin no archive
// reader made.
func TestAnImportPinRecordsItsGuild(t *testing.T) {
	s := completeStore(t)
	imported, older, readerPin, absent := blobID('a'), blobID('b'), blobID('c'), blobID('d')
	for _, id := range []string{imported, older, readerPin} {
		holdBlob(t, s, id)
	}
	if err := s.PinImportedBlob("g1", imported); err != nil {
		t.Fatal(err)
	}
	// Pinning a picture that is not stored is an error, not silence.
	if err := s.PinImportedBlob("g1", absent); err == nil {
		t.Fatal("pinning an absent blob reported success")
	}
	if err := s.PinAttachment(older, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.PinChronicleBlob("g2", "c", readerPin); err != nil || !ok {
		t.Fatalf("PinChronicleBlob: %v %v", ok, err)
	}

	scope := func(id string) []string {
		t.Helper()
		sc, ok := s.BlobServeScope(id)
		if !ok {
			t.Fatalf("blob %s… is not servable", id[:4])
		}
		return sc.Guilds
	}
	if got := scope(imported); !reflect.DeepEqual(got, []string{"g1"}) {
		t.Fatalf("imported picture: guilds %v, want [g1]", got)
	}
	if got := scope(older); len(got) != 0 {
		t.Fatalf("a pin with no guild recorded is in the scope of %v", got)
	}
	if _, ok := s.BlobServeScope(absent); ok || heldBlob(s, absent) {
		t.Fatal("pinning a blob not held made it servable")
	}

	unscoped, err := s.UnscopedPins()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(unscoped, map[string]bool{older: true}) {
		t.Fatalf("UnscopedPins = %v, want only the older pin", unscoped)
	}
	if err := s.ScopeImportPins("g3", []string{older, readerPin}); err != nil {
		t.Fatal(err)
	}
	if got := scope(older); !reflect.DeepEqual(got, []string{"g3"}) {
		t.Fatalf("older pin after ScopeImportPins: guilds %v, want [g3]", got)
	}
	if got := scope(readerPin); !reflect.DeepEqual(got, []string{"g2"}) {
		t.Fatalf("a reader's pin was given an import's guild: %v", got)
	}
}

// An import far larger than the attachment cache keeps every picture it
// stores. Before, each picture past the first gigabyte was evicted the moment
// it was inserted, before it could be pinned, and the pin then quietly found
// nothing. Ordinary cached pictures still evict under the cap, and the
// import's pictures do not count against it.
func TestAnImportLargerThanTheCacheKeepsEveryPicture(t *testing.T) {
	s := completeStore(t)
	old := maxAttachmentStore
	maxAttachmentStore = 64 << 10
	defer func() { maxAttachmentStore = old }()

	ct := make([]byte, 16<<10)
	var ids []string
	for i := 0; i < 40; i++ { // 640 KiB of import, ten times the cap
		id := fmt.Sprintf("%064x", i+1)
		if err := s.SaveImportedBlob("g1", id, ct); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if n, err := s.BlobsStored(ids); err != nil || n != len(ids) {
		t.Fatalf("stored %d of %d (%v)", n, len(ids), err)
	}
	// Ordinary pictures evict among themselves, down to the cap, and never
	// take an imported one with them.
	var cached []string
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("%064x", 1000+i)
		if err := s.SaveAttachment(id, ct); err != nil {
			t.Fatal(err)
		}
		cached = append(cached, id)
	}
	if n, _ := s.BlobsStored(ids); n != len(ids) {
		t.Fatalf("ordinary caching evicted imported pictures: %d of %d left", n, len(ids))
	}
	if n, _ := s.BlobsStored(cached); n == 0 || n > 4 {
		t.Fatalf("%d ordinary pictures of 16 KiB held under a 64 KiB cap", n)
	}
	// Storing an imported picture again only pins it.
	if err := s.SaveImportedBlob("g1", ids[0], ct); err != nil {
		t.Fatal(err)
	}
}
