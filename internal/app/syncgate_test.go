package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// Review 37, A3. A member with a modified client cannot get a row past the
// live lane's posting gates by serving it through history sync: not into an
// announcement channel, a closed post, or a channel where a mute or slow mode
// held at the row's date. Rows dated while the rule did not hold, and rows the
// receiver already holds, stay.
func TestSyncHoldsTheLiveLanesPostingGates(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, c := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, c)
	general := theGuild(t, a).Channels[0].ID

	serve := func(ms ...domain.Message) {
		t.Helper()
		byCh := map[string][]domain.Message{}
		for _, m := range ms {
			byCh[m.ChannelID] = append(byCh[m.ChannelID], m)
		}
		raw, err := json.Marshal(syncPayload{Guild: theGuild(t, c).Clone(), Messages: byCh})
		if err != nil {
			t.Fatal(err)
		}
		ct, err := c.mls.Encrypt(ctx, g.GroupID, raw)
		if err != nil {
			t.Fatal(err)
		}
		if ok, _, _ := a.applySyncPayloadFrom(g.ID, g.GroupID, ct, c.Fingerprint()); !ok {
			t.Fatal("the owner could not read the member's sync payload")
		}
	}
	row := func(from *Service, ch, text string, at time.Time) domain.Message {
		m := domain.Message{ID: domain.NewID(), ChannelID: ch, Sender: from.PublicKey(), Content: text, Sent: at.UTC()}
		m.Sig = from.signMessage(m)
		return m
	}
	held := func(m domain.Message) bool {
		_, ok, _ := a.store.MessageByID(m.ID)
		return ok
	}
	waitChannel := func(id string) {
		waitFor(t, 30*time.Second, func() bool {
			for _, ch := range theGuild(t, c).Channels {
				if ch.ID == id {
					return true
				}
			}
			return false
		}, "the member to hold the channel")
	}

	// An announcement channel takes a moderator's row, not a member's.
	news, err := a.CreateChannel(g.ID, "news", "announcement", "")
	if err != nil {
		t.Fatal(err)
	}
	waitChannel(news.ID)
	forged, fromOwner := row(c, news.ID, "forced into announcements", time.Now()), row(a, news.ID, "the owner's", time.Now())
	serve(forged, fromOwner)
	if held(forged) {
		t.Error("a member's row served by sync was kept in an announcement channel")
	}
	if !held(fromOwner) {
		t.Error("the owner's row served by sync was refused in an announcement channel")
	}

	// A closed post keeps what was written before it closed, and nothing after.
	forum, err := a.CreateChannel(g.ID, "help", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	post, err := a.CreateThread(g.ID, forum.ID, "Linking", "How?", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitChannel(post.ID)
	before := row(c, post.ID, "written while open", time.Now().Add(-time.Hour))
	if err := a.SetPostLocked(g.ID, post.ID, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return c.postIsLocked(post.ID) }, "the member to see the post closed")
	after := row(c, post.ID, "forced into a closed post", time.Now())
	serve(before, after)
	if !held(before) {
		t.Error("a row written before the post closed was refused by sync")
	}
	if held(after) {
		t.Error("a row dated after the post closed was kept from sync")
	}

	// Slow mode: a second row inside the interval is refused, one after it is
	// not, in whatever order the payload carries them.
	slow, err := a.CreateChannel(g.ID, "slow", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	waitChannel(slow.ID)
	if err := a.SetSlowMode(g.ID, slow.ID, 60); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(2 * time.Second)
	first, tooSoon, later := row(c, slow.ID, "first", t0), row(c, slow.ID, "too soon", t0.Add(10*time.Second)), row(c, slow.ID, "later", t0.Add(2*time.Minute))
	serve(later, tooSoon, first)
	if !held(first) || !held(later) {
		t.Error("rows paced inside slow mode were refused by sync")
	}
	if held(tooSoon) {
		t.Error("a row inside the slow-mode interval was kept from sync")
	}
	// A mute holds from its op on: a row from before it stays, one during it
	// does not, and a row already held keeps its place.
	early := row(c, general, "before the mute", time.Now().Add(-time.Hour))
	serve(early)
	if !held(early) {
		t.Fatal("an ordinary member row served by sync was refused")
	}
	if err := a.MuteMember(g.ID, c.Fingerprint(), 60, ""); err != nil {
		t.Fatal(err)
	}
	during := row(c, general, "while muted", time.Now().Add(time.Second))
	earlier := row(c, general, "also before the mute", time.Now().Add(-30*time.Minute))
	serve(during, earlier, early)
	if held(during) {
		t.Error("a muted member's row served by sync was kept")
	}
	if !held(earlier) || !held(early) {
		t.Error("rows from before the mute were refused once it was in force")
	}

}
