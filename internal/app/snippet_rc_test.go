package app

import (
	"strings"
	"testing"
)

// A large file's message is its v2 token and the line for builds that do not
// know it. The preview (chat list, notification) is a paperclip and the
// caption, never the token and never that line.
func TestSnippetOfALargeFile(t *testing.T) {
	tok := "[file](concord://file/v2/" + strings.Repeat("a", 64) + "/" + strings.Repeat("A", 43) +
		"/104857600/" + strings.Repeat("b", 64) + "/dmlkZW8vbXA0/ZmlsbS5tcDQ/)"
	if got := snippet(tok + "\n" + LargeFileFallbackLine); got != "File" {
		t.Fatalf("bare: %q", got)
	}
	if got := snippet(tok + "\n" + LargeFileFallbackLine + "\nfrom the trip"); got != "File: from the trip" {
		t.Fatalf("captioned: %q", got)
	}
}
