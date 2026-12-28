package domain

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanBody(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"plain text", "plain text"},
		{"tab\there\nnew line", "tab\there\nnew line"},
		{"crlf\r\nline", "crlf\nline"},
		{"a\x00b\x01c\x02d\x03e", "abcde"},
		{"`&&`[\x000\x00](https://a.example)\x010\x01", "`&&`[0](https://a.example)0"},
		{"esc \x1b[31mred\x1b[0m", "esc [31mred[0m"},
		{"del\x7f", "del"},
		{"عربي \x00 😀", "عربي  😀"},
	} {
		if got := CleanBody(c.in); got != c.want {
			t.Errorf("CleanBody(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Every byte value, alone and inside multibyte text: nothing below 0x20 but
// tab and newline survives, and valid UTF-8 stays valid and otherwise whole.
func TestCleanBodyEveryByte(t *testing.T) {
	for b := 0; b < 256; b++ {
		in := "é" + string([]byte{byte(b)}) + "😀"
		out := CleanBody(in)
		for i := 0; i < len(out); i++ {
			if droppedControl(out[i]) {
				t.Fatalf("byte %#x survived in %q", b, out)
			}
		}
		if b >= 0x20 && b != 0x7f || b == '\t' || b == '\n' {
			if out != in {
				t.Fatalf("byte %#x changed the text: %q", b, out)
			}
		}
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			t.Fatalf("byte %#x made invalid UTF-8", b)
		}
	}
	big := strings.Repeat("\x00\x01x", 1<<16)
	if got := CleanBody(big); got != strings.Repeat("x", 1<<16) {
		t.Fatal("a long body is cleaned whole")
	}
}
