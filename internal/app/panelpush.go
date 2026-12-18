package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/panel"
)

// Data widgets and the volatile lane, the calling side
// (docs/CHANNEL-PANELS.md §11).
//
// PanelPush writes a data cell to one of the caller's own registers. It is
// stored and drawn here at once; on the wire a register leaves at most once
// every panelDataFloor, the newest write winning, so a bot that pushes every
// second costs its peers one frame every five seconds and loses nothing that
// matters: each push is the whole value or the whole window.

const (
	// panelDataFloor is the sender's floor: one push per register per 5 s.
	panelDataFloor = 5 * time.Second
	// panelDataBudget bounds the data cells pushed to one panel a minute.
	panelDataBudget = 240 << 10
	panelDataWindow = time.Minute
	// panelAppendDt is a new window's step when an append names none.
	panelAppendDt = 15
)

var (
	errPanelDataKind   = errors.New("app: a push is of kind num, gauge, series or table")
	errPanelDataBudget = errors.New("app: this panel has had 240 KiB of data pushed in the last minute; push less often")
	errPanelAppend     = errors.New("app: an append is {\"append\":[t, v]}, t in unix seconds and v a number or null, and only to a series")
	errPanelAppendPast = errors.New("app: that point is older than the window held")
	errPanelSlotItem   = errors.New("app: that slot holds one of your items; push data to another slot")
	errPanelSlotData   = errors.New("app: that slot holds your data; put the item in another slot")
)

// panelData is the sender's floor and budget.
type panelData struct {
	mu     sync.Mutex
	last   map[panel.Key]time.Time // when the register last went to the queue
	wait   map[panel.Key]panel.Cell
	budget map[string][]dataSpend // panel id -> spend in the window
}

type dataSpend struct {
	at time.Time
	n  int
}

// spentLocked is what the panel's data cells that left in the last minute
// took, dropping older entries. The caller holds d.mu.
func (d *panelData) spentLocked(panelID string, now time.Time) int {
	if d.budget == nil {
		d.budget = map[string][]dataSpend{}
	}
	keep := d.budget[panelID][:0]
	total := 0
	for _, e := range d.budget[panelID] {
		if now.Sub(e.at) < panelDataWindow {
			keep = append(keep, e)
			total += e.n
		}
	}
	if len(keep) == 0 {
		delete(d.budget, panelID)
	} else {
		d.budget[panelID] = keep
	}
	return total
}

// room refuses a push of n bytes when what left in the last minute and this
// would pass the panel's budget. It counts nothing: the budget counts what
// leaves (countLocked), not what is pushed and then replaced inside the
// floor.
func (d *panelData) room(panelID string, n int, now time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.spentLocked(panelID, now)+n > panelDataBudget {
		return errPanelDataBudget
	}
	return nil
}

// countLocked records a data cell leaving. The caller holds d.mu.
func (d *panelData) countLocked(panelID string, n int, now time.Time) {
	d.spentLocked(panelID, now)
	d.budget[panelID] = append(d.budget[panelID], dataSpend{at: now, n: n})
}

// pushDataCell hands a stored data cell to the queue, no more often than the
// floor per register. A push inside the floor waits, replacing any push
// already waiting for the register, and leaves when the floor has passed.
func (s *Service) pushDataCell(channelID string, c panel.Cell) error {
	k := panel.KeyOf(c)
	d := &s.panelData
	d.mu.Lock()
	if d.last == nil {
		d.last = map[panel.Key]time.Time{}
		d.wait = map[panel.Key]panel.Cell{}
	}
	now := time.Now()
	for key, t := range d.last {
		if now.Sub(t) >= panelDataFloor {
			if _, waiting := d.wait[key]; !waiting {
				delete(d.last, key)
			}
		}
	}
	last, sent := d.last[k]
	if !sent || now.Sub(last) >= panelDataFloor {
		d.last[k] = now
		d.countLocked(c.Panel, len(c.Body), now)
		d.mu.Unlock()
		return s.enqueuePanelCell(channelID, c)
	}
	_, armed := d.wait[k]
	d.wait[k] = c
	d.mu.Unlock()
	if !armed {
		time.AfterFunc(panelDataFloor-now.Sub(last), func() { s.releaseDataCell(channelID, k) })
	}
	return nil
}

