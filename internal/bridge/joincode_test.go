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
	if got := b.TakeJoinCode(); got != "" {
		t.Fatalf("taken twice: %q", got)
	}
	b.HoldJoinCode("concord://channel?id=abc")
	b.HoldJoinCode("https://example.com/#c=CI1notpersonal")
	if got := b.TakeJoinCode(); got != "" || told != 1 {
		t.Fatalf("held %q from a link that is no personal invite (told %d)", got, told)
	}
	b.HoldJoinCode(code)
	b.heldJoinAt = time.Now().Add(-2 * linkCodeTTL)
	if got := b.TakeJoinCode(); got != "" {
		t.Fatalf("a stale code was handed over: %q", got)
	}
}
