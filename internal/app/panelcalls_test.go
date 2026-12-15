package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/panel"
)

// Slice 6: the calls. The sender refuses what receivers would; a hundred
// items added one call at a time land on a peer inside every receiver's
// limit; removal names (author, slot); the last revision is an error.
func TestPanelCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 3)
	owner, a, b := svcs[0], svcs[1], svcs[2]

	id, err := owner.PanelCreate(ch, "Workshop")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { p, err := s.Panel(ch, id); return err == nil && p.Title == "Workshop" }, "the new panel never arrived")
	}
	// Not listed: refused here, before anything is sent.
	if _, err := a.PanelAddItem(ch, id, panel.Item{T: "uninvited", St: "asked"}); !errors.Is(err, errPanelNoWrite) {
		t.Fatalf("an unlisted writer's add: %v", err)
	}
	if err := a.PanelConfigure(ch, id, PanelSettings{Title: "mine now"}); !errors.Is(err, errPanelNotOwner) {
		t.Fatalf("a non-owner configured the panel: %v", err)
	}
	if err := owner.PanelConfigure(ch, id, PanelSettings{Title: "Workshop", Writers: []PanelWriter{{Fingerprint: a.id.Fingerprint(), Slots: 128, Name: "Jabir"}}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { p, _ := a.Panel(ch, id); return p.CanWrite }, "a was never listed")
	if _, err := a.PanelAddItem(ch, id, panel.Item{T: ""}); !errors.Is(err, errPanelBadItem) {
		t.Fatalf("an item without a title: %v", err)
	}

	// A hundred adds, one call each, as a bot filling a tracker does.
	start := time.Now()
	for i := 0; i < 100; i++ {
		slot, err := a.PanelAddItem(ch, id, panel.Item{T: fmt.Sprintf("item %03d", i), St: panel.Statuses[i%4], Ord: int64(i)})
		if err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
		if slot != 16+i {
			t.Fatalf("add %d went to slot %d", i, slot)
		}
	}
	waitUntil(t, 60*time.Second, func() bool { p, _ := b.Panel(ch, id); return len(p.Items) == 100 }, "a hundred items never landed on b")
	t.Logf("100 items added and landed on a peer in %v", time.Since(start))
	b.panelStats.mu.Lock()
	limited := b.panelStats.limited
	b.panelStats.mu.Unlock()
	if limited != 0 {
		t.Errorf("b's receive limit dropped %d of a's frames", limited)
	}

	// Update and clear an own item; another's slot is not one's own.
	if err := a.PanelUpdateItem(ch, id, 16, panel.Item{T: "item 000", St: "shipped"}); err != nil {
		t.Fatal(err)
	}
	if err := a.PanelUpdateItem(ch, id, 17, panel.Item{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		p, _ := b.Panel(ch, id)
		return len(p.Items) == 99 && p.Items[0].Item.St == "shipped"
	}, "an update and a clear never landed")

	// Removal by (author, slot), from the owner; a member without the right
	// is refused before sending.
	p, _ := owner.Panel(ch, id)
	victim := p.Items[1]
	if err := b.PanelRemoveItem(ch, id, victim.Author, victim.Slot); !errors.Is(err, errPanelNoRemove) {
		t.Fatalf("a member removed an item: %v", err)
	}
	if err := owner.PanelRemoveItem(ch, id, victim.AuthorFpr, victim.Slot); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { p, _ := b.Panel(ch, id); return len(p.Items) == 98 }, "the owner's removal never landed")

	// The last revision is an error, not a wrap to zero.
	gidOf, _ := a.panelGuildOf(ch)
	top := panel.Cell{Panel: id, Author: a.PublicKey(), Slot: 200, Rev: ^uint64(0), Kind: panel.KindItem, Body: itemBody("top")}
	top.Sig = a.id.Sign(panel.SigningBytes(gidOf, ch, top))
	if ok, err := a.admitPanelCell(gidOf, ch, top, true); err != nil || !ok {
		t.Fatalf("setup: %v %v", ok, err)
	}
	if err := a.PanelUpdateItem(ch, id, 200, panel.Item{T: "after the top"}); !errors.Is(err, errPanelMaxRev) {
		t.Fatalf("a write past the last revision: %v", err)
	}
	_ = gid

	// Two adds at once take two slots: neither caller is told a slot the
	// other wrote.
	slots := make(chan int, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			slot, err := a.PanelAddItem(ch, id, panel.Item{T: fmt.Sprintf("at once %d", i), St: "asked"})
			if err != nil {
				slot = -1
			}
			slots <- slot
		}(i)
	}
	seen := map[int]bool{}
	for i := 0; i < 8; i++ {
		slot := <-slots
		if slot < 0 || seen[slot] {
			t.Fatalf("concurrent adds: slot %d failed or was given twice", slot)
		}
		seen[slot] = true
	}

	// A full queue refuses the write before it is kept: the error is true,
	// and nothing is stored here for sync to spread behind the caller's back.
	waitUntil(t, 60*time.Second, func() bool {
		a.panelOut.mu.Lock()
		defer a.panelOut.mu.Unlock()
		q := a.panelOut.queues[ch]
		return q == nil || (len(q.cells) == 0 && !q.running)
	}, "a's queue never drained")
	filler := &panelQueue{running: true}
	other := make([]byte, 32)
	for i := 0; i < panelQueueMax; i++ {
		filler.cells = append(filler.cells, panel.Cell{Panel: "filler", Author: other, Slot: uint16(16 + i), Rev: 1})
	}
	a.panelOut.mu.Lock()
	a.panelOut.queues[ch] = filler
	a.panelOut.mu.Unlock()
	before, _ := a.store.PanelCells(id, nil, 0, 0)
	if _, err := a.PanelAddItem(ch, id, panel.Item{T: "one too many", St: "asked"}); !errors.Is(err, errPanelBusy) {
		t.Fatalf("an add with the queue full: %v", err)
	}
	if err := a.PanelUpdateItem(ch, id, 16, panel.Item{T: "refused rewrite", St: "asked"}); !errors.Is(err, errPanelBusy) {
		t.Fatalf("an update with the queue full: %v", err)
	}
	after, _ := a.store.PanelCells(id, nil, 0, 0)
	if len(after) != len(before) {
		t.Fatalf("a refused add was stored: %d cells, then %d", len(before), len(after))
	}
	for i := range after {
		if after[i].Rev != before[i].Rev {
			t.Fatalf("a refused write moved slot %d to revision %d", after[i].Slot, after[i].Rev)
		}
	}
	a.panelOut.mu.Lock()
	delete(a.panelOut.queues, ch)
	a.panelOut.mu.Unlock()

	// The anchor is judged where it is, whatever channel the caller names;
	// and the moderator's broom leaves a panel standing.
	if !owner.IsPanelAnchor(ch, id) || !owner.IsPanelAnchor("no-such-channel", id) {
		t.Fatal("IsPanelAnchor followed the caller's channel, not the row's")
	}
	if _, err := owner.SendMessage(ch, "chatter", "", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := owner.PurgeMessages(ch, 20); err != nil || n == 0 {
		t.Fatalf("purge: %d, %v", n, err)
	}
	if m, ok, _ := owner.store.MessageByID(id); !ok || m.Deleted {
		t.Fatal("the purge removed the panel's anchor")
	}
	if p, err := owner.Panel(ch, id); err != nil || len(p.Items) == 0 {
		t.Fatalf("the purge took the panel's cells: %v", err)
	}
}

// The sender's queue: writes to one register coalesce, and a full queue is
// an error, never a silent drop.
func TestPanelSendQueueBound(t *testing.T) {
	s := &Service{ctx: context.Background()}
	s.panelOut.queues = map[string]*panelQueue{"ch": {running: true}}
	key := make([]byte, 32)
	for i := 0; i < panelQueueMax; i++ {
		if err := s.enqueuePanelCell("ch", panel.Cell{Panel: "p", Author: key, Slot: uint16(16 + i%300), Rev: uint64(i + 1)}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	if n := len(s.panelOut.queues["ch"].cells); n != 300 {
		t.Fatalf("%d queued; writes to one register should coalesce to 300", n)
	}
	for i := 0; i < panelQueueMax-300; i++ {
		_ = s.enqueuePanelCell("ch", panel.Cell{Panel: "q", Author: key, Slot: uint16(16 + i), Rev: 1})
	}
	if err := s.enqueuePanelCell("ch", panel.Cell{Panel: "r", Author: key, Slot: 16, Rev: 1}); !errors.Is(err, errPanelBusy) {
		t.Fatalf("a full queue: %v", err)
	}
}
