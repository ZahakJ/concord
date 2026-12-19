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
