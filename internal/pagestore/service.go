package pagestore

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"

	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

// The service loop's limits. Nothing is held on a promise: a body is
// accounted as its bytes arrive, a reply once the object it carries is
// found, and every exchange must keep moving at a minimum rate.
const (
	// stepWait bounds each step of an exchange: the header, each read of a
	// body, each write of a reply. A peer that stops sending or reading is
	// cut off after it.
	stepWait = 15 * time.Second
	// headWait bounds the request header, the one step that has sent
	// nothing yet (fix check 2a r2, finding 1): a stream that names the
	// protocol and then says nothing is cut at 5 s, not at a step.
	headWait = 5 * time.Second
	// minRate is the slowest a body or a reply may move, in bytes a second,
	// after a grace of stepWait (fix check 2a, finding 2): byte k of a body
	// is due stepWait + k/minRate after the body began. One byte per step
	// no longer holds a stream to the exchange ceiling: 5 MiB is due within
	// 95 s, a 4 KiB head within 15 s. 64 KiB/s is 512 kbit/s.
	minRate = 64 << 10
	// exchangeMax is the ceiling on one whole request and reply, however
	// steadily it moves.
	exchangeMax = 3 * time.Minute
	// inflightMax bounds the bytes of request bodies and replies held in
	// memory at once, across every stream.
	inflightMax = 128 << 20
	// peerMax bounds them for one peer (one session): two objects.
	peerMax = 2 * MaxObject
	// groupMax bounds them for what a stream is about, whoever asks
	// (fix check 2a, finding 2): what an allocation's owner writes ("w:"),
	// what its readers read ("r:"), or the small bodies of open and slot.
	// The owner's writes and the readers' reads are two keys (fix check 2a
	// r2, finding 2), so no reader, however many identities it uses, can
	// stop a page's owner from writing. Peer ids are free, allocations are
	// not: filling the account takes thirteen pages' slots, not thirteen
	// identities. The table of heads has no group: it is held per peer.
	groupMax = 2 * MaxObject
	// netMax bounds them for one direct address prefix (an IPv4 address,
	// an IPv6 /56). Relayed sessions share the relay's address, so they
	// are held by peer and group only; loopback is not limited.
	netMax = inflightMax / 4
	// memWait is how long a stream waits for room in the account before it
	// is reset, so a burst is queued rather than refused.
	memWait = 3 * time.Second
	// firstChunk is the first room taken for a body; it doubles as bytes
	// arrive, so the account holds at most twice what a peer has sent.
	firstChunk = 4 << 10
	// writeChunk is the size of each write of a reply.
	writeChunk = 64 << 10
	// openMax is the largest body of an `open`: a code, or a token (68
	// bytes and a signature of at most 512).
	openMax = 1 << 10
)

// limits are the service loop's timings and sizes, fixed outside tests.
type limits struct {
	step, head, exchange, memWait time.Duration
	rate                          int64 // bytes a second; 0 is no minimum
	inflight, peer, group, netw   int64
}

var defaultLimits = limits{step: stepWait, head: headWait, exchange: exchangeMax, memWait: memWait, rate: minRate,
	inflight: inflightMax, peer: peerMax, group: groupMax, netw: netMax}

// Kinds of key in the memory account.
const (
	kindPeer = iota
	kindGroup
	kindNet
)

// acct is one key of the memory account, of a kind with its own ceiling.
type acct struct {
	key  string
	kind int
}

// inflight is the memory account: in all, and per key (a peer, a group, a
// direct address prefix). A take must fit every key it names.
type inflight struct {
	mu   sync.Mutex
	max  int64
	caps [3]int64 // by kind: peer, group, net
	used int64
	peak int64 // the most used at once since resetPeak (for tests)
	by   map[string]int64
	wake chan struct{}
}

func newInflight(l limits) *inflight {
	return &inflight{max: l.inflight, caps: [3]int64{l.peer, l.group, l.netw}, by: map[string]int64{}, wake: make(chan struct{})}
}

func (f *inflight) fits(as []acct, n int64) (fits, ever bool) {
	if n > f.max {
		return false, false
	}
	fits = f.used+n <= f.max
	for _, a := range as {
		c := f.caps[a.kind]
		if n > c {
			return false, false
		}
		if f.by[a.key]+n > c {
			fits = false
		}
	}
	return fits, true
}

