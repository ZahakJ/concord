package panel

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The "w" field (§11) is a later field of the frozen v1 config: whatever it
// holds, the config stands, and the widgets are read on their own.
func TestConfigWidgetsGolden(t *testing.T) {
	k1 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	cases := []struct {
		body string
		ids  string // the widgets read, by id
	}{
		{`{"title":"x"}`, ""},
		{`{"title":"x","w":[{"id":"cpu","t":"series","src":[0,16]}]}`, "cpu"},
		{`{"title":"x","w":"not a list"}`, ""},
		{`{"title":"x","w":null}`, ""},
		{`{"title":"x","w":[1,2,3]}`, ""},
		// Required fields: id, t, and src for a data widget.
		{`{"w":[{"t":"num","src":[0,16]},{"id":"a","src":[0,16]},{"id":"b","t":"num"},{"id":"c","t":"num","src":[0,16]}]}`, "c"},
		// A list needs no src; a later type keeps its place when its src is shaped.
		{`{"w":[{"id":"l","t":"list"},{"id":"z","t":"heatmap","src":[0,16]},{"id":"y","t":"heatmap"}]}`, "l,z"},
		// Ids: [a-z0-9_-], 1 to 24, the first of a repeated id wins.
		{`{"w":[{"id":"Up","t":"list"},{"id":"a b","t":"list"},{"id":"` + strings.Repeat("a", 25) + `","t":"list"},{"id":"ok-1_x","t":"list"},{"id":"ok-1_x","t":"num","src":[0,16]}]}`, "ok-1_x"},
		// src: the writer from 0 to 32, a data slot.
		{`{"w":[{"id":"a","t":"num","src":[0,15]},{"id":"b","t":"num","src":[33,16]},{"id":"c","t":"num","src":[-1,16]},{"id":"d","t":"num","src":[0,65536]},{"id":"e","t":"num","src":[0,16,17]},{"id":"f","t":"num","src":[32,65535]}]}`, "f"},
		// The type must be kind-shaped.
		{`{"w":[{"id":"a","t":"Num","src":[0,16]},{"id":"b","t":"","src":[0,16]}]}`, ""},
		// viz is advisory: kept on a table as bar or share, read as absent
		// anywhere else; the widget stands either way.
		{`{"w":[{"id":"a","t":"table","src":[0,16],"viz":"bar"},{"id":"b","t":"table","src":[0,17],"viz":"pie"},{"id":"c","t":"num","src":[0,18],"viz":"bar"},{"id":"d","t":"table","src":[0,19],"viz":7}]}`, "a,b,c,d"},
		// An allow list beside it is read as before.
		{`{"allow":[{"a":"` + k1 + `","n":8,"feed":true}],"w":[{"id":"a","t":"gauge","src":[1,16]}]}`, "a"},
	}
	for _, tc := range cases {
		c, err := ParseConfig([]byte(tc.body))
		if err != nil {
			t.Errorf("%s: refused: %v", tc.body, err)
			continue
		}
		var ids []string
		for _, w := range c.W {
			ids = append(ids, w.ID)
		}
		if got := strings.Join(ids, ","); got != tc.ids {
			t.Errorf("%s: widgets %q, want %q", tc.body, got, tc.ids)
		}
	}
	// 24 widgets are read; 25 are none.
	for n, want := range map[int]int{24: 24, 25: 0} {
		var ws []string
		for i := 0; i < n; i++ {
			ws = append(ws, fmt.Sprintf(`{"id":"w%d","t":"num","src":[0,%d]}`, i, 16+i))
		}
		c, err := ParseConfig([]byte(`{"w":[` + strings.Join(ws, ",") + `]}`))
		if err != nil || len(c.W) != want {
			t.Errorf("%d widgets: read %d, %v; want %d", n, len(c.W), err, want)
		}
	}
}

