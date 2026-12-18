package panel

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Item is the body of an item cell (§5), cleaned for drawing.
type Item struct {
	T   string `json:"t"`
	St  string `json:"st"`
	O   string `json:"o,omitempty"`
	Rel string `json:"rel,omitempty"`
	Eta string `json:"eta,omitempty"`
	L   string `json:"l,omitempty"`
	Ord int64  `json:"ord,omitempty"`
	X   bool   `json:"x,omitempty"`
}

// The status vocabulary, in the order work moves. Any other value is kept as
// text and drawn under "Other".
var Statuses = []string{"asked", "building", "review", "shipped"}

// Field caps, in characters, applied after cleaning.
const (
	maxItemTitle  = 120
	maxItemStatus = 24
	maxItemOwner  = 64 // 40 characters of text, or a member's fingerprint
	maxItemRel    = 24
	maxItemLink   = 300
)

// Clean drops control and format characters (bidi controls and zero-width
// characters among them), trims, and cuts to max characters.
func Clean(s string, max int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

// ParseItem reads and cleans an item body. A body that is not an object, or
// whose title is empty once cleaned, is not an item.
func ParseItem(body []byte) (Item, bool) {
	var it Item
	if len(body) == 0 || json.Unmarshal(body, &it) != nil {
		return Item{}, false
	}
	it.T = Clean(it.T, maxItemTitle)
	if it.T == "" {
		return Item{}, false
	}
	it.St = Clean(it.St, maxItemStatus)
	it.O = Clean(it.O, maxItemOwner)
	it.Rel = Clean(it.Rel, maxItemRel)
	if !validDate(it.Eta) {
		it.Eta = ""
	}
	it.L = cleanLink(it.L)
	return it, true
}

func validDate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i, c := range []byte(s) {
		if i == 4 || i == 7 {
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	m := (s[5]-'0')*10 + (s[6] - '0')
	d := (s[8]-'0')*10 + (s[9] - '0')
	return m >= 1 && m <= 12 && d >= 1 && d <= 31
}

// cleanLink keeps a message link or an https URL, of bounded length and with
// nothing a URL does not hold; anything else is not a link.
func cleanLink(s string) string {
	if s == "" || len(s) > maxItemLink {
		return ""
	}
	for _, r := range s {
		if r <= ' ' || r > '~' || r == '"' || r == '<' || r == '>' || r == '\\' || r == '`' {
			return ""
		}
	}
	switch {
	case strings.HasPrefix(s, "concord://msg/"), strings.HasPrefix(s, "https://") && len(s) > len("https://"):
		return s
	}
	return ""
}

// ViewEnv is the governance a view is computed against: the device's folded
// state now, which every device converges on (§4).
type ViewEnv struct {
	Owner []byte
	// IsMember: a member account of the guild now.
	IsMember func(key []byte) bool
	// IsBanned: banned from the guild now.
	IsBanned func(key []byte) bool
	// MayRemove: holds Manage Messages now (a marked bot included).
	MayRemove func(key []byte) bool
	// FeedsBound: the panel's owner may bind an outside key to the guild now
	// (the guild's owner, or Manage Channels, §12.2). While false, the cells
	// of an allow entry marked as a feed are not drawn.
	FeedsBound bool
}

// View is what a panel shows.
type View struct {
	Panel     string     `json:"panel"`
	Owner     []byte     `json:"owner"`
	HasConfig bool       `json:"hasConfig"`
	Title     string     `json:"title"`
	Open      bool       `json:"open"`
	Group     string     `json:"group"`
	Writers   []Writer   `json:"writers,omitempty"`
	Items     []ItemView `json:"items"`
	// Unknown holds the registers of kinds this build does not draw.
	Unknown []Placeholder `json:"unknown,omitempty"`
	// Widgets is the config's widget list with each one's data (§11); empty
	// when the config names none, and the panel is then one status list.
	Widgets []WidgetView `json:"widgets,omitempty"`
}

// WidgetView is one widget as drawn: its config, and what its register
// holds. State says what there is to draw:
//
//	"ok"     a value
//	"empty"  nothing held for the register (yet), or the register is cleared
//	"kind"   the register holds a cell of another kind than the widget's
//	"bad"    the body does not parse as the widget's kind
//	"new"    a widget type this build does not draw
type WidgetView struct {
	W      Widget  `json:"w"`
	Author []byte  `json:"author,omitempty"`
	Slot   uint16  `json:"slot,omitempty"`
	State  string  `json:"state"`
	At     int64   `json:"at,omitempty"`
	Level  string  `json:"level,omitempty"`
	Num    *Num    `json:"num,omitempty"`
	Gauge  *Gauge  `json:"gauge,omitempty"`
	Series *Series `json:"series,omitempty"`
	Table  *Table  `json:"table,omitempty"`
	// Pairs is a table widget's cell read as [label, value] rows, when the
	// widget draws as bars or a share and every row is one (§11.1).
	Pairs []Pair     `json:"pairs,omitempty"`
	Items []ItemView `json:"items,omitempty"`
}

// Writer is one listed author, as the config names it.
type Writer struct {
	Key  []byte `json:"key"`
	N    int    `json:"n"`
	Name string `json:"name,omitempty"`
}

// ItemView is one item as drawn.
type ItemView struct {
	Author []byte `json:"author"`
	Slot   uint16 `json:"slot"`
	Rev    uint64 `json:"rev"`
	At     int64  `json:"at"`
	Item   Item   `json:"item"`
}

// Placeholder stands for a register whose kind this build does not draw.
type Placeholder struct {
	Author []byte `json:"author"`
	Slot   uint16 `json:"slot"`
	Kind   string `json:"kind"`
}

// Render computes a panel's view from the cells a device holds and the
// governance it holds now. It is a pure function of those: it records
// nothing, so a removal by a moderator who has since lost Manage Messages
// stops hiding anything the moment the demotion is folded, and two devices
// holding the same cells and governance draw the same panel.
func Render(panelID string, env ViewEnv, cells []Cell) View {
	v := View{Panel: panelID, Owner: env.Owner, Items: []ItemView{}}
	var cfg *Config
	for _, c := range cells {
		if c.Slot == SlotConfig && c.Kind == KindConfig && bytes.Equal(c.Author, env.Owner) {
			if parsed, err := ParseConfig(c.Body); err == nil {
				cfg = parsed
			}
		}
	}
	if cfg != nil {
		v.HasConfig, v.Title, v.Open, v.Group = true, Clean(cfg.Title, MaxTitle), cfg.Open, cfg.Group
		for _, a := range cfg.Allow {
			v.Writers = append(v.Writers, Writer{Key: a.A, N: a.N, Name: Clean(a.Name, 40)})
		}
	}
	if v.Group == "" {
		v.Group = "status"
	}
	ask := func(f func([]byte) bool, k []byte) bool { return f != nil && f(k) }
	type reg struct {
		a string
		s uint16
	}
	hidden := map[reg]uint64{}
	for _, c := range cells {
		if c.Slot != SlotRemovals || c.Kind != KindRm {
			continue
		}
		if !bytes.Equal(c.Author, env.Owner) && !ask(env.MayRemove, c.Author) {
			continue
		}
		for _, e := range ParseRemovals(c.Body) {
			k := reg{string(e.A), e.S}
			if e.R > hidden[k] {
				hidden[k] = e.R
			}
		}
	}
	// An outside key bound to the guild: an entry marked as a feed, and any
	// listed key that is not a member account, flagged or not, since the
	// flag is the owner's own word and binding a key is the decision (§12.2).
	feeds := map[string]bool{}
	if cfg != nil && !env.FeedsBound {
		for _, a := range cfg.Allow {
			if bytes.Equal(a.A, env.Owner) {
				continue
			}
			if a.Feed || !ask(env.IsMember, a.A) {
				feeds[string(a.A)] = true
			}
		}
	}
	data := map[reg]Cell{}
	for _, c := range cells {
		if c.Slot < FirstDataSlot {
			continue
		}
		if ask(env.IsBanned, c.Author) || feeds[string(c.Author)] {
			continue
		}
		lo, hi, ok := SlotRange(cfg, env.Owner, c.Author, ask(env.IsMember, c.Author))
		if !ok || c.Slot < lo || c.Slot > hi {
			continue
		}
		if r, ok := hidden[reg{string(c.Author), c.Slot}]; ok && c.Rev <= r {
			continue
		}
		if len(c.Body) == 0 {
			continue
		}
		if IsData(c.Kind) {
			data[reg{string(c.Author), c.Slot}] = c
			continue
		}
		if c.Kind != KindItem {
			v.Unknown = append(v.Unknown, Placeholder{Author: c.Author, Slot: c.Slot, Kind: c.Kind})
			continue
		}
		it, ok := ParseItem(c.Body)
		if !ok {
			continue
		}
		v.Items = append(v.Items, ItemView{Author: c.Author, Slot: c.Slot, Rev: c.Rev, At: c.At, Item: it})
	}
	sort.Slice(v.Items, func(i, j int) bool {
		a, b := v.Items[i], v.Items[j]
		if a.Item.Ord != b.Item.Ord {
			return a.Item.Ord < b.Item.Ord
		}
		if c := bytes.Compare(a.Author, b.Author); c != 0 {
			return c < 0
		}
		return a.Slot < b.Slot
	})
	if cfg != nil {
		for _, w := range cfg.W {
			v.Widgets = append(v.Widgets, widgetView(w, cfg, env.Owner, v.Items, func(author []byte, slot uint16) (Cell, bool) {
				c, ok := data[reg{string(author), slot}]
				return c, ok
			}))
		}
	}
	sort.Slice(v.Unknown, func(i, j int) bool {
		a, b := v.Unknown[i], v.Unknown[j]
		if c := bytes.Compare(a.Author, b.Author); c != 0 {
			return c < 0
		}
		return a.Slot < b.Slot
	})
	return v
}

// writerKey is the key a widget's src names: 0 the owner, k the k-th allow
// entry.
func writerKey(cfg *Config, owner []byte, i int) ([]byte, bool) {
	if i == 0 {
		return owner, true
	}
	if cfg == nil || i < 1 || i > len(cfg.Allow) {
		return nil, false
	}
	return cfg.Allow[i-1].A, true
}

// widgetView fills a widget with what its register holds. Only cells that
// rendering admits reach it: a removed, banned, unlisted or out-of-quota
// register is "empty".
func widgetView(w Widget, cfg *Config, owner []byte, items []ItemView, held func([]byte, uint16) (Cell, bool)) WidgetView {
	wv := WidgetView{W: w, State: "empty"}
	if !w.Known() {
		wv.State = "new"
		return wv
	}
	if w.T == WidgetList {
		wv.State = "ok"
		wv.Items = []ItemView{}
		var key []byte
		if len(w.Src) > 0 {
			k, ok := writerKey(cfg, owner, w.Src[0])
			if !ok {
				return wv
			}
			key = k
		}
		for _, it := range items {
			if key != nil && !bytes.Equal(it.Author, key) {
				continue
			}
			if len(w.Src) == 3 && (int(it.Slot) < w.Src[1] || int(it.Slot) > w.Src[2]) {
				continue
			}
			wv.Items = append(wv.Items, it)
		}
		return wv
	}
	key, ok := writerKey(cfg, owner, w.Src[0])
	if !ok {
		return wv
	}
	wv.Author, wv.Slot = key, uint16(w.Src[1])
	c, ok := held(key, wv.Slot)
	if !ok {
		return wv
	}
	wv.At = c.At
	if c.Kind != w.T {
		wv.State = "kind"
		return wv
	}
	d, ok := ParseData(c.Kind, c.Body)
	if !ok {
		wv.State = "bad"
		return wv
	}
	wv.State = "ok"
	switch d := d.(type) {
	case Num:
		wv.Num, wv.Level = &d, w.Level(d.V)
	case Gauge:
		wv.Gauge, wv.Level = &d, w.Level(d.V)
	case Series:
		wv.Series = &d
		for i := len(d.V) - 1; i >= 0; i-- {
			if d.V[i] != nil {
				wv.Level = w.Level(*d.V[i])
				break
			}
		}
	case Table:
		wv.Table = &d
		if w.Viz != "" {
			if p, ok := ParsePairs(c.Body); ok {
				wv.Pairs = p
			}
		}
	}
	return wv
}