// take holds n bytes under every key of as, waiting up to wait for room.
func (f *inflight) take(as []acct, n int64, wait time.Duration) bool {
	if n <= 0 {
		return true
	}
	var timer *time.Timer
	for {
		f.mu.Lock()
		fits, ever := f.fits(as, n)
		if !ever {
			f.mu.Unlock()
			return false
		}
		if fits {
			f.used += n
			f.peak = max(f.peak, f.used)
			for _, a := range as {
				f.by[a.key] += n
			}
			f.mu.Unlock()
			if timer != nil {
				timer.Stop()
			}
			return true
		}
		ch := f.wake
		f.mu.Unlock()
		if timer == nil {
			timer = time.NewTimer(wait)
		}
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
	}
}

func (f *inflight) give(as []acct, n int64) {
	if n <= 0 {
		return
	}
	f.mu.Lock()
	f.used -= n
	for _, a := range as {
		if f.by[a.key] -= n; f.by[a.key] <= 0 {
			delete(f.by, a.key)
		}
	}
	close(f.wake)
	f.wake = make(chan struct{})
	f.mu.Unlock()
}

// Used is the bytes the account holds now, in all.
func (f *inflight) Used() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.used
}

// maxUsed is the most the account held at once since resetPeak.
func (f *inflight) maxUsed() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}

func (f *inflight) resetPeak() {
	f.mu.Lock()
	f.peak = f.used
	f.mu.Unlock()
}

// held is the bytes the account holds under one key.
func (f *inflight) held(key string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.by[key]
}

// remoteHook, when set, stands in for a connection's remote address. Only
// a test sets it: every test listens on 127.0.0.1, which no address key or
// address count covers, so a test names the direct address a peer is from.
var remoteHook atomic.Pointer[func(network.Conn) ma.Multiaddr]

// remoteAddr is the address a connection's memory and streams are counted
// under: its remote address.
func remoteAddr(c network.Conn) ma.Multiaddr {
	if h := remoteHook.Load(); h != nil {
		return (*h)(c)
	}
	return c.RemoteMultiaddr()
}

// netKey is the direct address prefix a connection is held under, or ""
// for one that is relayed or on loopback.
func netKey(a ma.Multiaddr) string {
	if a == nil || isRelayed(a) {
		return ""
	}
	ip, err := manet.ToIP(a)
	if err != nil || ip.IsLoopback() {
		return ""
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return ""
	}
	addr = addr.Unmap()
	bits := 56
	if addr.Is4() {
		bits = 32
	}
	p, err := addr.Prefix(bits)
	if err != nil {
		return ""
	}
	return "n:" + p.String()
}

// exchange is one request's state: whose it is, what it is about, the
// memory it holds and the egress its reply was charged.
type exchange struct {
	peer   string // the remote peer id
	group  string // what the memory is held for: "w:"/"r:"+allocation, "small", or "" (heads)
	net    string // the direct address prefix, or ""
	held   int64
	charge charge

	ceiling time.Time // the whole exchange ends here
	lim     limits
}

// accts is the keys the exchange's memory is held under.
func (x *exchange) accts() []acct {
	as := []acct{{"p:" + x.peer, kindPeer}}
	if x.group != "" {
		as = append(as, acct{"g:" + x.group, kindGroup})
	}
	if x.net != "" {
		as = append(as, acct{x.net, kindNet})
	}
	return as
}

// headDue is when the request header must be in: headWait after the
// stream was taken, and within the ceiling.
func (x *exchange) headDue() time.Time {
	t := time.Now().Add(x.lim.head)
	if x.ceiling.Before(t) {
		t = x.ceiling
	}
	return t
}

// due is when the next step must be done: within a step from now, at the
// minimum rate for done bytes since began (done < 0: a header, which has
// no rate), and within the ceiling.
func (x *exchange) due(began time.Time, done int64) time.Time {
	t := time.Now().Add(x.lim.step)
	if x.lim.rate > 0 && done >= 0 {
		if r := began.Add(x.lim.step + time.Duration(done*int64(time.Second)/x.lim.rate)); r.Before(t) {
			t = r
		}
	}
	if x.ceiling.Before(t) {
		t = x.ceiling
	}
	return t
}

// gcEvery is how often the GC runs. clockJump is a move of the clock
// between two runs that is not the interval: past it the GC is held for
// clockHold runs (six hours) and says why, so a clock set years ahead
// does not delete every page before its operator can look (review F16).
// Readers and writers use the clock as it is all along, so a page looks
// expired while the clock is wrong; it is still there when it is fixed.
// After the hold the GC trusts the clock: a machine that slept for days
// was not wrong.
const (
	gcEvery   = 10 * time.Minute
	clockJump = time.Hour
	clockHold = 36
)

// gcClock is the GC loop's memory of the clock. last is also on the disk
// (the gc row), so a store that starts with its clock ahead holds its
// first GC as a running one would (fix check 2a r2, finding 6: a wrong
// clock is likeliest just after a boot, and the hold was in memory only).
type gcClock struct {
	last time.Time
	held int
}

