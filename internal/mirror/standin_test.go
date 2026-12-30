package mirror

import "testing"

// A body with no text and no file says what the message was.
func TestJoinBodyStandIn(t *testing.T) {
	for _, c := range []struct{ text, files, stand, want string }{
		{"hi", "", "embed", "hi"},
		{"", "file", "embed", "file"},
		{"", "", "embed", "*(embed)*"},
		{" ", "", "", "*(nothing to show)*"},
	} {
		if got := joinBody(c.text, c.files, c.stand); got != c.want {
			t.Fatalf("joinBody(%q,%q,%q) = %q, want %q", c.text, c.files, c.stand, got, c.want)
		}
	}
}
