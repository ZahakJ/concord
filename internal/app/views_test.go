package app_test

import (
	"context"
	"sort"
	"strings"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/bridge"
)

// viewBridge is a logged-in bridge over a fresh profile, mDNS off.
func viewBridge(t *testing.T) (*bridge.Bridge, *appsvc.Service) {
	t.Helper()
	t.Setenv("CONCORD_HOME", t.TempDir())
	t.Setenv("CONCORD_DISABLE_MDNS", "1")
	b := bridge.New(context.Background())
	if err := b.Login("views-test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	svc, err := b.Service()
	if err != nil {
		t.Fatal(err)
	}
	return b, svc
}

// The contact list is a list of people. Every device an account links is its
// own peer, and each one it was seen on used to come back as its own row: a
// friend with a phone and a laptop was listed twice under the same name, and
// a verification made through one row left the other saying "unverified".
func TestContactsAreOnePerAccount(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full node")
	}
	b, svc := viewBridge(t)
	bashir := strings.Repeat("B", 40)
	dana := strings.Repeat("D", 40)
	for _, r := range []struct{ peer, fpr string }{
		{"12D3KooWbashirLaptop", bashir},
		{"12D3KooWdana", dana},
		{"12D3KooWbashirPhone", bashir},
		{"12D3KooWbashirTablet", bashir},
	} {
		if err := appsvc.RecordContactForTest(svc, r.peer, r.fpr); err != nil {
			t.Fatal(err)
		}
	}
	// Verified through one device's row, the way the profile card's Verify does.
	if err := svc.VerifyContact("12D3KooWbashirPhone"); err != nil {
		t.Fatal(err)
	}
	// A device sighted after the verification is still the verified person.
	if err := appsvc.RecordContactForTest(svc, "12D3KooWbashirWatch", bashir); err != nil {
		t.Fatal(err)
	}

	got, err := b.Contacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d contacts, want one per account (2): %+v", len(got), got)
	}
	by := map[string]bridge.ContactView{}
	for _, c := range got {
		if _, dup := by[c.Fingerprint]; dup {
			t.Fatalf("account %s listed twice", c.Fingerprint)
		}
		by[c.Fingerprint] = c
	}
	bv, dv := by[bashir], by[dana]
	if !bv.Verified {
		t.Error("Bashir is verified, but his contact says otherwise")
	}
	if dv.Verified {
		t.Error("Dana was never verified, but her contact says she was")
	}
	devs := append([]string(nil), bv.Devices...)
	sort.Strings(devs)
	want := []string{"12D3KooWbashirLaptop", "12D3KooWbashirPhone", "12D3KooWbashirTablet", "12D3KooWbashirWatch"}
	if strings.Join(devs, ",") != strings.Join(want, ",") {
		t.Errorf("Bashir's devices = %v, want %v", devs, want)
	}
	if len(dv.Devices) != 1 || dv.Devices[0] != "12D3KooWdana" {
		t.Errorf("Dana's devices = %v, want only her own", dv.Devices)
	}
	if bv.PeerID != "12D3KooWbashirLaptop" {
		t.Errorf("peerId = %q, want the first device seen", bv.PeerID)
	}
	// Any device's peer ID still verifies the account it belongs to.
	if err := svc.VerifyContact(dv.PeerID); err != nil {
		t.Fatal(err)
	}
}

// A verification carried over from a linked device, for someone this device
// has not met yet, is a contact with no devices; its placeholder row is not a
// device of theirs.
func TestImportedVerificationIsAContactWithoutDevices(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full node")
	}
	b, svc := viewBridge(t)
	fpr := strings.Repeat("E", 40)
	svc.ImportVerifiedFingerprints([]string{fpr})
	got, err := b.Contacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Fingerprint != fpr || !got[0].Verified {
		t.Fatalf("contacts = %+v, want one verified contact for the import", got)
	}
	if len(got[0].Devices) != 0 {
		t.Fatalf("devices = %v, want none: nobody has been seen", got[0].Devices)
	}
	if err := appsvc.RecordContactForTest(svc, "12D3KooWerin", fpr); err != nil {
		t.Fatal(err)
	}
	got, _ = b.Contacts()
	if len(got) != 1 || len(got[0].Devices) != 1 || got[0].Devices[0] != "12D3KooWerin" || got[0].PeerID != "12D3KooWerin" {
		t.Fatalf("after a sighting: %+v, want one contact with that one device", got)
	}
}
