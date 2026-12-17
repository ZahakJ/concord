package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mailbox"
)

func init() { contactNodesAnyAddr.Store(true) }

// testRendezvousMailbox is testRendezvous with the mailbox service on it, as
// the real rendezvous node has.
func testRendezvousMailbox(t *testing.T, ctx context.Context) string {
	t.Helper()
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Security(noise.ID, noise.New),
	)
	if err != nil {
		t.Fatalf("rendezvous host: %v", err)
	}
	if _, err := relay.New(h); err != nil {
		t.Fatalf("rendezvous relay: %v", err)
	}
	kdht, err := dht.New(h, dht.Mode(dht.ModeServer))
	if err != nil {
		t.Fatalf("rendezvous dht: %v", err)
	}
	_ = kdht.Bootstrap(ctx)
	mailbox.NewService(mailbox.New()).Attach(ctx, h)
	t.Cleanup(func() { _ = kdht.Close(); _ = h.Close() })
	return fmt.Sprintf("%s/p2p/%s", h.Addrs()[0], h.ID())
}

func TestContactCodeRoundTripAndTamper(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keys, err := deriveContactKeys(make([]byte, 32), contactLinkLabel, make([]byte, contactIDLen))
	if err != nil {
		t.Fatal(err)
	}
	c := contactCode{
		Account: pub, LinkID: make([]byte, contactIDLen), Tag: keys.Tag(), Seal: keys.Seal.PublicKey().Bytes(),
		Nodes: []string{"/dns4/rdv.example.org/tcp/4001/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ"},
		Hint:  "Avicenna",
	}
	c.Sig = ed25519.Sign(priv, contactSigned(contactLinkLabel, c.body()))
	code := encodeContactCode(c)
	got, err := decodeContactCode(code)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Hint != "Avicenna" || len(got.Nodes) != 1 || string(got.Account) != string(pub) {
		t.Fatalf("round trip lost fields: %+v", got)
	}
	if ContactCodeIn("concord://contact?c="+code) != code {
		t.Fatal("ContactCodeIn did not find the code in its link")
	}
	if len(contactLinkURL(code)) > 600 {
		t.Fatalf("link is %d characters, too long for a modest QR", len(contactLinkURL(code)))
	}
	// Any altered field fails the signature.
	alt := c
	alt.Hint = "Someone"
	if _, err := decodeContactCode(encodeContactCode(alt)); err == nil {
		t.Fatal("an altered name hint verified")
	}
	alt = c
	alt.Seal = make([]byte, 32)
	alt.Seal[0] = 9
	if _, err := decodeContactCode(encodeContactCode(alt)); err == nil {
		t.Fatal("a swapped sealing key verified")
	}
	if _, err := decodeContactCode(code + "AA"); err == nil {
		t.Fatal("trailing bytes were accepted")
	}
}

func TestContactNodeAddressPolicy(t *testing.T) {
	contactNodesAnyAddr.Store(false)
	defer contactNodesAnyAddr.Store(true)
	ctx := context.Background()
	for _, a := range []string{
		"/ip4/127.0.0.1/tcp/4001/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ",
		"/ip4/192.168.1.5/tcp/4001/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ",
		"/ip6/::1/tcp/4001/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ",
		"/dns4/localhost/tcp/4001/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ",
	} {
		if _, err := contactNodeInfo(ctx, a); err == nil {
			t.Errorf("%s was accepted", a)
		}
	}
	if _, err := contactNodeInfo(ctx, "/ip4/8.8.8.8/tcp/4001/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ"); err != nil {
		t.Errorf("a public address was refused: %v", err)
	}
}

// pendingFrom is the nonce of a pending request from fpr in s's tray, or "".
func pendingFrom(s *Service, fpr string) string {
	for _, r := range s.ContactRequests() {
		if r.From == fpr {
			return r.Nonce
		}
	}
	return ""
}

