package pagenet

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/ZahakJ/concord/internal/pagestore"
	"github.com/ZahakJ/concord/internal/storerelay"
)

// relayBytes is what the store pool has counted for the client address
// key today.
func relayBytes(t *testing.T, r *relay, key string) int64 {
	t.Helper()
	for _, l := range r.svc.Held() {
		if !strings.HasPrefix(l, "addr:"+key+" ") {
			continue
		}
		for _, f := range strings.Fields(l) {
			if v, ok := strings.CutPrefix(f, "bytes="); ok {
				n, _ := strconv.ParseInt(v, 10, 64)
				return n
			}
		}
	}
	return 0
}

// TestRelayRuleEndToEnd (slice 3b): a device reaches a store through the
// rendezvous's relay as cmd/rendezvous builds it with the store listed,
// the store as `concord --node --relay` makes it, all in this process on
// 127.0.0.1: the token's key and its issue, open, a slot, a head and a
// whole object (5 MiB) put, the object got, the heads read. Every byte of
// it crossed the store pool and was counted against the device's address;
// nothing the relay holds names a slot, a slot's heads id or an object.
// (What the store holds is TestStoreRecordHoldsNoAccount's, which runs on
// this same relay.)
func TestRelayRuleEndToEnd(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	publish(t, w, o)
	obj := make([]byte, pagestore.MaxObject)
	if _, err := rand.Read(obj); err != nil {
		t.Fatal(err)
	}
	ws, err := w.d.OpenWrite(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Put(tctx(t), o.W, obj, 2); err != nil {
		t.Fatalf("a 5 MiB put through the relay: %v", err)
	}
	ws.Close()
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := rd.Get(tctx(t), o.slot(), pagestore.ObjectName(obj), pagestore.MaxObject)
	if err != nil || !bytes.Equal(got, obj) {
		t.Fatalf("a 5 MiB get through the relay: %d bytes, %v", len(got), err)
	}
	hs, err := rd.Heads(tctx(t), "all", 1<<20)
	if err != nil || len(hs) == 0 {
		t.Fatalf("heads: %v %v", hs, err)
	}
	rd.Close()

	// Through the store pool: the device's address has its bytes counted,
	// at least the object both ways.
	if n := relayBytes(t, w.r, "127.0.0.1"); n < 2*pagestore.MaxObject {
		t.Fatalf("the store pool counted %d bytes for the device's address: the sessions did not cross it", n)
	}
	// Every session the device opened reached the store through the
	// circuit, and the relay saw every one of them come from the device.
	ids := sessionIDs(w.tr)
	if len(ids) < 5 {
		t.Fatalf("%d sessions", len(ids))
	}
	for _, id := range ids {
		found := false
		for _, c := range w.r.conns.all() {
			found = found || c.peer == id
		}
		if !found {
			t.Errorf("session %s did not come through the relay", id)
		}
	}

	// What the relay holds: no slot, no heads id, no object name, in its
	// pool's record or its host's peerstore.
	slot := o.slot()
	hid := pagestore.HeadsID(slot)
	needles := map[string]string{
		"slot":      hex.EncodeToString(slot[:]),
		"slot raw":  string(slot[:]),
		"heads id":  hex.EncodeToString(hid[:]),
		"object":    pagestore.ObjectName(obj),
		"slot b64x": fmt.Sprintf("%x", slot[:8]),
	}
	var held []string
	held = append(held, w.r.svc.Held()...)
	ps := w.r.h.Peerstore()
	for _, p := range ps.Peers() {
		held = append(held, p.String())
		for _, a := range ps.Addrs(p) {
			held = append(held, a.String())
		}
		protos, _ := ps.GetProtocols(p)
		for _, pr := range protos {
			held = append(held, string(pr))
		}
		if pk := ps.PubKey(p); pk != nil {
			b, _ := pk.Raw()
			held = append(held, string(b))
		}
	}
	for _, h := range held {
		for name, n := range needles {
			if strings.Contains(h, n) {
				t.Errorf("the relay holds the %s: %q", name, h)
			}
		}
	}
	// And the pool's own record is exactly the listed store, one address
	// (the device's), its /24 and the day.
	for _, l := range w.r.svc.Held() {
		if !strings.HasPrefix(l, "store:"+w.s.h.ID().String()) && !strings.HasPrefix(l, "addr:127.0.0.1 ") && !strings.HasPrefix(l, "net:127.0.0.0/24 ") && !strings.HasPrefix(l, "day:") {
			t.Errorf("the store pool holds %q", l)
		}
	}
}

// TestFullStoreThroughOneRelay (slice 3b; 3a as built, item 12): a store
// behind one relay holds as many sessions at once as the relay gives one
// store (storerelay.DefaultMaxPerStore, 48: go-libp2p's 64 relay streams a
// peer less the store's own room and the room for displaced circuits,
// review 3b H2 and fix check 3b N1), each its own circuit, each answered
// while all are open. The relay's peer carries one stop stream a session;
// the store holds every other peer to 8 streams. (Every session here comes
// from 127.0.0.1, so the relay counts each under a key of its own,
// keyByPeer; a device holds a few at most.)
func TestFullStoreThroughOneRelay(t *testing.T) {
	clk := newClock()
	dir, id := newStoreDir(t)
	r := startRendezvous(t, []peer.ID{id}, func(c *storerelay.Config) { c.ClientKey = keyByPeer })
	s := startStoreAt(t, dir, r, clk, nil)
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	const n = storerelay.DefaultMaxPerStore
	open := make([]*ReadSession, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			open[i], errs[i] = d.SocialScreenOpened(tctx(t))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("session %d of %d: %v", i+1, n, err)
		}
	}
	defer func() {
		for _, rd := range open {
			rd.Close()
		}
	}()
	// All open at once: each answers, while every other is still open.
	for i, rd := range open {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = rd.Heads(tctx(t), "all", 1<<20)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("session %d of %d, all open: %v", i+1, n, err)
		}
	}
	live := 0
	for _, c := range s.h.Network().Conns() {
		if isCircuit(c.RemoteMultiaddr()) {
			live++
		}
	}
	if live < n {
		t.Fatalf("the store holds %d circuits, want %d", live, n)
	}
}

