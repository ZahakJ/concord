package chanseal

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"testing"
)

// The audience forms of BOT-ACCESS.md §3.4.

func TestAudienceFrameRoundTrip(t *testing.T) {
	k, _ := NewKey()
	b, err := SealAudience(k, "g1", "aud:x", "c1", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealed(b) || !IsAudience(b) {
		t.Fatal("not recognised")
	}
	if bytes.Contains(b, []byte("c1")) {
		t.Fatal("the channel id is in the clear")
	}
	if got, want := len(b)-len("hello"), AudienceOverhead("aud:x", "c1"); got != want {
		t.Fatalf("overhead %d, AudienceOverhead says %d", got, want)
	}
	var probe map[string]any
	if json.Unmarshal(b, &probe) == nil {
		t.Fatal("decodes as JSON")
	}
	if _, _, ok := Peek(b); ok {
		t.Fatal("Peek took an audience frame for a channel frame")
	}
	sc, id, aud, ok := PeekScope(b)
	if !ok || !aud || sc != "aud:x" || id != IDOf(k) {
		t.Fatalf("PeekScope = %q %v %v", sc, aud, ok)
	}
	a, ch, pt, err := OpenAudience(k, "g1", b)
	if err != nil || a != "aud:x" || ch != "c1" || string(pt) != "hello" {
		t.Fatalf("open = %q %q %q %v", a, ch, pt, err)
	}
	// A channel frame is not an audience frame, and the reverse.
	if _, _, err := Open(k, "g1", b); err == nil {
		t.Fatal("Open opened an audience frame")
	}
	c, _ := Seal(k, "g1", "c1", []byte("hello"))
	if _, _, _, err := OpenAudience(k, "g1", c); err == nil {
		t.Fatal("OpenAudience opened a channel frame")
	}
	if _, _, aud, ok := PeekScope(c); !ok || aud {
		t.Fatal("PeekScope misread a channel frame")
	}
	// Other guild, other key: refused.
	if _, _, _, err := OpenAudience(k, "g2", b); err == nil {
		t.Fatal("opened in another guild")
	}
	k2, _ := NewKey()
	if _, _, _, err := OpenAudience(k2, "g1", b); err == nil {
		t.Fatal("opened under another key")
	}
}

// A frame replayed under another audience's header does not open: the
// audience is bound by the AEAD.
func TestAudienceFrameHeaderSwap(t *testing.T) {
	k, _ := NewKey()
	b, _ := SealAudience(k, "g1", "aud:aaaa", "c1", []byte("x"))
	swapped := bytes.Replace(b, []byte("aud:aaaa"), []byte("aud:bbbb"), 1)
	if _, _, _, err := OpenAudience(k, "g1", swapped); err == nil {
		t.Fatal("a frame opened under another audience's header")
	}
	for i := 4; i < len(b); i++ {
		c := append([]byte(nil), b...)
		c[i] ^= 1
		if _, _, _, err := OpenAudience(k, "g1", c); err == nil {
			t.Fatalf("byte %d flipped and the frame still opened", i)
		}
	}
}

func TestAudienceGrant(t *testing.T) {
	as, rs := newAccts(t, 3)
	k, _ := NewKey()
	g, err := MintAudience(k, "g1", "aud:x", rs, as[0].priv, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if g.V != GrantAudience || g.Verify() != nil {
		t.Fatal("audience grant does not verify")
	}
	for _, a := range as {
		got, err := g.Unwrap(a.fpr, a.priv)
		if err != nil || got != k {
			t.Fatalf("unwrap for %s: %v", a.fpr, err)
		}
	}
	// Relabelled as a channel grant and signed again by the same minter: the
	// wraps were made under the audience label and do not open as a channel's.
	c := *g
	c.V = GrantChannel
	c.Sig = ed25519.Sign(as[0].priv, c.signingBytes())
	if c.Verify() != nil {
		t.Fatal("re-signed copy does not verify")
	}
	if _, err := c.Unwrap(as[1].fpr, as[1].priv); err == nil {
		t.Fatal("an audience wrap opened as a channel wrap")
	}
	// Changing V without the minter breaks the signature.
	d := *g
	d.V = GrantChannel
	if d.Verify() == nil {
		t.Fatal("version is not signed")
	}
	d.V = 3
	if d.Verify() == nil {
		t.Fatal("unknown version verified")
	}
}
