package store

import "testing"

// The first-seen check: a pid keeps its slot, a slot keeps its pid, and a
// pid keeps its commitment, across editions; an edition repeating what is
// held, or adding to it, is taken.
func TestLinkTableBoundFirstSeen(t *testing.T) {
	s, _ := openTestStore(t)
	seq := uint64(0)
	prev := ""
	put := func(b LinkBound) (bool, string) {
		t.Helper()
		seq++
		id := string(rune('a' + seq))
		ok, reason, err := s.ReplaceLinkTableBound(LinkTableRow{GuildID: "g", TableID: id, Signer: "o", Seq: seq, Raw: []byte("{}")}, prev, b)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			prev = id
		}
		return ok, reason
	}
	bound := func(bs []LinkBinding, cs ...LinkCommit) LinkBound {
		return LinkBound{Signer: "o", Chronicle: "c1", Bindings: bs, Commits: cs}
	}
	if ok, r := put(bound([]LinkBinding{{"id", "p1", "1"}, {"id", "p2", "2"}}, LinkCommit{"p1", "x"})); !ok {
		t.Fatalf("the first edition: %s", r)
	}
	if ok, r := put(bound([]LinkBinding{{"id", "p1", "1"}, {"id", "p2", "2"}, {"id", "p3", "3"}}, LinkCommit{"p1", "x"}, LinkCommit{"p3", "y"})); !ok {
		t.Fatalf("an edition adding to what is held: %s", r)
	}
	for _, c := range []struct {
		b    LinkBound
		want string
	}{
		{bound([]LinkBinding{{"id", "p1", "9"}}), BoundPidMoved},
		{bound([]LinkBinding{{"id", "p9", "2"}}), BoundSlotTaken},
		{bound(nil, LinkCommit{"p3", "z"}), BoundCommitDiff},
		{bound(nil, LinkCommit{"p1", ""}), BoundCommitDiff},
	} {
		if ok, r := put(c.b); ok || r != c.want {
			t.Errorf("%+v: ok=%v %q, want refused %q", c.b, ok, r, c.want)
		}
	}
	// Another kind, or another archive, is a namespace of its own.
	if ok, r := put(bound([]LinkBinding{{"alias", "p1", "9"}})); !ok {
		t.Fatalf("another kind: %s", r)
	}
	if ok, r := put(LinkBound{Signer: "o", Chronicle: "c2", Bindings: []LinkBinding{{"id", "p1", "9"}}}); !ok {
		t.Fatalf("another archive: %s", r)
	}
}