// Advisory fields of a widget fail on their own.
func TestWidgetAdvisoryFields(t *testing.T) {
	c, err := ParseConfig([]byte(`{"w":[
		{"id":"a","t":"num","src":[0,16],"title":"CPU‮ load","unit":"%","dec":2,"min":0,"max":100,"th":[70,90],"span":4,"iv":15,"cols":["x"],"group":"release"},
		{"id":"b","t":"num","src":[0,16],"title":7,"unit":["%"],"dec":9,"min":5,"max":5,"th":[1],"span":5,"iv":0,"cols":"x","group":"colour"},
		{"id":"c","t":"series","src":[0,16],"min":"0","max":1e999,"th":[1,"2"],"span":12,"iv":86401}
	]}`))
	if err != nil || len(c.W) != 3 {
		t.Fatalf("%v %v", c, err)
	}
	a, b, s := c.W[0], c.W[1], c.W[2]
	if a.Title != "CPU load" || a.Unit != "%" || *a.Dec != 2 || *a.Min != 0 || *a.Max != 100 || a.Th[1] != 90 || a.Span != 4 || a.Iv != 15 || a.Group != "release" || len(a.Cols) != 1 {
		t.Errorf("a: %+v", a)
	}
	if b.Title != "" || b.Unit != "" || b.Dec != nil || b.Min != nil || b.Max != nil || b.Th != nil || b.Span != 3 || b.Iv != 0 || b.Cols != nil || b.Group != "" {
		t.Errorf("b: %+v", b)
	}
	if s.Min != nil || s.Max != nil || s.Th != nil || s.Span != 12 || s.Iv != 0 {
		t.Errorf("series: %+v", s)
	}
}

func TestWidgetLevel(t *testing.T) {
	up := Widget{Th: []float64{70, 90}}
	down := Widget{Th: []float64{20, 5}}
	for _, tc := range []struct {
		w    Widget
		v    float64
		want string
	}{
		{up, 10, ""}, {up, 70, "warn"}, {up, 89.9, "warn"}, {up, 90, "bad"},
		{down, 50, ""}, {down, 20, "warn"}, {down, 5, "bad"}, {down, -3, "bad"},
		{Widget{}, 1e9, ""},
	} {
		if got := tc.w.Level(tc.v); got != tc.want {
			t.Errorf("%v at %v: %q, want %q", tc.w.Th, tc.v, got, tc.want)
		}
	}
}

