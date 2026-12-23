package main

import (
	"os"
	"strings"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/storerelay"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func testID(t *testing.T) peer.ID {
	t.Helper()
	_, pub, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestStorePoolOffByDefault (slice 3b): with no store listed the rendezvous
// gets no store pool and its relay is go-libp2p's relay service with the
// resources it always had, set on the host exactly as before; storerelay
// is not called. Read from what run() uses, without starting anything.
func TestStorePoolOffByDefault(t *testing.T) {
	for _, v := range []string{"", " ", ",", " , ,"} {
		pool, err := storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": v,
			// The pool's other settings alone switch nothing on.
			"CONCORD_STORE_RELAY_DAILY_GB": "1", "CONCORD_STORE_RELAY_ADDR_DAILY_MB": "1"}))
		if err != nil || pool != nil {
			t.Fatalf("CONCORD_STORE_RELAY_NODES=%q: %v, %v", v, pool, err)
		}
		if opts := relayOption(pool, relay.DefaultResources()); len(opts) != 1 {
			t.Fatalf("no list: %d relay options, want the one relay service", len(opts))
		}
	}
	// run() builds the store pool only when there is one, and gives the
	// host the relay service only when there is none.
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	m := string(src)
	for _, want := range []string{
		"storePool, err := storePoolFromEnv(os.Getenv)",
		"libp2p.New(append(relayOption(storePool, relayRes),",
		"if storePool != nil {\n\t\tsr, err := storerelay.New(h, relayRes, *storePool)",
	} {
		if !strings.Contains(m, want) {
			t.Fatalf("main.go no longer has %q", want)
		}
	}
	if strings.Count(m, "storerelay.New(") != 1 || strings.Contains(m, "EnableRelayService(") {
		t.Fatal("main.go sets a relay service other than through relayOption")
	}
}

// TestStorePoolFromEnv: a list turns the pool on with storerelay's
// defaults; the budgets are the operator's; a value that does not parse
// stops the node.
func TestStorePoolFromEnv(t *testing.T) {
	a, b := testID(t), testID(t)
	pool, err := storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": " " + a.String() + "," + b.String() + "," + a.String()}))
	if err != nil || pool == nil {
		t.Fatal(pool, err)
	}
	if len(pool.Stores) != 2 || pool.Stores[0] != a || pool.Stores[1] != b {
		t.Fatalf("stores %v", pool.Stores)
	}
	d := storerelay.Defaults(nil)
	if pool.DailyBytes != d.DailyBytes || pool.AddrDailyBytes != d.AddrDailyBytes || pool.CircuitBytes != d.CircuitBytes ||
		pool.MaxCircuits != d.MaxCircuits || pool.MaxPerStore != d.MaxPerStore || pool.MaxPerAddr != d.MaxPerAddr {
		t.Fatalf("not the defaults: %+v", pool)
	}
	if len(relayOption(pool, relay.DefaultResources())) != 0 {
		t.Fatal("a store pool and go-libp2p's relay service both")
	}
	pool, err = storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": a.String(),
		"CONCORD_STORE_RELAY_DAILY_GB": "2.5", "CONCORD_STORE_RELAY_ADDR_DAILY_MB": "64"}))
	if err != nil || pool.DailyBytes != 2.5e9 || pool.AddrDailyBytes != 64<<20 {
		t.Fatal(pool, err)
	}
	for _, bad := range []map[string]string{
		{"CONCORD_STORE_RELAY_NODES": "not-a-node"},
		{"CONCORD_STORE_RELAY_NODES": a.String(), "CONCORD_STORE_RELAY_DAILY_GB": "0"},
		{"CONCORD_STORE_RELAY_NODES": a.String(), "CONCORD_STORE_RELAY_DAILY_GB": "-1"},
		{"CONCORD_STORE_RELAY_NODES": a.String(), "CONCORD_STORE_RELAY_DAILY_GB": "x"},
		{"CONCORD_STORE_RELAY_NODES": a.String(), "CONCORD_STORE_RELAY_DAILY_GB": "1e9"},
		{"CONCORD_STORE_RELAY_NODES": a.String(), "CONCORD_STORE_RELAY_ADDR_DAILY_MB": "0"},
		{"CONCORD_STORE_RELAY_NODES": a.String(), "CONCORD_STORE_RELAY_ADDR_DAILY_MB": "NaN"},
	} {
		if p, err := storePoolFromEnv(envOf(bad)); err == nil {
			t.Errorf("%v taken: %+v", bad, p)
		}
	}
}

// TestStorePoolBehindFly: behind fly.io the libp2p port's socket peer is
// the edge, so no store circuit is taken, and the node says so.
func TestStorePoolBehindFly(t *testing.T) {
	was := behindFly
	t.Cleanup(func() { behindFly = was })
	behindFly = true
	pool, err := storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": testID(t).String()}))
	if err != nil || pool == nil || pool.ClientKey == nil {
		t.Fatal(pool, err)
	}
	if _, ok := pool.ClientKey(nil); ok {
		t.Fatal("a client address taken behind fly")
	}
	if !strings.Contains(storePoolNote(pool), "REFUSING") {
		t.Fatal(storePoolNote(pool))
	}
	behindFly = false
	pool, _ = storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": testID(t).String()}))
	if strings.Contains(storePoolNote(pool), "REFUSING") {
		t.Fatal("not behind fly, the connection's address is the client's")
	}
	if k, ok := pool.ClientKey(addrConn{a: ma.StringCast("/ip4/198.51.100.7/tcp/1")}); !ok || k != "198.51.100.7" {
		t.Fatalf("not behind fly, a public address: %q %v", k, ok)
	}
}