// releaseDataCell sends the newest push that waited out the floor.
func (s *Service) releaseDataCell(channelID string, k panel.Key) {
	d := &s.panelData
	d.mu.Lock()
	c, ok := d.wait[k]
	delete(d.wait, k)
	if ok {
		now := time.Now()
		d.last[k] = now
		d.countLocked(c.Panel, len(c.Body), now)
	}
	d.mu.Unlock()
	if !ok || s.ctx.Err() != nil {
		return
	}
	if err := s.enqueuePanelCell(channelID, c); err != nil {
		logPanelSend(channelID, c.Panel, err)
	}
}

// PanelPush writes data to one of this account's registers on a panel: the
// owner's, or a listed writer's, under the same checks as an item. kind is
// num, gauge, series or table, and data its body (§11):
//
//	num     {"v": 41.7, "s": "ok"}
//	gauge   {"v": 41.7}
//	series  {"t0": 1765700000, "dt": 15, "v": [..]}, at most 240 points
//	table   {"rows": [["api", "ok", "12 ms"], ...]}
//
// For a series, data may instead be {"append": [t, v]} (t in unix seconds),
// with "dt" to set a new window's step: this core keeps the window, puts the
// point at its step, fills skipped steps with gaps, drops the oldest past 240,
// and sends the whole window, so receivers never splice.
func (s *Service) PanelPush(channelID, panelID string, slot int, kind string, data json.RawMessage) error {
	if !panel.IsData(kind) {
		return errPanelDataKind
	}
	if slot < int(panel.FirstDataSlot) || slot > math.MaxUint16 {
		return errPanelNoWrite
	}
	s.panelOut.write.Lock()
	defer s.panelOut.write.Unlock()
	body := []byte(data)
	if kind == panel.KindSeries && isAppend(data) {
		b, err := s.appendSeries(panelID, uint16(slot), data, time.Now())
		if err != nil {
			return err
		}
		body = b
	} else {
		var buf bytes.Buffer
		if json.Compact(&buf, data) != nil {
			return errPanelBadData
		}
		body = buf.Bytes()
	}
	if len(body) > panel.MaxOtherBody {
		return errPanelBadData
	}
	if _, ok := panel.ParseData(kind, body); !ok {
		return errPanelBadData
	}
	// A data push does not write over an item this account keeps there.
	if held, ok, err := s.store.PanelCell(panelID, s.PublicKey(), uint16(slot)); err != nil {
		return err
	} else if ok && held.Kind == panel.KindItem && len(held.Body) > 0 {
		return errPanelSlotItem
	}
	if err := s.panelData.room(panelID, len(body), time.Now()); err != nil {
		return err
	}
	_, err := s.writeOwnCellVia(channelID, panelID, uint16(slot), kind, body, s.pushDataCell)
	return err
}

func isAppend(data json.RawMessage) bool {
	var probe map[string]json.RawMessage
	if json.Unmarshal(data, &probe) != nil {
		return false
	}
	_, ok := probe["append"]
	return ok
}