// lyingHost is a store's host whose store answers `issue` with a
// signature one bit off: a store that signs with another key than the one
// its code names, or signs nothing (the 3a survivor M2j).
type lyingHost struct{ host.Host }

func (h lyingHost) SetStreamHandler(pid protocol.ID, handler network.StreamHandler) {
	if pid != pagestore.Protocol {
		h.Host.SetStreamHandler(pid, handler)
		return
	}
	h.Host.SetStreamHandler(pid, func(s network.Stream) { handler(&lyingStream{Stream: s}) })
}

// lyingStream flips the last byte of the third write on an `issue`
// stream: the store's clock, the answer's header, then the signature.
type lyingStream struct {
	network.Stream
	read   []byte
	writes int
}

func (s *lyingStream) Read(b []byte) (int, error) {
	n, err := s.Stream.Read(b)
	if len(s.read) < 256 {
		s.read = append(s.read, b[:n]...)
	}
	return n, err
}

func (s *lyingStream) Write(b []byte) (int, error) {
	s.writes++
	if s.writes == 3 && bytes.Contains(s.read, []byte(`"v":"issue"`)) && len(b) > 0 {
		b = append([]byte(nil), b...)
		b[len(b)-1] ^= 1
	}
	return s.Stream.Write(b)
}

// TestLyingStoreSignature (3a fix round, M2j): a store whose signature at
// `issue` does not finalize has spent the code there; the way ends with
// ErrCodeRefused at once, nothing is asked again, and nothing is kept.
func TestLyingStoreSignature(t *testing.T) {
	clk := newClock()
	dir, id := newStoreDir(t)
	r := startRendezvous(t, []peer.ID{id}, nil)
	s := startStoreAt(t, dir, r, clk, nil, func(h host.Host) host.Host { return lyingHost{h} })
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	tr := traced(d)
	code, err := s.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	a := newKey(t)
	if err := d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	var last error
	for i := 0; i < 6; i++ {
		next, done, err := d.TokenStep(tctx(t), a, 1, 2)
		if done {
			t.Fatal("a token bought with a signature that does not finalize")
		}
		if err != nil {
			last = err
			break
		}
		clk.Set(next)
	}
	if !errors.Is(last, ErrCodeRefused) {
		t.Fatalf("the step at a lying issue: %v, want ErrCodeRefused", last)
	}
	issues := 0
	_, _, verbs := tr.sessions()
	for _, vs := range verbs {
		for _, v := range vs {
			if v == pagestore.VerbIssue {
				issues++
			}
		}
	}
	if issues != 1 {
		t.Fatalf("%d issues, want 1: a signature that does not finalize is not asked again", issues)
	}
	clk.Add(30 * 24 * time.Hour)
	if _, _, err := d.TokenStep(tctx(t), a, 1, 2); !errors.Is(err, ErrNoToken) {
		t.Fatalf("after the lie: %v, want ErrNoToken (nothing kept)", err)
	}
	ents, _ := os.ReadDir(d.dir)
	for _, e := range ents {
		if e.Name() != "token.lock" {
			t.Errorf("the device keeps %s after the lie", e.Name())
		}
	}
}

