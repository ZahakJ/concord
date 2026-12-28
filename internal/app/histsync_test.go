package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// A new member holds the guild's categories the moment the join returns, with
// no catch-up at all, and its guild reads as history-pending until a catch-up
// runs to the end. Before, categories arrived only in a sync payload, and the
// sidebar drew only the uncategorized channels until then: on Benzene, over a
// relay, seven channels of forty-four for minutes.
func TestJoinCarriesCategoriesAndHistoryPending(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := a.CreateCategory(g.ID, "Study Sessions")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.CreateChannel(g.ID, "media_of_the_day", "text", cat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendMessage(ch.ID, "the newest thing said here", "", ""); err != nil {
		t.Fatal(err)
	}
	if a.HistoryPending(g.ID) {
		t.Fatal("the guild's founder reads as waiting for its history")
	}

	held := syncAskFunc(func(context.Context, peer.ID, []byte) ([]byte, error) {
		return nil, errors.New("held off by the test")
	})
	b.requestSync.Store(&held)
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	cats, err := b.Categories(g.ID)
	if err != nil || len(cats) != 1 || cats[0].ID != cat.ID {
		t.Fatalf("joiner's categories with no catch-up: %v (err %v), want the one category", cats, err)
	}
	if !b.HistoryPending(g.ID) {
		t.Fatal("a member who has received no history does not read as pending")
	}
	if msgs, _ := b.Messages(ch.ID, 50); len(msgs) != 0 {
		t.Fatalf("setup: history reached the joiner with sync held: %d rows", len(msgs))
	}

	// The mark survives a restart of the process (it is persisted).
	b.hist = nil
	b.histOnce = sync.Once{}
	if !b.HistoryPending(g.ID) {
		t.Fatal("the pending mark did not survive a reload")
	}

	b.requestSync.Store(nil)
	waitUntil(t, 60*time.Second, func() bool {
		_ = b.syncGuildFromPeer(g.ID, a.host.PeerID())
		return !b.HistoryPending(g.ID)
	}, "a catch-up that ran to the end never cleared the pending mark")
	waitUntil(t, 30*time.Second, func() bool {
		msgs, _ := b.Messages(ch.ID, 50)
		for _, m := range msgs {
			if m.Content == "the newest thing said here" {
				return true
			}
		}
		return false
	}, "the channel's text never arrived")
}

// A manifest from a newer build is refused, as before, but no longer silently:
// the guild says what this build cannot read. One for another guild, or not
// named as the owner's, says nothing.
func TestNewerArchiveFormatIsNamed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	owner := a.effectiveOwner(g.ID)
	raw := func(v int, guild, signer string) []byte {
		b, _ := json.Marshal(map[string]any{"v": v, "guildId": guild, "signer": signer, "source": "x"})
		return b
	}
	if a.ingestChronicle(g.ID, raw(chronicleVersion+1, "other", owner)) || a.NeedsUpdate(g.ID) != "" {
		t.Fatal("another guild's newer manifest raised the update notice")
	}
	if a.ingestChronicle(g.ID, raw(chronicleVersion+1, g.ID, "SOMEONE ELSE")) || a.NeedsUpdate(g.ID) != "" {
		t.Fatal("a newer manifest not named as the owner's raised the update notice")
	}
	if a.ingestChronicle(g.ID, raw(chronicleVersion, g.ID, owner)) || a.NeedsUpdate(g.ID) != "" {
		t.Fatal("a malformed manifest of this build's own format raised the update notice")
	}
	if a.ingestChronicle(g.ID, raw(chronicleVersion+1, g.ID, owner)) {
		t.Fatal("a newer manifest was stored")
	}
	if got := a.NeedsUpdate(g.ID); got != "archive" {
		t.Fatalf("NeedsUpdate = %q, want archive", got)
	}
}

// A sync payload that says it needs a newer reader is named the same way.
func TestNewerSyncFormatIsNamed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a, b, g := joinedPair(t, ctx)
	// A's answers claim a format past this build's.
	a.testMinReader.Store(syncReaderFormat + 1)
	waitUntil(t, 60*time.Second, func() bool {
		_ = b.syncGuildFromPeer(g.ID, a.host.PeerID())
		return b.NeedsUpdate(g.ID) == "history"
	}, "a payload needing a newer reader was not named")
}

// An invite answer carries at most maxJoinCategories categories, none with a
// name past maxCategoryNameRunes: a pile planted by one member must not push
// the answer past its frame after the Welcome is minted.
func TestJoinCategoriesBounded(t *testing.T) {
	var cats []domain.Category
	for i := 0; i < maxJoinCategories+50; i++ {
		cats = append(cats, domain.Category{ID: domain.NewID(), Name: "c"})
	}
	cats = append([]domain.Category{{ID: domain.NewID(), Name: strings.Repeat("x", maxCategoryNameRunes+1)}}, cats...)
	got := joinCategories(cats)
	if len(got) != maxJoinCategories {
		t.Fatalf("carried %d categories, want %d", len(got), maxJoinCategories)
	}
	for _, c := range got {
		if len(c.Name) > maxCategoryNameRunes {
			t.Fatal("an overlong name was carried")
		}
	}
}

// A guild whose custom emoji overflow the payload still says its message rows
// are all there: More then promises pictures, not history, and a new member's
// channels must stop reading as loading (the walkthrough saw "Loading this
// guild's history" for minutes on Benzene, whose emoji are 12 MB).
func TestRowsDoneWhenOnlyPicturesRemain(t *testing.T) {
	img := "data:image/png;base64," + strings.Repeat("A", 300<<10)
	src := syncSource{
		emoji:    []domain.CustomEmoji{{Name: "a", Image: img}, {Name: "b", Image: img}, {Name: "c", Image: img}},
		channels: []syncChannelRows{{id: "c1", rows: []domain.Message{{ID: "m1", Content: "hi"}}}},
	}
	out, more := buildSyncPayload(src, nil)
	if !more {
		t.Fatal("setup: the emoji fit in one payload")
	}
	if !out.RowsDone {
		t.Fatal("a payload holding every message row says rows remain")
	}
	var many []domain.Message
	for i := 0; i < syncMessagesPerChannel; i++ {
		many = append(many, domain.Message{ID: domain.NewID(), Content: "x"})
	}
	src.channels = []syncChannelRows{{id: "c1", rows: many}}
	if out, _ = buildSyncPayload(src, nil); out.RowsDone {
		t.Fatal("a full page of rows says the rows are done")
	}
}
