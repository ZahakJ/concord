package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// An archive page is served to members of the guild whose archive names it:
// not to a peer outside the guild that holds the page's id, and not to a
// member after they were removed, who still holds every id and key.
func TestAnArchivePageIsServedToTheGuildsMembersOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	connectAll(t, ctx, a, b, c)
	raw, chunks := sampleChronicle(t, a, g.ID)
	if err := a.AttachChronicle(g.ID, raw, chunks); err != nil {
		t.Fatal(err)
	}
	var page string
	for id := range chunks {
		page = id
		break
	}
	req, _ := json.Marshal(chronicleRequest{ChunkID: page})
	ask := func(s *Service) int {
		rctx, rcancel := context.WithTimeout(ctx, 10*time.Second)
		defer rcancel()
		ct, err := s.host.RequestChronicleChunk(rctx, a.host.PeerID(), req)
		if err != nil {
			return 0
		}
		return len(ct)
	}
	waitFor(t, 30*time.Second, func() bool { return ask(b) == len(chunks[page]) }, "the member to be served the page")
	// The outsider is connected and known by now, and holds the id.
	waitFor(t, 30*time.Second, func() bool { return a.presence(c.host.PeerID()).Fingerprint != "" }, "the owner to know the outsider")
	if n := ask(c); n != 0 {
		t.Errorf("a peer outside the guild was served %d bytes of an archive page", n)
	}
	if err := a.RemoveMember(g.ID, b.PublicKey()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return ask(b) == 0 }, "the removed member to be refused the page")
}
