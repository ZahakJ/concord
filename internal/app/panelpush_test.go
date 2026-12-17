package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/panel"
)

func intp(n int) *int              { return &n }
func f64p(f float64) *float64      { return &f }
func raw(s string) json.RawMessage { return json.RawMessage(s) }

func widgetOf(p PanelInfo, id string) (PanelWidgetInfo, bool) {
	for _, w := range p.Widgets {
		if w.W.ID == id {
			return w, true
		}
	}
	return PanelWidgetInfo{}, false
}

// Phase 2 (§11, §15 slices 8 and 9): the owner configures widgets, the owner
// and a listed bot push data, and a peer draws it; pushes are bound by the
// floor, keep no versions, go to no mailbox and add nothing to
// applied_actions; a member who was not there gets the newest window by sync.
func TestPanelPushVolatile(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 3)
	owner, bot, peer := svcs[0], svcs[1], svcs[2]

	id, err := owner.PanelCreate(ch, "Ops")
	if err != nil {
		t.Fatal(err)
	}
	ws := []panel.Widget{
		{ID: "load", T: "num", Title: "Load", Src: []int{0, 16}, Unit: "%", Dec: intp(1), Th: []float64{70, 90}, Span: 3},
		{ID: "cpu", T: "series", Title: "CPU", Src: []int{1, 16}, Unit: "%", Min: f64p(0), Max: f64p(100), Span: 6},
		{ID: "disk", T: "gauge", Title: "Disk", Src: []int{1, 17}, Min: f64p(0), Max: f64p(100), Span: 3},
		{ID: "svc", T: "table", Title: "Services", Src: []int{0, 17}, Cols: []string{"Service", "State", "p50"}, Span: 6},
		{ID: "work", T: "list", Title: "Work", Span: 6},
	}
	if err := owner.PanelConfigure(ch, id, PanelSettings{Title: "Ops", Writers: []PanelWriter{{Fingerprint: bot.id.Fingerprint(), Slots: 8, Name: "bot"}}, Widgets: &ws}); err != nil {
		t.Fatal(err)
	}
	// A widget receivers would drop is refused here.
	bad := []panel.Widget{{ID: "x", T: "num"}}
	if err := owner.PanelConfigure(ch, id, PanelSettings{Title: "Ops", Widgets: &bad}); err == nil {
		t.Fatal("a data widget without a src was configured")
	}
	waitUntil(t, 30*time.Second, func() bool { p, _ := bot.Panel(ch, id); return p.CanWrite && len(p.Widgets) == 5 }, "the bot was never listed")

	// The settings sheet rewrites without widgets: they are kept.
	if err := owner.PanelConfigure(ch, id, PanelSettings{Title: "Ops", Writers: []PanelWriter{{Fingerprint: bot.id.Fingerprint(), Slots: 8, Name: "bot"}}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := owner.Panel(ch, id); len(p.Widgets) != 5 {
		t.Fatalf("a rewrite without widgets left %d", len(p.Widgets))
	}

	// Refusals, before anything is stored.
	if err := peer.PanelPush(ch, id, 16, "num", raw(`{"v":1}`)); !errors.Is(err, errPanelNoWrite) {
		t.Fatalf("an unlisted member's push: %v", err)
	}
	if err := owner.PanelPush(ch, id, 16, "item", raw(`{"t":"x"}`)); !errors.Is(err, errPanelDataKind) {
		t.Fatalf("an item by PanelPush: %v", err)
	}
	if err := owner.PanelPush(ch, id, 16, "num", raw(`{"v":"high"}`)); !errors.Is(err, errPanelBadData) {
		t.Fatalf("a malformed num: %v", err)
	}
	if err := owner.PanelPush(ch, id, 17, "table", raw(`{"append":[1,2]}`)); !errors.Is(err, errPanelBadData) {
		t.Fatalf("an append to a table: %v", err)
	}

	// The settings frames have left before counting starts.
	waitUntil(t, 30*time.Second, func() bool {
		owner.panelOut.mu.Lock()
		defer owner.panelOut.mu.Unlock()
		q := owner.panelOut.queues[ch]
		return q == nil || (!q.running && len(q.cells) == 0)
	}, "the owner's queue never drained")
	appliedBefore, _ := owner.store.AppliedActionCount()
	depBefore := owner.depositsQueued.Load()
	peer.panelStats.mu.Lock()
	storedBefore := peer.panelStats.stored
	peer.panelStats.mu.Unlock()

	// A thousand pushes as fast as the core takes them.
	for i := 1; i <= 1000; i++ {
		if err := owner.PanelPush(ch, id, 16, "num", raw(fmt.Sprintf(`{"v":%d,"s":"push %d"}`, i, i))); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	if err := owner.PanelPush(ch, id, 17, "table", raw(`{"rows":[["api","ok","12 ms"],["mesh","warn","80 ms"]]}`)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for i := 0; i < 30; i++ {
		if err := bot.PanelPush(ch, id, 16, "series", raw(fmt.Sprintf(`{"append":[%d,%d],"dt":15}`, now-int64(29-i)*15, 40+i))); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if err := bot.PanelPush(ch, id, 17, "gauge", raw(`{"v":63}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.PanelAddItem(ch, id, panel.Item{T: "Rotate keys", St: "building"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		p, _ := peer.Panel(ch, id)
		load, _ := widgetOf(p, "load")
		cpu, _ := widgetOf(p, "cpu")
		disk, _ := widgetOf(p, "disk")
		svc, _ := widgetOf(p, "svc")
		work, _ := widgetOf(p, "work")
		return load.Num != nil && load.Num.V == 1000 && cpu.Series != nil && len(cpu.Series.V) == 30 &&
			disk.Gauge != nil && svc.Table != nil && len(work.Items) == 1
	}, "the pushes never reached the peer")
	p, _ := peer.Panel(ch, id)
	if load, _ := widgetOf(p, "load"); load.Level != "bad" || load.Num.S != "push 1000" || load.State != "ok" {
		t.Errorf("load %+v", load)
	}
	if cpu, _ := widgetOf(p, "cpu"); *cpu.Series.V[29] != 69 || cpu.Series.Dt != 15 {
		t.Errorf("cpu %+v", cpu.Series)
	}

	// The floor: a thousand pushes to one register in well under five
	// seconds left as at most a couple of frames.
	peer.panelStats.mu.Lock()
	stored := peer.panelStats.stored - storedBefore
	peer.panelStats.mu.Unlock()
	if stored > 10 {
		t.Errorf("the peer stored %d cells; the floor let pushes through", stored)
	}
	t.Logf("1000 num pushes + 1 table + 30 appends + 1 gauge + 1 item: the peer stored %d cells", stored)

	// One row, no version, no mailbox deposit, nothing in applied_actions.
	rows, versions, _ := owner.store.PanelRowCounts(id)
	if rows != 6 || versions != 0 {
		t.Errorf("owner holds %d rows, %d versions", rows, versions)
	}
	if after, _ := owner.store.AppliedActionCount(); after != appliedBefore {
		t.Errorf("applied_actions grew from %d to %d", appliedBefore, after)
	}
	if d := owner.depositsQueued.Load() - depBefore; d != 0 {
		t.Errorf("%d data frames went to mailboxes", d)
	}

	// A member who was not there gets the newest values by sync.
	code, err := owner.InviteCode(gid)
	if err != nil {
		t.Fatal(err)
	}
	late := startService(t, ctx)
	if _, err := late.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 90*time.Second, func() bool {
		p, err := late.Panel(ch, id)
		if err != nil {
			return false
		}
		load, _ := widgetOf(p, "load")
		cpu, _ := widgetOf(p, "cpu")
		return load.Num != nil && load.Num.V == 1000 && cpu.Series != nil && len(cpu.Series.V) == 30
	}, "a late member never synced the newest data")
}

// The append form keeps the window: points land at their step, skipped steps
// are gaps, the oldest go past 240, a point older than the window is refused,
// and a silence longer than the window starts a new one.
func TestPanelPushAppend(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, _, ch := guildOf(t, ctx, 1)
	s := svcs[0]
	id, err := s.PanelCreate(ch, "Series")
	if err != nil {
		t.Fatal(err)
	}
	ws := []panel.Widget{{ID: "s", T: "series", Src: []int{0, 16}}}
	if err := s.PanelConfigure(ch, id, PanelSettings{Title: "Series", Widgets: &ws}); err != nil {
		t.Fatal(err)
	}
	win := func() panel.Series {
		c, ok, _ := s.store.PanelCell(id, s.PublicKey(), 16)
		if !ok {
			t.Fatal("no window held")
		}
		w, ok := panel.ParseSeries(c.Body)
		if !ok {
			t.Fatalf("window %s", c.Body)
		}
		return w
	}
	push := func(t0 int64, v string) error {
		return s.PanelPush(ch, id, 16, "series", raw(fmt.Sprintf(`{"append":[%d,%s],"dt":10}`, t0, v)))
	}
	const base = 1765700000
	if err := push(base, "1"); err != nil {
		t.Fatal(err)
	}
	_ = push(base+10, "2")
	_ = push(base+41, "5") // steps 3 and 4: step 2 is a gap
	_ = push(base+12, "9") // late, into step 1
	w := win()
	if w.T0 != base || w.Dt != 10 || len(w.V) != 5 || *w.V[1] != 9 || w.V[2] != nil || w.V[3] != nil || *w.V[4] != 5 {
		t.Fatalf("window %+v", w)
	}
	if err := push(base-100, "0"); !errors.Is(err, errPanelAppendPast) {
		t.Fatalf("a point before the window: %v", err)
	}
	for i := 5; i < 300; i++ {
		if err := push(base+int64(i)*10, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	w = win()
	if len(w.V) != 240 || w.T0 != base+60*10 || *w.V[239] != 299 {
		t.Fatalf("after 300 steps: t0 %d, %d points, last %v", w.T0, len(w.V), *w.V[len(w.V)-1])
	}
	if err := push(base+10_000_000, "7"); err != nil {
		t.Fatal(err)
	}
	if w = win(); w.T0 != base+10_000_000 || len(w.V) != 1 {
		t.Fatalf("after a long silence: %+v", w)
	}
	// A whole window replaces it.
	if err := s.PanelPush(ch, id, 16, "series", raw(`{"t0":5,"dt":60,"v":[1,2,null]}`)); err != nil {
		t.Fatal(err)
	}
	if w = win(); w.T0 != 5 || w.Dt != 60 || len(w.V) != 3 {
		t.Fatalf("a whole window: %+v", w)
	}
}

// Frames never mix the lanes: a data frame is not deposited and an item
// frame is.
func TestPanelFramesKeepTheirLane(t *testing.T) {
	k := keyOfSeed(5)
	mk := func(slot uint16, kind string) panel.Cell {
		return panel.Cell{Panel: "p1", Author: k, Slot: slot, Rev: 1, Kind: kind, Body: []byte(`{"v":1}`), Sig: make([]byte, 64)}
	}
	q := []panel.Cell{mk(16, "num"), mk(17, "series"), mk(18, "item"), mk(19, "gauge")}
	var frames [][]panel.Cell
	for len(q) > 0 {
		var f []panel.Cell
		f, q = nextPanelFrame(q)
		frames = append(frames, f)
	}
	if len(frames) != 2 || len(frames[0]) != 3 || len(frames[1]) != 1 || frames[1][0].Kind != "item" {
		t.Fatalf("frames %v", frames)
	}
	for i, f := range frames {
		raw, _ := json.Marshal(panelFrame{C: f})
		if got, want := panelFrameIsData(string(raw)), i == 0; got != want {
			t.Errorf("frame %d: data %v, want %v", i, got, want)
		}
	}
	if panelFrameIsData(`{"c":[]}`) || panelFrameIsData(`junk`) {
		t.Error("an empty or junk frame counted as data")
	}
}

func keyOfSeed(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b
	}
	return k
}
