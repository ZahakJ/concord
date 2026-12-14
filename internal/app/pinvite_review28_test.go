package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Review 28 M1: a second re-issue, with --unlink, for a person whose first
// invite was redeemed by the wrong account and whose second is still out.
// It mints, cancels the one out, and unlinks the redeemed one further back
// in the chain; the new invite then links whoever accepts it.
func TestPinvReissueTwiceUnlinksTheRedeemedAncestor(t *testing.T) {
	c := newPinvCast(t)
	c.admit(c.dave)
	seedA, iidA := c.mint(t, "100")
	c.redeemAccept(t, seedA, c.carol) // the wrong person
	lineB, err := c.o.InvitesReissue("g1", "100", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	lineC, err := c.o.InvitesReissue("g1", "100", true, 0, "")
	if err != nil {
		t.Fatalf("the second re-issue: %v", err)
	}
	if a := c.row(t, iidA); a.Unlinked == 0 {
		t.Fatalf("--unlink left the redeemed invite in the chain linked: %+v", a)
	}
	if b := c.row(t, lineB.IID); b.State != pinvRevoked {
		t.Fatalf("the invite still out was not cancelled: %q", b.State)
	}
	c.spread(t)
	if got := c.everyone(t, 0); got != "" {
		t.Fatalf("after Unlink and re-issue the persona is still linked to %s", got)
	}
	c.redeemAccept(t, seedOf(t, lineC.URL), c.dave)
	if got := c.everyone(t, 0); got != c.dave.Fingerprint() {
		t.Fatalf("the new invite's link: %q", got)
	}
}

// Review 28 M1: a re-issue whose mint is refused changes nothing; before,
// the invite out was cancelled first and the person was left with none.
func TestPinvRefusedReissueChangesNothing(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	if _, err := c.o.InvitesReissue("g1", "100", false, time.Minute, ""); err == nil {
		t.Fatal("a re-issue for a minute was minted; the floor is an hour")
	}
	if r := c.row(t, iid); r.State != pinvIssued {
		t.Fatalf("a refused re-issue cancelled the invite out: %q", r.State)
	}
	if _, r := c.join(seed, c.carol, "p"); r != "" {
		t.Fatalf("the invite after a refused re-issue: %q", r)
	}
}

// Review 28 M2: "Not me" whose removal fails once is finished by the same
// event sent again, and the owner's revoke --remove afterwards finds nothing
// left to do.
func TestPinvDisputeFinishesAfterAFailedRemoval(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	b, r := c.join(seed, c.carol, "p")
	if r != "" {
		t.Fatal(r)
	}
	c.admit(c.carol)
	if r := c.accept(c.carol, b); r != "" {
		t.Fatal(r)
	}
	fail := true
	var kicked []string
	c.o.pinv.kick = func(_, fpr string) error {
		if fail {
			return errors.New("the guild's group is busy")
		}
		kicked = append(kicked, fpr)
		return nil
	}
	ev := InviteEvent{Event: "dispute", IID: iid, DiscordUser: "100", Key: pinvKeyHash(c.carol.PublicKey())}
	if _, err := c.event(ev); err == nil {
		t.Fatal("the failed removal was not reported")
	}
	fail = false
	if what, err := c.event(ev); err != nil {
		t.Fatalf("the same dispute again: %v", err)
	} else {
		t.Logf("the same dispute again: %s", what)
	}
	if len(kicked) != 1 || kicked[0] != c.carol.Fingerprint() {
		t.Fatalf("removals made: %v", kicked)
	}
	if row := c.row(t, iid); !row.Removed {
		t.Fatalf("the row does not say the account was removed: %+v", row)
	}
	if _, err := c.o.InvitesRevoke("g1", iid, true); err != nil {
		t.Fatalf("revoke --remove after the dispute: %v", err)
	}
	if len(kicked) != 1 {
		t.Fatalf("the account was removed twice: %v", kicked)
	}
	c.spread(t)
	if got := c.everyone(t, 0); got != "" {
		t.Fatalf("the disputed link stands: %s", got)
	}
}

// Review 28 M2: a confirmation whose table edition never went out (the row
// says confirmed, the table does not) is published by confirming again.
func TestPinvConfirmAgainPublishesWhatTheRowHolds(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	c.redeemAccept(t, seed, c.carol)
	if _, err := c.o.pinvUpdate(iid, func(r *pinvRow) error {
		r.Confirm, r.ConfirmedBy, r.ConfirmedAt = pinvConfirmed, "owner", time.Now().Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.o.InvitesConfirm("g1", iid); err != nil {
		t.Fatalf("confirming again: %v", err)
	}
	c.spread(t)
	views, _ := c.a.ChronicleLinks("g1")
	if len(views) != 1 || views[0].Unconfirmed || views[0].ConfirmedBy != "owner" {
		t.Fatalf("Alice's view after confirming again: %+v", views)
	}
}

// Review 28 M2: an owner's unlink whose table edition never went out is
// taken out of the table by revoking again.
func TestPinvRevokeAgainTakesOutWhatTheRowUnlinked(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	c.redeemAccept(t, seed, c.carol)
	if _, err := c.o.pinvUpdate(iid, func(r *pinvRow) error {
		r.Unlinked, r.UnlinkedBy = time.Now().Unix(), "owner"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.o.InvitesRevoke("g1", iid, false); err != nil {
		t.Fatalf("revoking again: %v", err)
	}
	c.spread(t)
	if got := c.everyone(t, 0); got != "" {
		t.Fatalf("the unlinked invite's evidence is still in the table: %s", got)
	}
}

// Review 28 M3: consent requests naming invites that do not exist leave
// nothing behind in the host's memory.
func TestPinvMadeUpIDsLeaveNoLocks(t *testing.T) {
	c := newPinvCast(t)
	const n = 5000
	for i := 0; i < n; i++ {
		id := make([]byte, 16)
		_, _ = rand.Read(id)
		req := inviteRequest{GuildID: "g1", Credential: c.carol.PublicKey(),
			Personal: &personalRequest{IID: hex.EncodeToString(id), Accept: make([]byte, 64)}}
		if r := personalShape(&req); r != "" {
			t.Fatal(r)
		}
		_ = c.o.handlePersonalAccept("g1", req, true)
	}
	if got := len(c.o.pinv.locks); got > 64 {
		t.Fatalf("%d requests for invites that do not exist left %d locks", n, got)
	}
}

// The CLI's side of the profile lock: refused while a Service holds the
// profile, taken once it is gone, and a Service started under the exclusive
// lock runs.
func TestProfileLock(t *testing.T) {
	dir := t.TempDir()
	hold := holdProfile(dir)
	if _, err := LockProfile(dir); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("taken beside a running Service: %v", err)
	}
	hold()
	release, err := LockProfile(dir)
	if err != nil {
		t.Fatalf("with nothing running: %v", err)
	}
	inner := holdProfile(dir) // the command's own Service
	if _, err := LockProfile(dir); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("a second command beside the first: %v", err)
	}
	inner()
	release()
	if fi, err := os.Stat(filepath.Join(dir, profileLockName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the lock file: %v %v", fi, err)
	}
}

// A running Service holds its profile until Close.
func TestServiceHoldsItsProfile(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a Service")
	}
	ctx := t.Context()
	dir := t.TempDir()
	svc := startServiceInDir(t, ctx, dir)
	if _, err := LockProfile(dir); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("the CLI's lock beside a running Service: %v", err)
	}
	_ = svc.Close()
	release, err := LockProfile(dir)
	if err != nil {
		t.Fatalf("after Close: %v", err)
	}
	release()
}