// Each body's parser against malformed, oversize and hostile input (§15,
// slice 9).
func TestDataBodies(t *testing.T) {
	pts := func(n int) string {
		var p []string
		for i := 0; i < n; i++ {
			p = append(p, "1.5")
		}
		return strings.Join(p, ",")
	}
	rows := func(n, cols int) string {
		var r []string
		for i := 0; i < n; i++ {
			var c []string
			for j := 0; j < cols; j++ {
				c = append(c, `"x"`)
			}
			r = append(r, "["+strings.Join(c, ",")+"]")
		}
		return strings.Join(r, ",")
	}
	ok := map[string][]string{
		KindNum:   {`{"v":41.7}`, `{"v":-1e300,"s":"ok"}`, `{"v":0,"s":7}`, `{"v":1,"extra":{"x":[1]}}`},
		KindGauge: {`{"v":41.7}`, `{"v":0}`},
		KindSeries: {`{"t0":1765700000,"dt":15,"v":[]}`, `{"t0":0,"dt":1,"v":[1,null,2]}`,
			`{"t0":1765700000,"dt":86400,"v":[` + pts(240) + `]}`},
		KindTable: {`{"rows":[]}`, `{"rows":[["api","ok","12 ms"],[1,true,null]]}`, `{"rows":[` + rows(20, 6) + `]}`},
	}
	bad := map[string][]string{
		KindNum: {``, `null`, `[]`, `{}`, `{"v":"41"}`, `{"v":null}`, `{"v":1e999}`, `{"v":1} {}`, `{"v":1,}`,
			`{"v":1,"s":"` + strings.Repeat("x", MaxOtherBody) + `"}`},
		KindGauge: {`{"v":true}`, `{"V":1}`, `{"v":[1]}`},
		KindSeries: {`{"dt":15,"v":[]}`, `{"t0":-1,"dt":15,"v":[]}`, `{"t0":1,"dt":0,"v":[]}`, `{"t0":1,"dt":86401,"v":[]}`,
			`{"t0":1,"dt":1.5,"v":[]}`, `{"t0":1,"dt":1}`, `{"t0":1,"dt":1,"v":["1"]}`, `{"t0":1,"dt":1,"v":[[1]]}`,
			`{"t0":1,"dt":1,"v":[` + pts(241) + `]}`},
		KindTable: {`{"rows":{}}`, `{"rows":[` + rows(21, 1) + `]}`, `{"rows":[` + rows(1, 7) + `]}`, `{"rows":[[{"a":1}]]}`,
			`{"rows":[[["nested"]]]}`, `{"rows":["flat"]}`},
		"gizmo": {`{"v":1}`},
	}
	for kind, bodies := range ok {
		for _, b := range bodies {
			if _, good := ParseData(kind, []byte(b)); !good {
				t.Errorf("%s refused: %.80s", kind, b)
			}
		}
	}
	for kind, bodies := range bad {
		for _, b := range bodies {
			if _, good := ParseData(kind, []byte(b)); good {
				t.Errorf("%s accepted: %.80s", kind, b)
			}
		}
	}
	// Strings are cleaned and cut, and stay text.
	n, _ := ParseNum([]byte(`{"v":1,"s":"<b>​degraded</b>` + strings.Repeat("!", 40) + `"}`))
	if n.S != "<b>degraded</b>"+strings.Repeat("!", 9) {
		t.Errorf("status %q", n.S)
	}
	tb, _ := ParseTable([]byte(`{"rows":[["‮js:alert(1)` + strings.Repeat("y", 60) + `", 1.25e3]]}`))
	if got := tb.Rows[0]; len([]rune(got[0])) != 40 || strings.ContainsRune(got[0], '‮') || got[1] != "1250" {
		t.Errorf("table row %q", got)
	}
}

