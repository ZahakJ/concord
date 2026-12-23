package pagestore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peerstore"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pages"
)

// clock is a test clock both a store and its clients read.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// testListen is the one listen address any test may use: loopback, on a
// port the kernel picks.
const testListen = "/ip4/127.0.0.1/tcp/0"

// TestMain makes NewHost refuse, in every test of this package, any listen
// address but testListen, before it listens: so no test, and no mutant of
// the Social switch or of a default, can listen on another address.
func TestMain(m *testing.M) {
	listenCheck = onlyLoopbackZero
	os.Exit(m.Run())
}

// onlyLoopbackZero compares with a literal, not with testListen, so that a
// changed constant does not move the guard with it (fix check 2a, finding
// 8).
func onlyLoopbackZero(addrs []ma.Multiaddr) error {
	for _, a := range addrs {
		if a.String() != "/ip4/127.0.0.1/tcp/0" {
			return fmt.Errorf("test listener %s refused: tests listen only on /ip4/127.0.0.1/tcp/0", a)
		}
	}
	return nil
}

// node is an in-process store on 127.0.0.1.
type node struct {
	t     *testing.T
	dir   string
	cfg   Config
	h     host.Host
	st    *Store
	clk   *clock
	close context.CancelFunc
}

func testConfig(dir string, clk *clock) Config {
	return Config{Dir: dir, MaxDisk: 64 * AllocBytes, DailyBytes: 30e9, Now: clk.Now}
}

func startNode(t *testing.T, cfg Config) *node { t.Helper(); return startNodeWith(t, cfg, nil) }

// startNodeWith starts a node after tune has set the store's limits.
func startNodeWith(t *testing.T, cfg Config, tune func(*limits)) *node {
	t.Helper()
	priv, err := NodeKey(cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHost(priv, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	st, err := open(cfg, []byte(h.ID()))
	if err != nil {
		h.Close()
		t.Fatal(err)
	}
	if tune != nil {
		tune(&st.lim)
		st.mem = newInflight(st.lim)
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.Attach(ctx, h, func(err error) { t.Errorf("GC: %v", err) })
	n := &node{t: t, dir: cfg.Dir, cfg: cfg, h: h, st: st, close: cancel}
	t.Cleanup(n.stop)
	return n
}

func (n *node) stop() {
	if n.h == nil {
		return
	}
	n.close()
	n.h.Close()
	n.st.Close()
	n.h = nil
}

// client is a dial-only host with its own new key: a throwaway identity.
func (n *node) client(clk *clock) *Client {
	n.t.Helper()
	priv, _, err := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		n.t.Fatal(err)
	}
	h, err := NewHost(priv, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { h.Close() })
	h.Peerstore().AddAddrs(n.h.ID(), n.h.Addrs(), peerstore.PermanentAddrTTL)
	c := &Client{H: h, Node: n.h.ID()}
	if clk != nil {
		c.Now = clk.Now
	}
	return c
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

func newKey(t *testing.T) ed25519.PrivateKey {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func pub(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

// owner is one page owner's keys: O, its allocation key and a room.
type owner struct {
	O     [32]byte
	T     pages.Removed
	epoch uint32
	A     ed25519.PrivateKey
	W     ed25519.PrivateKey // the room's key for (ring page, epoch, T)
}

func newOwner(t *testing.T, node []byte) *owner {
	o := &owner{T: pages.Removed{}, epoch: 7}
	if _, err := rand.Read(o.O[:]); err != nil {
		t.Fatal(err)
	}
	o.A = pages.AllocationSigner(o.O, node)
	o.W = pages.RoomSigner(o.O, pages.RingPage, o.epoch, o.T.Hash())
	return o
}

func (o *owner) slot() pages.Slot { return pages.SlotOf(pub(o.W)) }

// room builds a room head at a version (and the owner's epoch).
func (o *owner) room(t *testing.T, version uint64) []byte {
	t.Helper()
	b, err := pages.BuildRoom(pages.RoomInput{Owner: o.O, Ring: pages.RingPage, Epoch: o.epoch, Removed: o.T, Version: version,
		Expiry: uint32(time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC).Unix()),
		First:  pages.Chunk{Items: []pages.Item{{ID: pages.NewID(), At: 1_800_000_000, Text: "hello"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// setup opens o's allocation with a fresh code and adds its room slot.
func setup(t *testing.T, n *node, c *Client, o *owner) {
	t.Helper()
	code, err := n.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Open(ctx(t), o.A, "code", []byte(code), 1); err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := c.AddSlot(ctx(t), o.A, o.W, 2); err != nil {
		t.Fatalf("slot: %v", err)
	}
}

func blob(t *testing.T, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	we, ok := err.(*WriterError)
	if !ok || we.Code != code {
		t.Fatalf("got %v, want writer refusal %q", err, code)
	}
}

// getRefused says err is a reader's plain refusal from Get: no body read
// (review 5, H1: Get says what it read).
func getRefused(err error) bool {
	n, ok := ReadCount(err)
	return ok && n == 0 && errors.Is(err, ErrRefused)
}

func wantGetRefused(t *testing.T, err error) {
	t.Helper()
	if !getRefused(err) {
		t.Fatalf("got %v, want the plain refusal", err)
	}
}

func wantRefused(t *testing.T, err error) {
	t.Helper()
	if err != ErrRefused {
		t.Fatalf("got %v, want the plain refusal", err)
	}
}
