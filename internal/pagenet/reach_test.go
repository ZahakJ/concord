package pagenet

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// world is one relay, one store behind it, and a device's way to it. The
// relay is the rendezvous's with its store pool listing the store (slice
// 3b), as a store is reached in use.
type world struct {
	clk *clock
	r   *relay
	s   *store
	d   *Device
	tr  *trace
}

func newWorld(t *testing.T) *world {
	t.Helper()
	clk := newClock()
	dir, id := newStoreDir(t)
	r := startRendezvous(t, []peer.ID{id}, nil)
	s := startStoreAt(t, dir, r, clk, nil)
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	return &world{clk: clk, r: r, s: s, d: d, tr: traced(d)}
}

func (w *world) code(t *testing.T) string {
	t.Helper()
	c, err := w.s.st.NewCode()
	if err != nil || !strings.HasPrefix(c, "CS2-") {
		t.Fatalf("code %q: %v", c, err)
	}
	return c
}

// owner is a page's keys: O, its allocation key and its room's key.
type owner struct {
	O    [32]byte
	A, W ed25519.PrivateKey
}

func newOwner(t *testing.T, node peer.ID) owner {
	t.Helper()
	var o owner
	if _, err := rand.Read(o.O[:]); err != nil {
		t.Fatal(err)
	}
	o.A = pages.AllocationSigner(o.O, []byte(node))
	o.W = pages.RoomSigner(o.O, pages.RingPage, 7, pages.Removed{}.Hash())
	return o
}

func (o owner) slot() pages.Slot { return pages.SlotOf(o.W.Public().(ed25519.PublicKey)) }

