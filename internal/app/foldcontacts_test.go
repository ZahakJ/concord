package app

import (
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// Folding joins a device to the account it was recorded under and to no
// other: not by peer ID, not by a placeholder that names another account, and
// never two rows that carry no fingerprint at all.
func TestFoldContactsJoinsOnlyTheRecordedAccount(t *testing.T) {
	t0 := time.Unix(1000, 0)
	a, b := "AAAA", "BBBB"
	rows := []domain.Contact{
		{PeerID: "p1", Fingerprint: a, FirstSeen: t0},
		{PeerID: "p2", Fingerprint: b, FirstSeen: t0.Add(time.Second)},
		{PeerID: store.PlaceholderPeerID(b), Fingerprint: a, Verified: true, FirstSeen: t0.Add(2 * time.Second)},
		{PeerID: "p3", Fingerprint: "", FirstSeen: t0.Add(3 * time.Second)},
		{PeerID: "p4", Fingerprint: "", FirstSeen: t0.Add(4 * time.Second)},
		{PeerID: store.PlaceholderPeerID(b), Fingerprint: b, Verified: true, FirstSeen: t0.Add(5 * time.Second)},
		{PeerID: "p5", Fingerprint: a, FirstSeen: t0.Add(6 * time.Second)},
	}
	got := foldContacts(rows)
	if len(got) != 4 {
		t.Fatalf("got %d entries, want 4 (a, b and two unfingerprinted rows): %+v", len(got), got)
	}
	ga, gb := got[0], got[1]
	if ga.Fingerprint != a || gb.Fingerprint != b {
		t.Fatalf("order = %s, %s; want first-seen order", ga.Fingerprint, gb.Fingerprint)
	}
	// A row keyed like b's placeholder but recorded under a is a device of a,
	// odd as it is; it must not make a verified-and-deviceless b of itself.
	if want := []string{"p1", store.PlaceholderPeerID(b), "p5"}; !equalStrings(ga.Devices, want) {
		t.Errorf("a's devices = %v, want %v", ga.Devices, want)
	}
	if !ga.Verified || ga.PeerID != "p1" || !ga.FirstSeen.Equal(t0) {
		t.Errorf("a = %+v", ga)
	}
	if !equalStrings(gb.Devices, []string{"p2"}) || !gb.Verified || gb.PeerID != "p2" {
		t.Errorf("b = %+v, want one device p2, verified through its placeholder", gb)
	}
	if got[2].PeerID != "p3" || got[3].PeerID != "p4" || got[2].Verified || got[3].Verified {
		t.Errorf("rows with no fingerprint were merged or altered: %+v %+v", got[2], got[3])
	}
}

func equalStrings(x, y []string) bool {
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
