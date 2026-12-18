package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/panel"
)

// A marked bot and panels (docs/CHANNEL-PANELS.md §7): held to the roles it
// has, as a person with those roles is. Without the right to post in the
// channel it is refused at its own device and on every receiver, a forged
// anchor and config included; given the role it creates, configures, fills,
// removes from, pins and deletes its own panel, and every node agrees; its
// slots stay inside the quota any author has; taking the role away stops its
// writes again on every receiver.
func TestBotPanelsUnderRoles(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 3)
	owner, m, bot := svcs[0], svcs[1], svcs[2]
	botFpr := bot.id.Fingerprint()

	if err := owner.MarkBot(gid, botFpr, true); err != nil {
		t.Fatal(err)
	}
	posters, err := owner.UpsertRole(gid, "", "Posters", "#33aa66", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	mods, err := owner.UpsertRole(gid, "", "Mods", "#3366cc", PermManageMessages, 3)
	if err != nil {
		t.Fatal(err)
	}
	// Posting in the channel needs Posters; the owner and m are allowed by name.
	acl := ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOnly,
		AllowRoles: []string{posters}, AllowPeople: []string{owner.id.Fingerprint(), m.id.Fingerprint()}}}
	if err := owner.SetChannelAccess(gid, ch, acl); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool {
			return s.IsMarkedBot(gid, botFpr) && !s.canSendChannel(gid, ch, botFpr) && s.canSendChannel(gid, ch, m.id.Fingerprint())
		}, "the bot mark and the channel's send rule never converged")
	}

	// Without the role: refused at the bot's own device...
	if _, err := bot.PanelCreate(ch, "Not mine to make"); err == nil {
		t.Fatal("a bot that may not post in the channel created a panel")
	}
	// ...and a modified bot's anchor and config, sent anyway, are refused by
	// every receiver: the anchor fails the send gate, so the config has no
	// panel to belong to, and its own send gate refuses it too.
	forged := signedMsg(bot, ch, panelAnchorText)
	raw, _ := json.Marshal(forged)
	publishRaw(t, bot, gid, ch, raw)
	cfg, err := bot.signPanelCell(gid, ch, panel.Cell{Panel: forged.ID, Slot: panel.SlotConfig, Kind: panel.KindConfig, Body: confBody(t, true)})
	if err != nil {
		t.Fatal(err)
	}
	frameBody, _ := json.Marshal(panelFrame{C: []panel.Cell{cfg}})
	frame := signedMsg(bot, ch, string(frameBody))
	frame.Kind, frame.ReplyTo = panelCellKind, forged.ID
	frame.Sig = bot.signMessage(frame)
	raw, _ = json.Marshal(frame)
	publishRaw(t, bot, gid, ch, raw)
	time.Sleep(2 * time.Second)
	for i, s := range []*Service{owner, m} {
		if _, ok, _ := s.store.MessageByID(forged.ID); ok {
			t.Errorf("node %d stored an anchor from a bot that may not post", i)
		}
		if _, ok, _ := s.PanelView(ch, forged.ID); ok {
			t.Errorf("node %d shows a panel from a bot that may not post", i)
		}
		if _, ok := cellOn(s, forged.ID, bot.PublicKey(), panel.SlotConfig); ok {
			t.Errorf("node %d stored a config from a bot that may not post", i)
		}
	}

	// Given the role, the bot creates and configures a panel, and every
	// node holds it as the bot's.
	if err := owner.AssignRole(gid, botFpr, posters, true); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return s.canSendChannel(gid, ch, botFpr) }, "the bot's role never arrived")
	}
	id, err := bot.PanelCreate(ch, "Bot board")
	if err != nil {
		t.Fatalf("a bot with the role could not create a panel: %v", err)
	}
	if err := bot.PanelConfigure(ch, id, PanelSettings{Title: "Bot board", Writers: []PanelWriter{{Fingerprint: m.id.Fingerprint(), Slots: 4, Name: "m"}}}); err != nil {
		t.Fatalf("a bot could not configure its own panel: %v", err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool {
			p, err := s.Panel(ch, id)
			v, ok, _ := s.PanelView(ch, id)
			return err == nil && ok && p.Title == "Bot board" && len(v.Writers) == 1 && bytes.Equal(v.Owner, bot.PublicKey())
		}, "the bot's panel and config never stood on every node")
	}
	waitUntil(t, 30*time.Second, func() bool { p, _ := m.Panel(ch, id); return p.CanWrite }, "m was never listed by the bot")
	if _, err := m.PanelAddItem(ch, id, panel.Item{T: "m1", St: "asked"}); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.PanelAddItem(ch, id, panel.Item{T: "bot1", St: "building"}); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, id, "bot1|m1", "items on the bot's panel")

	// The bot, as the panel's owner, removes m's item: hidden everywhere.
	if err := bot.PanelRemoveItem(ch, id, m.id.Fingerprint(), 16); err != nil {
		t.Fatalf("a bot could not remove an item from its own panel: %v", err)
	}
	waitTitles(t, svcs, ch, id, "bot1", "the bot's removal on its own panel")

	// Slots stay bounded: the owner's range ends at 271 for a bot as for
	// anyone, and a listed writer's at its quota. Receivers refuse past both.
	over := panel.FirstDataSlot + panel.MaxSlotsOwner
	if _, err := bot.writePanelCell(ch, id, over, panel.KindItem, itemBody("past the owner's range")); err != nil {
		t.Fatal(err)
	}
	p2, err := owner.PanelCreate(ch, "Owner board")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.PanelConfigure(ch, p2, PanelSettings{Title: "Owner board", Writers: []PanelWriter{{Fingerprint: botFpr, Slots: 2, Name: "bot"}}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { p, _ := bot.Panel(ch, p2); return p.CanWrite }, "the bot was never listed on the owner's panel")
	for _, title := range []string{"q1", "q2"} {
		if _, err := bot.PanelAddItem(ch, p2, panel.Item{T: title, St: "asked"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := bot.PanelAddItem(ch, p2, panel.Item{T: "q3", St: "asked"}); !errors.Is(err, errPanelFull) {
		t.Fatalf("a bot's third item on a quota of two: %v", err)
	}
	if _, err := bot.writePanelCell(ch, p2, panel.FirstDataSlot+2, panel.KindItem, itemBody("past the quota")); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, p2, "q1|q2", "the bot's items within its quota")
	if _, err := m.PanelAddItem(ch, p2, panel.Item{T: "never", St: "asked"}); !errors.Is(err, errPanelNoWrite) {
		t.Fatalf("an unlisted member wrote: %v", err)
	}

	// Without Manage Messages the bot may not remove someone else's item from
	// the owner's panel: refused here, and a forged removal list is not
	// honoured anywhere.
	ownerItem, err := owner.PanelAddItem(ch, p2, panel.Item{T: "o1", St: "asked"})
	if err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, p2, "o1|q1|q2", "the owner's item")
	if err := bot.PanelRemoveItem(ch, p2, owner.id.Fingerprint(), ownerItem); !errors.Is(err, errPanelNoRemove) {
		t.Fatalf("a bot without Manage Messages removed an item: %v", err)
	}
	if _, err := bot.writePanelCell(ch, p2, panel.SlotRemovals, panel.KindRm, rmBody(panel.Removal{A: owner.PublicKey(), S: uint16(ownerItem), R: 1})); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	for i, s := range []*Service{owner, m} {
		if got := titles(t, s, ch, p2); got != "o1|q1|q2" {
			t.Errorf("node %d: a removal by a bot without Manage Messages was honoured, or a slot past the quota shows: %q", i, got)
		}
		if _, ok := cellOn(s, id, bot.PublicKey(), over); ok {
			t.Errorf("node %d stored a bot's cell past the owner's range", i)
		}
	}

	// With Manage Messages it removes as a moderator does, and pins its own
	// panel. The owner's panel it does not pin or delete yet: older builds
	// would refuse it and the guild would disagree (§10).
	if err := owner.AssignRole(gid, botFpr, mods, true); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return s.memberHasPerm(gid, botFpr, PermManageMessages) }, "the bot never became a moderator")
	}
	if err := bot.PanelRemoveItem(ch, p2, owner.id.Fingerprint(), ownerItem); err != nil {
		t.Fatalf("a moderator bot could not remove an item: %v", err)
	}
	waitTitles(t, svcs, ch, p2, "q1|q2", "a moderator bot's removal")
	if err := bot.PinMessage(ch, id); err != nil {
		t.Fatalf("a moderator bot could not pin its own panel: %v", err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { r, _, _ := s.store.MessageByID(id); return r.Pinned }, "the bot's pin of its own panel never applied")
	}
	if err := bot.PinMessage(ch, p2); !errors.Is(err, errBotPanelSkew) {
		t.Fatalf("a bot's pin of the owner's panel: %v", err)
	}
	if err := bot.DeleteMessage(ch, p2); !errors.Is(err, errBotPanelSkew) {
		t.Fatalf("a bot's delete of the owner's panel: %v", err)
	}
	// The row's own channel decides, whatever channel the call names.
	if err := bot.PinMessage("no-such-channel", p2); !errors.Is(err, errBotPanelSkew) {
		t.Fatalf("a bot's pin of the owner's panel, naming another channel: %v", err)
	}
	if err := bot.DeleteMessage("no-such-channel", p2); !errors.Is(err, errBotPanelSkew) {
		t.Fatalf("a bot's delete of the owner's panel, naming another channel: %v", err)
	}
	// A refused call sends nothing and changes nothing here.
	if r, _, _ := owner.store.MessageByID(p2); r.Pinned || r.Deleted {
		t.Fatalf("the owner's panel changed under a refused call (pinned=%v deleted=%v)", r.Pinned, r.Deleted)
	}
	// Receivers on this build judge such a pin by the bot's roles, as a
	// person's: a modified bot's pin applies; once the role is gone, its
	// unpin does not.
	if err := bot.sendActionOnce(ch, "pin", "pin", p2, "", "forged-pin-1"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{owner, m} {
		s := s
		waitUntil(t, 30*time.Second, func() bool { r, _, _ := s.store.MessageByID(p2); return r.Pinned }, "a moderator bot's pin was refused by a receiver")
	}
	if err := owner.AssignRole(gid, botFpr, mods, false); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return !s.memberHasPerm(gid, botFpr, PermManageMessages) }, "the bot was never demoted")
	}
	if err := bot.sendActionOnce(ch, "pin", "pin", p2, "", "forged-pin-2"); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, p2, "o1|q1|q2", "a demoted bot's removal lapses")
	time.Sleep(2 * time.Second)
	for i, s := range []*Service{owner, m} {
		if r, _, _ := s.store.MessageByID(p2); !r.Pinned {
			t.Errorf("node %d applied an unpin by a bot without Manage Messages", i)
		}
	}

	// The owner takes Posters away: the bot can no longer configure its
	// panel, and a forged config is refused by every receiver.
	if err := owner.AssignRole(gid, botFpr, posters, false); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return !s.canSendChannel(gid, ch, botFpr) }, "the bot's role was never taken away")
	}
	if err := bot.PanelConfigure(ch, id, PanelSettings{Title: "Renamed"}); err == nil {
		t.Fatal("a bot that may no longer post configured its panel")
	}
	held, _ := cellOn(owner, id, bot.PublicKey(), panel.SlotConfig)
	b, _ := json.Marshal(panel.Config{Title: "Forged"})
	if _, err := bot.writePanelCell(ch, id, panel.SlotConfig, panel.KindConfig, b); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	for i, s := range []*Service{owner, m} {
		if c, _ := cellOn(s, id, bot.PublicKey(), panel.SlotConfig); c.Rev != held.Rev {
			t.Errorf("node %d took a config from a bot that may no longer post (rev %d, held %d)", i, c.Rev, held.Rev)
		}
		if p, _ := s.Panel(ch, id); p.Title != "Bot board" {
			t.Errorf("node %d shows the forged title %q", i, p.Title)
		}
	}

	// Its own panel stays the bot's to delete, as a message is its author's.
	if err := bot.DeleteMessage(ch, id); err != nil {
		t.Fatalf("a bot could not delete its own panel: %v", err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok, _ := s.PanelView(ch, id); return !ok }, "the bot's deleted panel still stands")
	}
}
