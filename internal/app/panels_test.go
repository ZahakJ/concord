package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

const panelAnchorText = "Panel: Projects. Shown live in a newer Concord.\n" + panel.Marker

// panelGuild is a guild of n with a panel anchored by its owner (svcs[0]) in
// its first channel, held by every node.
func panelGuild(t *testing.T, ctx context.Context, n int) (svcs []*Service, guildID, ch, anchorID string) {
	t.Helper()
	svcs, guildID, ch = guildOf(t, ctx, n)
	m, err := svcs[0].SendMessage(ch, panelAnchorText, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok, _ := s.store.MessageByID(m.ID); return ok }, "a node never got the anchor")
	}
	return svcs, guildID, ch, m.ID
}

func confBody(t *testing.T, open bool, listed ...*Service) []byte {
	t.Helper()
	c := panel.Config{Title: "Projects", Open: open}
	for _, s := range listed {
		c.Allow = append(c.Allow, panel.Allow{A: s.PublicKey(), N: 8, Name: s.DisplayName()})
	}
	b, _ := json.Marshal(c)
	return b
}

func itemBody(title string) []byte {
	b, _ := json.Marshal(panel.Item{T: title, St: "building"})
	return b
}

func rmBody(entries ...panel.Removal) []byte {
	b, _ := json.Marshal(panel.Removals{Rm: entries})
	return b
}

func cellOn(s *Service, panelID string, author []byte, slot uint16) (panel.Cell, bool) {
	c, ok, err := s.store.PanelCell(panelID, author, slot)
	return c, err == nil && ok
}

func waitCell(t *testing.T, s *Service, panelID string, author []byte, slot uint16, rev uint64, what string) {
	t.Helper()
	waitUntil(t, 30*time.Second, func() bool { c, ok := cellOn(s, panelID, author, slot); return ok && c.Rev >= rev }, what)
}

func titles(t *testing.T, s *Service, ch, panelID string) string {
	t.Helper()
	v, ok, err := s.PanelView(ch, panelID)
	if err != nil || !ok {
		return fmt.Sprintf("<no panel: %v>", err)
	}
	var out []string
	for _, it := range v.Items {
		out = append(out, it.Item.T)
	}
	sort.Strings(out)
	return strings.Join(out, "|")
}

func waitTitles(t *testing.T, svcs []*Service, ch, panelID, want, what string) {
	t.Helper()
	for i, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return titles(t, s, ch, panelID) == want },
			fmt.Sprintf("%s: node %d shows %q, want %q", what, i, titles(t, s, ch, panelID), want))
	}
}

// forgeFor signs a cell with signer's own key under owner's name.
func forgeFor(signer *Service, guildID, ch string, c panel.Cell, owner []byte) panel.Cell {
	c.Author = owner
	c.Sig = signer.id.Sign(panel.SigningBytes(guildID, ch, c))
	return c
}

// hostileAnswer makes `from` answer a sync with the given cells, MLS-encrypted
// to the group as an honest answer is.
func hostileAnswer(t *testing.T, from *Service, guildID string, cells []panel.Cell) syncAskFunc {
	return func(ctx context.Context, _ peer.ID, _ []byte) ([]byte, error) {
		from.mu.RLock()
		g := from.guilds[guildID].Clone()
		from.mu.RUnlock()
		raw, _ := json.Marshal(syncPayload{Guild: g, Cells: cells})
		ct, err := from.mls.Encrypt(ctx, g.GroupID, raw)
		if err != nil {
			return nil, err
		}
		ep, _ := from.mls.Epoch(ctx, g.GroupID)
		return json.Marshal(syncResponse{Epoch: ep, Payload: ct})
	}
}

