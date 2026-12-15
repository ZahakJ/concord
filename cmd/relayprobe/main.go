// Command relayprobe proves that a rendezvous's call relay carries media.
//
//	relayprobe [--staged] https://rendezvous.example
//
// It asks the gateway for its call servers, as the app does at each call
// start, takes two allocations on every relay listed and sends datagrams
// between them. It exits 0 when every relay carried them, 1 when one did not,
// and 3 when the gateway lists no relay. Credentials are never printed.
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
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: relayprobe [--staged] https://rendezvous.example")
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	results, err := relayprobe.Gateway(ctx, flag.Arg(0), *staged)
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
