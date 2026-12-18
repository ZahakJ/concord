package discord

import (
	"context"
	"encoding/json"
	"testing"
)

// The wizard's two reads (9.2): the application, for its id and whether
// the privileged intents are on, and the servers the bot is in.
func TestApplicationAndServers(t *testing.T) {
	w := newWorld(t)
	w.f.SetObject("/oauth2/applications/@me", json.RawMessage(`{"id":"1100000000000000009","name":"Concord Bridge","flags":`+
		`262144,"bot_public":true}`))
	w.f.SetObject("/users/@me/guilds", json.RawMessage(`[{"id":"1300000000000000001","name":"Benzene","icon":null,"owner":false,"permissions":"66560"}]`))
	ctx := context.Background()
	a, err := w.c.MyApplication(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "1100000000000000009" || !a.ContentIntent() || a.MembersIntent() {
		t.Fatalf("application %+v: content %v members %v", a, a.ContentIntent(), a.MembersIntent())
	}
	gs, err := w.c.MyGuilds(ctx)
	if err != nil || len(gs) != 1 || gs[0].Name != "Benzene" {
		t.Fatalf("servers %+v, %v", gs, err)
	}
	// A server list of the wrong shape is refused, not half read.
	w.f.SetObject("/users/@me/guilds", json.RawMessage(`[{"id":"not-an-id","name":"x"}]`))
	if _, err := w.c.MyGuilds(ctx); err == nil {
		t.Fatal("a server with a bad id was taken")
	}
	// The limited grant counts as on.
	lim := Application{ID: "1100000000000000009", Flags: 1<<19 | 1<<15}
	if !lim.ContentIntent() || !lim.MembersIntent() {
		t.Fatal("the limited intents of an unverified bot read as off")
	}
}