// The live lane, peer to peer: forgery, replay across channel and guild,
// unsigned frames, a config rolled back, cells ahead of their anchor, an
// unlisted author listed later, and a flood.
func TestPanelLiveLane(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch, anchorID := panelGuild(t, ctx, 3)
	owner, a, b := svcs[0], svcs[1], svcs[2]

	if panel.GuildBinding(gid) != guildBinding(gid) {
		t.Fatal("the panel guild binding is not the channel_access one")
	}

	conf1, err := owner.writePanelCell(ch, anchorID, panel.SlotConfig, panel.KindConfig, confBody(t, false, a))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, owner.PublicKey(), 0, 1, "config never arrived")
	}
	aItem, err := a.writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody("a's item"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, a.PublicKey(), 16, 1, "a's item never arrived")
	}

	// 1. A cross-author edit: b signs with its own key under a's name.
	forged := forgeFor(b, gid, ch, panel.Cell{Panel: anchorID, Slot: 16, Rev: 2, Kind: panel.KindItem, At: time.Now().UnixMilli(), Body: itemBody("b wrote this")}, a.PublicKey())
	if err := b.sendPanelCells(ch, anchorID, []panel.Cell{forged}); err != nil {
		t.Fatal(err)
	}
	// 2. a's own cell, re-pointed at another channel and another guild: a
	// genuine signature, but over somewhere else.
	other := panel.Cell{Panel: anchorID, Author: a.PublicKey(), Slot: 17, Rev: 1, Kind: panel.KindItem, At: time.Now().UnixMilli(), Body: itemBody("replayed")}
	otherChan := other
	otherChan.Sig = a.id.Sign(panel.SigningBytes(gid, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", other))
	otherGuild := other
	otherGuild.Slot = 18
	otherGuild.Sig = a.id.Sign(panel.SigningBytes("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ch, otherGuild))
	if err := a.sendPanelCells(ch, anchorID, []panel.Cell{otherChan, otherGuild}); err != nil {
		t.Fatal(err)
	}
	// 3. An unsigned frame from a listed writer.
	signed17, _ := a.signPanelCell(gid, ch, panel.Cell{Panel: anchorID, Slot: 19, Kind: panel.KindItem, Body: itemBody("unsigned frame")})
	raw, _ := json.Marshal(panelFrame{C: []panel.Cell{signed17}})
	unsigned, _ := domain.NewMessage(ch, a.PublicKey(), string(raw))
	unsigned.Kind, unsigned.ReplyTo = panelCellKind, anchorID
	frame, _ := json.Marshal(unsigned)
	publishRaw(t, a, gid, ch, frame)
	// 4. A config rolled back: b carries the owner's first config after a
	// second one is out.
	if _, err := owner.writePanelCell(ch, anchorID, panel.SlotConfig, panel.KindConfig, confBody(t, false, a, b)); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, owner.PublicKey(), 0, 2, "second config never arrived")
	}
	if err := b.sendPanelCells(ch, anchorID, []panel.Cell{conf1}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	for i, s := range svcs {
		if c, _ := cellOn(s, anchorID, a.PublicKey(), 16); c.Rev != 1 || !bytes.Equal(c.Sig, aItem.Sig) {
			t.Errorf("node %d: the forged edit replaced a's item (rev %d)", i, c.Rev)
		}
		for _, slot := range []uint16{17, 18} {
			if _, ok := cellOn(s, anchorID, a.PublicKey(), slot); ok {
				t.Errorf("node %d: a cell signed for another channel or guild was stored in slot %d", i, slot)
			}
		}
		if i != 1 { // a applies its own frame; every other node refuses it unsigned
			if _, ok := cellOn(s, anchorID, a.PublicKey(), 19); ok {
				t.Errorf("node %d: an unsigned frame's cell was stored", i)
			}
		}
		if c, _ := cellOn(s, anchorID, owner.PublicKey(), 0); c.Rev != 2 {
			t.Errorf("node %d: the config was rolled back to rev %d", i, c.Rev)
		}
	}

	// 5. The same forged edit inside a history-sync answer is refused; an
	// honest cell beside it is taken.
	honest, _ := a.signPanelCell(gid, ch, panel.Cell{Panel: anchorID, Slot: 20, Kind: panel.KindItem, Body: itemBody("came by sync")})
	ask := hostileAnswer(t, b, gid, []panel.Cell{forged, honest})
	owner.requestSync.Store(&ask)
	_ = owner.syncGuildFromPeerOnce(gid, b.host.PeerID())
	owner.requestSync.Store(nil)
	if c, _ := cellOn(owner, anchorID, a.PublicKey(), 16); c.Rev != 1 {
		t.Error("the forged edit was taken from a sync answer")
	}
	if _, ok := cellOn(owner, anchorID, a.PublicKey(), 20); !ok {
		t.Error("an honest cell in the same sync answer was not taken")
	}

	// 6. An unlisted author's cell is not stored; listed, it arrives by sync.
	c3 := svcs[2] // b is listed now; use a fresh unlisted key: the owner unlists b first
	if _, err := owner.writePanelCell(ch, anchorID, panel.SlotConfig, panel.KindConfig, confBody(t, false, a)); err != nil {
		t.Fatal(err)
	}
	waitCell(t, c3, anchorID, owner.PublicKey(), 0, 3, "third config never reached b")
	waitCell(t, a, anchorID, owner.PublicKey(), 0, 3, "third config never reached a")
	if _, err := b.writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody("b while unlisted")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if _, ok := cellOn(a, anchorID, b.PublicKey(), 16); ok {
		t.Fatal("an unlisted author's cell was stored")
	}
	if _, err := owner.writePanelCell(ch, anchorID, panel.SlotConfig, panel.KindConfig, confBody(t, false, a, b)); err != nil {
		t.Fatal(err)
	}
	waitCell(t, a, anchorID, owner.PublicKey(), 0, 4, "fourth config never reached a")
	if _, ok := cellOn(a, anchorID, b.PublicKey(), 16); ok {
		t.Fatal("setup: a holds b's cell before any sync")
	}
	if err := a.host.Connect(ctx, b.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a, gid, b)
	if _, ok := cellOn(a, anchorID, b.PublicKey(), 16); !ok {
		t.Fatal("b's cell, once listed, did not arrive by sync")
	}

	// 7. Cells ahead of their anchor wait for it, then apply.
	early, _ := domain.NewMessage(ch, owner.PublicKey(), panelAnchorText)
	early.Name = owner.DisplayName()
	early.Sig = owner.signMessage(early)
	cfgEarly, _ := owner.signPanelCell(gid, ch, panel.Cell{Panel: early.ID, Slot: 0, Kind: panel.KindConfig, Body: confBody(t, false)})
	itEarly, _ := owner.signPanelCell(gid, ch, panel.Cell{Panel: early.ID, Slot: 16, Kind: panel.KindItem, Body: itemBody("before the anchor")})
	fraw, _ := json.Marshal(panelFrame{C: []panel.Cell{cfgEarly, itEarly}})
	fm, _ := domain.NewMessage(ch, owner.PublicKey(), string(fraw))
	fm.Name, fm.Kind, fm.ReplyTo = owner.DisplayName(), panelCellKind, early.ID
	fm.Sig = owner.signMessage(fm)
	fb, _ := json.Marshal(fm)
	publishRaw(t, owner, gid, ch, fb)
	time.Sleep(time.Second)
	if _, ok := cellOn(a, early.ID, owner.PublicKey(), 16); ok {
		t.Fatal("a cell was stored before its anchor")
	}
	eb, _ := json.Marshal(early)
	publishRaw(t, owner, gid, ch, eb)
	waitCell(t, a, early.ID, owner.PublicKey(), 16, 1, "a cell held for its anchor never applied")
	if got := titles(t, a, ch, early.ID); got != "before the anchor" {
		t.Fatalf("early panel shows %q", got)
	}

	// 8. Ten thousand junk frames from one leaf: dropped unread past the
	// limit, and nothing changes.
	before, _ := owner.store.PanelCells(anchorID, nil, 0, 0)
	owner.panelStats.mu.Lock()
	lim0 := owner.panelStats.limited
	owner.panelStats.mu.Unlock()
	junk := make([]panel.Cell, panel.MaxCellsFrame)
	for i := range junk {
		junk[i] = forgeFor(b, gid, ch, panel.Cell{Panel: anchorID, Slot: uint16(16 + i%8), Rev: uint64(1000 + i), Kind: panel.KindItem, At: 1, Body: itemBody("junk")}, a.PublicKey())
	}
	jraw, _ := json.Marshal(panelFrame{C: junk})
	start := time.Now()
	for i := 0; i < 10000; i++ {
		m, _ := domain.NewMessage(ch, b.PublicKey(), string(jraw))
		m.Name, m.Kind, m.ReplyTo = b.DisplayName(), panelCellKind, anchorID
		m.Sig = b.signMessage(m)
		owner.deliverMessageAs(gid, m, b.PublicKey(), b.PublicKey(), false, false)
	}
	took := time.Since(start)
	after, _ := owner.store.PanelCells(anchorID, nil, 0, 0)
	if len(after) != len(before) {
		t.Fatalf("junk changed the panel: %d cells, was %d", len(after), len(before))
	}
	for i := range after {
		if !bytes.Equal(after[i].Sig, before[i].Sig) {
			t.Fatal("junk replaced a cell")
		}
	}
	owner.panelStats.mu.Lock()
	limited := owner.panelStats.limited - lim0
	owner.panelStats.mu.Unlock()
	// The flood can begin part of the way through a window b's earlier frames
	// opened, and so end in one more window than its own length spans.
	windows := int(took/panelRecvWindow) + 2
	if read := 10000 - limited; read > windows*panelRecvFrames {
		t.Fatalf("%d junk frames were read in %v; the limit allows %d", read, took, windows*panelRecvFrames)
	}
	t.Logf("10,000 junk frames in %v: %d dropped unread", took, limited)
}

// Authority at render: concurrent writers, removals by the owner and by a
// moderator who is then demoted, bot marks, unlisting, and a late joiner who
// computes the same view.
func TestPanelAuthorityAtRender(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch, anchorID := panelGuild(t, ctx, 3)
	owner, a, b := svcs[0], svcs[1], svcs[2]

	if _, err := owner.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false, a, b)); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitCell(t, s, anchorID, owner.PublicKey(), 0, 1, "config never arrived")
	}

	// Two members writing at once both appear everywhere.
	var wg sync.WaitGroup
	for _, w := range []struct {
		s     *Service
		title string
	}{{a, "a1"}, {b, "b1"}} {
		wg.Add(1)
		go func(s *Service, title string) {
			defer wg.Done()
			if _, err := s.writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody(title)); err != nil {
				t.Error(err)
			}
		}(w.s, w.title)
	}
	wg.Wait()
	waitTitles(t, svcs, ch, anchorID, "a1|b1", "concurrent writes")

	// The owner removes a's item: hidden on every node.
	if _, err := owner.writePanelCell(ch, anchorID, 1, panel.KindRm, rmBody(panel.Removal{A: a.PublicKey(), S: 16, R: 1})); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, anchorID, "b1", "owner's removal")

	// b, made a moderator, removes a's second item; demoted, the removal
	// lapses on every node with no further panel message.
	if _, err := a.writePanelCell(ch, anchorID, 17, panel.KindItem, itemBody("a2")); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, anchorID, "a2|b1", "a's second item")
	role, err := owner.UpsertRole(gid, "", "Mods", "#3366cc", PermManageMessages, 3)
	if err != nil {
		t.Fatal(err)
	}
	bFpr := b.id.Fingerprint()
	if err := owner.AssignRole(gid, bFpr, role, true); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return s.memberHasPerm(gid, bFpr, PermManageMessages) }, "b never became a moderator")
	}
	if _, err := b.writePanelCell(ch, anchorID, 1, panel.KindRm, rmBody(panel.Removal{A: a.PublicKey(), S: 17, R: 1})); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, anchorID, "b1", "moderator's removal")
	if err := owner.AssignRole(gid, bFpr, role, false); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, anchorID, "a2|b1", "a demoted moderator's removal lapses")

	// b, a moderator again and now a marked bot: held to its roles as a
	// person is (§7). Its removal is honoured on every node, its anchor is a
	// panel, and its own device holds back a pin or delete of the owner's
	// anchor while older builds would refuse it (§10).
	if err := owner.AssignRole(gid, bFpr, role, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.MarkBot(gid, bFpr, true); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool {
			return s.IsMarkedBot(gid, bFpr) && s.memberHasPerm(gid, bFpr, PermManageMessages)
		}, "the bot mark and role never converged")
	}
	if _, err := b.writePanelCell(ch, anchorID, 1, panel.KindRm, rmBody(panel.Removal{A: a.PublicKey(), S: 17, R: 1})); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, anchorID, "b1", "a moderator bot's removal")
	if err := b.PinMessage(ch, anchorID); !errors.Is(err, errBotPanelSkew) {
		t.Fatalf("a bot's pin of the owner's anchor: %v", err)
	}
	if err := b.DeleteMessage(ch, anchorID); !errors.Is(err, errBotPanelSkew) {
		t.Fatalf("a bot's delete of the owner's anchor: %v", err)
	}
	botAnchor, err := b.SendMessage(ch, panelAnchorText, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{owner, a} {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok, _ := s.PanelView(ch, botAnchor.ID); return ok }, "a bot's anchor is not a panel")
	}
	for i, s := range []*Service{owner, a} {
		row, _, _ := s.store.MessageByID(anchorID)
		if row.Deleted || row.Pinned {
			t.Errorf("node %d: the owner's anchor changed (deleted=%v pinned=%v)", i, row.Deleted, row.Pinned)
		}
	}

	// Unlisting hides an author's items everywhere.
	if _, err := owner.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false, b)); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, svcs, ch, anchorID, "b1", "unlisting a")

	// A node that joins now and syncs from an ordinary member computes the
	// same view as the nodes that watched it live.
	code, err := owner.InviteCode(gid)
	if err != nil {
		t.Fatal(err)
	}
	d := startService(t, ctx)
	if _, err := d.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 60*time.Second, 4, owner, a, b, d)
	if err := d.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 60*time.Second, func() bool {
		_ = d.syncGuildFromPeer(gid, a.host.PeerID())
		return titles(t, d, ch, anchorID) == "b1" && d.IsMarkedBot(gid, bFpr)
	}, "the late joiner never caught up from a")
	// A panel stands while its owner does: banned, its owner's panel is drawn
	// as its anchor text on every node.
	aAnchor, err := a.SendMessage(ch, panelAnchorText, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{owner, b} {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok, _ := s.PanelView(ch, aAnchor.ID); return ok }, "a's panel never stood")
	}
	if err := owner.BanMember(gid, a.id.Fingerprint(), "test"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{owner, b, d} {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok, _ := s.PanelView(ch, aAnchor.ID); return !ok }, "a banned owner's panel still stands")
	}
	want, _, _ := b.PanelView(ch, anchorID)
	got, _, _ := d.PanelView(ch, anchorID)
	wj, _ := json.Marshal(want)
	gj, _ := json.Marshal(got)
	if !bytes.Equal(wj, gj) {
		t.Fatalf("the late joiner's view differs:\n live %s\n late %s", wj, gj)
	}
}

