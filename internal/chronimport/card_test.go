package chronimport

import "testing"

// A bot's own emphasis in a card's title is taken off, not shown as escaped
// asterisks; a lone or in-word mark is kept, escaped.
func TestUnmarkedTitles(t *testing.T) {
	for in, want := range map[string]string{
		"Weekly *leaderboard*":   "Weekly leaderboard",
		"**Bold** and __under__": "Bold and under",
		"~~gone~~ now":           "gone now",
		"5 * 3 = 15":             "5 \\* 3 = 15",
		"snake_case_name":        "snake_case_name",
		"* not a pair *":         "\\* not a pair \\*",
		"mixed *marks_":          "mixed \\*marks_",
	} {
		if got := Unmarked(in); got != want {
			t.Errorf("Unmarked(%q) = %q, want %q", in, got, want)
		}
	}
}

// Review: a card of nothing but references is cut before the names go in.
func TestCardReferencesAreCutBeforeTheyGrow(t *testing.T) {
	m := Message{Content: "", Embeds: []byte(`[{"description":"` + repeat("<@1>", 50000) + `"}]`)}
	long := repeat("N", 500)
	got := m.EmbedCards(Refs{Users: map[string]string{"1": long}})
	if n := len([]rune(got)); n > MaxCardText+10 {
		t.Fatalf("the card came to %d runes", n)
	}
}

func repeat(s string, n int) string {
	b := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		b = append(b, s...)
	}
	return string(b)
}
