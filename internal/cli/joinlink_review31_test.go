package cli

import (
	"bytes"
	"flag"
	"testing"
)

// Review 31 L1. A link comes alone: Windows starts the handler as
// "<exe>" "%1", and a launcher that does not escape a quote inside the link
// turns its tail into arguments, --uninstall among them. With a link present,
// every other argument is refused.
func TestJoinLinkIsTakenAlone(t *testing.T) {
	for _, args := range [][]string{
		{"concord://join?c=CP1x", "--uninstall"},
		{"--uninstall", "concord://join?c=CP1x"},
		{"concord://join?c=CP1x", "concord://join?c=CP1y"},
	} {
		if rest, link, err := SplitJoinLink(args); err == nil {
			t.Errorf("%q: taken as link %q with %q passed on", args, link, rest)
		}
	}
	rest, link, err := SplitJoinLink([]string{"concord://join?c=CP1x"})
	if err != nil || link != "concord://join?c=CP1x" || len(rest) != 0 {
		t.Fatalf("a link alone: rest %q link %q err %v", rest, link, err)
	}
}

// Review 31 L1. What the desktop main does with its arguments: a link alone
// starts the app holding it; a link with anything else exits refused, before
// any install or uninstall step runs.
func TestDesktopArgumentsTakeTheLink(t *testing.T) {
	var out, errb bytes.Buffer
	newFS := func() (*flag.FlagSet, *bool) {
		fs := flag.NewFlagSet("concord", flag.ContinueOnError)
		return fs, fs.Bool("uninstall", false, "")
	}
	fs, un := newFS()
	link, done, code := StartArgs(fs, []string{"concord://join?c=CP1x"}, "desktop", "usage\n", &out, &errb)
	if done || link != "concord://join?c=CP1x" || *un {
		t.Fatalf("a link alone: link %q done %v code %d uninstall %v", link, done, code, *un)
	}
	fs, un = newFS()
	link, done, code = StartArgs(fs, []string{"concord://join?c=CP1x\"", "--uninstall"}, "desktop", "usage\n", &out, &errb)
	if !done || code != 2 || *un || link != "" {
		t.Fatalf("a link with --uninstall: link %q done %v code %d uninstall %v", link, done, code, *un)
	}
	fs, un = newFS()
	if _, done, _ = StartArgs(fs, []string{"--uninstall"}, "desktop", "usage\n", &out, &errb); done || !*un {
		t.Fatal("--uninstall alone no longer parses")
	}
}
