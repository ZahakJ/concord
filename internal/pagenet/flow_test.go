package pagenet

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pagestore"
)

// allowed is the verbs each kind of session may send.
var allowed = map[Kind][]string{
	KindToken: {pagestore.VerbTokenKey, pagestore.VerbIssue},
	KindWrite: {pagestore.VerbOpen, pagestore.VerbRenew, pagestore.VerbSlot, pagestore.VerbPut, pagestore.VerbDel, pagestore.VerbDrop},
	KindRead:  {pagestore.VerbGet, pagestore.VerbHeads},
}

// TestThreeKindsNeverShare (§10 slice 3: the token, write and read
// identities are three keys and never share a session). The whole way,
// token to read: every session has a key of its own, is one kind, sends
// only its kind's verbs, and the store sees exactly those keys, each
// through the circuit. The token's two sessions are one with `tokenkey`
// alone and one with `issue` alone; the spend is in a write session.
func TestThreeKindsNeverShare(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	publish(t, w, o)
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := rd.Get(tctx(t), o.slot(), pagestore.HeadName, 1<<20); err != nil {
		t.Fatal(err)
	}
	rd.Close()

	ids, kinds, verbs := w.tr.sessions()
	seenIDs := map[peer.ID]bool{}
	for _, id := range ids {
		if seenIDs[id] {
			t.Fatalf("session %s opened twice", id)
		}
		seenIDs[id] = true
	}
	var order []string
	for _, id := range ids {
		k := kinds[id]
		order = append(order, fmt.Sprintf("%s%v", k, verbs[id]))
		for _, v := range verbs[id] {
			if !slices.Contains(allowed[k], v) {
				t.Errorf("a %s session sent %s", k, v)
			}
		}
	}
	want := []string{"token[tokenkey]", "token[issue]", "write[open]", "write[slot put]", "read[heads get]"}
	if !slices.Equal(order, want) {
		t.Fatalf("sessions %v, want %v", order, want)
	}
	// What the store saw: those keys, through the circuit, and the relay.
	atStore := map[peer.ID]bool{}
	for _, c := range w.s.conns.all() {
		if c.peer == w.r.h.ID() {
			continue
		}
		if !isCircuit(c.remote) {
			t.Errorf("%s reached the store at %s", c.peer, c.remote)
		}
		atStore[c.peer] = true
	}
	if len(atStore) != len(ids) {
		t.Fatalf("the store saw %d peers, the device opened %d sessions", len(atStore), len(ids))
	}
	for _, id := range ids {
		if !atStore[id] {
			t.Fatalf("session %s not seen at the store", id)
		}
	}
}

// TestKeyFetchUnrelatedToIssue (§10 slice 3: the token key is fetched in a
// session unrelated to the one that issues). Two keys; the key's session
// is closed at the store before the issue's is opened; the issue comes at
// least IssueGap of the device's clock after the fetch. A key from a
// contact makes no key session at all.
func TestKeyFetchUnrelatedToIssue(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, w.d, w.clk, o.A)
	if n := len(w.tr.events()); n != 0 {
		t.Fatalf("%d sessions before the fetch's time", n)
	}
	fetchedAt := w.clk.Now()
	issueAt, done, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil || done {
		t.Fatal(done, err)
	}
	if gap := issueAt.Sub(fetchedAt); gap < IssueGap || gap >= IssueGap+IssueSpread {
		t.Fatalf("issue %s after the fetch", gap)
	}
	// Not yet due: nothing dialled.
	before := len(w.tr.events())
	w.clk.Set(issueAt.Add(-time.Second))
	if next, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil || !next.Equal(issueAt) {
		t.Fatalf("early step: %v %v", next, err)
	}
	if len(w.tr.events()) != before {
		t.Fatal("a step that was not due dialled")
	}
	w.clk.Set(issueAt)
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatal(err)
	}
	ids, _, verbs := w.tr.sessions()
	if len(ids) != 2 || ids[0] == ids[1] || !slices.Equal(verbs[ids[0]], []string{"tokenkey"}) || !slices.Equal(verbs[ids[1]], []string{"issue"}) {
		t.Fatalf("sessions %v %v", ids, verbs)
	}
	var keyGone, issueUp time.Time
	for _, c := range w.s.conns.all() {
		if c.peer == ids[0] && !c.up {
			keyGone = c.at
		}
		if c.peer == ids[1] && c.up && issueUp.IsZero() {
			issueUp = c.at
		}
	}
	if keyGone.IsZero() || issueUp.IsZero() || !keyGone.Before(issueUp) {
		t.Fatalf("the key's session ended at the store %v, the issue's began %v", keyGone, issueUp)
	}

	// From a contact: no key session.
	w2 := newWorld(t)
	pk := w2.s.tk.Public()
	if err := w2.d.StartToken(w2.code(t), pk.Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w2.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatal(err)
	}
	ids, _, verbs = w2.tr.sessions()
	if len(ids) != 1 || !slices.Equal(verbs[ids[0]], []string{"issue"}) {
		t.Fatalf("with a contact's key: %v %v", ids, verbs)
	}
}

