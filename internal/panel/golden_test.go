package panel

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

// The config bodies every build must read alike (ParseConfig, B1). A later
// build may add fields; it may not move a body between these two lists.
func TestConfigGolden(t *testing.T) {
	k1 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	k2 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	short := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 31))
	r := strings.NewReplacer("K1", k1, "K2", k2, "SHORT", short)
	accept := []string{
		`{}`,
		`{"title":"Projects"}`,
		`{"title":"Projects","open":true,"group":"release"}`,
		`{"group":"by-colour"}`,
		`{"allow":[{"a":"K1","n":128,"name":"Jabir"},{"a":"K2","n":8,"name":"ci","feed":true}]}`,
		`{"allow":[{"a":"K1","n":256},{"a":"K2","n":256},{"a":"K1","n":256},{"a":"K2","n":256}]}`,
		// Later fields, well-formed or not, never void the config.
		`{"title":"x","w":[{"id":"cpu","t":"series"}]}`,
		`{"title":"x","w":"not a list"}`,
		`{"title":"x","w":[1,2,3],"future":{"deep":[null]}}`,
		// Advisory fields of an allow entry fail on their own.
		`{"allow":[{"a":"K1","n":1,"name":7,"feed":"yes"}]}`,
		// Keys are matched exactly: these are later fields, not v1 ones.
		`{"Title":7,"OPEN":"x","Allow":"x"}`,
		`{"title":null,"open":null,"allow":null}`,
		// What the decoder does with the odd cases is part of the freeze.
		// A key given twice is read at its last value, at the top and in an
		// allow entry.
		`{"title":7,"title":"x"}`,
		`{"allow":[{"a":"SHORT","n":1,"a":"K1"}]}`,
		// A title of 60 characters is 60 characters, whatever their bytes;
		// bytes that are not UTF-8 are read as U+FFFD, one character each.
		`{"title":"` + strings.Repeat("ج", 60) + `"}`,
		"{\"title\":\"a\xffb\"}",
		// A line break inside a base64 key is skipped.
		`{"allow":[{"a":"` + k1[:20] + `\n` + k1[20:] + `","n":1}]}`,
		// Space around the object is not part of it.
		" \n{\"title\":\"x\"}\n ",
	}
	refuse := []string{
		``,
		`null`,
		`[]`,
		`"config"`,
		`{"title":7}`,
		`{"title":"` + strings.Repeat("x", 61) + `"}`,
		`{"open":"yes"}`,
		`{"group":3}`,
		`{"allow":{}}`,
		`{"allow":[null]}`,
		`{"allow":[{"a":"K1"}]}`,
		`{"allow":[{"n":1}]}`,
		`{"allow":[{"a":"SHORT","n":1}]}`,
		`{"allow":[{"a":"K1","n":0}]}`,
		`{"allow":[{"a":"K1","n":257}]}`,
		`{"allow":[{"a":"K1","n":1.5}]}`,
		`{"allow":[{"a":"K1","n":"8"}]}`,
		`{"allow":[{"a":"K1","n":256},{"a":"K2","n":256},{"a":"K1","n":256},{"a":"K2","n":256},{"a":"K1","n":1}]}`,
		`{"title":"x",}`,
		`{"title":"x","title":7}`,
		`{"allow":[{"a":"K1","n":1,"a":"SHORT"}]}`,
		`{"title":"` + strings.Repeat("ج", 61) + `"}`,
		`{"allow":[{"a":"K1","n":1e2}]}`,
		`{"allow":[{"a":"K1","n":1.0}]}`,
		`{"allow":[{"a":"K1","n":-1}]}`,
		`{"allow":[{"a":"K1","n":null}]}`,
		`{"allow":[{"a":null,"n":1}]}`,
		`{"allow":[{"a":"` + strings.TrimRight(k1, "=") + `","n":1}]}`,
		`{"allow":["K1"]}`,
		`{"allow":[[]]}`,
		`{"open":1}`,
		`{"title":"x"} {}`,
		"\xef\xbb\xbf{}",
	}
	for _, b := range accept {
		if _, err := ParseConfig([]byte(r.Replace(b))); err != nil {
			t.Errorf("refused, must accept: %s", b)
		}
	}
	for _, b := range refuse {
		if _, err := ParseConfig([]byte(r.Replace(b))); err == nil {
			t.Errorf("accepted, must refuse: %s", b)
		}
	}
	var wide []string
	for i := 0; i < 33; i++ {
		wide = append(wide, `{"a":"K1","n":1}`)
	}
	if _, err := ParseConfig([]byte(r.Replace(`{"allow":[` + strings.Join(wide, ",") + `]}`))); err == nil {
		t.Error("33 allow entries accepted")
	}
	// "ord" (§12.3) is a later field: read when it is an integer, 0 when it
	// is not, and never the reason a config is refused.
	for body, want := range map[string]int64{
		`{"title":"x","ord":3}`:   3,
		`{"ord":-2}`:              -2,
		`{"ord":"first"}`:         0,
		`{"ord":1.5,"title":"x"}`: 0,
		`{"ord":null}`:            0,
	} {
		c, err := ParseConfig([]byte(body))
		if err != nil || c.Ord != want {
			t.Errorf("%s: ord %v, %v; want %d", body, c, err, want)
		}
	}
	big := `{"title":"x","pad":"` + strings.Repeat("p", MaxOtherBody) + `"}`
	if _, err := ParseConfig([]byte(big)); err == nil {
		t.Error("a config over 4 KiB accepted")
	}
}

