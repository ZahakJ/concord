package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

// writeMany signs n items of s's own, slots from 16, and sends them in full
// frames: what a bot's first full write of a tracker is.
func writeMany(t *testing.T, s *Service, gid, ch, anchorID string, n int, prefix string) {
	t.Helper()
	var batch []panel.Cell
	for i := 0; i < n; i++ {
		c, err := s.signPanelCell(gid, ch, panel.Cell{Panel: anchorID, Slot: uint16(16 + i), Kind: panel.KindItem, Body: itemBody(fmt.Sprintf("%s %02d", prefix, i))})
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, c)
		if len(batch) == panel.MaxCellsFrame || i == n-1 {
			if err := s.sendPanelCells(ch, anchorID, batch); err != nil {
				t.Fatal(err)
			}
			batch = nil
		}
	}
}

func countItems(s *Service, ch, anchorID string) int {
	v, ok, err := s.PanelView(ch, anchorID)
	if err != nil || !ok {
		return -1
	}
	return len(v.Items)
}

func dropPanelFrames(s *Service, on bool) {
	if !on {
		s.dropLive.Store(nil)
		return
	}
	f := func(m domain.Message) bool { return m.Kind == panelCellKind }
	s.dropLive.Store(&f)
}

// noSync takes a node's catch-up off the wire (on), or puts it back: every
// request it would send fails as an unreachable peer's does. Turning it on
// returns once no catch-up that began before is still in flight.
func noSync(t *testing.T, s *Service, on bool) {
	t.Helper()
	if !on {
		s.requestSync.Store(nil)
		return
	}
	var off syncAskFunc = func(context.Context, peer.ID, []byte) ([]byte, error) {
		return nil, errors.New("test: sync is off")
	}
	s.requestSync.Store(&off)
	waitUntil(t, 30*time.Second, func() bool {
		s.syncFlightMu.Lock()
		defer s.syncFlightMu.Unlock()
		return len(s.syncFlight) == 0
	}, "a catch-up in flight never ended")
}

