// Package cli is the command-line front door every shipped Concord binary goes
// through before it does anything else.
//
// It exists because the app binaries used to ignore their arguments: running
// `concord --version` opened the default profile, bound the default port and,
// for the desktop build, relocated the binary into the install home — all to
// answer a question that needs none of it. Parse runs first in each main, and
// when it says the program is done, the program exits before touching the
// disk, the keystore or the network.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/ZahakJ/concord/internal/version"
)

// VersionLine is what --version prints: the stamped release (or "dev" for an
// unstamped build), which build of Concord this is, and the platform it was
// compiled for — the three things a bug report needs and a user can't see.
func VersionLine(flavour string) string {
	return fmt.Sprintf("concord %s (%s, %s/%s)", version.Version, flavour, runtime.GOOS, runtime.GOARCH)
}

// Parse adds --version to fs, parses args with it, and settles the cases
// where the binary must not start: --version prints VersionLine(flavour) and
// --help prints usage, both to stdout with status 0; an unknown flag or a
// stray argument prints usage to stderr with status 2, the convention for a
// command-line mistake. done reports whether the caller must exit with code.
//
// Go's flag package accepts every flag with one dash or two, so --version,
// -version, --help, -help and -h all work without listing each spelling.
func Parse(fs *flag.FlagSet, args []string, flavour, usage string, stdout, stderr io.Writer) (done bool, code int) {
	showVersion := fs.Bool("version", false, "print the version and exit")
	// The flag package's own error line quotes what it refused ("invalid
	// boolean value %q", "bad flag syntax: %s"), and what it refused may be
	// a passphrase typed where it does not belong. The line is written here
	// instead, naming the mistake and never the text.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}

	err := fs.Parse(stripLaunchServices(args))
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		fmt.Fprint(stdout, BuiltInRendezvousNote())
		return true, 0
	case err != nil:
		fmt.Fprintf(stderr, "%s: %s\n", fs.Name(), parseMistake(err))
		fmt.Fprint(stderr, usage)
		return true, 2
	case fs.NArg() > 0:
		// Not repeated: a stray word on the command line is as likely to be
		// a secret as a typo, and stderr is kept in logs.
		fmt.Fprintf(stderr, "%s: unexpected argument (%d given; not repeated here in case it is a secret, which never belongs on the command line)\n", fs.Name(), fs.NArg())
		fmt.Fprint(stderr, usage)
		return true, 2
	case *showVersion:
		fmt.Fprintln(stdout, VersionLine(flavour))
		if hosts := version.RendezvousHosts(); len(hosts) > 0 {
			fmt.Fprintf(stdout, "built-in rendezvous: %s\n", strings.Join(hosts, ", "))
		}
		return true, 0
	}
	return false, 0
}

// parseMistake says what was wrong with the flags without quoting any of
// the text that was typed, which may be a secret.
func parseMistake(err error) string {
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined"):
		return "unknown flag (not repeated here in case it is a secret)"
	case strings.HasPrefix(msg, "flag needs an argument"):
		return msg // only the name of a flag this binary defines
	default:
		return "a flag was given a value it does not take (not repeated here in case it is a secret)"
	}
}

// SplitJoinLink takes a concord: URL out of the arguments, the way the OS
// hands one over when a link is opened (PERSONAL-INVITES 4.3). A link comes
// alone: the OS starts the handler as `<exe> "%1"`, and a launcher that does
// not escape a quote inside the link turns its tail into further arguments,
// so with a link present any other argument is refused rather than parsed.
// Without a link the arguments are returned as they are. The app judges what
// is inside the link.
func SplitJoinLink(args []string) (rest []string, link string, err error) {
	for _, a := range args {
		if isConcordURL(a) {
			if len(args) != 1 {
				return nil, "", errors.New("a concord: link must be the only argument")
			}
			return nil, a, nil
		}
	}
	return args, "", nil
}

func isConcordURL(a string) bool {
	return len(a) >= 8 && strings.EqualFold(a[:8], "concord:")
}

// StartArgs is what a main does with its arguments: a concord: link alone
// is returned to be held; a link with anything else is refused with status 2;
// otherwise the flags are parsed as Parse does.
func StartArgs(fs *flag.FlagSet, args []string, flavour, usage string, stdout, stderr io.Writer) (link string, done bool, code int) {
	rest, link, err := SplitJoinLink(args)
	if err != nil {
		fmt.Fprintf(stderr, "concord: %v\n", err)
		return "", true, 2
	}
	if link != "" {
		return link, false, 0
	}
	done, code = Parse(fs, rest, flavour, usage, stdout, stderr)
	return "", done, code
}

// BuiltInRendezvousNote is the --help paragraph naming the rendezvous built in
// to this copy, or "" for a build with none. Said out loud because that node
// sees every new user's peer id and network address, and when they are online.
func BuiltInRendezvousNote() string {
	hosts := version.RendezvousHosts()
	if len(hosts) == 0 {
		return ""
	}
	return fmt.Sprintf("\nBuilt-in rendezvous: %s\n  This copy of Concord meets other people through that node until you set\n  another (Settings > Connection, or CONCORD_BOOTSTRAP). The node sees your\n  peer id, your network address and when you are online; it cannot read\n  anything you send.\n", strings.Join(hosts, ", "))
}

// stripLaunchServices drops the -psn_<n>_<n> argument macOS has handed to
// apps opened from Finder. Current releases no longer send it, but an app
// that exited with a usage error on an older one would never open at all.
func stripLaunchServices(args []string) []string {
	out := args[:0:0]
	for _, a := range args {
		if !strings.HasPrefix(a, "-psn_") {
			out = append(out, a)
		}
	}
	return out
}
