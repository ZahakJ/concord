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
