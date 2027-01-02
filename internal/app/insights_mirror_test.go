package app

import (
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
)

// Insights credit a mirrored message to the person who wrote it, not to the
// bridge account that carried it: the linked member where a link is drawn,
// the persona (or the archive author the owner's table names) otherwise. A
// row whose origin does not hold stays the bridge's, as it is drawn.
func TestInsightsCreditMirroredMessagesToTheirAuthors(t *testing.T) {
	c := newMirrorCast(t)
	c.personaEverywhere(t, c.pidAlice, "alice on discord")
	c.personaEverywhere(t, c.pidNew, "newcomer")
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	res, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 0, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !c.o.ingestLinkClaim(mpGuild, mpClaimRaw(t, c.a, res.ClaimID)) {
		t.Fatal("claim refused")
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	c.o.mu.Lock()
	c.o.guilds[mpGuild].Channels = []domain.Channel{{ID: mpRoom, Name: "general"}}
	c.o.mu.Unlock()

	for range 3 {
		c.row(t, c.o, c.pidAlice, "alice on discord")
	}
	for range 2 {
		c.row(t, c.o, c.pidNew, "newcomer")
	}
	v, err := c.o.GuildInsights(mpGuild)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, p := range v.People {
		got[p.Name] += p.Messages
		if p.Fingerprint == c.bridge.Fingerprint() {
			t.Errorf("the bridge is credited with %d messages", p.Messages)
		}
	}
	var alice int64
	for _, p := range v.People {
		if p.Fingerprint == c.alice.Fingerprint() {
			alice = p.Messages
		}
	}
	if alice != 3 {
		t.Errorf("the linked member has %d messages, want 3: %+v", alice, v.People)
	}
	if got["newcomer"] != 2 {
		t.Errorf("the persona has %d messages, want 2: %+v", got["newcomer"], v.People)
	}
	if v.Total != 5 {
		t.Errorf("total %d, want 5", v.Total)
	}
}
