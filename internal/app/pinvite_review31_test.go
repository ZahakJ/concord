package app

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

// Review 31 L3. A waiting invite stops at the code's own expiry, and one
// without an expiry stops two weeks after the press. Either way the code is
// dropped and nothing more is dialled: the record is marked failed before
// any attempt (the junk code here would fail differently if one were made).
func TestPinvWaitEndsAtExpiryOrTwoWeeks(t *testing.T) {
	c := newPinvCast(t)
	s := chronicleTestService(t, c.carol, c.owner)
	now := time.Now().Unix()
	for _, j := range []pinvJoin{
		{Guild: "g1", GuildName: "Benzene", IID: "aa", State: pinvJoinWaiting, Code: "junk-1", At: now - 60, Expires: now - 1},
		{Guild: "g2", GuildName: "Toluene", IID: "bb", State: pinvJoinWaiting, Code: "junk-2", At: now - 15*24*3600},
	} {
		if err := s.savePinvJoin(j); err != nil {
			t.Fatal(err)
		}
	}
	if s.retryWaitingInvites() {
		t.Fatal("an invite past its end is still waiting")
	}
	want := map[string]string{"aa": "expired", "bb": pinvReasonUnreachable}
	for _, j := range s.pinvJoins() {
		if j.State != pinvJoinFailed || j.Reason != want[j.IID] || j.Code != "" {
			t.Errorf("%s: state %q reason %q code kept %v, want failed %q with no code", j.IID, j.State, j.Reason, j.Code != "", want[j.IID])
		}
	}
}

// Review 31 L4 and the small on reasons, over real peers. The owner is away:
// Carol's press is told, as a field, that it waits. A retry attempt in
// flight when she puts it away does not write it back. Pressed again, it
// waits again; the owner comes back, and an attempt that succeeds after she
// put it away leaves the guild rather than keeping her in it. Then a second
// account opening the spent link is told, as a field, that it was used.
func TestPinvRetryRespectsPuttingAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	prevFirst := setPinvRetryFirst(time.Hour) // only this test's own calls retry
	t.Cleanup(func() { setPinvRetryFirst(prevFirst); pinvRetryAttemptHook.Store(nil) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ownerDir := t.TempDir()
	listen := []string{"/ip4/127.0.0.1/tcp/" + strconv.Itoa(freeLoopbackPort(t))}
	owner := startServiceInDirListening(t, ctx, ownerDir, listen)
	g, err := owner.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	raw, chunks := sampleChronicle(t, owner, g.ID)
	if err := owner.AttachChronicle(g.ID, raw, chunks); err != nil {
		t.Fatal(err)
	}
	info, _ := owner.ChronicleInfo(g.ID)
	if err := owner.store.SaveLinkAuthorMap(g.ID, testAuthorMap(info.ID)); err != nil {
		t.Fatal(err)
	}
	lines, err := owner.InvitesMint(g.ID, []InviteMintSpec{{DiscordUser: "100"}}, 0, "")
	if err != nil || len(lines) != 1 {
		t.Fatalf("mint: %v %v", lines, err)
	}
	code, iid := PersonalCodeIn(lines[0].URL), lines[0].IID

	_ = owner.Close()
	carol := startService(t, ctx)
	_, err = carol.JoinViaInvite(code)
	var pe *PersonalInviteError
	if !errors.As(err, &pe) || pe.Reason != "waiting" {
		t.Fatalf("the press with the host away: %v (reason field %+v)", err, pe)
	}

	// An attempt in flight when she puts it away.
	dismiss := func(error) { _ = carol.PersonalInviteDismiss(g.ID, iid) }
	pinvRetryAttemptHook.Store(&dismiss)
	carol.retryWaitingInvites()
	pinvRetryAttemptHook.Store(nil)
	if p := carol.PersonalInvites(); len(p) != 0 {
		t.Fatalf("an attempt in flight wrote back the invite she put away: %+v", p)
	}

	// Pressed again; the owner comes back; she puts it away while the
	// attempt that succeeds is under way.
	if _, err := carol.JoinViaInvite(code); !errors.As(err, &pe) || pe.Reason != "waiting" {
		t.Fatalf("the second press: %v", err)
	}
	owner = startServiceInDirListening(t, ctx, ownerDir, listen)
	// Put away only once an attempt has got through to the host.
	putAway := func(err error) {
		if err == nil {
			_ = carol.PersonalInviteDismiss(g.ID, iid)
		}
	}
	pinvRetryAttemptHook.Store(&putAway)
	waitUntil(t, 60*time.Second, func() bool {
		carol.retryWaitingInvites()
		return len(carol.PersonalInvites()) == 0
	}, "the retry never got through to the host")
	pinvRetryAttemptHook.Store(nil)
	if p := carol.PersonalInvites(); len(p) != 0 {
		t.Fatalf("an invite put away during a successful attempt was kept: %+v", p)
	}
	waitUntil(t, 10*time.Second, func() bool {
		_, inGuild := carol.healthyMembership(g.ID)
		return !inGuild
	}, "she stayed in a guild whose invite she had put away")

	// Someone else opens the spent link.
	dave := startService(t, ctx)
	_, err = dave.JoinViaInvite(code)
	if !errors.As(err, &pe) || pe.Reason != pinvReasonUsed {
		t.Fatalf("a spent link: %v (reason field %+v)", err, pe)
	}
}

// Review 31, small. A persona name the profile refuses (one with nothing
// visible in it) is reported, not dropped: the account is still nameless,
// and the page then asks for a name.
func TestPinvPersonaNameRefusedIsReported(t *testing.T) {
	c := newPinvCast(t)
	s := chronicleTestService(t, c.carol, c.owner)
	if err := s.adoptPersona(personalBlock{Name: "\u200b\u200b"}); err == nil {
		t.Fatal("a name the profile refused was dropped without a word")
	}
	if stored, _ := s.store.GetSetting("display_name"); stored != "" {
		t.Fatalf("stored name %q", stored)
	}
	if err := s.adoptPersona(personalBlock{Name: "Grace"}); err != nil {
		t.Fatalf("an ordinary name: %v", err)
	}
}
