package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// Review 31 L5. Only what the landing page itself accepts is held: CP1 and
// 40 to 2045 base64url characters. Anything else that begins CP1 is dropped.
func TestHeldJoinCodeIsWellFormed(t *testing.T) {
	b := New(context.Background())
	good := "CP1" + strings.Repeat("A_-9", 10)
	for _, junk := range []string{
		"CP1 <img src=x> " + strings.Repeat("A", 1<<20),
		"concord://join?c=CP1" + strings.Repeat("A", 39),
		"concord://join?c=CP1" + strings.Repeat("A", 2046),
		"concord://join?c=CP1" + strings.Repeat("A", 39) + "%3Cb%3E",
	} {
		if b.HoldJoinCode(junk) {
			t.Errorf("held %.40q…", junk)
		}
		if got := b.TakeJoinCode(); got != "" {
			t.Errorf("handed the page %.40q…", got)
		}
	}
	if !b.HoldJoinCode("concord://join?c="+good) || b.TakeJoinCode() != good {
		t.Fatal("a well-formed code was not held")
	}
}

// Review 31: the reason a personal invite was refused travels as a field.
func TestPersonalInviteRefusalIsCoded(t *testing.T) {
	err := codedJoinError(fmt.Errorf("wrapped: %w", &appsvc.PersonalInviteError{Reason: "used"}))
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != CodePersonalInvite || ce.Detail.(map[string]string)["reason"] != "used" {
		t.Fatalf("got %#v", err)
	}
	plain := errors.New("app: bad invite code")
	if codedJoinError(plain) != plain {
		t.Fatal("an ordinary error was changed")
	}
}