// The whole path: a request goes to the link's box, the owner accepts, the
// requester takes the answer and is seated in a one-to-one with the owner.
// The owner is offline when the request is sent, and the requester is
// offline when it is accepted.
func TestContactLinkRequestAcceptOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvousMailbox(t, ctx)
	ownerDir, reqDir := t.TempDir(), t.TempDir()
	owner, err := Start(ctx, Config{DataDir: ownerDir, Passphrase: "test-pass", DisableMDNS: true, BootstrapPeers: []string{boot}})
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDisplayName("Avicenna"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return len(owner.contactNodesForLink()) > 0 }, "owner has no rendezvous")
	link, err := owner.MintContactLink(false, "bio")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if !link.Live || link.Label != "bio" || !strings.HasPrefix(link.URL, "concord://contact?c=CC1") {
		t.Fatalf("link view: %+v", link)
	}
	ownerFpr := owner.Fingerprint()
	_ = owner.Close()

	req, err := Start(ctx, Config{DataDir: reqDir, Passphrase: "test-pass", DisableMDNS: true, BootstrapPeers: []string{boot}})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return len(req.contactNodesForLink()) > 0 }, "requester has no rendezvous")
	p, err := req.PreviewContactLink(link.URL)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if p.Fingerprint != ownerFpr || p.Hint != "Avicenna" || !p.KnownHost || p.Self {
		t.Fatalf("preview: %+v", p)
	}
	delivered, err := req.SendContactRequest(link.URL, "we met at the reading group")
	if err != nil || !delivered {
		t.Fatalf("send: delivered=%v err=%v", delivered, err)
	}
	if _, err := req.SendContactRequest(link.URL, "again"); err == nil {
		t.Fatal("a second request to the same person went out at once")
	}
	reqFpr := req.Fingerprint()

	// The owner comes back and finds it.
	owner = startServiceOn(t, ctx, ownerDir, boot)
	var nonce string
	waitUntil(t, 60*time.Second, func() bool {
		owner.SweepContacts(true)
		nonce = pendingFrom(owner, reqFpr)
		return nonce != ""
	}, "the request never reached the owner")
	rv := owner.ContactRequests()[0]
	if rv.Note != "we met at the reading group" || rv.Label != "bio" {
		t.Fatalf("tray row: %+v", rv)
	}
	// Nothing has been joined by anyone yet.
	if owner.findPeerDM(reqFpr) != nil || req.findPeerDM(ownerFpr) != nil {
		t.Fatal("a conversation exists before the accept")
	}

	// The requester goes away; the owner accepts.
	_ = req.Close()
	if err := owner.AcceptContactRequest(nonce); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if pendingFrom(owner, reqFpr) != "" {
		t.Fatal("the request is still pending after the accept")
	}
	dm := owner.findPeerDM(reqFpr)
	if dm == nil {
		t.Fatal("no conversation on the owner after the accept")
	}
	// Let the reply reach the node.
	waitUntil(t, 30*time.Second, func() bool {
		owner.contactMu.Lock()
		_, sent := owner.contactAnswered[nonce]
		owner.contactMu.Unlock()
		return sent
	}, "the owner never answered")
	time.Sleep(time.Second)

	req = startServiceOn(t, ctx, reqDir, boot)
	waitUntil(t, 90*time.Second, func() bool {
		req.SweepContacts(true)
		return owner.guildHasMember(dm.ID, reqFpr)
	}, "the requester was never seated")
	waitUntil(t, 30*time.Second, func() bool {
		oneToOne, isDM := req.dmSenderRole(dm.ID, ownerFpr)
		return oneToOne && isDM
	}, "the requester's side is not a one-to-one with the owner")
}