// TestKeyIDChecked (§10 slice 3: the key is taken only if its id is the one
// the code names). A store that serves a key other than the code's is
// refused at the fetch, nothing is issued, and the way ends there (the
// code is unspent: its own store takes it); a contact's key of another id
// is refused at StartToken.
func TestKeyIDChecked(t *testing.T) {
	w := newWorld(t)
	other := startStore(t, w.r, w.clk)
	// A code of the first store, taken to the other one, which serves its
	// own key.
	code := w.code(t)
	d, err := New(t.TempDir(), other.path(t, w.r), w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	tr := traced(d)
	if err := d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, d, w.clk, newKey(t))
	if _, _, err := d.TokenStep(tctx(t), newKey(t), 1, 2); !errors.Is(err, pagestore.ErrWrongKey) {
		t.Fatalf("a key of another id: %v", err)
	}
	_, _, verbs := tr.sessions()
	for _, vs := range verbs {
		if slices.Contains(vs, pagestore.VerbIssue) {
			t.Fatal("issued for a key the code does not name")
		}
	}
	// The way ends there, said once (review 3a, M2): the code is not
	// shown to the store again, nor a key asked for again.
	if st, err := d.loadState(); err != nil || st != nil {
		t.Fatalf("the state outlived a wrong key: %+v %v", st, err)
	}
	if _, _, err := d.TokenStep(tctx(t), newKey(t), 1, 2); !errors.Is(err, ErrNoToken) {
		t.Fatalf("after a wrong key: %v", err)
	}
	if ids := sessionIDs(tr); len(ids) != 1 {
		t.Fatalf("%d sessions, want the one key fetch", len(ids))
	}
	// The code was not spent: given to its own store it buys a token.
	d3, err := New(t.TempDir(), w.s.path(t, w.r), w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	buyAndSpend(t, d3, w.clk, code, newKey(t))
	// A contact's key of another id.
	d2, _ := New(t.TempDir(), w.s.path(t, w.r), w.r.list(), w.clk.Now)
	if err := d2.StartToken(w.code(t), other.tk.Public().Bytes()); !errors.Is(err, pagestore.ErrWrongKey) {
		t.Fatalf("a contact's key of another id: %v", err)
	}
	// And a CS1 code, or nonsense, is no token code.
	if err := d2.StartToken("CS1-AAAA", nil); !errors.Is(err, ErrNotTokenCode) {
		t.Fatal(err)
	}
}

// TestSpendAfterDelay (§10 slice 3: the token is asked for through the
// relay and spent after the delay). The spend's time is up to two days
// after the issue and named in the state on disk, so a device made again
// from the directory keeps it; before it nothing dials; at it a write
// session opens the allocation, and the state is gone.
func TestSpendAfterDelay(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, w.d, w.clk, o.A)
	next, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	w.clk.Set(next)
	issuedAt := w.clk.Now()
	spendAt, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if d := spendAt.Sub(issuedAt); d < SpendFloor || d >= SpendDelay {
		t.Fatalf("spend %s after the issue", d)
	}
	st, err := w.d.loadState()
	if err != nil || st.Token == nil || st.Code != "" || st.SpendAt != spendAt.Unix() || st.Period != pagestore.Period(spendAt) {
		t.Fatalf("state %+v %v", st, err)
	}
	fi, _ := os.Stat(w.d.statePath())
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v", fi.Mode())
	}
	// A restart: a new device from the same directory.
	d2, err := New(w.d.dir, w.d.path, w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	tr2 := traced(d2)
	w.clk.Set(spendAt.Add(-time.Second))
	if next, done, err := d2.TokenStep(tctx(t), o.A, 1, 2); err != nil || done || !next.Equal(spendAt) {
		t.Fatalf("before the spend: %v %v %v", next, done, err)
	}
	if len(tr2.events()) != 0 {
		t.Fatal("dialled before the spend")
	}
	if as, _ := w.s.st.List(); len(as) != 0 {
		t.Fatal("an allocation before the spend")
	}
	w.clk.Set(spendAt)
	if _, done, err := d2.TokenStep(tctx(t), o.A, 1, 2); err != nil || !done {
		t.Fatalf("spend: %v %v", done, err)
	}
	ids, kinds, verbs := tr2.sessions()
	if len(ids) != 1 || kinds[ids[0]] != KindWrite || !slices.Equal(verbs[ids[0]], []string{"open"}) {
		t.Fatalf("the spend: %v %v %v", ids, kinds, verbs)
	}
	if as, _ := w.s.st.List(); len(as) != 1 {
		t.Fatal("no allocation after the spend")
	}
	if _, err := os.Stat(w.d.statePath()); !os.IsNotExist(err) {
		t.Fatal("the state outlived the spend")
	}
	if _, _, err := d2.TokenStep(tctx(t), o.A, 1, 2); !errors.Is(err, ErrNoToken) {
		t.Fatal(err)
	}
}

