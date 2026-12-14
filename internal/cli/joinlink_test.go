package cli

import (
	"slices"
	"testing"
)

func TestSplitJoinLink(t *testing.T) {
	rest, link, err := SplitJoinLink([]string{"-h"})
	if err != nil || link != "" || !slices.Equal(rest, []string{"-h"}) {
		t.Fatalf("rest %v link %q err %v", rest, link, err)
	}
	if _, link, err = SplitJoinLink([]string{"CONCORD:join?c=CP1y"}); err != nil || link != "CONCORD:join?c=CP1y" {
		t.Fatalf("a scheme in capitals: %q %v", link, err)
	}
}