// appendSeries puts one point into the window this account holds in the
// register and returns the new window's body.
func (s *Service) appendSeries(panelID string, slot uint16, data json.RawMessage, now time.Time) ([]byte, error) {
	var req struct {
		Append []json.RawMessage `json:"append"`
		Dt     int               `json:"dt"`
	}
	if json.Unmarshal(data, &req) != nil || len(req.Append) != 2 {
		return nil, errPanelAppend
	}
	var t int64
	// A point at most a day ahead of this clock: further, and the step index
	// below could overflow.
	if json.Unmarshal(req.Append[0], &t) != nil || t < 0 || t > now.Unix()+86400 {
		return nil, errPanelAppend
	}
	var v *float64
	if string(req.Append[1]) != "null" {
		var f float64
		if json.Unmarshal(req.Append[1], &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, errPanelAppend
		}
		// Kept exact: a counter must read as it was sent. A window too
		// long for a cell drops its oldest points instead (below).
		v = &f
	}
	if req.Dt < 0 || req.Dt > 86400 {
		return nil, errPanelAppend
	}
	var win panel.Series
	held, ok, err := s.store.PanelCell(panelID, s.PublicKey(), slot)
	if err != nil {
		return nil, err
	}
	if ok && held.Kind == panel.KindSeries {
		if w, good := panel.ParseSeries(held.Body); good {
			win = w
		}
	}
	if req.Dt > 0 && win.Dt != 0 && req.Dt != win.Dt {
		win = panel.Series{} // a new step starts a new window
	}
	if win.Dt == 0 {
		dt := req.Dt
		if dt == 0 {
			dt = panelAppendDt
		}
		win = panel.Series{T0: t, Dt: dt, V: nil}
	}
	step := int64(win.Dt)
	if t < win.T0-step/2 {
		return nil, errPanelAppendPast
	}
	i := (t - win.T0 + step/2) / step
	switch {
	case i-int64(len(win.V)) >= int64(panel.MaxSeriesPoints):
		// Past a whole window of silence: start again at t.
		win = panel.Series{T0: t, Dt: win.Dt, V: []*float64{v}}
	case i < int64(len(win.V)):
		win.V[i] = v // a late point, or a second one in the same step
	default:
		for int64(len(win.V)) < i {
			win.V = append(win.V, nil)
		}
		win.V = append(win.V, v)
	}
	if n := len(win.V) - panel.MaxSeriesPoints; n > 0 {
		win.V = win.V[n:]
		win.T0 += int64(n) * step
	}
	if win.V == nil {
		win.V = []*float64{}
	}
	// The window must fit a cell. Points pushed as a whole window may carry
	// more digits than appends do: drop the oldest until it fits, so an
	// append never jams on a full window.
	for {
		b, err := json.Marshal(win)
		if err != nil {
			return nil, err
		}
		if len(b) <= panel.MaxOtherBody || len(win.V) <= 1 {
			return b, nil
		}
		win.V = win.V[1:]
		win.T0 += step
	}
}

// normalizeWidgets reads a widget list given to PanelConfigure as receivers
// will read it, and refuses one they would drop, so the owner is told rather
// than shown a widget that never appears.
func normalizeWidgets(in []panel.Widget, writers int) ([]panel.Widget, error) {
	if len(in) > panel.MaxWidgets {
		return nil, fmt.Errorf("app: a panel has at most %d widgets", panel.MaxWidgets)
	}
	seen := map[string]bool{}
	out := make([]panel.Widget, 0, len(in))
	for i, w := range in {
		raw, _ := json.Marshal([]panel.Widget{w})
		got := panel.ParseWidgets(raw)
		if len(got) != 1 {
			return nil, fmt.Errorf("app: widget %d (%q) needs an id of 1 to 24 of a-z, 0-9, - and _, a type, and for data a src of [writer, slot]: writer 0 the owner or k the k-th listed writer, slot 16 or above", i+1, w.ID)
		}
		if len(got[0].Src) > 0 && got[0].Src[0] > writers {
			return nil, fmt.Errorf("app: widget %q reads writer %d, and the panel lists %d", w.ID, got[0].Src[0], writers)
		}
		if seen[got[0].ID] {
			return nil, fmt.Errorf("app: two widgets are called %q", w.ID)
		}
		seen[got[0].ID] = true
		out = append(out, got[0])
	}
	return out, nil
}