// TestSpendRefusedThenRenew: an `open` whose OK was lost is answered
// `refused` the second time; the device then renews and finds its page
// open. A spend tried past its period drops the token.
func TestSpendRefusedThenRenew(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	// Buy a second token and spend it on the page already open.
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	for {
		next, done, err := w.d.TokenStep(tctx(t), o.A, 5, 6)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
		w.clk.Set(next)
	}
	_, _, verbs := w.tr.sessions()
	var last []string
	for _, v := range verbs {
		if slices.Contains(v, "renew") {
			last = v
		}
	}
	if !slices.Equal(last, []string{"open", "renew"}) {
		t.Fatalf("verbs %v", verbs)
	}

	// Past its period.
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		next, _, err := w.d.TokenStep(tctx(t), o.A, 9, 10)
		if err != nil {
			t.Fatal(err)
		}
		w.clk.Set(next)
	}
	w.clk.Add(pagestore.TokenPeriod * time.Second)
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 9, 10); !errors.Is(err, ErrTokenLapsed) {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.d.statePath()); !os.IsNotExist(err) {
		t.Fatal("a lapsed token kept")
	}
}

// TestSpendDraw: the delay is below two days, never within five minutes
// of a period boundary, and spread over the two days.
func TestSpendDraw(t *testing.T) {
	p := pagestore.Period(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)) + 1
	boundary := time.Unix(int64(p)*pagestore.TokenPeriod, 0)
	lo, hi := SpendDelay, time.Duration(0)
	for _, now := range []time.Time{boundary.Add(-24 * time.Hour), boundary.Add(-5 * time.Minute), boundary.Add(-47 * time.Hour), boundary} {
		for i := 0; i < 400; i++ {
			at, err := drawSpend(now)
			if err != nil {
				t.Fatal(err)
			}
			d := at.Sub(now)
			if d < 0 || d >= SpendDelay {
				t.Fatalf("delay %s", d)
			}
			if off := at.Sub(boundary); off > -boundaryGuard && off < boundaryGuard {
				t.Fatalf("spend %s from a boundary", off)
			}
			lo, hi = min(lo, d), max(hi, d)
		}
	}
	if lo > 4*time.Hour || hi < 44*time.Hour {
		t.Fatalf("delays from %s to %s", lo, hi)
	}
	for _, c := range []struct {
		off  time.Duration
		near bool
	}{{0, true}, {4 * time.Minute, true}, {-4 * time.Minute, true}, {-5 * time.Minute, true}, {6 * time.Minute, false}, {-6 * time.Minute, false}, {24 * time.Hour, false}} {
		if nearBoundary(boundary.Add(c.off)) != c.near {
			t.Errorf("%s from a boundary: near %v", c.off, !c.near)
		}
	}
}

