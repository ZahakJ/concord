package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
)

// A relay named for Social alone takes a store's path, and is nowhere else:
// not among the rendezvous nodes, not in an invite, not in a contact link.
func TestPageRelayForSocialAlone(t *testing.T) {
	const (
		rdv   = "/ip4/198.51.100.7/tcp/4001/p2p/12D3KooWNuxsyuCtq2dNPnqz3KFH663Vw4t3TVPrNoyygr6BPeEa"
		relay = "12D3KooWQBEQR85BYjAVqecnUPgSGdbiUQzAs59EdR8QZhv9N5gH"
		addr  = "203.0.113.1"
		store = "12D3KooWGRUfXGF5yqDwp4yXUW9Jk6Nn8Z6m2YbM2xk7n3mGdZ3P"
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceInDir(t, ctx, t.TempDir())
	if err := s.SetBootstrapLive([]string{rdv}); err != nil {
		t.Fatal(err)
	}
	path := "/p2p/" + relay + "/p2p-circuit/p2p/" + store
	if _, err := s.pageDev(path); !errors.Is(err, pagenet.ErrUnknownRelay) {
		t.Fatalf("a relay nobody named: %v", err)
	}
	t.Setenv(pages.SocialRelayEnv, "/ip4/"+addr+"/tcp/4401/p2p/"+relay)
	if _, err := s.pageDev(path); err != nil {
		t.Fatalf("the relay named for Social: %v", err)
	}
	if n := len(s.bootstrapPeers()); n != 1 {
		t.Fatalf("%d rendezvous nodes, want 1", n)
	}
	g, err := s.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	code, err := s.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	ic, err := decodeInviteCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(append(ic.Bootstrap, ic.OwnerAddr...), " "); !strings.Contains(got, "198.51.100.7") || strings.Contains(got, addr) || strings.Contains(got, relay) {
		t.Fatalf("an invite names %s", got)
	}
	if got := strings.Join(s.contactNodesForLink(), " "); !strings.Contains(got, "198.51.100.7") || strings.Contains(got, relay) {
		t.Fatalf("a contact link names %s", got)
	}
	// One bad address: the rendezvous list still serves, and no half list.
	t.Setenv(pages.SocialRelayEnv, "/ip4/"+addr+"/tcp/4401/p2p/"+relay+",nonsense")
	if n := len(s.pageRelays()); n != 1 {
		t.Fatalf("%d relays with a bad value, want 1", n)
	}
}
