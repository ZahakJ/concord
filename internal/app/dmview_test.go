package app_test

import (
	"strings"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// A 1:1 whose other person holds no seat in its group and has no invite
// outstanding was named "Direct message", the placeholder every DM is stored
// under, though this device recorded whom it was opened with. Two of them
// read "Direct message" twice, with nothing to tell them apart.
func TestDMWithNobodyElseSeatedIsStillTheirs(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full node")
	}
	b, svc := viewBridge(t)
	friend := strings.Repeat("F", 40)
	dm, err := svc.StartDM(friend)
	if err != nil {
		t.Fatal(err)
	}
	appsvc.DropDMInvitesForTest(svc, dm.ID)
	views, err := b.Guilds()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID != dm.ID {
			continue
		}
		if v.DMPeer != friend {
			t.Errorf("dmPeer = %q, want the person it was opened with", v.DMPeer)
		}
		if v.Name == "Direct message" {
			t.Error(`named "Direct message" though the device knows whose it is`)
		}
		if !v.DMLeft {
			t.Error("a 1:1 with nobody else in its group is not marked as left")
		}
		if v.DMPeerOnline || v.DMPeerPresence != "" {
			t.Errorf("a DM they left shows them present: online=%v presence=%q", v.DMPeerOnline, v.DMPeerPresence)
		}
		return
	}
	t.Fatal("the DM is not listed")
}

// A 1:1 grown into a group is no longer anybody's 1:1: emptied out, it must
// not come back named after the person it was first opened with.
func TestGrownDMForgetsItsOnePeer(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full node")
	}
	_, svc := viewBridge(t)
	friend, other := strings.Repeat("F", 40), strings.Repeat("G", 40)
	dm, err := svc.StartDM(friend)
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.DMRecordedPeer(dm.ID); got != friend {
		t.Fatalf("recorded peer = %q, want %q", got, friend)
	}
	if err := svc.VerifyFingerprint(other); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMember(dm.ID, other); err != nil {
		t.Fatal(err)
	}
	if got := svc.DMRecordedPeer(dm.ID); got != "" {
		t.Fatalf("recorded peer after the group grew = %q, want none", got)
	}
}

// A 1:1 whose invite is still out is waiting for them, not left by them: it
// keeps its composer and its call button.
func TestDMAwaitingItsInviteIsNotLeft(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full node")
	}
	b, svc := viewBridge(t)
	friend := strings.Repeat("F", 40)
	dm, err := svc.StartDM(friend)
	if err != nil {
		t.Fatal(err)
	}
	views, err := b.Guilds()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID == dm.ID {
			if v.DMLeft {
				t.Error("a DM whose invite is pending is marked as left")
			}
			return
		}
	}
	t.Fatal("the DM is not listed")
}

// Messaging someone again after they left a 1:1 opens a fresh conversation
// (StartDMAfterLeave; plain StartDM keeps the old one):
// re-inviting them into the old group could never work, since a node refuses
// a pushed invite to a group it left. Asking again finds the fresh one, not
// another fresh one.
func TestStartDMAfterTheyLeftOpensAFreshConversation(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full node")
	}
	_, svc := viewBridge(t)
	friend := strings.Repeat("F", 40)
	dm, err := svc.StartDM(friend)
	if err != nil {
		t.Fatal(err)
	}
	appsvc.DropDMInvitesForTest(svc, dm.ID)
	if again, err := svc.StartDM(friend); err != nil || again.ID != dm.ID {
		t.Fatalf("plain StartDM after a leave opened %s (err %v), want the old %s: only the explicit path mints", again.ID, err, dm.ID)
	}
	appsvc.DropDMInvitesForTest(svc, dm.ID)
	fresh, err := svc.StartDMAfterLeave(friend)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == dm.ID {
		t.Fatal("StartDM reopened the conversation they left")
	}
	again, err := svc.StartDMAfterLeave(friend)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != fresh.ID {
		t.Fatalf("a second StartDM opened %s, want the fresh conversation %s", again.ID, fresh.ID)
	}
}