// The envelope every build must judge alike (CheckEnvelope, B2). A later kind
// takes the 4 KiB cap, never another.
func TestEnvelopeGolden(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	base := Cell{Panel: "00112233445566778899aabbccddeeff", Author: key, Slot: 16, Rev: 1, Kind: "item"}
	with := func(f func(*Cell)) Cell { c := base; f(&c); return c }
	cases := []struct {
		name string
		c    Cell
		want error
	}{
		{"plain item", base, nil},
		{"item at 1 KiB", with(func(c *Cell) { c.Body = make([]byte, 1024) }), nil},
		{"item at 1 KiB + 1", with(func(c *Cell) { c.Body = make([]byte, 1025) }), ErrBody},
		{"conf at 4 KiB", with(func(c *Cell) { c.Kind = "conf"; c.Body = make([]byte, 4096) }), nil},
		{"rm at 4 KiB + 1", with(func(c *Cell) { c.Kind = "rm"; c.Body = make([]byte, 4097) }), ErrBody},
		{"later kind at 4 KiB", with(func(c *Cell) { c.Kind = "series"; c.Body = make([]byte, 4096) }), nil},
		{"later kind at 4 KiB + 1", with(func(c *Cell) { c.Kind = "zz9"; c.Body = make([]byte, 4097) }), ErrBody},
		{"num at 4 KiB", with(func(c *Cell) { c.Kind = "num"; c.Body = make([]byte, 4096) }), nil},
		{"gauge at 4 KiB + 1", with(func(c *Cell) { c.Kind = "gauge"; c.Body = make([]byte, 4097) }), ErrBody},
		{"table at 4 KiB + 1", with(func(c *Cell) { c.Kind = "table"; c.Body = make([]byte, 4097) }), ErrBody},
		{"series at 4 KiB + 1", with(func(c *Cell) { c.Kind = "series"; c.Body = make([]byte, 4097) }), ErrBody},
		{"empty body", with(func(c *Cell) { c.Body = nil }), nil},
		{"slot 0 is not the envelope's", with(func(c *Cell) { c.Slot = 0 }), nil},
		{"slot 65535", with(func(c *Cell) { c.Slot = 65535 }), nil},
		{"revision 0", with(func(c *Cell) { c.Rev = 0 }), ErrRev},
		{"top revision", with(func(c *Cell) { c.Rev = ^uint64(0) }), nil},
		{"negative time", with(func(c *Cell) { c.At = -1 }), nil},
		{"empty panel", with(func(c *Cell) { c.Panel = "" }), ErrPanelID},
		{"panel of 64", with(func(c *Cell) { c.Panel = strings.Repeat("a", 64) }), nil},
		{"panel of 65", with(func(c *Cell) { c.Panel = strings.Repeat("a", 65) }), ErrPanelID},
		{"panel with a space", with(func(c *Cell) { c.Panel = "a b" }), ErrPanelID},
		{"panel with non-ASCII", with(func(c *Cell) { c.Panel = "aé" }), ErrPanelID},
		{"author of 31", with(func(c *Cell) { c.Author = key[:31] }), ErrAuthor},
		{"author of 33", with(func(c *Cell) { c.Author = append(append([]byte{}, key...), 0) }), ErrAuthor},
		{"empty kind", with(func(c *Cell) { c.Kind = "" }), ErrKind},
		{"kind of 16", with(func(c *Cell) { c.Kind = strings.Repeat("k", 16) }), nil},
		{"kind of 17", with(func(c *Cell) { c.Kind = strings.Repeat("k", 17) }), ErrKind},
		{"kind upper", with(func(c *Cell) { c.Kind = "Item" }), ErrKind},
		{"kind dash", with(func(c *Cell) { c.Kind = "my-kind" }), ErrKind},
	}
	for _, tc := range cases {
		if got := CheckEnvelope(tc.c); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
