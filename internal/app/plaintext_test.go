package app

import (
	"strings"
	"testing"
)

// PlainText is the words of a message for a reader outside Concord.
func TestPlainText(t *testing.T) {
	img := "![image](concord://attach/v2/" + strings.Repeat("a", 64) + "/" + strings.Repeat("K", 75) + "/jpeg/640x480/0//)"
	cases := []struct {
		kind, in, want string
		ok             bool
	}{
		{"", "plain words", "plain words", true},
		{"guest", "**bold** _it_ `code`", "bold _it_ code", true},
		{"", "two\n\n\n\nparas  ", "two\n\nparas", true},
		{"", "see:\n```go\nx := **1**\n```\nend", "see:\nx := **1**\nend", true},
		{"", img + "\ncaption", "caption", true},
		{"", "[a link](https://example.com/x)", "a link (example.com)", true},
		{"system", "joined", "", false},
		{"app", "{}", "", false},
		{"keychange", "x", "", false},
	}
	for _, c := range cases {
		got, ok := PlainText(c.kind, c.in, false)
		if got != c.want || ok != c.ok {
			t.Errorf("PlainText(%q, %q) = %q %v, want %q %v", c.kind, c.in, got, ok, c.want, c.ok)
		}
	}
	if got, ok := PlainText("call-missed", "", false); !ok || got == "" {
		t.Errorf("a missed call: %q %v", got, ok)
	}
}