// TestNoReadBeforeScreen (§10 slice 3: no read session opens until the
// Social screen does). A device made, buying its token, opening its page
// and publishing, opens no read session and, until the token's first step,
// dials nothing at all: the relay sees no connection from it. The Social
// screen's call is what opens the first read session.
func TestNoReadBeforeScreen(t *testing.T) {
	w := newWorld(t)
	base := w.r.conns.count()
	time.Sleep(300 * time.Millisecond)
	if n := w.r.conns.count(); n != base || len(w.tr.events()) != 0 {
		t.Fatalf("a device that was only made dialled: %d connections at the relay, %d events", n-base, len(w.tr.events()))
	}
	o := newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	publish(t, w, o)
	for _, e := range w.tr.events() {
		if e.kind == KindRead {
			t.Fatalf("a read session before the screen: %+v", e)
		}
	}
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	_, kinds, _ := w.tr.sessions()
	if kinds[rd.ID()] != KindRead {
		t.Fatal("the screen's call opened no read session")
	}
}

// TestSinceSpans (§10 slice 3: `since` takes only the six spans). Every
// other value is refused by the client and nothing is sent; each of the
// six is answered.
func TestSinceSpans(t *testing.T) {
	w := newWorld(t)
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	for _, bad := range []string{"", "2h", "1", "ALL", "1h ", "3600", "since:12345"} {
		if _, err := rd.Heads(tctx(t), bad, 1<<20); !errors.Is(err, pagestore.ErrSpan) {
			t.Fatalf("since %q: %v", bad, err)
		}
	}
	if heads, _, _ := w.s.st.Spent(""); heads != 0 {
		t.Fatal("a refused span reached the store")
	}
	if len(pagestore.Spans) != 6 {
		t.Fatalf("%d spans", len(pagestore.Spans))
	}
	for _, s := range []string{"1h", "6h", "1d", "3d", "7d", "all"} {
		if _, err := rd.Heads(tctx(t), s, 1<<20); err != nil {
			t.Fatalf("since %q: %v", s, err)
		}
		w.clk.Add(61 * time.Second) // one heads a minute a session
	}
}

// TestOneOperatorSetting (§10 slice 3: with one operator for both, the
// setting says so).
func TestOneOperatorSetting(t *testing.T) {
	for _, c := range []struct {
		relay, store string
		same         bool
	}{
		{"Operator", "Operator", true},
		{" operator ", "OPERATOR", true},
		{"Node  One", "node one", true},
		{"Operator", "Another", false},
		{"", "", false},
		{"Operator", "", false},
	} {
		got := OneOperator(c.relay, c.store)
		if (got == OneOperatorText) != c.same || (got != "" && got != OneOperatorText) {
			t.Errorf("%q, %q: %q", c.relay, c.store, got)
		}
	}
	if OneOperatorText != "One operator can see who reads whose page." {
		t.Fatal("the setting's text changed")
	}
}