// gcStart is the GC loop's clock at start: the last GC the disk records.
func (s *Store) gcStart() gcClock {
	var last int64
	if s.db.QueryRow(`SELECT last FROM gc WHERE k = 0`).Scan(&last) != nil || last <= 0 {
		return gcClock{}
	}
	return gcClock{last: time.Unix(last, 0)}
}

// gcTick is one run of the GC loop.
func (s *Store) gcTick(g *gcClock) error {
	now := s.now()
	if !g.last.IsZero() && now.Sub(g.last) > clockJump && g.held < clockHold {
		g.held++
		// What reorder writes does not depend on the clock: it runs held
		// or not (fix check 2b, F3), when something was written since the
		// last (fix check 2b r2, R3).
		s.mu.Lock()
		rerr := s.reorderIfDirty()
		s.mu.Unlock()
		if rerr != nil {
			return rerr
		}
		return fmt.Errorf("the clock moved %v since the last GC; GC held (%d of %d runs) in case the clock is wrong", now.Sub(g.last).Round(time.Second), g.held, clockHold)
	}
	g.last, g.held = now, 0
	if err := s.GC(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO gc (k, last) VALUES (0, ?) ON CONFLICT(k) DO UPDATE SET last = excluded.last`, now.Unix())
	return err
}

// Attach serves the store on h and runs its GC every ten minutes until ctx
// ends or the store closes; Close waits for the loop. It is the store's
// only handler, and the host runs no other (see NewHost). gcErr, if set,
// is told of a GC that failed or was held.
func (s *Store) Attach(ctx context.Context, h host.Host, gcErr func(error)) {
	s.attached.Store(&attachedHost{h})
	forgetOnDisconnect(h)
	h.SetStreamHandler(Protocol, s.serve)
	// The first GC reorders whatever it finds: a process that stopped
	// without Close left its last window (fix check 2b r2, R3).
	s.wrote()
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		g := s.gcStart()
		t := time.NewTicker(gcEvery)
		defer t.Stop()
		for first := true; ; first = false {
			if !first {
				select {
				case <-ctx.Done():
					return
				case <-s.closing:
					return
				case <-t.C:
				}
			}
			select {
			case <-s.closing:
				return
			default:
			}
			if err := s.gcTick(&g); err != nil && gcErr != nil {
				gcErr(err)
			}
		}
	}()
}

// bodyFits says whether a body of req.Size is allowed for its verb: none
// for a read or a verb with nothing to carry, a code or a token for `open`,
// a CS2 code and a blinded message for `issue`, W.pub for `slot`, one object
// for `put`. Anything else is reset before a byte of
// body is read or a byte of memory held.
func bodyFits(req Request) bool {
	switch req.Verb {
	case VerbGet, VerbHeads, VerbRenew, VerbDel, VerbDrop, VerbTokenKey:
		return req.Size == 0
	case VerbIssue:
		return req.Size >= tokenCodeLen+blindrsa.MinBits/8 && req.Size <= tokenCodeLen+blindrsa.MaxBits/8
	case VerbOpen:
		return req.Size > 0 && req.Size <= openMax
	case VerbSlot:
		return req.Size == 32
	case VerbPut:
		return req.Size > 0 && req.Size <= MaxObject
	}
	return false
}

func (s *Store) serve(st network.Stream) {
	defer st.Close()
	if !s.enter() {
		_ = st.Reset()
		return
	}
	defer s.serving.Done()
	x := &exchange{peer: st.Conn().RemotePeer().String(), net: netKey(remoteAddr(st.Conn())),
		ceiling: time.Now().Add(s.lim.exchange), lim: s.lim}
	_ = st.SetDeadline(x.headDue())
	var req Request
	if readHeader(st, &req) != nil || !bodyFits(req) {
		_ = st.Reset()
		return
	}
	// The header is in: the stream leaves its address's count of streams
	// that have said nothing yet (node.go, negotiateWithin).
	if r, ok := st.(interface{ ready() }); ok {
		r.ready()
	}
	defer func() { s.mem.give(x.accts(), x.held) }()
	if req.Verb == VerbIssue && !s.issueFirst(st, x) {
		_ = st.Reset()
		return
	}
	if resp, refused := s.beforeBody(req, x); refused {
		// Read and dropped, never held, at the minimum rate; then the
		// same answer the request would have had with its body.
		if !s.drain(st, req.Size, x) {
			_ = st.Reset()
			return
		}
		_ = st.SetWriteDeadline(x.due(time.Time{}, -1))
		_ = writeHeader(st, resp)
		return
	}
	body, ok := s.readBody(st, req.Size, x)
	if !ok {
		_ = st.Reset()
		return
	}
	// A whole, valid request: the session's idle clock (node.go,
	// relayedIdle) counts it from here to the answer's end.
	if u, ok := st.(interface{ serving() func() }); ok {
		defer u.serving()()
	}
	resp, out := s.handle(req, body, x)
	_ = st.SetWriteDeadline(x.due(time.Time{}, -1))
	if writeHeader(st, resp) != nil {
		s.eg.refund(x.charge, int64(len(out)))
		_ = st.Reset()
		return
	}
	if !resp.Body {
		return
	}
	// Charged for what leaves: whatever is not written is given back. Each
	// chunk has its own deadline, at the minimum rate.
	began := time.Now()
	sent := 0
	for sent < len(out) {
		end := min(len(out), sent+writeChunk)
		_ = st.SetWriteDeadline(x.due(began, int64(end)))
		n, err := st.Write(out[sent:end])
		sent += n
		if err != nil {
			s.eg.refund(x.charge, int64(len(out)-sent))
			_ = st.Reset()
			return
		}
	}
}

// attachedHost is the host a store serves on.
type attachedHost struct{ h host.Host }

func (s *Store) host() host.Host {
	if a := s.attached.Load(); a != nil {
		return a.h
	}
	return nil
}

// issueFirst is the store's first word at `issue`: its clock, before the
// device sends the code (Client.Issue checks it and sends the code only if
// it agrees). Nothing of the device's clock is asked for.
func (s *Store) issueFirst(st network.Stream, x *exchange) bool {
	_ = st.SetWriteDeadline(x.due(time.Time{}, -1))
	return writeHeader(st, Response{Time: s.now().Unix()}) == nil
}

// beforeBody decides, from the header alone, what a body is held under,
// and refuses a put whose signature or slot fails before a byte of its
// body is held (fix check 2a, finding 2). A put's header carries the hash
// its signature covers (Request.Sum), so the signature is checked first;
// a put is then held under the allocation its slot is in, so a stranger
// holds nothing and an owner holds within its own allocation's share of
// writes ("w:"), which no reader holds anything under. The
// bodies of open and slot are at most 1 KiB and are held as "small".
func (s *Store) beforeBody(req Request, x *exchange) (Response, bool) {
	if req.Verb != VerbPut {
		if req.Size > 0 {
			x.group = "small"
		}
		return Response{}, false
	}
	if len(req.Sum) != 32 {
		return refuse, true
	}
	switch s.verified(req, req.Size, [32]byte(req.Sum)) {
	case sigBad:
		return refuse, true
	case sigExpired:
		return Response{Code: CodeExpired, Time: s.now().Unix()}, true
	}
	sl, resp, ok := s.slotFor(s.db, req)
	if !ok {
		return resp, true
	}
	x.group = "w:" + string(sl.alloc)
	return Response{}, false
}

// drain reads n bytes of body and keeps none of them.
func (s *Store) drain(r interface {
	io.Reader
	SetReadDeadline(time.Time) error
}, n int64, x *exchange) bool {
	var scratch [4 << 10]byte
	began := time.Now()
	for got := int64(0); got < n; {
		_ = r.SetReadDeadline(x.due(began, got+1))
		m, err := r.Read(scratch[:min(int64(len(scratch)), n-got)])
		got += int64(m)
		if err != nil && !(err == io.EOF && got == n) {
			return false
		}
	}
	return true
}

// readBody reads n bytes, holding memory in the account only as they
// arrive (at most twice what has arrived), so a header that promises a body
// and sends none holds a few KiB, and every byte is due at the minimum
// rate.
func (s *Store) readBody(r interface {
	io.Reader
	SetReadDeadline(time.Time) error
}, n int64, x *exchange) ([]byte, bool) {
	if n == 0 {
		return nil, true
	}
	began := time.Now()
	var buf []byte
	for int64(len(buf)) < n {
		if len(buf) == cap(buf) {
			size := min(n, max(int64(2*cap(buf)), firstChunk))
			grow := size - int64(cap(buf))
			if !s.mem.take(x.accts(), grow, s.lim.memWait) {
				return nil, false
			}
			x.held += grow
			nb := make([]byte, len(buf), size)
			copy(nb, buf)
			buf = nb
		}
		_ = r.SetReadDeadline(x.due(began, int64(len(buf))+1))
		m, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+m]
		if err != nil && !(err == io.EOF && int64(len(buf)) == n) {
			return nil, false
		}
	}
	return buf, true
}
