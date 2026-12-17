package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// startUnlisted is startNATed for an unlisted node.
func startUnlisted(t *testing.T, ctx context.Context, dir, boot, ownIP string, unreachable ...string) *Service {
	t.Helper()
	svc, err := Start(ctx, Config{
		DataDir: dir, Passphrase: "test-pass", DisableMDNS: true, Unlisted: true,
		BootstrapPeers: []string{boot},
		listenAddrs: []string{
			fmt.Sprintf("/ip4/%s/tcp/0", ownIP),
			fmt.Sprintf("/ip4/%s/udp/0/quic-v1", ownIP),
		},
		blockedIPs: unreachable,
	})
	if err != nil {
		t.Fatalf("Start unlisted service in %s: %v", dir, err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

// Two unlisted accounts behind different simulated NATs meet through a direct
// message invite, talk over the rendezvous relay, and — after both restart with
// their remembered addresses wiped — find each other again by peer ID alone and
// keep talking. Nothing here can come from the listing: neither node is in it.
func TestUnlistedPairMeetsByInviteAndReconnectsByLookup(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := productionRendezvous(t, ctx)
	aDir, bDir := t.TempDir(), t.TempDir()
	a := startUnlisted(t, ctx, aDir, boot, "127.0.0.2", "127.0.0.3")
	b := startUnlisted(t, ctx, bDir, boot, "127.0.0.3", "127.0.0.2")
	if !a.host.Unlisted() || !b.host.Unlisted() {
		t.Fatal("services did not come up unlisted")
	}

	var code string
	waitUntil(t, 60*time.Second, func() bool {
		var err error
		code, err = a.NewDMInvite()
		return err == nil && code != ""
	}, "no DM invite (the relay reservation never landed?)")
	var dm string
	waitUntil(t, 90*time.Second, func() bool {
		g, err := b.JoinViaInvite(code)
		if err != nil {
			return false
		}
		dm = g.Channels[0].ID
		return true
	}, "the joiner never got into the unlisted inviter's DM")

	send := func(from, to *Service, text string) {
		t.Helper()
		waitUntil(t, 90*time.Second, func() bool {
			if !hasMessage(from, dm, text) {
				if _, err := from.SendMessage(dm, text, "", ""); err != nil {
					return false
				}
			}
			return hasMessage(to, dm, text)
		}, "message never crossed: "+text)
	}
	send(b, a, "first, after the invite")

	// The lookup set names the other side (a handshaken DM peer).
	waitUntil(t, 30*time.Second, func() bool {
		for _, id := range a.unlistedLookupSet() {
			if id == b.host.PeerID() {
				return true
			}
		}
		return false
	}, "the DM peer is missing from the unlisted lookup set")

	// Both go home to new networks: remembered addresses are gone.
	_ = a.Close()
	_ = b.Close()
	for _, d := range []string{aDir, bDir} {
		_ = os.Remove(filepath.Join(d, "peers.json"))
	}
	a = startUnlisted(t, ctx, aDir, boot, "127.0.0.2", "127.0.0.3")
	b = startUnlisted(t, ctx, bDir, boot, "127.0.0.3", "127.0.0.2")
	start := time.Now()
	waitUntil(t, 3*time.Minute, func() bool {
		return a.host.Libp2p().Network().Connectedness(b.host.PeerID()) == 1 // network.Connected
	}, "the unlisted pair never found each other again by lookup")
	t.Logf("reconnected by lookup after %v", time.Since(start).Round(time.Second))
	send(a, b, "second, after both restarted")
	_ = peer.ID("")
}