// TestDirectDialRefused: a device does not dial a store directly. A
// direct address is not a path; a session host given the store's direct
// address anyway refuses the dial at its own gate, and the store sees no
// connection from it.
func TestDirectDialRefused(t *testing.T) {
	w := newWorld(t)
	sid, rid := w.s.h.ID(), w.r.h.ID()
	direct := w.s.h.Network().ListenAddresses()[0].String()
	for _, s := range []string{
		direct + "/p2p/" + sid.String(),
		"/p2p/" + sid.String(),
		w.r.h.Addrs()[0].String() + "/p2p/" + rid.String() + "/p2p-circuit/p2p/" + sid.String() + "/p2p-circuit/p2p/" + rid.String(),
		w.r.h.Addrs()[0].String() + "/p2p/" + rid.String() + "/p2p-circuit",
		w.r.h.Addrs()[0].String() + "/p2p/" + sid.String() + "/p2p-circuit/p2p/" + sid.String(),
	} {
		if _, err := ParsePath(s); !errors.Is(err, ErrNotRelayed) {
			t.Errorf("%s: %v", s, err)
		}
	}
	if _, err := New(t.TempDir(), Path{Relay: peer.AddrInfo{ID: sid, Addrs: w.s.h.Addrs()[:1]}, Store: sid}, []peer.AddrInfo{{ID: sid, Addrs: w.s.h.Addrs()[:1]}}, nil); !errors.Is(err, ErrNotRelayed) {
		t.Fatalf("a path with the store as its relay: %v", err)
	}
	h, err := newHost(w.d.path)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	before := len(w.s.conns.all())
	h.Peerstore().ClearAddrs(sid)
	h.Peerstore().AddAddrs(sid, w.s.h.Network().ListenAddresses(), peerstore.PermanentAddrTTL)
	if _, err := h.Network().DialPeer(tctx(t), sid); err == nil {
		t.Fatal("the store dialled directly")
	}
	// Nor anyone else but the relay.
	if _, err := h.Network().DialPeer(tctx(t), peer.ID("someone")); err == nil {
		t.Fatal("dialled a third peer")
	}
	time.Sleep(100 * time.Millisecond)
	for _, c := range w.s.conns.all()[before:] {
		if c.peer == h.ID() {
			t.Fatalf("the store saw the session at %s", c.remote)
		}
	}
	if h.Network().Connectedness(sid) == network.Connected {
		t.Fatal("connected to the store")
	}
}

// TestGate: the session's gate on its own. The relay is taken only
// directly, the store only through a circuit, nobody else either way, and
// nothing inbound; each check holds by itself, so a dial that got past
// one would still be refused by the next.
func TestGate(t *testing.T) {
	relay, store, other := mustKeyID(t), mustKeyID(t), mustKeyID(t)
	g := gate{relay: relay, store: store}
	direct := ma.StringCast("/ip4/127.0.0.1/tcp/4001")
	circuit := ma.StringCast("/ip4/127.0.0.1/tcp/4001/p2p/" + relay.String() + "/p2p-circuit")
	conn := func(a ma.Multiaddr) network.ConnMultiaddrs { return connAddrs{a} }
	for _, c := range []struct {
		name string
		got  bool
		want bool
	}{
		{"dial relay", g.InterceptPeerDial(relay), true},
		{"dial store", g.InterceptPeerDial(store), true},
		{"dial other", g.InterceptPeerDial(other), false},
		{"relay direct", g.InterceptAddrDial(relay, direct), true},
		{"relay by circuit", g.InterceptAddrDial(relay, circuit), false},
		{"store direct", g.InterceptAddrDial(store, direct), false},
		{"store by circuit", g.InterceptAddrDial(store, circuit), true},
		{"other by circuit", g.InterceptAddrDial(other, circuit), false},
		{"accept", g.InterceptAccept(conn(direct)), false},
		{"secured relay direct", g.InterceptSecured(network.DirOutbound, relay, conn(direct)), true},
		{"secured relay by circuit", g.InterceptSecured(network.DirOutbound, relay, conn(circuit)), false},
		{"secured store direct", g.InterceptSecured(network.DirOutbound, store, conn(direct)), false},
		{"secured store by circuit", g.InterceptSecured(network.DirOutbound, store, conn(circuit)), true},
		{"secured other", g.InterceptSecured(network.DirOutbound, other, conn(circuit)), false},
		{"secured inbound store", g.InterceptSecured(network.DirInbound, store, conn(circuit)), false},
		{"secured inbound relay", g.InterceptSecured(network.DirInbound, relay, conn(direct)), false},
	} {
		if c.got != c.want {
			t.Errorf("%s: %v", c.name, c.got)
		}
	}
}

type connAddrs struct{ remote ma.Multiaddr }

func (c connAddrs) LocalMultiaddr() ma.Multiaddr  { return ma.StringCast("/ip4/127.0.0.1/tcp/1") }
func (c connAddrs) RemoteMultiaddr() ma.Multiaddr { return c.remote }

func mustKeyID(t *testing.T) peer.ID {
	id, err := peer.IDFromPrivateKey(mustKey(t))
	if err != nil {
		t.Fatal(err)
	}
	return id
}