// A fork (DESIGN §7.5): concurrent commits split the group, and frames sent
// on one branch are unreadable on the other, for good, once the losing branch
// is re-welcomed. Cells written on both branches, an item each, a config each
// (the same account on two devices, so the same register at the same
// revision) and a removal, must still converge everywhere. They do because
// every author keeps its own cells, a re-welcome keeps the store, and the
// digest sync of §6.3 moves whatever one side holds that the other lacks.
func TestPanelCellsSurviveAFork(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, ch, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	gid := theGuild(t, desk).ID
	groupID := theGuild(t, desk).GroupID
	var friends []*Service
	for i := 0; i < 2; i++ {
		f := startServiceOn(t, ctx, t.TempDir(), boot)
		code, err := desk.InviteCode(gid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.JoinViaInvite(code); err != nil {
			t.Fatal(err)
		}
		friends = append(friends, f)
	}
	waitUntil(t, 30*time.Second, func() bool { n, _ := desk.MemberCount(gid); return n == 4 }, "the friends never joined")
	if err := friends[1].host.Connect(ctx, phone.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	all := []*Service{desk, phone, friends[0], friends[1]}
	deliverAll(t, desk, ch, "warmup", 60*time.Second, phone, friends[0], friends[1])

	m, err := desk.SendMessage(ch, panelAnchorText, "", "")
	if err != nil {
		t.Fatal(err)
	}
	anchorID := m.ID
	if _, err := desk.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false, friends[0], friends[1])); err != nil {
		t.Fatal(err)
	}
	if _, err := friends[0].writePanelCell(ch, anchorID, 17, panel.KindItem, itemBody("before the fork")); err != nil {
		t.Fatal(err)
	}
	waitTitles(t, all, ch, anchorID, "before the fork", "setup")
	time.Sleep(12 * time.Second) // let the connect tails settle, as TestForkedGuildConverges does
	// And past any membership commit still on its way: the fork below is made
	// by losing commits on two nodes, and a late commit of the friends' joins
	// landing after that (a loaded machine stretches the tails past twelve
	// seconds) moved a node onto the other branch or healed the split before
	// the test had made it. Every node on one epoch, holding it for three
	// seconds, is what settled means.
	sameEpoch := func() bool {
		want, err := desk.mls.Epoch(ctx, groupID)
		if err != nil {
			return false
		}
		for _, s := range all[1:] {
			if e, err := s.mls.Epoch(ctx, groupID); err != nil || e != want {
				return false
			}
		}
		return true
	}
	waitUntil(t, 90*time.Second, func() bool {
		if !sameEpoch() {
			return false
		}
		time.Sleep(3 * time.Second)
		return sameEpoch()
	}, "the four nodes never settled on one epoch before the fork")

	loseOneCommit(t, ctx, desk, gid)
	loseOneCommit(t, ctx, phone, gid)
	loseOneCommit(t, ctx, phone, gid)
	if err := friends[0].syncGuildFromPeer(gid, desk.host.PeerID()); err != nil {
		t.Fatal(err)
	}
	if err := friends[1].syncGuildFromPeer(gid, phone.host.PeerID()); err != nil {
		t.Fatal(err)
	}
	probe, _ := desk.mls.Encrypt(ctx, groupID, []byte("fork probe"))
	if _, err := phone.mls.Decrypt(ctx, groupID, probe); err == nil {
		t.Fatal("not a fork: the phone reads the desk's branch")
	}

	// Writes on both branches, sent live into the split.
	if _, err := friends[0].writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody("desk branch")); err != nil {
		t.Fatal(err)
	}
	if _, err := friends[1].writePanelCell(ch, anchorID, 16, panel.KindItem, itemBody("phone branch")); err != nil {
		t.Fatal(err)
	}
	dc, err := desk.writePanelCell(ch, anchorID, 0, panel.KindConfig, confBody(t, false, friends[0], friends[1]))
	if err != nil {
		t.Fatal(err)
	}
	pc, err := phone.writePanelCell(ch, anchorID, 0, panel.KindConfig, []byte(`{"title":"Renamed on the phone","allow":`+allowJSON(friends...)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if dc.Rev != pc.Rev {
		t.Logf("config revisions differ across branches: %d and %d", dc.Rev, pc.Rev)
	}
	if _, err := phone.writePanelCell(ch, anchorID, 1, panel.KindRm, rmBody(panel.Removal{A: friends[0].PublicKey(), S: 17, R: 1})); err != nil {
		t.Fatal(err)
	}

	// The group heals by re-welcome; the cells converge by sync.
	waitUntil(t, 120*time.Second, func() bool {
		want, err := desk.mls.Epoch(ctx, groupID)
		if err != nil {
			return false
		}
		for _, s := range all[1:] {
			if e, err := s.mls.Epoch(ctx, groupID); err != nil || e != want {
				return false
			}
		}
		return true
	}, "the branches never converged on one epoch")
	converged := func() bool {
		for _, s := range all {
			for _, o := range all {
				if s != o {
					_ = s.syncGuildFromPeer(gid, o.host.PeerID())
				}
			}
		}
		ref := ""
		for i, s := range all {
			v, ok, err := s.PanelView(ch, anchorID)
			if err != nil || !ok {
				return false
			}
			j, _ := json.Marshal(v)
			if i == 0 {
				ref = string(j)
			} else if string(j) != ref {
				return false
			}
		}
		return titles(t, desk, ch, anchorID) == "desk branch|phone branch"
	}
	waitUntil(t, 120*time.Second, converged, "panel cells written on two branches never converged: desk shows "+titles(t, desk, ch, anchorID))
	v, _, _ := friends[1].PanelView(ch, anchorID)
	t.Logf("converged after the fork: %q, title %q", titles(t, friends[1], ch, anchorID), v.Title)
}

func allowJSON(svcs ...*Service) string {
	var a []panel.Allow
	for _, s := range svcs {
		a = append(a, panel.Allow{A: s.PublicKey(), N: 8})
	}
	b, _ := json.Marshal(a)
	return string(b)
}