// contactRequestEnv builds a sealed request on owner's link from a fresh
// account key, as a requester's client would.
func contactRequestEnv(t *testing.T, link ContactLinkView, name string) (env []byte, from string) {
	t.Helper()
	c, err := decodeContactCode(link.Code)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	for !identity.UsableAccountKey(pub) {
		pub, priv, _ = ed25519.GenerateKey(rand.Reader)
	}
	nonce := make([]byte, contactIDLen)
	_, _ = rand.Read(nonce)
	rk := make([]byte, 32)
	rk[0] = 9
	body, _ := json.Marshal(contactRequest{
		Link: c.LinkID, Owner: c.Account, From: pub, Name: name, Nonce: nonce, At: time.Now().UnixMilli(),
		ReplyTag: make([]byte, contactTagLen), ReplyKey: rk, ReplyNodes: c.Nodes,
	})
	plain, _ := json.Marshal(contactEnvelope{K: "creq", R: body, S: ed25519.Sign(priv, contactSigned(contactRequestLabel, body))})
	env, err = sealContact(c.Seal, plain)
	if err != nil {
		t.Fatal(err)
	}
	return env, identity.FingerprintOf(pub)
}

func linkKeys(t *testing.T, s *Service, id string) contactKeys {
	t.Helper()
	raw, _ := hex.DecodeString(id)
	k, err := deriveContactKeys(s.id.Seed(), contactLinkLabel, raw)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// A link posted in public: the hourly and pending limits hold, the overflow
// is counted, a revoked link takes nothing, a one-time link takes five and is
// spent by the first accept, and another link is untouched by all of it.
func TestContactLinkLimitsAndRevoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvousMailbox(t, ctx)
	owner := startServiceOn(t, ctx, t.TempDir(), boot)
	waitUntil(t, 30*time.Second, func() bool { return len(owner.contactNodesForLink()) > 0 }, "owner has no rendezvous")
	public, err := owner.MintContactLink(false, "public")
	if err != nil {
		t.Fatal(err)
	}
	other, err := owner.MintContactLink(false, "friends")
	if err != nil {
		t.Fatal(err)
	}
	once, err := owner.MintContactLink(true, "for Sam")
	if err != nil {
		t.Fatal(err)
	}
	pk, ok := linkKeys(t, owner, public.ID), linkKeys(t, owner, other.ID)
	kept := 0
	for i := 0; i < 40; i++ {
		env, _ := contactRequestEnv(t, public, fmt.Sprintf("bot%d", i))
		if _, keep := owner.takeContactEnvelope(public.ID, pk, env); keep {
			kept++
		}
	}
	if kept != contactLinkHourly {
		t.Fatalf("kept %d requests in an hour, want %d", kept, contactLinkHourly)
	}
	var pv ContactLinkView
	for _, l := range owner.ContactLinks() {
		if l.ID == public.ID {
			pv = l
		}
	}
	if pv.Dropped != 10 || pv.Pending != contactLinkHourly {
		t.Fatalf("public link: pending %d dropped %d, want %d and 10", pv.Pending, pv.Dropped, contactLinkHourly)
	}
	// The other link is unaffected.
	env, friend := contactRequestEnv(t, other, "friend")
	if _, keep := owner.takeContactEnvelope(other.ID, ok, env); !keep || pendingFrom(owner, friend) == "" {
		t.Fatal("a request on the other link was not taken")
	}
	// Replaying the same envelope adds nothing.
	before := len(owner.ContactRequests())
	owner.takeContactEnvelope(other.ID, ok, env)
	if len(owner.ContactRequests()) != before {
		t.Fatal("a replayed request made a second row")
	}

	// Revoke: nothing more is taken, and what waited goes.
	if err := owner.RevokeContactLink(public.ID); err != nil {
		t.Fatal(err)
	}
	env, late := contactRequestEnv(t, public, "late")
	if _, keep := owner.takeContactEnvelope(public.ID, pk, env); keep || pendingFrom(owner, late) != "" {
		t.Fatal("a revoked link took a request")
	}
	for _, r := range owner.ContactRequests() {
		if r.Link == public.ID {
			t.Fatal("a request on a revoked link is still in the tray")
		}
	}
	if pendingFrom(owner, friend) == "" {
		t.Fatal("revoking one link dropped another link's request")
	}

	// One-time: five may wait; the first accept spends it.
	unk := linkKeys(t, owner, once.ID)
	var first string
	for i := 0; i < 7; i++ {
		env, f := contactRequestEnv(t, once, fmt.Sprintf("sam%d", i))
		_, keep := owner.takeContactEnvelope(once.ID, unk, env)
		if i < contactOncePending && !keep || i >= contactOncePending && keep {
			t.Fatalf("one-time link, request %d: keep=%v", i, keep)
		}
		if i == 0 {
			first = f
		}
	}
	if err := owner.AcceptContactRequest(pendingFrom(owner, first)); err != nil {
		t.Fatalf("accept on the one-time link: %v", err)
	}
	for _, l := range owner.ContactLinks() {
		if l.ID == once.ID && (l.Live || !l.Spent) {
			t.Fatalf("one-time link after an accept: %+v", l)
		}
	}
	for _, r := range owner.ContactRequests() {
		if r.Link == once.ID {
			t.Fatal("other requests on a spent one-time link still wait")
		}
	}
	env, _ = contactRequestEnv(t, once, "sam9")
	if _, keep := owner.takeContactEnvelope(once.ID, unk, env); keep {
		t.Fatal("a spent one-time link took a request")
	}

	// A decline is remembered: the same account's next request is ignored.
	n := pendingFrom(owner, friend)
	if err := owner.DeclineContactRequest(n, false); err != nil {
		t.Fatal(err)
	}
	if pendingFrom(owner, friend) != "" {
		t.Fatal("a declined request is still pending")
	}
}

