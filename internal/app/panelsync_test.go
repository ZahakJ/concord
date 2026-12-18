package app

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

// One guild's senders cannot fill the receive limiter for another's: each
// guild has its own table, and a full one refuses only its own new senders.
func TestPanelRecvLimiterIsPerGuild(t *testing.T) {
	var l panelRecvLimiter
	now := time.Now()
	for i := 0; i < panelRecvKeys; i++ {
		if !l.allow("hostile", []byte("leaf"), fmt.Sprintf("ch%d", i), now) {
			t.Fatalf("key %d of the hostile guild was refused before its table was full", i)
		}
	}
	if l.allow("hostile", []byte("leaf"), "one more", now) {
		t.Fatal("a full table took a new key")
	}
	if !l.allow("honest", []byte("alice"), "general", now) {
		t.Fatal("a guild with a full table shut out a sender in another guild")
	}
	// A sender already counted keeps its place in a full table.
	if !l.allow("hostile", []byte("leaf"), "ch0", now.Add(panelRecvWindow)) {
		t.Fatal("a known sender lost its place when its window turned over")
	}
}

func guildCopy(s *Service, guildID string) domain.Guild {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.guilds[guildID].Clone()
}

// Catching up by digest: what the digest must tell apart, what it must not,
// and what a cut-short answer may carry.
func TestPanelSyncDigest(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch, anchorID := panelGuild(t, ctx, 3)
	owner, a, b := svcs[0], svcs[1], svcs[2]
	if _, err := owner.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false, a)); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, owner.PublicKey(), 0, 1, "the config never arrived")
	}
	x, err := a.writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody("said to everyone"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, a.PublicKey(), 16, 1, "the item never arrived")
	}

	// 1. Two writes of one register at one revision. The author signs a second
	// cell at the revision everyone holds, one that wins the tie, and gives it
	// to the owner alone, in a sync answer. The owner now holds a different
	// write from b under the same (author, slot, rev); an honest sync between
	// them has to notice and bring b the winner.
	var twin panel.Cell
	for i := 0; ; i++ {
		twin = panel.Cell{Panel: anchorID, Author: a.PublicKey(), Slot: 16, Rev: x.Rev, Kind: panel.KindItem, At: x.At,
			Body: itemBody(fmt.Sprintf("said to one device %d", i))}
		twin.Sig = a.id.Sign(panel.SigningBytes(gid, ch, twin))
		if panel.Beats(gid, ch, twin, x) {
			break
		}
	}
	ask := hostileAnswer(t, a, gid, []panel.Cell{twin})
	owner.requestSync.Store(&ask)
	_ = owner.syncGuildFromPeerOnce(gid, a.host.PeerID())
	owner.requestSync.Store(nil)
	if c, _ := cellOn(owner, anchorID, a.PublicKey(), 16); !bytes.Equal(c.Body, twin.Body) {
		t.Fatal("setup: the owner did not take the write that wins the tie")
	}
	waitUntil(t, 60*time.Second, func() bool {
		_ = b.syncGuildFromPeerOnce(gid, owner.host.PeerID())
		c, _ := cellOn(b, anchorID, a.PublicKey(), 16)
		return bytes.Equal(c.Body, twin.Body)
	}, "two devices held different writes of one register at one revision, and sync never brought the winner")

	// 2. A cell a device holds but would not serve is in nobody's digest. b is
	// not listed; it keeps its own write, and nobody else stores it. Counted,
	// it would make b differ from every peer for good, and have the whole
	// panel sent to it on every pass.
	if _, err := b.writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody("not listed yet")); err != nil {
		t.Fatal(err)
	}
	if _, ok := cellOn(b, anchorID, b.PublicKey(), 16); !ok {
		t.Fatal("setup: b did not keep its own write")
	}
	waitUntil(t, 60*time.Second, func() bool {
		_ = b.syncGuildFromPeerOnce(gid, owner.host.PeerID())
		have, skip := b.panelSyncHave(guildCopy(b, gid), owner.host.PeerID())
		cells, _, _, more := owner.servePanelCells(guildCopy(owner, gid), b.id.Fingerprint(), have, skip, 1<<20)
		return len(cells) == 0 && !more
	}, "a cell b holds and nobody would serve keeps the panel out of step: the owner still answers b with cells")
	if _, ok := cellOn(owner, anchorID, b.PublicKey(), 16); ok {
		t.Fatal("the owner stored an unlisted author's cell")
	}

	// 3. An answer with no room names no panel: the list of panels cut short
	// is the responder's bytes to send, and is not one name per panel held.
	for i := 0; i < 3; i++ {
		m, err := owner.SendMessage(ch, panelAnchorText, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := owner.writePanelCell(ch, m.ID, 16, panel.KindItem, itemBody("another panel")); err != nil {
			t.Fatal(err)
		}
	}
	cells, _, cut, more := owner.servePanelCells(guildCopy(owner, gid), b.id.Fingerprint(), nil, nil, 0)
	if len(cells) != 0 || len(cut) != 0 || !more {
		t.Fatalf("no room: %d cells, %d panels named, more=%v; want none, none, more", len(cells), len(cut), more)
	}
	// A requester part of the way through a panel is told to keep its place.
	_, _, cut, _ = owner.servePanelCells(guildCopy(owner, gid), b.id.Fingerprint(),
		map[string]panelHave{anchorID: {D: "x", After: panel.OrderKey(make([]byte, 32), 0)}}, nil, 0)
	if len(cut) != 1 || cut[0] != anchorID {
		t.Fatalf("a resumed panel with no room: cut = %v, want the panel", cut)
	}

	// 4. A resume point does not outlive the answer that had nothing past it.
	p := owner.host.PeerID()
	b.panelResume.set(p, anchorID, panel.OrderKey(a.PublicKey(), 16))
	b.applySyncedCells(gid, p, nil, nil, nil)
	if got := b.panelResume.get(p, anchorID); got != "" {
		t.Fatalf("a resume point stayed after an answer that did not cut the panel: %q", got)
	}
	b.panelResume.set(p, anchorID, panel.OrderKey(a.PublicKey(), 16))
	b.applySyncedCells(gid, p, nil, nil, []string{anchorID})
	if got := b.panelResume.get(p, anchorID); got == "" {
		t.Fatal("a resume point was dropped though the answer said the panel is cut short")
	}

	// 5. A cell whose author has lost its standing is dropped, not kept for
	// good: nothing shows it and nothing serves it, and an owner who lists
	// fresh keys round after round would otherwise grow every device without
	// bound. The author keeps its own, and it comes back if it is listed again.
	if _, err := owner.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false)); err != nil {
		t.Fatal(err)
	}
	for i, s := range []*Service{owner, b} {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok := cellOn(s, anchorID, a.PublicKey(), 16); return !ok },
			fmt.Sprintf("node %d still holds the cell of an author the config no longer lists", i))
	}
	waitCell(t, a, anchorID, owner.PublicKey(), 0, 2, "the unlisting never reached the author")
	if _, ok := cellOn(a, anchorID, a.PublicKey(), 16); !ok {
		t.Fatal("the author lost its own cell when it was unlisted")
	}
	if _, ok := cellOn(b, anchorID, b.PublicKey(), 16); !ok {
		t.Fatal("b lost its own unlisted write")
	}
	if _, err := owner.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false, a)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 60*time.Second, func() bool {
		_ = owner.syncGuildFromPeerOnce(gid, a.host.PeerID())
		_, ok := cellOn(owner, anchorID, a.PublicKey(), 16)
		return ok
	}, "an author listed again never got its cell back to the owner")
}
