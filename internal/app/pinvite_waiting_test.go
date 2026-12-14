package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// A waiting or refused invite is shown to the page with a short reason and
// never with its code, and the person can put it away; an answered or
// unanswered consent cannot be put away that way.
func TestPinvWaitingAndFailedInvites(t *testing.T) {
	c := newPinvCast(t)
	s := chronicleTestService(t, c.carol, c.owner)
	for _, j := range []pinvJoin{
		{Guild: "g1", GuildName: "Benzene", IID: "aa", State: pinvJoinWaiting, Code: "CP1secret", At: 3},
		{Guild: "g2", GuildName: "Toluene", IID: "bb", State: pinvJoinFailed, Reason: pinvReasonUsed, At: 2},
		{Guild: "g3", GuildName: "Xylene", IID: "cc", State: pinvJoinPending, At: 1},
	} {
		if err := s.savePinvJoin(j); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]PersonalInviteView{}
	for _, v := range s.PersonalInvites() {
		got[v.IID] = v
	}
	if got["aa"].State != "waiting" || got["aa"].GuildName != "Benzene" {
		t.Fatalf("the waiting invite: %+v", got["aa"])
	}
	if got["bb"].State != "failed" || got["bb"].Reason != "used" {
		t.Fatalf("the refused invite: %+v", got["bb"])
	}
	if containsCode(s.PersonalInvites()) {
		t.Fatal("the page was given a waiting invite's code")
	}
	if err := s.PersonalInviteDismiss("g3", "cc"); err == nil {
		t.Fatal("an unanswered consent was put away")
	}
	for _, k := range [][2]string{{"g1", "aa"}, {"g2", "bb"}} {
		if err := s.PersonalInviteDismiss(k[0], k[1]); err != nil {
			t.Fatalf("dismiss %s: %v", k[1], err)
		}
	}
	if v := s.PersonalInvites(); len(v) != 1 || v[0].IID != "cc" {
		t.Fatalf("after putting two away: %+v", v)
	}
}

func containsCode(vs []PersonalInviteView) bool {
	raw, _ := json.Marshal(vs)
	return strings.Contains(fmt.Sprintf("%#v", vs), "CP1secret") || strings.Contains(string(raw), "CP1secret")
}

// The host's refusals become the short reasons the page words.
func TestPinvReasonOf(t *testing.T) {
	for in, want := range map[string]string{
		pinvRefuseUsed:      pinvReasonUsed,
		pinvRefuseCancelled: "cancelled",
		pinvRefuseExpired:   "expired",
		pinvRefuseInvalid:   "invalid",
		"something else":    "refused",
	} {
		if got := pinvReasonOf(errors.New("app: invite rejected: " + in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
