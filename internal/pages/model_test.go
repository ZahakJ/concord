package pages

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Review finding 3: text that is not UTF-8 is refused on write, so the owner
// can never build a room its readers refuse.
func TestInvalidUTF8Refused(t *testing.T) {
	O := newKey()
	bad := strings.Repeat("\xff", 4000) // 4,000 bytes; json would make it 12,000
	if _, err := BuildRoom(RoomInput{Owner: O, Ring: RingPage, First: Chunk{Items: []Item{{ID: "a", Text: bad}}}}); err == nil {
		t.Fatal("built a room with invalid UTF-8 text")
	}
	for name, c := range map[string]Chunk{
		"short text": {Items: []Item{{ID: "a", Text: "a\xffb"}}},
		"card name":  {Card: &Card{Name: "a\xffb"}},
		"card note":  {Card: &Card{Note: "\xc3"}},
	} {
		if _, err := c.encode(); err == nil {
			t.Errorf("%s: invalid UTF-8 encoded", name)
		}
	}
}

// Whatever encode writes, ParseChunk reads back unchanged.
func FuzzChunkRoundTrip(f *testing.F) {
	f.Add("hello", "name", "note", int64(1), int64(0))
	f.Add("a\xffb", "<&>", " ", int64(-1), int64(5))
	f.Fuzz(func(t *testing.T, text, name, note string, at, exp int64) {
		c := Chunk{Card: &Card{Name: name, Note: note}, Items: []Item{{ID: "x", At: at, Text: text, Exp: exp}}}
		js, err := c.encode()
		if err != nil {
			return
		}
		got, err := ParseChunk(js)
		if err != nil {
			t.Fatalf("encode wrote %q, ParseChunk refused it", js)
		}
		if !reflect.DeepEqual(got, c) {
			t.Fatalf("round trip changed %+v into %+v", c, got)
		}
	})
}

// Review finding 7: a chunk has one encoding.
func TestParseChunkStrict(t *testing.T) {
	good := `{"items":[{"id":"a","at":1,"text":"hi"}]}`
	if _, err := ParseChunk([]byte(good)); err != nil {
		t.Fatalf("canonical chunk refused: %v", err)
	}
	key := base64.RawURLEncoding.EncodeToString(newKeyBytes())
	for _, s := range []string{
		`{"items":[{"id":"a","at":1,"text":"hi","extra":1}]}`,  // unknown field
		`{"ITEMS":[{"id":"a","at":1,"text":"hi"}]}`,            // other case
		`{"items":[{"ID":"a","at":1,"text":"hi"}]}`,            // other case
		`{"items":[],"items":[{"id":"a","at":1,"text":"hi"}]}`, // duplicate key
		`null`, // null
		`{"items":[{"id":"a","at":1,"text":"hi"}]} `,                                                                  // trailing space
		`{"items":[{"id":"a","at":1,"text":"hi"}]}{}`,                                                                 // trailing value
		`{ "items":[{"id":"a","at":1,"text":"hi"}]}`,                                                                  // whitespace
		`{"items":[{"id":"a","at":1,"text":"\u0068i"}]}`,                                                              // other escape
		`{"card":{"pic":{"b":"` + strings.Repeat("0", 64) + `","k":"` + key[:20] + "\n" + key[20:] + `","t":"png"}}}`, // newline in key
		`{"card":{"pic":{"b":"` + strings.Repeat("0", 64) + `","k":"` + key[:42] + "B" + `","t":"png"}}}`,             // stray trailing bits
	} {
		if _, err := ParseChunk([]byte(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

// Codes refuse loose base64 too. The check needs a code whose length leaves
// unused bits in the last character, so it tries codes of several lengths and
// fails, rather than skips, if none does (review test gap 6).
func TestCodeStrictBase64(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	peer := testPeerID(t)
	tried := 0
	for n := range 8 {
		var addrs []string
		for i := range n {
			addrs = append(addrs, fmt.Sprintf("/ip4/10.0.0.%d/tcp/4001", i+1))
		}
		c, err := NewCode(ModeMeet, peer, addrs, nil, now)
		if err != nil {
			t.Fatal(err)
		}
		s := c.Encode()
		if _, err := DecodeCode(s[:10]+"\n"+s[10:], now); err == nil {
			t.Fatal("accepted a code with a newline inside")
		}
		var unused int
		switch (len(s) - len(codePrefix)) % 4 {
		case 2:
			unused = 4
		case 3:
			unused = 2
		default:
			continue // this code's length leaves no unused bits
		}
		tried++
		// Last character changed so only its unused low bits differ.
		last := strings.IndexByte(b64alphabet, s[len(s)-1])
		loose := s[:len(s)-1] + string(b64alphabet[last|(1<<unused-1)])
		if loose == s {
			loose = s[:len(s)-1] + string(b64alphabet[last&^(1<<unused-1)|1])
		}
		if _, err := DecodeCode(loose, now); err == nil {
			t.Fatalf("accepted a code with stray trailing bits (%d addresses)", n)
		}
		if _, err := DecodeCode(s, now); err != nil {
			t.Fatalf("control: the real code is refused: %v", err)
		}
	}
	if tried == 0 {
		t.Fatal("no code length left unused bits: the check did not run")
	}
}

const b64alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
