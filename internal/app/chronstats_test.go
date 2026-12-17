package app

import (
	"context"
	"fmt"
	"testing"
)

// An old name's card counts what that name wrote and when, over every page
// of the archive, and says the count is complete only when it is.
func TestChronicleAuthorStatsCountsEveryPage(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a service")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := a.ChronicleAuthorStats(g.ID); err != nil || v.Complete || len(v.Authors) != 0 {
		t.Fatalf("no archive: %+v %v", v, err)
	}
	const base = int64(1_600_000_000_000_000_000)
	by := map[string][]chronicleMessage{}
	want := map[int]int{}
	for ch := 0; ch < 2; ch++ {
		id := fmt.Sprintf("c%d", ch)
		for i := 0; i < 1500; i++ {
			au := i % 3
			if au == 2 && ch == 1 {
				au = 0
			}
			by[id] = append(by[id], chronicleMessage{ID: fmt.Sprintf("%s-%d", id, i), Author: au, Nano: base + int64(ch*2000+i)*1e9, Content: "x"})
			want[au]++
		}
	}
	raw, chunks, err := a.buildChronicle(g.ID, "the old guild", "",
		[]chronicleChannel{{ID: "c0", Name: "general", Type: "text"}, {ID: "c1", Name: "plans", Type: "text"}},
		[]chronicleAuthor{{Name: "Ada"}, {Name: "Grace"}, {Name: "Linus"}}, by, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 2 {
		t.Fatalf("want several pages, got %d", len(chunks))
	}
	if err := a.AttachChronicle(g.ID, raw, chunks); err != nil {
		t.Fatal(err)
	}
	v, err := a.ChronicleAuthorStats(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Complete || v.Archive == "" {
		t.Fatalf("every page is held: %+v", v)
	}
	for au, n := range want {
		s := v.Authors[au]
		if s == nil || s.Messages != n {
			t.Fatalf("author %d: %+v, want %d", au, s, n)
		}
	}
	if s := v.Authors[0]; s.First != base || s.Last != base+int64(2000+1499)*1e9 {
		t.Fatalf("Ada's span: %+v", s)
	}
	if s := v.Authors[2]; s.Last >= base+2000*1e9 {
		t.Fatalf("Linus wrote only in general: %+v", s)
	}
	// Read again: nothing is counted twice.
	v2, _ := a.ChronicleAuthorStats(g.ID)
	if v2.Authors[1].Messages != want[1] {
		t.Fatalf("counted twice: %+v", v2.Authors[1])
	}
}