// TestMeasureRelay measures, on the machine it runs on, sessions a second
// through one relay (each a new key, TCP and Noise to the relay, the
// circuit, Noise inside it, one `heads`, closed), one at a time and eight
// at once; and the heap one open store circuit holds, the device's, the
// relay's and the store's sides together (an upper bound for the relay's
// share). Run with CONCORD_PAGENET_MEASURE=1 and without -race.
func TestMeasureRelay(t *testing.T) {
	if os.Getenv("CONCORD_PAGENET_MEASURE") != "1" {
		t.Skip("CONCORD_PAGENET_MEASURE=1 to measure")
	}
	clk := newClock()
	dir, id := newStoreDir(t)
	r := startRendezvous(t, []peer.ID{id}, func(c *storerelay.Config) { c.ClientKey = keyByPeer })
	s := startStoreAt(t, dir, r, clk, nil)
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	one := func() {
		rd, err := d.SocialScreenOpened(tctx(t))
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
			t.Error(err)
		}
		rd.Close()
	}
	for _, par := range []int{1, 8} {
		const total = 200
		start := time.Now()
		var wg sync.WaitGroup
		jobs := make(chan struct{})
		for range par {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range jobs {
					one()
				}
			}()
		}
		for range total {
			jobs <- struct{}{}
		}
		close(jobs)
		wg.Wait()
		el := time.Since(start)
		t.Logf("this PC: %d sessions through one relay, %d at a time: %.0f sessions a second", total, par, float64(total)/el.Seconds())
	}

	var heaps []float64
	for run := 0; run < 3; run++ {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		const m = storerelay.DefaultMaxPerStore
		var open []*ReadSession
		for i := 0; i < m; i++ {
			rd, err := d.SocialScreenOpened(tctx(t))
			if err != nil {
				t.Fatal(err)
			}
			open = append(open, rd)
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		heaps = append(heaps, float64(int64(after.HeapInuse)-int64(before.HeapInuse))/m/1024)
		for _, rd := range open {
			rd.Close()
		}
		time.Sleep(500 * time.Millisecond)
	}
	sort.Float64s(heaps)
	t.Logf("this PC: heap in use per open store circuit (device, relay and store sides together), %d open, three runs: %.0f, %.0f, %.0f KiB", storerelay.DefaultMaxPerStore, heaps[0], heaps[1], heaps[2])
}
