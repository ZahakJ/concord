package cli

import (
	"slices"
	"testing"
)

func TestSplitJoinLink(t *testing.T) {
	rest, link := SplitJoinLink([]string{"--version", "concord://join?c=CP1x", "concord://other"})
	if link != "concord://join?c=CP1x" || !slices.Equal(rest, []string{"--version", "concord://other"}) {
		t.Fatalf("rest %v link %q", rest, link)
	}
	rest, link = SplitJoinLink([]string{"-h"})
	if link != "" || !slices.Equal(rest, []string{"-h"}) {
		t.Fatalf("rest %v link %q", rest, link)
	}
	if _, link = SplitJoinLink([]string{"CONCORD:join?c=CP1y"}); link != "CONCORD:join?c=CP1y" {
		t.Fatalf("a scheme in capitals: %q", link)
	}
}
