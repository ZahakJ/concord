package app

import (
	"context"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/p2p/security/noise"

	"github.com/ZahakJ/concord/internal/mailbox"
)

// mailRig is one service attached to a mailbox node whose store the test can
// see into: what is deposited there and when it has been read. Other nodes
// come before it in the service's list.
type mailRig struct {
	svc *Service
	box *mailbox.Store
}

func newMailRig(t *testing.T, others ...string) *mailRig {
	t.Helper()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Security(noise.ID, noise.New),
	)
	if err != nil {
		t.Fatalf("start mailbox node: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	r := &mailRig{box: mailbox.New()}
	mailbox.NewService(r.box).Attach(ctx, h)
	r.svc = startServiceWithBootstrap(t, ctx, t.TempDir(),
		append(others, h.Addrs()[0].String()+"/p2p/"+h.ID().String()))
	// The node takes deposits only for a mailbox its owner has registered.
	waitUntil(t, 20*time.Second, func() bool { return r.put("first") }, "the mailbox was never registered")
	return r
}

func (r *mailRig) id() string { return mailbox.MailboxID(mailboxKeyOf(r.svc.myCredential)) }

// put leaves an envelope that does not open: it is acked and dropped like any
// other, which is all these tests need to see that the mailbox was read.
func (r *mailRig) put(body string) bool {
	_, ok := r.box.Deposit(r.id(), "someone", []byte(body), time.Hour)
	return ok
}

func (r *mailRig) waitRead(t *testing.T, within time.Duration, why string) {
	t.Helper()
	waitUntil(t, within, func() bool { return len(r.box.Drain(r.id())) == 0 }, why)
}

// Three returns in a row, because the fault was one in three.
func TestComingBackToTheScreenReadsTheMailEveryTime(t *testing.T) {
	r := newMailRig(t)
	for i := 1; i <= 3; i++ {
		r.svc.SetBackground(true)
		if !r.put("while away") {
			t.Fatal("the node refused the deposit")
		}
		r.svc.SetBackground(false)
		r.waitRead(t, 4*time.Second, "a return to the screen left the mailbox unread")
	}
}
