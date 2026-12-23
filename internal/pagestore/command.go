package pagestore

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pages"
)

// NodeUsage is `concord --node --help`.
const NodeUsage = `Usage: concord --node [flags]
       concord --node store code | key | list | find <slot|hash> | rm <allocation> | block <hash>

Runs this machine as a Concord node with the role store: it holds sealed
Social pages for the people it admits by code, or by a blind token bought
with a code (docs/SOCIAL.md §3.2, §3.3). Social is off unless
CONCORD_SOCIAL=1.

Flags:
  --role       the node's roles; only "store" is built (default store)
  --dir        the node's data directory (default: node/ in CONCORD_HOME)
  --listen     comma-separated listen multiaddrs (default /ip4/127.0.0.1/tcp/4002:
               loopback; devices reach a store through a relay, so a public
               address is only for an operator who means it)
  --max-disk   gigabytes the store may use; it holds that ÷ 16 MiB pages
               and refuses more, evicting nothing (default 16)
  --relay      comma-separated rendezvous relays, each a multiaddr ending in
               /p2p/<relay id>, to hold a circuit reservation at and take
               devices' sessions from (default none: no circuit is taken).
               The store dials out to them; nothing new listens. Use relays
               whose operator lists this node (CONCORD_STORE_RELAY_NODES)
               and is not you (docs/SOCIAL.md §3.5)

Operator commands (they act on a running node's disk):
  store code          print a new admission code: good once, for 30 days
  store key           print the token key's id (with CONCORD_STORE_TOKEN=1);
                      every code names it
  store list          every allocation: id, slots, bytes, last touch
  store find <id>     the allocation holding a slot id or an object hash
  store rm <id>       delete an allocation and refuse its keys from now on
  store block <hash>  refuse an object's SHA-256, now and later

Environment:
  CONCORD_SOCIAL           must be 1
  CONCORD_STORE_DAILY_GB   egress a UTC day in GB (default 30; no unlimited)
  CONCORD_STORE_TOKEN      1 admits by blind token instead of code: a code buys
                           one token, and the store cannot tell which code
                           opened which page. The token key is token.key in
                           --dir, made on first use. A backup of --dir restored
                           beside the original brings back spent codes and tokens
`

// ErrSocialOff is the refusal to run any part of the store without the
// Social switch.
var ErrSocialOff = errors.New("Social is off: the store role runs only with CONCORD_SOCIAL=1")

// nodeFlags is the flag set of `concord --node`.
func nodeFlags(defaultDir string, stderr io.Writer) (fs *flag.FlagSet, role, dir, listen, relays *string, maxDisk *float64) {
	fs = flag.NewFlagSet("concord --node", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, NodeUsage) }
	role = fs.String("role", "store", "")
	dir = fs.String("dir", defaultDir, "")
	listen = fs.String("listen", DefaultListen, "")
	maxDisk = fs.Float64("max-disk", 16, "")
	relays = fs.String("relay", "", "")
	return
}

// ParseRelays is --relay: comma-separated multiaddrs, each naming its
// relay's id (/p2p/<id>), and at least one address of it; empty is none.
func ParseRelays(s string) ([]peer.AddrInfo, error) {
	var out []peer.AddrInfo
	at := map[peer.ID]int{}
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		ai, err := peer.AddrInfoFromString(f)
		if err != nil {
			return nil, fmt.Errorf("--relay %q: %w", f, err)
		}
		if len(ai.Addrs) == 0 {
			return nil, fmt.Errorf("--relay %q names no address to dial", f)
		}
		if i, ok := at[ai.ID]; ok {
			out[i].Addrs = append(out[i].Addrs, ai.Addrs...)
			continue
		}
		at[ai.ID] = len(out)
		out = append(out, *ai)
	}
	return out, nil
}

// Command is `concord --node …`. defaultDir is node/ under the profile
// directory; getenv is os.Getenv outside tests.
func Command(ctx context.Context, args []string, defaultDir string, getenv func(string) string, stdout, stderr io.Writer) error {
	if !pages.SocialEnabled(getenv) {
		return ErrSocialOff
	}
	fs, role, dir, listen, relayFlag, maxDisk := nodeFlags(defaultDir, stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *role != "store" {
		return fmt.Errorf("role %q is not built; the only role is store", *role)
	}
	if *dir == "" {
		return errors.New("no data directory: set --dir or CONCORD_HOME")
	}
	if !(*maxDisk > 0 && *maxDisk <= 1e6) {
		return fmt.Errorf("--max-disk %v is not a number of gigabytes above 0", *maxDisk)
	}
	daily, err := DailyBytes(getenv("CONCORD_STORE_DAILY_GB"))
	if err != nil {
		return err
	}
	relays, err := ParseRelays(*relayFlag)
	if err != nil {
		return err
	}
	cfg := Config{Dir: *dir, MaxDisk: int64(*maxDisk * 1e9), DailyBytes: daily, Token: getenv("CONCORD_STORE_TOKEN") == "1", Getenv: getenv, Relays: relays}
	var tokens *Tokens
	if cfg.Token {
		if tokens, err = LoadTokens(*dir); err != nil {
			return err
		}
		cfg.Tokens = tokens
	}

	rest := fs.Args()
	if len(rest) == 0 {
		return RunNode(ctx, cfg, strings.Split(*listen, ","), stdout)
	}
	if rest[0] != "store" || len(rest) < 2 {
		fs.Usage()
		return fmt.Errorf("unknown command %q", strings.Join(rest, " "))
	}
	st, err := Open(cfg, nil)
	if err != nil {
		return err
	}
	defer st.Close()
	switch {
	case rest[1] == "code" && len(rest) == 2:
		code, err := st.NewCode()
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s\n\nIt opens one page on this store, once, within 30 days. Hand it to the person it is for.\n", code)
		return nil
	case rest[1] == "key" && len(rest) == 2:
		if tokens == nil {
			return errors.New("the token is off (CONCORD_STORE_TOKEN=1 switches it on); there is no token key")
		}
		fmt.Fprintf(stdout, "%s\n\nThe id of this store's token key. Every code this store prints names its first\n32 characters, and a device takes no other key. It does not yet prove that\neveryone was given the same key: that check is not built.\n", tokens.ID())
		return nil
	case rest[1] == "list" && len(rest) == 2:
		as, err := st.List()
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ALLOCATION\tSLOTS\tBYTES\tLAST TOUCHED (UTC)")
		for _, a := range as {
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", a.ID, a.Slots, strconv.FormatInt(a.Bytes, 10), time.Unix(a.Touched, 0).UTC().Format(time.DateTime))
		}
		return tw.Flush()
	case rest[1] == "find" && len(rest) == 3:
		ids, err := st.Find(rest[2])
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			fmt.Fprintln(stdout, "No allocation holds it.")
		}
		for _, id := range ids {
			fmt.Fprintln(stdout, id)
		}
		return nil
	case rest[1] == "rm" && len(rest) == 3:
		if err := st.Remove(rest[2]); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Removed. Its keys are refused from now on, and its owner's devices are told when they next write.")
		return nil
	case rest[1] == "block" && len(rest) == 3:
		if err := st.Block(rest[2]); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Blocked. Any copy is deleted and it will not be taken again.")
		return nil
	}
	fs.Usage()
	return fmt.Errorf("unknown command %q", strings.Join(rest, " "))
}
