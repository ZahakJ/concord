package panel

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
)

// Data widgets (docs/CHANNEL-PANELS.md §11). The owner's config says what each
// widget is and which register feeds it; the data cell carries only data. A
// widget draws what it was sent: nothing here is a URL, a script or an
// expression, and every string is cleaned and drawn as text.

// Data kinds: the cells a widget reads. They take the 4 KiB cap of every
// non-item kind (§8), keep no versions, are not deposited in mailboxes, are
// not held for an anchor that has not arrived, and are written to disk at
// most once every 30 seconds per register (§11).
const (
	KindNum    = "num"
	KindGauge  = "gauge"
	KindSeries = "series"
	KindTable  = "table"
)

// Widget types. "list" reads the panel's item cells (§5); the others read the
// data cell of the same name.
const (
	WidgetNum    = KindNum
	WidgetGauge  = KindGauge
	WidgetSeries = KindSeries
	WidgetTable  = KindTable
	WidgetList   = "list"
)

// IsData reports whether kind is a data kind: the volatile lane (§11).
func IsData(kind string) bool {
	switch kind {
	case KindNum, KindGauge, KindSeries, KindTable:
		return true
	}
	return false
}

// Widget caps.
const (
	MaxWidgets      = 24
	MaxWidgetID     = 24
	maxWidgetTitle  = 40
	maxWidgetUnit   = 12
	maxWidgetCol    = 24
	MaxTableRows    = 20
	MaxTableCols    = 6
	maxTableCell    = 40
	MaxSeriesPoints = 240
	maxNumStatus    = 24
	maxDecimals     = 6
	maxInterval     = 86400 // seconds
	maxPairLabel    = 24
	MaxPairValue    = 1e15
)

// Widget is one entry of the config's "w" list, as this build reads it.
//
//	{"id":"cpu","t":"series","title":"CPU","src":[0,16],"unit":"%",
//	 "dec":1,"min":0,"max":100,"th":[70,90],"span":6,"iv":15}
//
// src names the register: [writer, slot], writer 0 being the panel's owner
// and k the config's k-th allow entry. A list takes [writer] or
// [writer, lo, hi] to show only that writer's items (in those slots), and no
// src to show every item. th is [warn, bad]: when warn ≤ bad a higher value
// is worse, otherwise a lower one. iv is how often the value is expected, in
// seconds; a value older than three of them is stale (§14.3). A series'
// interval defaults to its own step.
//
// Required: id, t, and src for a data widget. An entry without them is no
// widget. Every other field is advisory: one that fails its check is read
// as absent, so a later build can add a field or a value without an older
// one dropping the widget.
type Widget struct {
	ID    string    `json:"id"`
	T     string    `json:"t"`
	Title string    `json:"title,omitempty"`
	Src   []int     `json:"src,omitempty"`
	Unit  string    `json:"unit,omitempty"`
	Dec   *int      `json:"dec,omitempty"`
	Min   *float64  `json:"min,omitempty"`
	Max   *float64  `json:"max,omitempty"`
	Th    []float64 `json:"th,omitempty"`
	Span  int       `json:"span"`
	Iv    int       `json:"iv,omitempty"`
	Cols  []string  `json:"cols,omitempty"`
	Group string    `json:"group,omitempty"`
	// Viz draws a table of [label, value] rows as bars or as a share of a
	// whole (§11.1). Advisory: an older build reads the widget as a table.
	Viz string `json:"viz,omitempty"`
}

// Ways of drawing a table widget (§11.1).
const (
	VizBar   = "bar"
	VizShare = "share"
)

// Known reports whether this build draws the widget's type.
func (w Widget) Known() bool {
	switch w.T {
	case WidgetNum, WidgetGauge, WidgetSeries, WidgetTable, WidgetList:
		return true
	}
	return false
}

func idChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