// room builds the room head at version, expiring 30 days after now.
func (o owner) room(t *testing.T, version uint64, now time.Time) []byte {
	t.Helper()
	b, err := pages.BuildRoom(pages.RoomInput{Owner: o.O, Ring: pages.RingPage, Epoch: 7, Removed: pages.Removed{}, Version: version,
		Expiry: uint32(now.Add(30 * 24 * time.Hour).Unix()),
		First:  pages.Chunk{Items: []pages.Item{{ID: pages.NewID(), At: now.Unix(), Text: "hello"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// publish adds o's room slot and puts its head, in a write session.
func publish(t *testing.T, w *world, o owner) {
	t.Helper()
	ws, err := w.d.OpenWrite(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err := ws.AddSlot(tctx(t), o.A, o.W, 2); err != nil {
		t.Fatalf("slot: %v", err)
	}
	if err := ws.PutHead(tctx(t), o.W, o.room(t, 1, w.clk.Now()), 1); err != nil {
		t.Fatalf("head: %v", err)
	}
}

func mustKey(t *testing.T) p2pcrypto.PrivKey {
	t.Helper()
	k, _, err := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// TestStoreRecordHoldsNoAccount (§10 slice 3: the store's record of a
// session holds no key or address of the account). A device whose account
// has its own key and its own host, with an address, buys a token, opens
// its page, publishes and reads, every session through the relay. Then
// nothing the store holds, in memory (Held), in its peerstore, on its
// connections or on its disk, has the account's key, the account host's
// peer id or address, or any address the device's sessions used.
func TestStoreRecordHoldsNoAccount(t *testing.T) {
	w := newWorld(t)
	// The account: its key, and the app's own host with an address, on
	// the same relay as the app would be.
	acct := newKey(t)
	app, err := pagestore.NewHost(mustKey(t), listenAt(t))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	loopbackOnly(t, app)
	if err := app.Connect(tctx(t), w.r.info()); err != nil {
		t.Fatal(err)
	}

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
	// What the sessions' own addresses were: the local ends of their
	// connections to the relay.
	var ports []string
	for _, h := range w.tr.host {
		for _, c := range h.Network().Conns() {
			if p, err := c.LocalMultiaddr().ValueForProtocol(ma.P_TCP); err == nil {
				ports = append(ports, p)
			}
		}
	}
	if len(ports) == 0 {
		t.Fatal("no session address seen")
	}
	held := w.s.st.Held()
	rd.Close()
	if len(held) == 0 {
		t.Fatal("the store holds nothing about the sessions: the check below would see nothing")
	}
	if as, err := w.s.st.List(); err != nil || len(as) != 1 {
		t.Fatalf("allocations %v %v", as, err)
	}

	appPort, _ := app.Network().ListenAddresses()[0].ValueForProtocol(ma.P_TCP)
	acctPub := acct.Public().(ed25519.PublicKey)
	needles := map[string][]byte{
		"account key":      acctPub,
		"account key hex":  []byte(hex.EncodeToString(acctPub)),
		"app peer id":      []byte(app.ID()),
		"app peer id text": []byte(app.ID().String()),
		"app address":      []byte("/tcp/" + appPort),
	}
	for _, p := range ports {
		needles["session address "+p] = []byte("/tcp/" + p)
	}
	// In memory.
	for _, k := range held {
		for name, n := range needles {
			if bytes.Contains([]byte(k), n) {
				t.Errorf("the store's memory holds %s: %q", name, k)
			}
		}
	}
	// Its peerstore and connections: the relay, directly, and sessions
	// only through the circuit.
	for _, p := range w.s.h.Peerstore().Peers() {
		if p == app.ID() {
			t.Error("the store's peerstore knows the app's host")
		}
		for _, a := range w.s.h.Peerstore().Addrs(p) {
			for name, n := range needles {
				if strings.Contains(a.String(), string(n)) {
					t.Errorf("the store's peerstore holds %s: %s", name, a)
				}
			}
		}
	}
	for _, c := range w.s.conns.all() {
		if c.peer == app.ID() {
			t.Error("the app's host reached the store")
		}
		if c.peer != w.r.h.ID() && !isCircuit(c.remote) {
			t.Errorf("a session reached the store directly from %s", c.remote)
		}
		for name, n := range needles {
			if strings.Contains(c.remote.String(), string(n)) {
				t.Errorf("a connection at the store shows %s: %s", name, c.remote)
			}
		}
	}
	// Its peerstore once the sessions are over: no session's key or
	// address (review 3a, L5), and Held says the same.
	for deadline := time.Now().Add(5 * time.Second); ; {
		var left []peer.ID
		for _, id := range sessionIDs(w.tr) {
			if slices.Contains(w.s.h.Peerstore().Peers(), id) || slices.Contains(w.s.st.Held(), "peer:"+id.String()) {
				left = append(left, id)
			}
		}
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the store still holds sessions that are over: %v", left)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Its disk.
	w.s.st.Close()
	_ = filepath.Walk(w.s.dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		b, _ := os.ReadFile(p)
		for name, n := range needles {
			if bytes.Contains(b, n) {
				t.Errorf("%s holds %s", filepath.Base(p), name)
			}
		}
		for _, id := range sessionIDs(w.tr) {
			if bytes.Contains(b, []byte(id)) || bytes.Contains(b, []byte(id.String())) {
				t.Errorf("%s holds a session's peer id", filepath.Base(p))
			}
		}
		return nil
	})
}

func sessionIDs(tr *trace) []peer.ID { ids, _, _ := tr.sessions(); return ids }

// TestThrowawayHostDialOnly (§10 slice 3: the throwaway host has no listen
// address and no DHT). A session's host listens on nothing, serves no
// protocol (no identify, so no address pushed and no build string, no
// DHT, no circuit stop), has a key of its own, and tells the relay no
// agent and no protocol.
func TestThrowawayHostDialOnly(t *testing.T) {
	w := newWorld(t)
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	h := rd.s.h
	if la := h.Network().ListenAddresses(); len(la) != 0 {
		t.Fatalf("listens on %v", la)
	}
	if a := h.Addrs(); len(a) != 0 {
		t.Fatalf("has addresses %v", a)
	}
	if ps := h.Mux().Protocols(); len(ps) != 0 {
		t.Fatalf("serves %v", ps)
	}
	for _, c := range h.Network().Conns() {
		if c.RemotePeer() != w.r.h.ID() && c.RemotePeer() != w.s.h.ID() {
			t.Fatalf("connected to %s", c.RemotePeer())
		}
		if c.RemotePeer() == w.s.h.ID() && !isCircuit(c.RemoteMultiaddr()) {
			t.Fatalf("the store directly, at %s", c.RemoteMultiaddr())
		}
	}
	// The relay learnt no agent, no protocol, no listen address.
	time.Sleep(200 * time.Millisecond) // the relay's identify has failed by now
	if v, err := w.r.h.Peerstore().Get(h.ID(), "AgentVersion"); err == nil {
		t.Fatalf("the relay knows an agent: %v", v)
	}
	if ps, _ := w.r.h.Peerstore().GetProtocols(h.ID()); len(ps) != 0 {
		t.Fatalf("the relay knows protocols %v", ps)
	}
	// Two sessions never share a key.
	rd2, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rd2.Close()
	if rd2.ID() == rd.ID() {
		t.Fatal("two sessions, one key")
	}
}