// Merges are monotone: a revoke is not undone by a later label edit, and a
// request's state never moves back.
func TestContactMergeMonotone(t *testing.T) {
	mine := contactLinkRec{ID: "a", Revoked: true, Label: "old", LabelAt: 1}
	if !mergeContactLink(&mine, contactLinkRec{ID: "a", Label: "new", LabelAt: 5}) || !mine.Revoked || mine.Label != "new" {
		t.Fatalf("label edit after a revoke: %+v", mine)
	}
	mine = contactLinkRec{ID: "a", Spent: "X"}
	mergeContactLink(&mine, contactLinkRec{ID: "a", Spent: "Y"})
	if mine.Spent != "X" {
		t.Fatal("spent changed hands")
	}
	r := contactReqRec{State: contactAccepted, DM: "b"}
	if ch, _ := mergeContactReq(&r, contactReqRec{State: contactDeclined}); ch || r.State != contactAccepted {
		t.Fatal("a stale decline beat an accept")
	}
	ch, lost := mergeContactReq(&r, contactReqRec{State: contactAccepted, DM: "a"})
	if !ch || r.DM != "a" || lost != "b" {
		t.Fatalf("two accepts: dm %q lost %q", r.DM, lost)
	}
	if ch, _ := mergeContactReq(&r, contactReqRec{State: contactAccepted, DM: "c"}); ch || r.DM != "a" {
		t.Fatal("the higher DM id won")
	}
}

