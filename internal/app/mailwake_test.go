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

// readFirst takes newMailRig's own envelope out of the way. It can land just
// after the read that comes with connecting, and the next sweep is a minute off.
func (r *mailRig) readFirst(t *testing.T) {
	t.Helper()
	r.svc.drainMailbox(r.svc.mailboxNodes()[0])
	r.waitRead(t, 5*time.Second, "the first envelope is still there")
}

// What two nodes hand out is applied one batch after the other: both have a
// copy of every message, and a delete must not overtake its message.
func TestMailFromTwoNodesIsAppliedInTurn(t *testing.T) {
	r := newMailRig(t)
	r.readFirst(t)
	r.svc.mbxApplyMu.Lock() // another node's batch
	r.put("the same from this node")
	go r.svc.drainMailbox(r.svc.mailboxNodes()[0])
	time.Sleep(time.Second)
	still := len(r.box.Drain(r.id())) > 0
	r.svc.mbxApplyMu.Unlock()
	if !still {
		t.Fatal("a second batch was applied beside the first")
	}
	r.waitRead(t, 5*time.Second, "the second batch was never applied")
}

// A return while a node is being read has it read once more: the mail may have
// come after that read was answered.
func TestComingBackDuringAReadReadsAgain(t *testing.T) {
	r := newMailRig(t)
	r.readFirst(t)
	mu := r.svc.mbxDrainLock(r.svc.mailboxNodes()[0])
	mu.Lock()
	r.svc.SetBackground(true)
	r.put("while away")
	r.svc.SetBackground(false)
	time.Sleep(time.Second)
	mu.Unlock()
	r.waitRead(t, 4*time.Second, "a return during a read left the mailbox unread")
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