func kindShaped(s string) bool {
	if s == "" || len(s) > MaxKindLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// defaultSpan is a widget's width when the config does not give one.
func defaultSpan(t string) int {
	switch t {
	case WidgetNum, WidgetGauge:
		return 3
	}
	return 6
}

// ParseWidgets reads the config's "w" value. A value that is not a list, or
// is a list of more than 24, is no widgets (the config itself stands). Each
// entry is read on its own: one without its required fields is dropped, an
// id seen before is dropped, and an advisory field that fails is absent.
func ParseWidgets(raw json.RawMessage) []Widget {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || len(entries) > MaxWidgets {
		return nil
	}
	seen := map[string]bool{}
	var out []Widget
	for _, e := range entries {
		w, ok := parseWidget(e)
		if !ok || seen[w.ID] {
			continue
		}
		seen[w.ID] = true
		out = append(out, w)
	}
	return out
}

func parseWidget(e json.RawMessage) (Widget, bool) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(e, &raw) != nil || raw == nil {
		return Widget{}, false
	}
	var w Widget
	// A null is absent: decoding it would leave the target as it was.
	get := func(name string, into any) bool {
		v, ok := raw[name]
		return ok && string(v) != "null" && json.Unmarshal(v, into) == nil
	}
	if !get("id", &w.ID) || w.ID == "" || len(w.ID) > MaxWidgetID {
		return Widget{}, false
	}
	for i := 0; i < len(w.ID); i++ {
		if !idChar(w.ID[i]) {
			return Widget{}, false
		}
	}
	if !get("t", &w.T) || !kindShaped(w.T) {
		return Widget{}, false
	}
	var src []int
	hasSrc := get("src", &src)
	switch w.T {
	case WidgetList:
		if hasSrc && (len(src) == 1 || len(src) == 3) && src[0] >= 0 && src[0] <= MaxAllow {
			if len(src) == 1 || src[1] >= int(FirstDataSlot) && src[1] <= src[2] && src[2] <= math.MaxUint16 {
				w.Src = src
			}
		}
	default:
		// A data widget names its register; one from a later build is held to
		// the same shape, so it can be drawn as a placeholder in its place.
		if !hasSrc || len(src) != 2 || src[0] < 0 || src[0] > MaxAllow || src[1] < int(FirstDataSlot) || src[1] > math.MaxUint16 {
			return Widget{}, false
		}
		w.Src = src
	}
	var title, unit, group string
	if get("title", &title) {
		w.Title = Clean(title, maxWidgetTitle)
	}
	if get("unit", &unit) {
		w.Unit = Clean(unit, maxWidgetUnit)
	}
	// Each field decodes into its own variable: a decode that fails part way
	// must not leave a value another field reads.
	var dec, span, iv int
	if get("dec", &dec) && dec >= 0 && dec <= maxDecimals {
		w.Dec = &dec
	}
	var lo, hi float64
	if get("min", &lo) && finite(lo) {
		w.Min = &lo
	}
	if get("max", &hi) && finite(hi) {
		w.Max = &hi
	}
	if w.Min != nil && w.Max != nil && *w.Min >= *w.Max {
		w.Min, w.Max = nil, nil
	}
	var th []float64
	if get("th", &th) && len(th) == 2 && finite(th[0]) && finite(th[1]) {
		w.Th = th
	}
	w.Span = defaultSpan(w.T)
	if get("span", &span) && (span == 3 || span == 4 || span == 6 || span == 12) {
		w.Span = span
	}
	if get("iv", &iv) && iv >= 1 && iv <= maxInterval {
		w.Iv = iv
	}
	var cols []string
	if get("cols", &cols) && len(cols) <= MaxTableCols {
		for _, c := range cols {
			w.Cols = append(w.Cols, Clean(c, maxWidgetCol))
		}
	}
	if get("group", &group) && (group == "status" || group == "release") {
		w.Group = group
	}
	var viz string
	if w.T == WidgetTable && get("viz", &viz) && (viz == VizBar || viz == VizShare) {
		w.Viz = viz
	}
	return w, true
}