// Slice 5, open channels: fifty writes missed live arrive in one exchange; a
// cut-short answer resumes; a responder serving older cells or none changes
// nothing, and the next honest peer corrects it; a requester from before
// panels is sent no cells; a requester without the anchor names the panel
// and is not sent its cells again.
func TestPanelSyncCatchUp(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch, anchorID := panelGuild(t, ctx, 3)
	owner, a, c := svcs[0], svcs[1], svcs[2]
	if err := c.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false)); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, owner.PublicKey(), 0, 1, "config never arrived")
	}

	// Fifty writes while c hears nothing of the panel.
	dropPanelFrames(c, true)
	writeMany(t, owner, gid, ch, anchorID, 50, "item")
	waitUntil(t, 30*time.Second, func() bool { return countItems(a, ch, anchorID) == 50 }, "a never got the fifty")
	if n := countItems(c, ch, anchorID); n != 0 {
		t.Fatalf("setup: c holds %d items with live frames dropped", n)
	}
	// A responder serving nothing gives c nothing, and the next honest peer
	// corrects it.
	empty := hostileAnswer(t, a, gid, nil)
	c.requestSync.Store(&empty)
	_ = c.syncGuildFromPeerOnce(gid, a.host.PeerID())
	c.requestSync.Store(nil)
	if n := countItems(c, ch, anchorID); n != 0 {
		t.Fatalf("an empty answer gave c %d items", n)
	}
	// One honest exchange brings all fifty.
	dropPanelFrames(c, false)
	if err := c.syncGuildFromPeerOnce(gid, a.host.PeerID()); err != nil {
		t.Fatal(err)
	}
	if n := countItems(c, ch, anchorID); n != 50 {
		t.Fatalf("after one exchange c shows %d of 50", n)
	}
	// Every item written again, missed live: c then holds revision 2, and an
	// answer serving the revision-1 cells changes nothing.
	firsts, _ := owner.store.PanelCells(anchorID, owner.PublicKey(), 15, 0)
	dropPanelFrames(c, true)
	writeMany(t, owner, gid, ch, anchorID, 50, "second")
	waitUntil(t, 30*time.Second, func() bool {
		v, _, _ := a.PanelView(ch, anchorID)
		return len(v.Items) == 50 && v.Items[0].Rev == 2
	}, "a never got the second round")
	// Cut short: with a budget of a few cells an answer, c still converges,
	// round after round, resuming where each answer stopped.
	prev := panelSyncBudget
	panelSyncBudget = 2 << 10
	waitUntil(t, 60*time.Second, func() bool {
		_ = c.syncGuildFromPeerOnce(gid, a.host.PeerID())
		v, _, _ := c.PanelView(ch, anchorID)
		for _, it := range v.Items {
			if it.Rev != 2 {
				return false
			}
		}
		return len(v.Items) == 50
	}, "a cut-short exchange never resumed to the end")
	panelSyncBudget = prev
	dropPanelFrames(c, false)
	olderAns := hostileAnswer(t, a, gid, firsts)
	c.requestSync.Store(&olderAns)
	_ = c.syncGuildFromPeerOnce(gid, a.host.PeerID())
	c.requestSync.Store(nil)
	v, _, _ := c.PanelView(ch, anchorID)
	for _, it := range v.Items {
		if it.Rev != 2 {
			t.Fatalf("an answer of older cells rolled %d back to rev %d", it.Slot, it.Rev)
		}
	}

	// A cell outside the envelope is dropped before anything is remembered
	// of it: a panel id of the responder's choosing, of any length, must not
	// be kept for the next request.
	junk := hostileAnswer(t, a, gid, []panel.Cell{{Panel: strings.Repeat("z", 100<<10), Author: owner.PublicKey(), Slot: 16, Rev: 1, Kind: "item", Sig: make([]byte, 64)}})
	c.requestSync.Store(&junk)
	_ = c.syncGuildFromPeerOnce(gid, a.host.PeerID())
	c.requestSync.Store(nil)
	if _, skip := c.panelSyncHave(guildCopy(c, gid), a.host.PeerID()); len(skip) != 0 {
		t.Fatalf("an oversize panel id was remembered for the next request (%d bytes)", len(skip[0]))
	}

	// A requester from before panels is sent no cells.
	cg := guildCopy(c, gid)
	ep, _ := c.mls.Epoch(ctx, cg.GroupID)
	req, _ := json.Marshal(syncRequest{GuildID: gid, Epoch: ep})
	raw, err := a.handleSyncRequest(ctx, c.host.PeerID(), req)
	if err != nil {
		t.Fatal(err)
	}
	var resp syncResponse
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Payload) == 0 {
		t.Fatalf("no payload: %v", err)
	}
	dec, err := c.mls.Decrypt(ctx, cg.GroupID, resp.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var pl syncPayload
	_ = json.Unmarshal(dec.Plaintext, &pl)
	if len(pl.Cells) != 0 || len(pl.SealedCells) != 0 || len(pl.PanelCut) != 0 {
		t.Fatalf("an older requester was sent %d cells", len(pl.Cells))
	}

	// B4: a requester without the anchor names the panel, and is not sent
	// its cells again.
	if _, err := c.store.PruneMessagesBefore([]string{ch}, time.Now().Add(time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.store.MessageByID(anchorID); ok {
		t.Fatal("setup: the anchor was not pruned")
	}
	_ = c.syncGuildFromPeerOnce(gid, a.host.PeerID())
	if _, ok, _ := c.store.MessageByID(anchorID); ok {
		t.Skip("sync brought the pruned anchor back; nothing to skip")
	}
	have, skip := c.panelSyncHave(guildCopy(c, gid), a.host.PeerID())
	if len(skip) != 1 || skip[0] != anchorID {
		t.Fatalf("the requester did not name the panel it lacks the anchor of: %v", skip)
	}
	cells, _, _, _ := a.servePanelCells(guildCopy(a, gid), c.id.Fingerprint(), have, skip, 1<<20)
	for _, x := range cells {
		if x.Panel == anchorID {
			t.Fatal("the responder sent cells of a panel the requester said it lacks the anchor of")
		}
	}
}

// Slice 5, restricted channels (B3): cells missed live arrive by sync, sealed
// under the channel key, and a member denied the channel gets none.
func TestPanelSyncRestricted(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, gid, ch := restrictedTrio(t, ctx)
	m, err := owner.SendMessage(ch, panelAnchorText, "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { _, ok, _ := member.store.MessageByID(m.ID); return ok }, "the member never got the anchor")
	if err := member.host.Connect(ctx, owner.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	dropPanelFrames(member, true)
	// No catch-up either while the writes are missed. A connect is followed
	// 1.5 s later by a sync of its own (Start's connect tail), and on a slow
	// run (-race) that one lands in this window and brings the cells before
	// the check below.
	noSync(t, member, true)
	if _, err := owner.writePanelCell(ch, m.ID, 0, panel.KindConfig, confBody(t, false)); err != nil {
		t.Fatal(err)
	}
	writeMany(t, owner, gid, ch, m.ID, 20, "secret")
	time.Sleep(time.Second)
	if n := countItems(member, ch, m.ID); n > 0 {
		t.Fatalf("setup: the member holds %d items with live frames dropped", n)
	}
	noSync(t, member, false)
	dropPanelFrames(member, false)
	waitUntil(t, 60*time.Second, func() bool {
		_ = member.syncGuildFromPeerOnce(gid, owner.host.PeerID())
		return countItems(member, ch, m.ID) == 20
	}, "a restricted channel's cells never arrived by sync")
	// A restricted channel's cells are taken only from its seal: the same
	// cells in the clear, validly signed, from a member allowed in the
	// channel, are not.
	dropPanelFrames(member, true)
	fresh, err := owner.writePanelCell(ch, m.ID, 40, panel.KindItem, itemBody("only under the seal"))
	if err != nil {
		t.Fatal(err)
	}
	clear := hostileAnswer(t, owner, gid, []panel.Cell{fresh})
	member.requestSync.Store(&clear)
	_ = member.syncGuildFromPeerOnce(gid, owner.host.PeerID())
	member.requestSync.Store(nil)
	if _, ok := cellOn(member, m.ID, owner.PublicKey(), 40); ok {
		t.Fatal("a restricted channel's cell was taken in the clear")
	}
	dropPanelFrames(member, false)
	waitUntil(t, 60*time.Second, func() bool {
		_ = member.syncGuildFromPeerOnce(gid, owner.host.PeerID())
		_, ok := cellOn(member, m.ID, owner.PublicKey(), 40)
		return ok
	}, "the cell never arrived under the seal")

	// The grant rides outside the cells' byte budget, so the payload is
	// measured again once a channel is sealed in: one that would take the
	// answer past what the transport carries is held back, not sent.
	all, _ := owner.store.PanelCells(m.ID, nil, 0, 0)
	room := syncPayload{}
	if owner.sealPanelCells(gid, &room, map[string][]panel.Cell{ch: all}, owner.newSealServer(gid, member.id.Fingerprint())) || len(room.SealedCells[ch]) == 0 {
		t.Fatal("setup: a small payload did not take the sealed cells")
	}
	full := syncPayload{}
	empty, _ := json.Marshal(full)
	full.GovOps = []json.RawMessage{json.RawMessage(`"` + strings.Repeat("x", syncSealedCap-len(empty)-64) + `"`)}
	if raw, _ := json.Marshal(full); len(raw) > syncSealedCap {
		t.Fatalf("setup: the filler alone is %d bytes", len(raw))
	}
	if !owner.sealPanelCells(gid, &full, map[string][]panel.Cell{ch: all}, owner.newSealServer(gid, member.id.Fingerprint())) {
		t.Fatal("a payload at its cap took a sealed channel and did not say it held any back")
	}
	if raw, _ := json.Marshal(full); len(raw) > syncSealedCap || len(full.SealedCells) != 0 || len(full.Grants[ch]) != 0 {
		t.Fatalf("a payload at its cap grew to %d bytes with %d sealed sets", len(raw), len(full.SealedCells))
	}

	// The bot, denied the channel, is served nothing of it.
	have, skip := bot.panelSyncHave(guildCopy(bot, gid), owner.host.PeerID())
	cells, sealed, _, _ := owner.servePanelCells(guildCopy(owner, gid), bot.id.Fingerprint(), have, skip, 1<<20)
	if len(cells) != 0 || len(sealed) != 0 {
		t.Fatalf("a member denied the channel was served %d cells, %d sealed sets", len(cells), len(sealed))
	}
	_ = bot.syncGuildFromPeerOnce(gid, owner.host.PeerID())
	if _, ok := cellOn(bot, m.ID, owner.PublicKey(), 16); ok {
		t.Fatal("a member denied the channel holds its cells")
	}
	// And the member's sync answer to the bot carries no sealed cells either.
	_, sealed, _, _ = member.servePanelCells(guildCopy(member, gid), bot.id.Fingerprint(), nil, nil, 1<<20)
	if len(sealed) != 0 {
		t.Fatal("the member would serve the channel's cells to the bot")
	}
}
