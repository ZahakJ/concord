package app

import (
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// A mute with no end is a fixed far-future instant; every finite mute is
// still clamped to a week; 0 is still ten minutes.
func TestMuteDeadline(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name    string
		minutes int
		want    int64
	}{
		{"no end", MuteNoEnd, MuteForever},
		{"any negative is no end", -500, MuteForever},
		{"zero is the ten-minute default", 0, now.Add(10 * time.Minute).Unix()},
		{"an hour", 60, now.Add(time.Hour).Unix()},
		{"a week", maxMuteMinutes, now.Add(7 * 24 * time.Hour).Unix()},
		{"past a week clamps", maxMuteMinutes + 1, now.Add(7 * 24 * time.Hour).Unix()},
		{"a year clamps", 365 * 24 * 60, now.Add(7 * 24 * time.Hour).Unix()},
	}
	for _, c := range cases {
		if got := muteDeadline(now, c.minutes); got != c.want {
			t.Errorf("%s: muteDeadline(%d) = %d, want %d", c.name, c.minutes, got, c.want)
		}
	}
	if got := time.Unix(MuteForever, 0).UTC().Format(time.RFC3339); got != "9999-12-31T23:59:59Z" {
		t.Errorf("MuteForever is %s, want 9999-12-31T23:59:59Z", got)
	}
}

// The replay stores the far-future deadline as it does any other, and unmute
// lifts it the same way.
func TestMuteNoEndReplaysAndUnmutes(t *testing.T) {
	owner := mustID(t)
	bot := identity.FingerprintOf(mustID(t).PublicKey())
	op := func(seq uint64, typ string, until int64) govOp {
		o := govOp{Seq: seq, Signer: owner.PublicKey(), Type: typ, Target: bot, Until: until, Time: int64(seq)}
		o.Sig = owner.Sign(o.signingBytes())
		return o
	}
	ops := []govOp{op(1, "mute", MuteForever)}
	st := replayGuildOps(owner.PublicKey(), ops)
	if st.Muted[bot] != MuteForever {
		t.Fatalf("muted until %d, want %d", st.Muted[bot], MuteForever)
	}
	st = replayGuildOps(owner.PublicKey(), append(ops, op(2, "unmute", 0)))
	if st.Muted[bot] != 0 {
		t.Fatal("unmute must lift a mute with no end")
	}
}
