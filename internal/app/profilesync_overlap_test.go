package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// The race behind the own-device profile flake: an edit made while a push of
// the previous profile was still on its way found the device "sending" and
// started no push of its own; the push in flight delivered the older copy,
// recorded the device as holding it, and stopped. The edit reached the phone
// only on the next own-device beat, half a minute later, past every test's
// wait. Under load the earlier push is slower, so the overlap was likelier.
func TestAnEditDuringAPushIsPushedToo(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, _, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	waitDevice(t, desk, phone.PeerID())
	for _, g := range phone.Guilds() {
		phone.ps.Unsubscribe(domain.GuildMetaTopicID(g.GroupID))
	}
	desk.testPushProfileOnly.Store(true)
	phone.testNoSyncProfile.Store(true)

	// The first push is held on its way until the second edit is made.
	release := make(chan struct{})
	var calls atomic.Int32
	desk.testSayProfile = func(ctx context.Context, p peer.ID, req []byte) ([]byte, error) {
		if calls.Add(1) == 1 {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return desk.host.SayHello(ctx, p, req)
	}

	first := sentinelProfile("first")
	if err := desk.SetProfile(first); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return calls.Load() >= 1 }, "the first push never started")
	second := sentinelProfile("second, made while the first was on its way")
	if err := desk.SetProfile(second); err != nil {
		t.Fatal(err)
	}
	// Past the second edit's own look for devices behind (it finds the
	// first push sending), then the first push goes on.
	time.Sleep(300 * time.Millisecond)
	close(release)
	waitUntil(t, 10*time.Second, func() bool { return profileMatches(phone.SelfProfile(), second) },
		"the edit made during a push waited for the next beat")
}
