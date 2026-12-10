package app

import (
	"context"
	"testing"

	manet "github.com/multiformats/go-multiaddr/net"
)

// A test Service listens on loopback only. Binding every interface puts each
// test node on the LAN (and on a global IPv6 address, where the machine has
// one) for the length of the run, and trips the host's perimeter alarm.
func TestServiceTestsListenOnLoopbackOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := startService(t, ctx)
	addrs := svc.host.Addrs()
	if len(addrs) == 0 {
		t.Fatal("service advertises no addresses")
	}
	for _, a := range addrs {
		if !manet.IsIPLoopback(a) {
			t.Errorf("test service listens on %s, want loopback only", a)
		}
	}
}

// startServiceListening is startService on the given listen addresses, for
// the few tests that need an address other than loopback.
func startServiceListening(t *testing.T, ctx context.Context, listen []string) *Service {
	t.Helper()
	return startServiceInDirListening(t, ctx, t.TempDir(), listen)
}

// startServiceInDirListening is startServiceInDir on the given listen addresses.
func startServiceInDirListening(t *testing.T, ctx context.Context, dir string, listen []string) *Service {
	t.Helper()
	svc, err := Start(ctx, Config{
		DataDir:     dir,
		Passphrase:  "test-pass",
		DisableMDNS: true,
		listenAddrs: listen,
	})
	if err != nil {
		t.Fatalf("Start service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

// lanListen is TCP and QUIC on one LAN address (see lanIP).
func lanListen(ip string) []string {
	return []string{"/ip4/" + ip + "/tcp/0", "/ip4/" + ip + "/udp/0/quic-v1"}
}