// Across the owner's devices: a link made on the desk is drained by the
// phone, the request shows on both, the phone accepts, the desk learns the
// accept, its door admits the requester to that DM and nobody else, and the
// requester is seated.
func TestContactLinkTwoDevices(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvousMailbox(t, ctx)
	desk, phone, _, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	req := startServiceOn(t, ctx, t.TempDir(), boot)
	stranger := startServiceOn(t, ctx, t.TempDir(), boot)
	waitUntil(t, 30*time.Second, func() bool {
		return len(desk.contactNodesForLink()) > 0 && len(req.contactNodesForLink()) > 0
	}, "no rendezvous")

	link, err := desk.MintContactLink(false, "bio")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 60*time.Second, func() bool {
		for _, l := range phone.ContactLinks() {
			if l.ID == link.ID && l.Label == "bio" && l.Live {
				return true
			}
		}
		return false
	}, "the phone never learned the desk's link")

	if _, err := req.SendContactRequest(link.Code, "hello"); err != nil {
		t.Fatal(err)
	}
	reqFpr := req.Fingerprint()
	// The phone drains; the request is not acked, so the desk sees it at the
	// node as well, besides by sync.
	var nonce string
	waitUntil(t, 60*time.Second, func() bool {
		phone.SweepContacts(true)
		nonce = pendingFrom(phone, reqFpr)
		return nonce != ""
	}, "the phone never saw the request")
	waitUntil(t, 60*time.Second, func() bool {
		desk.SweepContacts(true)
		return pendingFrom(desk, reqFpr) == nonce
	}, "the desk never saw the request")

	if err := phone.AcceptContactRequest(nonce); err != nil {
		t.Fatalf("accept on the phone: %v", err)
	}
	dm := phone.findPeerDM(reqFpr)
	if dm == nil {
		t.Fatal("no DM on the phone")
	}
	waitUntil(t, 60*time.Second, func() bool {
		return pendingFrom(desk, reqFpr) == "" && desk.contactDoorAdmits(dm.ID, reqFpr)
	}, "the desk never learned the accept")
	if desk.contactDoorAdmits(dm.ID, stranger.Fingerprint()) {
		t.Fatal("the accept admits someone else")
	}

	// The door's hold on a freshly started device with a sibling (door.go
	// ownerDeviceBehind) only delays this, by up to a minute; not under test.
	phone.noteGovSynced(dm.ID)
	waitUntil(t, 90*time.Second, func() bool {
		phone.answerAcceptedRequests(true)
		req.SweepContacts(true)
		return phone.guildHasMember(dm.ID, reqFpr)
	}, "the requester was never seated")
	if oneToOne, isDM := req.dmSenderRole(dm.ID, desk.Fingerprint()); !oneToOne || !isDM {
		t.Fatal("the requester's DM is not a one-to-one with the owner")
	}
}

// Review finding 1 and 10: an answer, or a pushed or requested code, that
// names a guild this device already holds never deletes it.
func TestContactReplyNeverDeletesAHeldGuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvousMailbox(t, ctx)
	victim := startServiceOn(t, ctx, t.TempDir(), boot)
	g, err := victim.CreateGuild("kept")
	if err != nil {
		t.Fatal(err)
	}
	code, err := victim.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	attacker := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	victim.contactMu.Lock()
	victim.contacts.Out["n1"] = &contactOut{Nonce: "n1", Owner: attacker, DM: g.ID, Code: code, Sent: time.Now().UnixMilli()}
	victim.contactMu.Unlock()
	victim.redeemContactReply("n1")
	if !tracked(victim, g.ID) {
		t.Fatal("an answer naming a held guild deleted it")
	}
	victim.contactMu.Lock()
	joined := victim.contacts.Out["n1"].Joined
	victim.contactMu.Unlock()
	if !joined {
		t.Fatal("the request was not ended")
	}

	victim.reqMu.Lock()
	victim.requests[attacker] = MessageRequest{From: attacker, Code: code, At: time.Now().UnixMilli()}
	victim.reqMu.Unlock()
	_, _ = victim.AcceptMessageRequest(attacker)
	if !tracked(victim, g.ID) {
		t.Fatal("accepting a message request whose code names a held guild deleted it")
	}
}

func TestContactNodeAddressForms(t *testing.T) {
	contactNodesAnyAddr.Store(false)
	defer contactNodesAnyAddr.Store(true)
	const id = "/p2p/12D3KooWGzBkr3aYMxJm6qjG6oWfBHnKa4zUuhRK2v4C6GsrCbJQ"
	for _, a := range []string{
		"/ip4/100.100.1.1/tcp/1",
		"/ip4/0.1.2.3/tcp/1",
		"/ip6/64:ff9b::a00:1/tcp/1",
		"/ip6/2002:c0a8:101::1/tcp/1",
		"/ip6/::ffff:10.0.0.1/tcp/1",
		"/ip6/::a00:1/tcp/1",
		"/dnsaddr/example.org",
	} {
		if _, err := contactNodeInfo(context.Background(), a+id); err == nil {
			t.Errorf("%s was accepted", a)
		}
	}
	var g contactGater
	for _, a := range []string{"/ip4/192.168.1.1/tcp/1", "/ip4/127.0.0.1/tcp/1", "/ip4/100.64.0.1/tcp/1"} {
		m, _ := ma.NewMultiaddr(a)
		if g.InterceptAddrDial("", m) {
			t.Errorf("the dial gate let %s through", a)
		}
	}
	m, _ := ma.NewMultiaddr("/ip4/8.8.8.8/tcp/1")
	if !g.InterceptAddrDial("", m) {
		t.Error("the dial gate refused a public address")
	}
}

