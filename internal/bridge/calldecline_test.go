package bridge

import (
	"sort"
	"testing"
)

// A decline goes to the others in the room: never to this node, never to
// another device of this account.
func TestDeclineTargets(t *testing.T) {
	room := map[string]*seenPeer{
		"caller-phone":   {fingerprint: "bob"},
		"caller-desktop": {fingerprint: "bob"},
		"me":             {fingerprint: "alice"},
		"my-laptop":      {fingerprint: "alice"},
	}
	got := declineTargets(room, "me", "alice")
	sort.Strings(got)
	if len(got) != 2 || got[0] != "caller-desktop" || got[1] != "caller-phone" {
		t.Fatalf("declined to %v", got)
	}
	if declineTargets(nil, "me", "alice") != nil {
		t.Fatal("an empty room has someone to decline")
	}
}