// Rendering binds each widget to its register, under the same authority as
// items: an unlisted, banned or removed register is empty, a cell of another
// kind is "kind", and a feed is drawn only while the owner may bind it.
func TestRenderWidgets(t *testing.T) {
	owner, bot, feed, stranger, outsider := keyFrom(90), keyFrom(91), keyFrom(92), keyFrom(93), keyFrom(94)
	cfg := fmt.Sprintf(`{"title":"Ops","allow":[{"a":%q,"n":8,"name":"bot"},{"a":%q,"n":4,"name":"ci","feed":true},{"a":%q,"n":4,"name":"unflagged"}],"w":[
		{"id":"out","t":"num","src":[3,16]},
		{"id":"load","t":"num","src":[0,16],"unit":"%%","th":[70,90]},
		{"id":"disk","t":"gauge","src":[1,16],"min":0,"max":100},
		{"id":"cpu","t":"series","src":[1,17],"th":[70,90]},
		{"id":"svc","t":"table","src":[2,16]},
		{"id":"gone","t":"num","src":[1,18]},
		{"id":"wrong","t":"gauge","src":[1,19]},
		{"id":"junk","t":"num","src":[1,20]},
		{"id":"far","t":"num","src":[5,16]},
		{"id":"work","t":"list","src":[1]},
		{"id":"heat","t":"heatmap","src":[0,16]}
	]}`, base64.StdEncoding.EncodeToString(pub(bot)), base64.StdEncoding.EncodeToString(pub(feed)), base64.StdEncoding.EncodeToString(pub(outsider)))
	rm, _ := json.Marshal(Removals{Rm: []Removal{{A: pub(bot), S: 18, R: 5}}})
	cells := []Cell{
		signed(owner, 0, 1, KindConfig, cfg),
		signed(owner, 1, 1, KindRm, string(rm)),
		signed(owner, 16, 3, KindNum, `{"v":93.5,"s":"hot"}`),
		signed(bot, 16, 9, KindGauge, `{"v":41}`),
		signed(bot, 17, 2, KindSeries, `{"t0":1765700000,"dt":15,"v":[10,null,75]}`),
		signed(feed, 16, 1, KindTable, `{"rows":[["api","ok"]]}`),
		signed(bot, 18, 5, KindNum, `{"v":1}`),
		signed(bot, 19, 1, KindNum, `{"v":1}`),
		signed(bot, 20, 1, KindNum, `{"v":"x"}`),
		signed(bot, 21, 1, KindItem, `{"t":"deploy","st":"building"}`),
		signed(owner, 17, 1, KindItem, `{"t":"owner's"}`),
		signed(stranger, 16, 1, KindNum, `{"v":1}`),
		signed(outsider, 16, 1, KindNum, `{"v":7}`),
	}
	member := func(k []byte) bool { return bytes.Equal(k, pub(owner)) || bytes.Equal(k, pub(bot)) }
	env := ViewEnv{Owner: pub(owner), FeedsBound: true, IsMember: member}
	v := Render(tPanel, env, cells)
	byID := map[string]WidgetView{}
	for _, w := range v.Widgets {
		byID[w.W.ID] = w
	}
	if len(v.Widgets) != 11 {
		t.Fatalf("%d widgets", len(v.Widgets))
	}
	if w := byID["out"]; w.State != "ok" || w.Num.V != 7 {
		t.Errorf("an outside key while bound: %+v", w)
	}
	if w := byID["load"]; w.State != "ok" || w.Num.V != 93.5 || w.Num.S != "hot" || w.Level != "bad" {
		t.Errorf("load %+v", w)
	}
	if w := byID["disk"]; w.State != "ok" || w.Gauge.V != 41 || w.Level != "" {
		t.Errorf("disk %+v", w)
	}
	if w := byID["cpu"]; w.State != "ok" || len(w.Series.V) != 3 || w.Series.V[1] != nil || w.Level != "warn" {
		t.Errorf("cpu %+v", w)
	}
	if w := byID["svc"]; w.State != "ok" || w.Table.Rows[0][0] != "api" {
		t.Errorf("svc %+v", w)
	}
	for id, want := range map[string]string{"gone": "empty", "wrong": "kind", "junk": "bad", "far": "empty", "heat": "new"} {
		if w := byID[id]; w.State != want {
			t.Errorf("%s: state %q, want %q", id, w.State, want)
		}
	}
	if w := byID["work"]; len(w.Items) != 1 || w.Items[0].Item.T != "deploy" {
		t.Errorf("work %+v", w)
	}
	if len(v.Items) != 2 || len(v.Unknown) != 0 {
		t.Errorf("items %d unknown %d", len(v.Items), len(v.Unknown))
	}
	// The owner loses the right to bind outside keys: the feed's widget empties.
	env.FeedsBound = false
	v = Render(tPanel, env, cells)
	for _, w := range v.Widgets {
		if (w.W.ID == "svc" || w.W.ID == "out") && w.State != "empty" {
			t.Errorf("an outside key drawn while unbound, flagged or not: %+v", w)
		}
		if w.W.ID == "disk" && w.State != "ok" {
			t.Errorf("a member writer hidden with the feeds: %+v", w)
		}
	}
	// No config, no widgets; data cells are not placeholders.
	v = Render(tPanel, env, cells[2:])
	if len(v.Widgets) != 0 || len(v.Unknown) != 0 {
		t.Errorf("without a config: %d widgets, %d unknown", len(v.Widgets), len(v.Unknown))
	}
}

