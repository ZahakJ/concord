package app

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"
)

// freeLoopbackPort is a TCP port on 127.0.0.1 that nothing holds now, so a
// host can be stopped and started again at the address its invites name.
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestPinvRedeemWithTheHostOfflineThenTheWholeWay runs a personal invite over
// real peers (docs/PERSONAL-INVITES.md 2.3 to 2.7). The owner mints an invite
// for Ada and goes offline. Carol's redeem fails with the host away, and
// spends nothing: when the owner comes back the invite is still issued. She
// redeems again and is let in with nothing linked, sees the same four digits
// the owner's status shows for her key, and accepts. Every client then shows
// her as Ada, unconfirmed, until the owner confirms by hand.
func TestPinvRedeemWithTheHostOfflineThenTheWholeWay(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ownerDir := t.TempDir()
	listen := []string{"/ip4/127.0.0.1/tcp/" + strconv.Itoa(freeLoopbackPort(t))}
	owner := startServiceInDirListening(t, ctx, ownerDir, listen)
	bob := startService(t, ctx)

	g, err := owner.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := owner.InviteCode(g.ID)
	if _, err := bob.JoinViaInvite(plain); err != nil {
		t.Fatalf("bob joins: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, owner, bob)

	raw, chunks := sampleChronicle(t, owner, g.ID)
	if err := owner.AttachChronicle(g.ID, raw, chunks); err != nil {
		t.Fatal(err)
	}
	info, _ := owner.ChronicleInfo(g.ID)
	if err := owner.store.SaveLinkAuthorMap(g.ID, testAuthorMap(info.ID)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 25*time.Second, func() bool {
		i, _ := bob.ChronicleInfo(g.ID)
		return i.ID == info.ID
	}, "bob never learned the archive")

	lines, err := owner.InvitesMint(g.ID, []InviteMintSpec{{DiscordUser: "100"}}, 0, "")
	if err != nil || len(lines) != 1 {
		t.Fatalf("mint: %v %v", lines, err)
	}
	iid := lines[0].IID
	code := PersonalCodeIn(lines[0].URL)
	if code == "" {
		t.Fatalf("the outbox link %q holds no code", lines[0].URL)
	}

	// The host goes away. The redeem fails, and says so.
	_ = owner.Close()
	carol := startService(t, ctx)
	if _, err := carol.JoinViaInvite(lines[0].URL); err == nil {
		t.Fatal("a personal invite was redeemed with its host offline")
	}
	if len(carol.PersonalInvites()) != 0 {
		t.Fatal("a failed redeem left a pending invite behind at the joiner")
	}

	// Back at the same address: nothing was spent.
	owner = startServiceInDirListening(t, ctx, ownerDir, listen)
	if st, _ := owner.InvitesStatus(g.ID); len(st) != 1 || st[0].Status != "minted" {
		t.Fatalf("the invite after a redeem with the host away: %+v", st)
	}

	// Redeem: in, and nothing linked yet. Carol's failed dial left the host
	// in her dial backoff for a few seconds; she tries again, as a person
	// would, until it clears.
	var rerr error
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		if _, rerr = carol.JoinViaInvite(code); rerr == nil {
			break
		}
	}
	if rerr != nil {
		t.Fatalf("carol redeems: %v", rerr)
	}
	waitMembers(t, 30*time.Second, 3, owner, carol)
	pend := carol.PersonalInvites()
	if len(pend) != 1 || pend[0].State != "pending" || pend[0].IID != iid || pend[0].Name != "ada" {
		t.Fatalf("carol's pending invite: %+v", pend)
	}
	if links, _ := owner.ChronicleLinks(g.ID); len(links) != 0 {
		t.Fatalf("a redeem linked before consent: %+v", links)
	}
	st, _ := owner.InvitesStatus(g.ID)
	if len(st) != 1 || st[0].Status != "joined" || st[0].Member != carol.Fingerprint() {
		t.Fatalf("the owner's status after the redeem: %+v", st)
	}
	row, _, _ := owner.pinvLoad(iid)
	if want := pinvSAS(row.IPK, row.RedeemedBy); pend[0].SAS != want || st[0].KeyHash != pinvKeyHash(row.RedeemedBy) {
		t.Fatalf("carol sees check code %s, the owner's row says %s", pend[0].SAS, want)
	}

	// Consent: every client shows Carol as Ada, unconfirmed.
	if err := carol.PersonalInviteAccept(g.ID, iid); err != nil {
		t.Fatalf("accept: %v", err)
	}
	linkedAs := func(s *Service, unconfirmed bool) func() bool {
		return func() bool {
			links, _ := s.ChronicleLinks(g.ID)
			for _, l := range links {
				if l.Author == 0 && l.Member == carol.Fingerprint() && l.Basis == "invite" && l.Unconfirmed == unconfirmed {
					return true
				}
			}
			return false
		}
	}
	for _, s := range []*Service{owner, bob, carol} {
		waitUntil(t, 30*time.Second, linkedAs(s, true), "a client never showed Carol as Ada, unconfirmed")
	}
	if p := carol.PersonalInvites(); len(p) != 1 || p[0].State != "accepted" {
		t.Fatalf("carol's invite after consent: %+v", p)
	}

	// The owner confirms by hand; the mark goes for everyone.
	if err := owner.InvitesConfirm(g.ID, iid); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	for _, s := range []*Service{owner, bob, carol} {
		waitUntil(t, 30*time.Second, linkedAs(s, false), "a client still showed the link unconfirmed after the owner confirmed it")
	}
}