// Review finding 3: intake bounds. An oversized reply hint is refused; one
// person cannot churn the tray with replacements; a request turned away over
// a limit is judged afresh when it comes again.
func TestContactIntakeBounds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvousMailbox(t, ctx)
	owner := startServiceOn(t, ctx, t.TempDir(), boot)
	waitUntil(t, 30*time.Second, func() bool { return len(owner.contactNodesForLink()) > 0 }, "no rendezvous")
	link, err := owner.MintContactLink(false, "")
	if err != nil {
		t.Fatal(err)
	}
	keys := linkKeys(t, owner, link.ID)
	c, _ := decodeContactCode(link.Code)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	for !identity.UsableAccountKey(pub) {
		pub, priv, _ = ed25519.GenerateKey(rand.Reader)
	}
	build := func(nodes []string, name string) []byte {
		nonce := make([]byte, contactIDLen)
		_, _ = rand.Read(nonce)
		rk := make([]byte, 32)
		rk[0] = 9
		body, _ := json.Marshal(contactRequest{
			Link: c.LinkID, Owner: c.Account, From: pub, Name: name, Nonce: nonce, At: time.Now().UnixMilli(),
			ReplyTag: make([]byte, contactTagLen), ReplyKey: rk, ReplyNodes: nodes,
		})
		plain, _ := json.Marshal(contactEnvelope{K: "creq", R: body, S: ed25519.Sign(priv, contactSigned(contactRequestLabel, body))})
		env, _ := sealContact(c.Seal, plain)
		return env
	}
	if _, keep := owner.takeContactEnvelope(link.ID, keys, build([]string{strings.Repeat("<", 1500)}, "x")); keep {
		t.Fatal("an oversized reply hint was taken")
	}
	if _, keep := owner.takeContactEnvelope(link.ID, keys, build(c.Nodes, "first‮name")); !keep {
		t.Fatal("a good request was not taken")
	}
	if r := owner.ContactRequests(); len(r) != 1 || r[0].Name != "firstname" {
		t.Fatalf("tray: %+v (bidi control kept?)", r)
	}
	if _, keep := owner.takeContactEnvelope(link.ID, keys, build(c.Nodes, "second")); keep {
		t.Fatal("a replacement within a day was taken")
	}
	if r := owner.ContactRequests(); len(r) != 1 || r[0].Name != "firstname" {
		t.Fatalf("the replacement changed the tray: %+v", r)
	}

	// Over the hourly limit: not remembered, so taken later.
	owner.contactMu.Lock()
	for i := 0; i < contactLinkHourly; i++ {
		owner.contacts.hourly[link.ID] = append(owner.contacts.hourly[link.ID], time.Now().UnixMilli())
	}
	owner.contactMu.Unlock()
	pub, priv, _ = ed25519.GenerateKey(rand.Reader)
	for !identity.UsableAccountKey(pub) {
		pub, priv, _ = ed25519.GenerateKey(rand.Reader)
	}
	env := build(c.Nodes, "late")
	if _, keep := owner.takeContactEnvelope(link.ID, keys, env); keep {
		t.Fatal("taken over the hourly limit")
	}
	owner.contactMu.Lock()
	owner.contacts.hourly[link.ID] = nil
	owner.contactMu.Unlock()
	if _, keep := owner.takeContactEnvelope(link.ID, keys, env); !keep {
		t.Fatal("a request turned away by the hourly limit stayed turned away")
	}
}
