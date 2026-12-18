package bridge

import (
	"context"
	"strings"
	"testing"
)

// A contact link the OS opened is held in a slot of its own: it never
// replaces a personal invite that waits, only a well-formed CC1 code is kept,
// and it is handed over once.
func TestHoldContactCode(t *testing.T) {
	b := New(context.Background())
	told := 0
	b.OnJoinLink = func() { told++ }
	personal := "CP1AQEGah8AwP_uB0JlbnplbmUBJgAkCAESIMKXFPlO7M_w7BMi4Pmg"
	b.HoldJoinCode("concord://join?c=" + personal)
	contact := "CC1" + strings.Repeat("Ab-_", 40)
	if !b.HoldJoinCode("concord://contact?c=" + contact) {
		t.Fatal("a well-formed contact link was not held")
	}
	if told != 2 {
		t.Fatalf("the page was told %d times", told)
	}
	if got := b.TakeJoinCode(); got != personal {
		t.Fatalf("the personal invite was replaced: %q", got)
	}
	if got := b.TakeContactCode(); got != contact {
		t.Fatalf("took %q", got)
	}
	if got := b.TakeContactCode(); got != "" {
		t.Fatalf("taken twice: %q", got)
	}
	for _, bad := range []string{
		"concord://contact?c=CC1short",
		"concord://contact?c=" + contact + "&x=<script>",
		"concord://contact?c=" + "CC1" + strings.Repeat("A", 2000),
		"concord://contact?c=CI1" + strings.Repeat("A", 80),
	} {
		if b.HoldJoinCode(bad) {
			t.Errorf("held %q", bad)
		}
	}
	if got := b.TakeContactCode(); got != "" {
		t.Fatalf("held a malformed code: %q", got)
	}
}
