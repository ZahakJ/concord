package store

import (
	"fmt"
	"testing"
)

// F4 (review 22): the skipped list is bounded and old rows go.
func TestMirrorSkippedBoundedAndPruned(t *testing.T) {
	s, _ := openTestStore(t)
	add := func(i int, at int64) {
		if err := s.AddMirrorSkipped(MirrorSkip{Guild: "g", Net: "discord", Room: "r", Mid: fmt.Sprint(i), Ref: "f", Name: "n", Reason: "failed", At: at}); err != nil {
			t.Fatal(err)
		}
	}
	add(0, 1000)
	add(1, 1000+MirrorSkippedKeep+1) // the first is now past keeping
	if l, _ := s.MirrorSkipped("g"); len(l) != 1 || l[0].Mid != "1" {
		t.Fatalf("old row kept: %+v", l)
	}
	for i := 2; i < MaxMirrorSkipped+50; i++ {
		add(i, 1000+MirrorSkippedKeep+int64(i))
	}
	if l, _ := s.MirrorSkipped("g"); len(l) != MaxMirrorSkipped || l[len(l)-1].Mid != fmt.Sprint(MaxMirrorSkipped+49) {
		t.Fatalf("%d rows", len(l))
	}
}

// F6: a guild removed takes the bridge's state for it along.
func TestDeleteGuildClearsMirrorState(t *testing.T) {
	s, _ := openTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetMirrorCursor("g", "discord", "r", "5"))
	must(s.MirrorCommit(MirrorSentRow{Guild: "g", Net: "discord", Mid: "5", Room: "r", At: 1, Files: "[file](x)"}, "5"))
	_, err := s.AddMirrorPoolBlob("g", "b", 10, 1, 0)
	must(err)
	must(s.AddMirrorSkipped(MirrorSkip{Guild: "g", Net: "discord", Room: "r", Mid: "5", Ref: "f", Name: "n", Reason: "failed", At: 1}))
	must(s.AddMirrorBytes("g", "2026-12-13", "p", 10))
	must(s.DeleteGuild("g"))
	for _, table := range []string{"mirror_cursor", "mirror_sent", "mirror_pool", "mirror_skipped", "mirror_budget"} {
		var n int
		must(s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n))
		if n != 0 {
			t.Fatalf("%s kept %d rows", table, n)
		}
	}
}