// viz (§11.1): what is kept, and a table cell read as [label, value] rows.
func TestPairs(t *testing.T) {
	c, err := ParseConfig([]byte(`{"w":[{"id":"a","t":"table","src":[0,16],"viz":"bar"},{"id":"b","t":"table","src":[0,17],"viz":"share"},{"id":"c","t":"table","src":[0,18],"viz":"pie"},{"id":"d","t":"num","src":[0,19],"viz":"bar"},{"id":"e","t":"table","src":[0,20],"viz":null}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var viz []string
	for _, w := range c.W {
		viz = append(viz, w.Viz)
	}
	if got := strings.Join(viz, ","); got != "bar,share,,," {
		t.Fatalf("viz %q", got)
	}
	rows := func(n int) string {
		var r []string
		for i := 0; i < n; i++ {
			r = append(r, fmt.Sprintf(`["r%d",%d]`, i, i))
		}
		return `{"rows":[` + strings.Join(r, ",") + `]}`
	}
	good := map[string][]Pair{
		`{"rows":[["v0.9.1",12],["v0.9.2",7.5]]}`:                 {{"v0.9.1", 12}, {"v0.9.2", 7.5}},
		`{"rows":[[2026,0],["no word",1e15]],"extra":{"x":1}}`:    {{"2026", 0}, {"no word", 1e15}},
		`{"rows":[["a",1],["a",2]]}`:                              {{"a", 1}, {"a", 2}},
		`{"rows":[["<b>` + strings.Repeat("x", 40) + `</b>",3]]}`: {{"<b>" + strings.Repeat("x", 21), 3}},
	}
	for body, want := range good {
		got, ok := ParsePairs([]byte(body))
		if !ok || len(got) != len(want) {
			t.Errorf("%s: %v %v", body, got, ok)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: row %d %+v, want %+v", body, i, got[i], want[i])
			}
		}
	}
	if p, ok := ParsePairs([]byte(rows(20))); !ok || len(p) != 20 {
		t.Errorf("20 rows: %d %v", len(p), ok)
	}
	for _, body := range []string{
		``, `null`, `[]`, `{}`, `{"rows":[]}`, `{"rows":{}}`, rows(21),
		`{"rows":[["a"]]}`, `{"rows":[["a",1,2]]}`, `{"rows":[[null,1]]}`, `{"rows":[[true,1]]}`,
		`{"rows":[["",1]]}`, `{"rows":[["\u200b",1]]}`, `{"rows":[["a",-1]]}`, `{"rows":[["a",1.0000001e15]]}`,
		`{"rows":[["a",1e999]]}`, `{"rows":[["a",null]]}`, `{"rows":[["a","1"]]}`, `{"rows":[["a",1]]} {}`,
		`{"rows":[["a",1]]}` + strings.Repeat(" ", MaxOtherBody),
	} {
		if p, ok := ParsePairs([]byte(body)); ok {
			t.Errorf("%.60s: read as %v", body, p)
		}
	}

	// Rendering: pairs ride beside the table when the widget asks for them
	// and every row is one; otherwise the widget is the table it is.
	owner := keyFrom(95)
	cells := []Cell{
		signed(owner, 0, 1, KindConfig, `{"title":"Taste","w":[{"id":"bar","t":"table","src":[0,16],"viz":"bar"},{"id":"plain","t":"table","src":[0,16]},{"id":"mixed","t":"table","src":[0,17],"viz":"share"}]}`),
		signed(owner, 16, 1, KindTable, `{"rows":[["liked",14],["hated",2]]}`),
		signed(owner, 17, 1, KindTable, `{"rows":[["api","ok","12 ms"]]}`),
	}
	v := Render(tPanel, ViewEnv{Owner: pub(owner)}, cells)
	if len(v.Widgets) != 3 {
		t.Fatalf("%d widgets", len(v.Widgets))
	}
	if w := v.Widgets[0]; w.State != "ok" || len(w.Pairs) != 2 || w.Pairs[0] != (Pair{"liked", 14}) || w.Table == nil {
		t.Errorf("bar %+v", w)
	}
	if w := v.Widgets[1]; w.State != "ok" || w.Pairs != nil {
		t.Errorf("a plain table read pairs: %+v", w)
	}
	if w := v.Widgets[2]; w.State != "ok" || w.Pairs != nil || len(w.Table.Rows) != 1 {
		t.Errorf("a share over a body of other rows is its table: %+v", w)
	}
}