// PanelWidgetInfo is one widget as the page and bots read it.
type PanelWidgetInfo struct {
	W         panel.Widget    `json:"w"`
	State     string          `json:"state"` // ok | empty | kind | bad | new (panel.WidgetView)
	Author    string          `json:"author,omitempty"`
	AuthorFpr string          `json:"authorFpr,omitempty"`
	Slot      int             `json:"slot,omitempty"`
	Mine      bool            `json:"mine,omitempty"`
	At        int64           `json:"at,omitempty"` // the author's time, unix ms, never past now
	Level     string          `json:"level,omitempty"`
	Num       *panel.Num      `json:"num,omitempty"`
	Gauge     *panel.Gauge    `json:"gauge,omitempty"`
	Series    *panel.Series   `json:"series,omitempty"`
	Table     *panel.Table    `json:"table,omitempty"`
	Pairs     []panel.Pair    `json:"pairs,omitempty"` // a table drawn as bars or a share (§11.1)
	Items     []PanelItemInfo `json:"items,omitempty"`
}

func widgetInfos(ws []panel.WidgetView, self []byte, now int64, item func(panel.ItemView) PanelItemInfo) []PanelWidgetInfo {
	out := make([]PanelWidgetInfo, 0, len(ws))
	for _, w := range ws {
		wi := PanelWidgetInfo{W: w.W, State: w.State, Slot: int(w.Slot), Level: w.Level,
			Num: w.Num, Gauge: w.Gauge, Series: w.Series, Table: w.Table, Pairs: w.Pairs}
		if len(w.Author) > 0 {
			wi.Author = base64.StdEncoding.EncodeToString(w.Author)
			wi.AuthorFpr = identity.FingerprintOf(w.Author)
			wi.Mine = bytes.Equal(w.Author, self)
		}
		if w.At > 0 {
			wi.At = min(w.At, now)
		}
		if w.W.T == panel.WidgetList {
			wi.Items = make([]PanelItemInfo, 0, len(w.Items))
			for _, it := range w.Items {
				wi.Items = append(wi.Items, item(it))
			}
		}
		out = append(out, wi)
	}
	return out
}

// panelConfigRawW is the "w" value of the config held, as its bytes.
func (s *Service) panelConfigRawW(panelID string, owner []byte) json.RawMessage {
	c, ok, err := s.store.PanelCell(panelID, owner, panel.SlotConfig)
	if err != nil || !ok || c.Kind != panel.KindConfig {
		return nil
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(c.Body, &raw) != nil {
		return nil
	}
	return raw["w"]
}

// remapWidgets moves each widget's writer from its place in the old allow
// list to the same key's place in the new one (the first, as the config
// reads a key listed twice), and drops a widget whose writer is gone. Writer
// 0 is the owner and stays. Every other field of an entry is kept as it was,
// unknown ones included.
func remapWidgets(raw json.RawMessage, old []panel.Allow, newKeys [][]byte) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return raw, nil // not a list: receivers read it as no widgets, and so do we
	}
	place := func(key []byte) int {
		for i, k := range newKeys {
			if bytes.Equal(k, key) {
				return i + 1
			}
		}
		return 0
	}
	out := make([]json.RawMessage, 0, len(entries))
	for _, e := range entries {
		var obj map[string]json.RawMessage
		var src []int
		if json.Unmarshal(e, &obj) != nil || obj == nil || json.Unmarshal(obj["src"], &src) != nil || len(src) == 0 || src[0] == 0 {
			out = append(out, e)
			continue
		}
		if src[0] < 1 || src[0] > len(old) {
			continue // named no writer before; names none now
		}
		j := place(old[src[0]-1].A)
		if j == 0 {
			continue // the writer is no longer listed
		}
		if j != src[0] {
			src[0] = j
			obj["src"], _ = json.Marshal(src)
			b, err := json.Marshal(obj)
			if err != nil {
				return nil, err
			}
			e = b
		}
		out = append(out, e)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return json.Marshal(out)
}
