package app

import (
	"testing"

	"github.com/ZahakJ/concord/internal/version"
)

// An install whose saved bootstrap list predates the rendezvous's HTTPS door
// still dials it: the build's addresses for a node it already lists are
// added. A node it does not list gains nothing, and nothing is duplicated.
func TestSavedBootstrapLearnsTheBuiltInDoor(t *testing.T) {
	const rdv = "12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q"
	const other = "12D3KooWNuxsyuCtq2dNPnqz3KFH663Vw4t3TVPrNoyygr6BPeEa"
	old := version.Rendezvous
	t.Cleanup(func() { version.Rendezvous = old })
	version.Rendezvous = "/dns/rdv.example.com/tcp/4001/p2p/" + rdv + ",/dns/rdv.example.com/tcp/443/tls/ws/p2p/" + rdv

	saved, err := parseBootstrapPeers([]string{
		"/dns/rdv.example.com/tcp/4001/p2p/" + rdv,
		"/ip4/192.0.2.7/tcp/4001/p2p/" + other,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := withBuiltInDoors(saved)
	if len(got) != 2 {
		t.Fatalf("peers = %v", got)
	}
	var addrs []string
	for _, a := range got[0].Addrs {
		addrs = append(addrs, a.String())
	}
	want := []string{"/dns/rdv.example.com/tcp/4001", "/dns/rdv.example.com/tcp/443/tls/ws"}
	if len(addrs) != 2 || addrs[0] != want[0] || addrs[1] != want[1] {
		t.Fatalf("the listed rendezvous dials %v, want %v", addrs, want)
	}
	if len(got[1].Addrs) != 1 {
		t.Fatalf("a node not built in gained addresses: %v", got[1].Addrs)
	}
	if len(saved[0].Addrs) != 1 {
		t.Fatal("the saved list itself was changed")
	}

	version.Rendezvous = ""
	if g := withBuiltInDoors(saved); len(g[0].Addrs) != 1 {
		t.Fatalf("a build with no rendezvous added %v", g[0].Addrs)
	}
}
