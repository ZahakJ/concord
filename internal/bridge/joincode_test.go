package bridge

import (
	"context"
	"testing"
	"time"
)

// The join code from an opened link is kept in memory for the page to take
// once; anything that is not a personal invite is dropped, and a stale one
// is forgotten unread.
func TestHoldJoinCode(t *testing.T) {
	b := New(context.Background())
	told := 0
	b.OnJoinLink = func() { told++ }
	code := "CP1AQEGah8AwP_uB0JlbnplbmUBJgAkCAESIMKXFPlO7M_w7BMi4Pmg"
	b.HoldJoinCode("concord://join?c=" + code)
	if told != 1 {
		t.Fatalf("the page was told %d times", told)
	}
	if got := b.TakeJoinCode(); got != code {
		t.Fatalf("took %q", got)
	}
	// Before sign-in it stays held: a page reloaded mid-setup takes it again.
	if got := b.TakeJoinCode(); got != code {
		t.Fatalf("a code taken before sign-in was forgotten: %q", got)
	}
	b.heldJoinCode = ""
	b.HoldJoinCode("concord://channel?id=abc")
	b.HoldJoinCode("https://example.com/#c=CI1notpersonal")
	if got := b.TakeJoinCode(); got != "" || told != 1 {
		t.Fatalf("held %q from a link that is no personal invite (told %d)", got, told)
	}
	b.HoldJoinCode(code)
	b.heldJoinAt = time.Now().Add(-2 * joinCodeTTL)
	if got := b.TakeJoinCode(); got != "" {
		t.Fatalf("a stale code was handed over: %q", got)
	}
}

// A guild invite link (CI1) is held like a personal one, and only whole.
func TestHoldGuildJoinCode(t *testing.T) {
	b := New(context.Background())
	told := 0
	b.OnJoinLink = func() { told++ }
	// A real CI1 code: guild "Benzene", an owner peer id, no addresses.
	code := "CI1ARAKGyw9Tl9gcYKTpLXG1-j5B0JlbnplbmUBJgAkCAESIC8_153b0J6rjhq4yaEYovzU469ZhBxIr9cA1lr1z8EsAAAA"
	for _, link := range []string{"concord://join?c=" + code, "https://zahakj.github.io/concord/j#c=" + code} {
		if !b.HoldJoinCode(link) {
			t.Fatalf("not held: %s", link)
		}
		if got := b.TakeJoinCode(); got != code {
			t.Fatalf("took %q", got)
		}
		b.heldJoinCode = "" // what a take after sign-in does
	}
	if told != 2 {
		t.Fatalf("the page was told %d times", told)
	}
	if b.HoldJoinCode("concord://join?c="+code[:30]) || b.TakeJoinCode() != "" {
		t.Fatal("a cut guild code was held")
	}
}