// Level is a value's place against its widget's thresholds.
func (w Widget) Level(v float64) string {
	if len(w.Th) != 2 {
		return ""
	}
	warn, bad := w.Th[0], w.Th[1]
	if warn <= bad {
		switch {
		case v >= bad:
			return "bad"
		case v >= warn:
			return "warn"
		}
		return ""
	}
	switch {
	case v <= bad:
		return "bad"
	case v <= warn:
		return "warn"
	}
	return ""
}

// Num is the body of a num cell: {"v": 41.7, "s": "ok"}.
type Num struct {
	V float64 `json:"v"`
	S string  `json:"s,omitempty"`
}

// Gauge is the body of a gauge cell: {"v": 41.7}.
type Gauge struct {
	V float64 `json:"v"`
}

// Series is the body of a series cell: a window of evenly spaced points,
// the first at T0 (unix seconds), one every Dt seconds. A null point is a
// gap.
type Series struct {
	T0 int64      `json:"t0"`
	Dt int        `json:"dt"`
	V  []*float64 `json:"v"`
}

// Table is the body of a table cell: rows of cells, each drawn as text.
type Table struct {
	Rows [][]string `json:"rows"`
}

// strictObject decodes body as a JSON object of exactly one value, refusing
// trailing data, and returns its fields.
func strictObject(body []byte) (map[string]json.RawMessage, bool) {
	if len(body) == 0 || len(body) > MaxOtherBody {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	var raw map[string]json.RawMessage
	if dec.Decode(&raw) != nil || raw == nil || dec.More() {
		return nil, false
	}
	return raw, true
}

func number(raw map[string]json.RawMessage, name string) (float64, bool) {
	v, ok := raw[name]
	if !ok || string(v) == "null" {
		return 0, false
	}
	var f float64
	if json.Unmarshal(v, &f) != nil || !finite(f) {
		return 0, false
	}
	return f, true
}

// ParseNum reads a num body. Without a number in "v" it is no value.
func ParseNum(body []byte) (Num, bool) {
	raw, ok := strictObject(body)
	if !ok {
		return Num{}, false
	}
	v, ok := number(raw, "v")
	if !ok {
		return Num{}, false
	}
	n := Num{V: v}
	var s string
	if x, ok := raw["s"]; ok && json.Unmarshal(x, &s) == nil {
		n.S = Clean(s, maxNumStatus)
	}
	return n, true
}

// ParseGauge reads a gauge body.
func ParseGauge(body []byte) (Gauge, bool) {
	raw, ok := strictObject(body)
	if !ok {
		return Gauge{}, false
	}
	v, ok := number(raw, "v")
	if !ok {
		return Gauge{}, false
	}
	return Gauge{V: v}, true
}

// ParseSeries reads a series body: t0 an integer, dt from 1 to 86,400
// seconds, and at most 240 points, each a number or null.
func ParseSeries(body []byte) (Series, bool) {
	raw, ok := strictObject(body)
	if !ok {
		return Series{}, false
	}
	var s Series
	if x, ok := raw["t0"]; !ok || string(x) == "null" || json.Unmarshal(x, &s.T0) != nil || s.T0 < 0 {
		return Series{}, false
	}
	if x, ok := raw["dt"]; !ok || json.Unmarshal(x, &s.Dt) != nil || s.Dt < 1 || s.Dt > maxInterval {
		return Series{}, false
	}
	var pts []json.RawMessage
	if x, ok := raw["v"]; !ok || json.Unmarshal(x, &pts) != nil || len(pts) > MaxSeriesPoints {
		return Series{}, false
	}
	s.V = make([]*float64, len(pts))
	for i, p := range pts {
		if string(p) == "null" {
			continue
		}
		var f float64
		if json.Unmarshal(p, &f) != nil || !finite(f) {
			return Series{}, false
		}
		s.V[i] = &f
	}
	return s, true
}

// ParseTable reads a table body: at most 20 rows of at most 6 cells, each a
// string, a number or a boolean, drawn as text of at most 40 characters.
func ParseTable(body []byte) (Table, bool) {
	raw, ok := strictObject(body)
	if !ok {
		return Table{}, false
	}
	var rows [][]json.RawMessage
	if x, ok := raw["rows"]; !ok || json.Unmarshal(x, &rows) != nil || len(rows) > MaxTableRows {
		return Table{}, false
	}
	t := Table{Rows: make([][]string, 0, len(rows))}
	for _, r := range rows {
		if len(r) > MaxTableCols {
			return Table{}, false
		}
		row := make([]string, len(r))
		for i, c := range r {
			var s string
			var f float64
			var b bool
			switch {
			case json.Unmarshal(c, &s) == nil:
				row[i] = Clean(s, maxTableCell)
			case json.Unmarshal(c, &f) == nil && finite(f):
				row[i] = Clean(strconv.FormatFloat(f, 'g', -1, 64), maxTableCell)
			case json.Unmarshal(c, &b) == nil:
				row[i] = strconv.FormatBool(b)
			case string(c) == "null":
			default:
				return Table{}, false
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t, true
}

// Pair is one row of a table drawn as bars or a share (§11.1): a label and a
// value from 0 to 1e15.
type Pair struct {
	L string  `json:"l"`
	V float64 `json:"v"`
}

// ParsePairs reads a table body as [label, value] rows: each row exactly two
// cells, the label a string or a number that cleans to text of at most 24
// characters, the value a finite number from 0 to 1e15; at least one row and
// at most the table's 20. False when the body is not that; the same body may
// still be a table.
func ParsePairs(body []byte) ([]Pair, bool) {
	raw, ok := strictObject(body)
	if !ok {
		return nil, false
	}
	var rows [][]json.RawMessage
	if x, ok := raw["rows"]; !ok || json.Unmarshal(x, &rows) != nil || len(rows) == 0 || len(rows) > MaxTableRows {
		return nil, false
	}
	out := make([]Pair, 0, len(rows))
	for _, r := range rows {
		if len(r) != 2 {
			return nil, false
		}
		var label string
		var lf float64
		switch {
		case json.Unmarshal(r[0], &label) == nil:
		case string(r[0]) != "null" && json.Unmarshal(r[0], &lf) == nil && finite(lf):
			label = strconv.FormatFloat(lf, 'g', -1, 64)
		default:
			return nil, false
		}
		label = Clean(label, maxPairLabel)
		if label == "" {
			return nil, false
		}
		var v float64
		if string(r[1]) == "null" || json.Unmarshal(r[1], &v) != nil || !finite(v) || v < 0 || v > MaxPairValue {
			return nil, false
		}
		out = append(out, Pair{L: label, V: v})
	}
	return out, true
}

// ParseData reads a data cell's body by its kind: a Num, Gauge, Series or
// Table, or false when the body is not one.
func ParseData(kind string, body []byte) (any, bool) {
	switch kind {
	case KindNum:
		return ParseNum(body)
	case KindGauge:
		return ParseGauge(body)
	case KindSeries:
		return ParseSeries(body)
	case KindTable:
		return ParseTable(body)
	}
	return nil, false
}

// BoundSlots are the slots of author's registers that the config's data
// widgets read. An item is not added to one (it would hide the widget's
// data, and a push would write over the item).
func (c *Config) BoundSlots(owner, author []byte) map[uint16]bool {
	out := map[uint16]bool{}
	if c == nil {
		return out
	}
	for _, w := range c.W {
		if w.T == WidgetList || len(w.Src) != 2 {
			continue
		}
		if k, ok := writerKey(c, owner, w.Src[0]); ok && bytes.Equal(k, author) {
			out[uint16(w.Src[1])] = true
		}
	}
	return out
}
