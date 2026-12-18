// Command relayprobe proves that a rendezvous's call relay carries media.
//
//	relayprobe [--staged] https://rendezvous.example
//	relayprobe [--staged] --hold 10m --pairs 2 https://rendezvous.example
//
// It asks the gateway for its call servers, as the app does at each call
// start, takes two allocations on every relay listed and sends datagrams
// between them. It exits 0 when every relay carried them, 1 when one did not,
// and 3 when the gateway lists no relay. Credentials are never printed.
//
// With --hold it instead holds --pairs pairs of allocations, each pair in a
// room of its own, and carries voice on all of them at once for that long:
// the load test of docs/CALL-RELAY.md (proving step 3). The relay holds one
// client address to four allocations, so more than two pairs need more than
// one address: run it from several networks at once.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/ZahakJ/concord/internal/relayprobe"
)

func main() {
	staged := flag.Bool("staged", false, "probe the relay a node runs but does not list yet (/turn?staged=1)")
	hold := flag.Duration("hold", 0, "hold pairs of allocations carrying voice for this long, instead of one second")
	pairs := flag.Int("pairs", 2, "with --hold, how many pairs (each is two allocations from this address)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: relayprobe [--staged] [--hold 10m --pairs 2] https://rendezvous.example")
	}
	flag.Parse()
	if flag.NArg() != 1 || *pairs < 1 || *hold < 0 {
		flag.Usage()
		os.Exit(2)
	}
	var (
		results []relayprobe.Result
		err     error
	)
	if *hold > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), *hold+2*time.Minute)
		defer cancel()
		results, err = relayprobe.Hold(ctx, flag.Arg(0), *staged, *pairs, *hold)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		results, err = relayprobe.Gateway(ctx, flag.Arg(0), *staged)
	}
	for _, r := range results {
		fmt.Println(r)
	}
	switch {
	case errors.Is(err, relayprobe.ErrNoRelay):
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	case err != nil:
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
