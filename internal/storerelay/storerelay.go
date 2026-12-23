// Package storerelay is the relay rule of docs/SOCIAL.md §3.5: a rendezvous
// that lists store nodes holds a circuit reservation for them, and carries
// circuits to them from a pool of their own, under budgets per client
// address and per day, beside its ordinary relay and never out of it.
//
// It is the rendezvous's relay service when the operator lists stores
// (cmd/rendezvous, CONCORD_STORE_RELAY_NODES); with no list the rendezvous
// does not use this package at all and runs go-libp2p's relay as before.
// It lives outside cmd/rendezvous for the reason RendezvousRelayResources
// lives in internal/net: the tests that stand in for the rendezvous
// (internal/pagenet's) run the relay the node runs.
//
// Two go-libp2p relays share the host's one hop protocol. A dispatcher
// reads the first hop message of each stream and hands the stream, with
// that message put back in front of it, to one of them:
//
//   - a reservation from a listed store, and a circuit to one, go to the
//     store pool: its own relay, its own counts, the budgets below;
//   - everything else goes to the ordinary relay, built with the
//     resources the rendezvous always had (RendezvousRelayResources and
//     CONCORD_RELAY_*), unchanged.
//
// The two relays keep separate circuit counts (go-libp2p counts circuits
// per peer, in the relay that carries them), so no store circuit is ever
// counted against an ordinary circuit's limit, nor the other way round.
// They share the host's resource manager and its one relay service scope
// (libp2p.relay/v2): on a box of 1 GB or less go-libp2p's default gives
// that scope 256 streams, 128 circuits, for both relays together, and the
// host 64 inbound connections. So New holds the pool to a quarter of the
// scope's streams (each circuit is two) and half the host's inbound
// connections, read from the host's resource manager at start (fit): the
// ordinary relay always keeps at least half of everything they share.
// On the 256 MB reference box that is 32 store circuits in all.
//
// A full pool does not simply refuse (fix check 3b, N1 and N3): a CONNECT
// from a key that holds less than the biggest holder ends that holder's
// oldest circuit and takes its place (admit, pick), so no handful of
// addresses or networks can keep everybody else out.
package storerelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/util"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// Defaults. An honest session is one of a device's token, write or read
// sessions (internal/pagenet): it lives at most pagenet.SessionLife (10
// minutes) and moves a feed's first screen, about 1 MiB, or one 5 MiB
// object and its head (SOCIAL.md §7). The allowance per circuit is ten
// times the largest of those; the day of one address is a heavy reader's
// day several times over; the relay's day is the store's default egress
// (CONCORD_STORE_DAILY_GB, 30 GB) a third of, as §7 sizes the relay's
// bill beside the store's.
const (
	DefaultCircuitBytes   = 64 << 20
	DefaultCircuitLife    = 15 * time.Minute
	DefaultAddrDailyBytes = 256 << 20
	DefaultDailyBytes     = 10e9
	// DefaultMaxCircuits is store circuits at once, every store together,
	// at most. Each costs the relay two streams and two copy buffers, so
	// New holds it under what the host's resource manager gives (fit):
	// with go-libp2p's default, 32 on a box of 1 GB or less (the 256 MB
	// reference box), 64 on 8 GB, 160 on 32 GB (TestFitByBox).
	DefaultMaxCircuits = 256
	// DefaultMaxPerStore is circuits at once to one store. go-libp2p's
	// default resource manager holds one peer to servicePeerStreams
	// streams of the relay service, and each circuit is one stop stream
	// toward the store; storeRoom of them are left for the store's own
	// reservation and its renewal, so circuits held never refuse it, and
	// displaceRoom for circuits the pool has ended and the relay has not
	// yet let go of.
	DefaultMaxPerStore = servicePeerStreams - storeRoom - displaceRoom
	// DefaultMaxPerAddr is store circuits at once from one client
	// address, at most: a device holds three or so (a token, a write and a
	// read session); eight is a household. fit holds it to an eighth of
	// the pool (two at least), and a /24, /56 or /48 to a quarter (wider).
	DefaultMaxPerAddr = 8
	// DefaultConnectsPerMinute is CONNECTs to a listed store one client
	// address may make a minute, taken or not: a holder that is displaced
	// cannot win its place back by asking again and again.
	DefaultConnectsPerMinute = 30
	// servicePeerStreams is go-libp2p's default limit of one peer's
	// streams in the relay service scope, on every box (limits.go: 64, no
	// increase); TestLibraryPerPeer reads it from the library. The
	// resource manager's interface does not show it, so New cannot read
	// it from the host: Config.ServicePeerStreams says it when the host's
	// is not go-libp2p's default.
	servicePeerStreams = 64
	// storeRoom is the relay service streams of a store kept free for its
	// reservation's hop streams.
	storeRoom = 8
	// displaceRoom is the stop streams of a store kept for circuits the
	// pool has displaced or cut while go-libp2p's relay finishes their
	// copy: the store pool's relay counts a store to its share and these.
	displaceRoom = 8
	// bufferSize is each direction's copy buffer in a store circuit:
	// larger than the ordinary relay's 2 KiB, for a 5 MiB get.
	bufferSize = 16 << 10
	// maxAddrs bounds the table of client addresses.
	maxAddrs = 1 << 16
)

// Config is the store pool.
type Config struct {
	// Stores is the node ids the relay holds a reservation for. Required.
	Stores []peer.ID
	// DailyBytes is the store circuits' bytes a UTC day, both ways,
	// every address together. At it no new store circuit is taken; at it
	// and a tenth more every store circuit is cut until the day turns.
	DailyBytes int64
	// AddrDailyBytes is the same for one client address (an IPv4
	// address, an IPv6 /64); a wider network has a multiple of it (wider).
	AddrDailyBytes int64
	// CircuitBytes and CircuitLife are one circuit's allowance: bytes
	// both ways together, and time. Past either the circuit is cut.
	CircuitBytes int64
	CircuitLife  time.Duration
	// MaxCircuits, MaxPerStore and MaxPerAddr are the circuits at once:
	// in all, to one store, from one client address. New holds them under
	// the host's resource manager (fit); Service.Config is what it runs
	// with. MaxPerNet is the most a wider network of an address (an IPv4
	// /24, an IPv6 /56 or /48) holds; zero is a quarter of the pool, and
	// fit holds it there at most.
	MaxCircuits, MaxPerStore, MaxPerAddr, MaxPerNet int
	// ConnectsPerMinute is the CONNECTs to a listed store one client
	// address may make a minute; zero is DefaultConnectsPerMinute.
	ConnectsPerMinute int
	// ServicePeerStreams is the host's limit of one peer's streams in the
	// relay service scope; zero is go-libp2p's default (64). The resource
	// manager does not show it, so a host with its own limits says it here.
	ServicePeerStreams int
	// Fitted is what fit did, set by New for the start line.
	Fitted string
	// ClientKey is the client address a connection's store circuits are
	// counted under, or false to refuse them: nil is AddrKey of the
	// connection's remote address.
	ClientKey func(network.Conn) (string, bool)
	// Now is the clock the day is read from; nil is time.Now.
	Now func() time.Time
}

// Defaults is the store pool for stores with every default.
func Defaults(stores []peer.ID) Config {
	return Config{Stores: stores, DailyBytes: DefaultDailyBytes, AddrDailyBytes: DefaultAddrDailyBytes,
		CircuitBytes: DefaultCircuitBytes, CircuitLife: DefaultCircuitLife,
		MaxCircuits: DefaultMaxCircuits, MaxPerStore: DefaultMaxPerStore, MaxPerAddr: DefaultMaxPerAddr,
		ConnectsPerMinute: DefaultConnectsPerMinute}
}

// ErrNoStores is New with an empty list: with none, the rendezvous runs
// its ordinary relay alone and does not call New.
var ErrNoStores = errors.New("storerelay: no store listed")

// errSpent cuts a circuit past an allowance or a budget.
var errSpent = errors.New("storerelay: budget spent")

// AddrKey is the client address of a, the key of its budgets: an IPv4
// address, or an IPv6 address's /64 (one subscriber is routinely handed a
// whole /64). A circuit is charged and counted at its wider networks too
// (wider). False for an address with no IP.
func AddrKey(a ma.Multiaddr) (string, bool) {
	if a == nil {
		return "", false
	}
	ip, err := manet.ToIP(a)
	if err != nil {
		return "", false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String(), true
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64", true
}

// net is a network a client address is in, and the multiple of one
// address's budget and count it has.
type netKey struct {
	key  string
	mult int64
}

// wider is the networks a client address key is in, each charged and
// counted with the address: an IPv4 address's /24 (four addresses'
// worth of bytes), an IPv6 /64's /56 (two: a home line is commonly a
// /56) and /48 (four: a site, or a free tunnel). Circuits: the same
// multiple of an address's, and never past MaxPerNet (a quarter of the
// pool). Holding a store, or the day, then takes keys from as many of
// these as the places it holds, not 256 /64s from one line. A key that is
// not an address (a test's, or a ClientKey's own) has none. What is left:
// whoever has many /48s, or many IPv4 /24s, still has many budgets
// (SOCIAL.md, slice 3b as built).
func wider(key string) []netKey {
	if a, err := netip.ParseAddr(key); err == nil && a.Is4() {
		p, _ := a.Prefix(24)
		return []netKey{{p.String(), 4}}
	}
	if p, err := netip.ParsePrefix(key); err == nil && p.Addr().Is6() && p.Bits() == 64 {
		p56, _ := p.Addr().Prefix(56)
		p48, _ := p.Addr().Prefix(48)
		return []netKey{{p56.String(), 2}, {p48.String(), 4}}
	}
	return nil
}

// Service is the rendezvous's relay with the store pool beside it.
type Service struct {
	h        host.Host
	ordinary *relay.Relay
	store    *relay.Relay
	ordHop   network.StreamHandler
	storeHop network.StreamHandler
	listed   map[peer.ID]bool
	cfg      Config

	mu     sync.Mutex
	day    int64
	total  int64 // bytes on day
	live   int   // store circuits now
	addrs  map[string]*addrUse
	places map[*place]struct{} // store circuits now
	stores map[peer.ID]int     // store circuits now, by store
	seq    uint64              // places made
	closed bool
	stop   chan struct{}

	hopWait time.Duration // hopReadTimeout, read once at New
}

// addrUse is what the relay keeps of one client address, or one of its
// wider networks (mult above 1): its bytes on a day, its store circuits
// now and when it was last seen. Nothing else.
type addrUse struct {
	day   int64
	bytes int64
	live  int
	last  time.Time
	mult  int64
	// CONNECTs in the minute from since (an address's own entry only).
	since time.Time
	asked int
}

// place is one store circuit's place in the pool: whose (its client key),
// to which store, since when, and its stream. It is counted from admit to
// release, once.
type place struct {
	key     string
	dest    peer.ID
	start   time.Time
	seq     uint64
	m       *metered // nil in tests of the counts alone
	counted bool
	// both is set once the circuit has carried bytes each way (the
	// client's and the store's first words: a session's handshake).
	both bool
}

// displaceAfter is how old a circuit that has carried bytes each way must
// be before another key may take its place. A circuit that has not (a
// bare CONNECT, a handshake not done) may be taken at once. A var only so
// a test can shorten it.
var displaceAfter = 10 * time.Second

// rollEvery is how often the day is looked at with no store traffic, so
// an idle address is forgotten when the UTC day turns whether or not a
// circuit comes. A var only so a test can shorten it; New reads it once.
var rollEvery = time.Minute

// New makes h's relay service: the ordinary relay with the resources
// given, the store pool with cfg. The caller must not have given h a
// relay service of its own (libp2p.EnableRelayService).
func New(h host.Host, ordinary relay.Resources, cfg Config) (*Service, error) {
	if len(cfg.Stores) == 0 {
		return nil, ErrNoStores
	}
	if cfg.DailyBytes <= 0 || cfg.AddrDailyBytes <= 0 || cfg.CircuitBytes <= 0 || cfg.CircuitLife <= 0 ||
		cfg.MaxCircuits <= 0 || cfg.MaxPerStore <= 0 || cfg.MaxPerAddr <= 0 {
		return nil, fmt.Errorf("storerelay: every budget and count must be above zero: %+v", cfg)
	}
	cfg, err := fit(h.Network().ResourceManager(), cfg)
	if err != nil {
		return nil, err
	}
	s := &Service{h: h, cfg: cfg, listed: map[peer.ID]bool{}, addrs: map[string]*addrUse{},
		places: map[*place]struct{}{}, stores: map[peer.ID]int{}, stop: make(chan struct{}), hopWait: hopReadTimeout}
	for _, p := range cfg.Stores {
		if p == h.ID() {
			return nil, errors.New("storerelay: the relay cannot list itself")
		}
		s.listed[p] = true
	}
	oc := &capture{Host: h}
	ord, err := relay.New(oc, relay.WithResources(ordinary))
	if err != nil {
		return nil, err
	}
	n := len(s.listed)
	// The pool's stop streams end at the circuit's life and stopGrace,
	// whatever the relay's copy is doing (bounded).
	sc := &capture{Host: h, stopLife: cfg.CircuitLife + stopGrace}
	st, err := relay.New(sc, relay.WithResources(relay.Resources{
		Limit:           nil, // the pool's own allowance is in metered; a relay Limit would mark every circuit "limited"
		ReservationTTL:  time.Hour,
		MaxReservations: n,
		// The pool counts a store to MaxPerStore itself (admit); the
		// relay's own count is the room past it a displaced circuit's
		// copy takes to end.
		MaxCircuits:            cfg.MaxPerStore + displaceRoom,
		BufferSize:             bufferSize,
		MaxReservationsPerPeer: 1,
		MaxReservationsPerIP:   n,
		MaxReservationsPerASN:  n,
	}), relay.WithACL(listACL(s.listed)))
	if err != nil {
		ord.Close()
		return nil, err
	}
	s.ordinary, s.store, s.ordHop, s.storeHop = ord, st, oc.hop, sc.hop
	if s.ordHop == nil || s.storeHop == nil {
		ord.Close()
		st.Close()
		return nil, errors.New("storerelay: the relay set no hop handler")
	}
	h.SetStreamHandler(proto.ProtoIDv2Hop, s.dispatch)
	go s.rolling(rollEvery)
	return s, nil
}

// rolling turns the day every period until Close.
func (s *Service) rolling(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			now := s.now()
			s.mu.Lock()
			s.roll(now)
			s.mu.Unlock()
		}
	}
}

// fit is cfg with its circuits held under what the host's resource
// manager gives the relay service and the host, which both relays share.
// A circuit is two streams of the relay service, one inbound (the
// client's hop stream) and one outbound (the stop stream to the store),
// and one inbound connection. The pool takes at most a quarter of the
// relay service scope's streams (total/8 circuits) and a quarter of each
// direction (/4), half its memory (two copy buffers a circuit), half the
// host's inbound and total connections and a quarter of the host's
// streams (/8). A store's circuits are held under what one peer may have
// in the relay service, less storeRoom and displaceRoom, and under the
// pool; an address's to an eighth of the pool (two at least) and a wider
// network's to a quarter (fix check 3b, N1), so no one network holds the
// pool on any box. cfg.Fitted says what was read; a resource manager that
// is not go-libp2p's leaves the asked numbers and says so.
func fit(rm network.ResourceManager, cfg Config) (Config, error) {
	n := cfg.MaxCircuits
	read := []string{}
	_ = rm.ViewService(relay.ServiceName, func(sc network.ServiceScope) error {
		if l, ok := sc.(rcmgr.ResourceScopeLimiter); ok {
			lim := l.Limit()
			n = min(n, lim.GetStreamTotalLimit()/8, lim.GetStreamLimit(network.DirInbound)/4,
				lim.GetStreamLimit(network.DirOutbound)/4, int(min(lim.GetMemoryLimit()/2/(2*bufferSize), 1<<30)))
			read = append(read, fmt.Sprintf("relay service %d streams (%d in, %d out), %d MiB", lim.GetStreamTotalLimit(),
				lim.GetStreamLimit(network.DirInbound), lim.GetStreamLimit(network.DirOutbound), lim.GetMemoryLimit()>>20))
		}
		return nil
	})
	_ = rm.ViewSystem(func(sc network.ResourceScope) error {
		if l, ok := sc.(rcmgr.ResourceScopeLimiter); ok {
			lim := l.Limit()
			n = min(n, lim.GetConnLimit(network.DirInbound)/2, lim.GetConnTotalLimit()/2, lim.GetStreamTotalLimit()/8)
			read = append(read, fmt.Sprintf("host %d inbound connections, %d in all, %d streams", lim.GetConnLimit(network.DirInbound),
				lim.GetConnTotalLimit(), lim.GetStreamTotalLimit()))
		}
		return nil
	})
	if n < 1 {
		return cfg, errors.New("storerelay: the host's resource manager leaves the store pool no circuit")
	}
	peerStreams, peerFrom := servicePeerStreams, "go-libp2p's default, not readable from the host"
	if cfg.ServicePeerStreams > 0 {
		peerStreams, peerFrom = cfg.ServicePeerStreams, "as configured"
	}
	perStore := peerStreams - storeRoom - displaceRoom
	if perStore < 1 {
		return cfg, fmt.Errorf("storerelay: %d relay service streams a peer leave a store no circuit", peerStreams)
	}
	cfg.MaxCircuits = n
	cfg.MaxPerStore = min(cfg.MaxPerStore, perStore, n)
	cfg.MaxPerAddr = min(cfg.MaxPerAddr, max(2, n/8))
	if cfg.MaxPerNet <= 0 {
		cfg.MaxPerNet = n
	}
	cfg.MaxPerNet = max(cfg.MaxPerAddr, min(cfg.MaxPerNet, n/4))
	if cfg.ConnectsPerMinute <= 0 {
		cfg.ConnectsPerMinute = DefaultConnectsPerMinute
	}
	if len(read) == 0 {
		cfg.Fitted = "not fitted: the host's resource manager shows no limits (not go-libp2p's), the numbers asked are used"
	} else {
		cfg.Fitted = "fitted to " + strings.Join(read, "; ")
	}
	cfg.Fitted += fmt.Sprintf("; a store's relay streams %d (%s)", peerStreams, peerFrom)
	return cfg, nil
}

// Config is the pool as it runs: the Config given, with the counts fit
// holds it to.
func (s *Service) Config() Config { return s.cfg }

// Close stops both relays.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.stop)
	s.mu.Unlock()
	s.h.RemoveStreamHandler(proto.ProtoIDv2Hop)
	s.ordinary.Close()
	s.store.Close()
	return nil
}

// capture is h as a relay sees it: the hop handler the relay sets is kept
// for the dispatcher, not set on the host. With stopLife set, every stream
// the relay opens (its stop streams) ends that long after it is opened.
type capture struct {
	host.Host
	hop      network.StreamHandler
	stopLife time.Duration
}

func (c *capture) NewStream(ctx context.Context, p peer.ID, pids ...protocol.ID) (network.Stream, error) {
	st, err := c.Host.NewStream(ctx, p, pids...)
	if err != nil || c.stopLife <= 0 {
		return st, err
	}
	return &bounded{Stream: st, end: time.Now().Add(c.stopLife)}, nil
}

// bounded is a stop stream of the pool: a deadline the relay sets is never
// later than end, and its "no deadline" is end. When the pool cuts a
// circuit it resets the client's stream; the relay's copy toward a store
// that is not reading would otherwise hold the stop stream, its buffer and
// its place in the relay service scope for ever (review 3b, L2).
type bounded struct {
	network.Stream
	end time.Time
}

func (b *bounded) at(t time.Time) time.Time {
	if t.IsZero() || t.After(b.end) {
		return b.end
	}
	return t
}

func (b *bounded) SetDeadline(t time.Time) error      { return b.Stream.SetDeadline(b.at(t)) }
func (b *bounded) SetReadDeadline(t time.Time) error  { return b.Stream.SetReadDeadline(b.at(t)) }
func (b *bounded) SetWriteDeadline(t time.Time) error { return b.Stream.SetWriteDeadline(b.at(t)) }

func (c *capture) SetStreamHandler(pid protocol.ID, h network.StreamHandler) {
	if pid == proto.ProtoIDv2Hop {
		c.hop = h
		return
	}
	c.Host.SetStreamHandler(pid, h)
}

func (c *capture) RemoveStreamHandler(pid protocol.ID) {
	if pid == proto.ProtoIDv2Hop {
		return // the Service removes the dispatcher
	}
	c.Host.RemoveStreamHandler(pid)
}

// listACL is the store pool's own refusal of anything off the list, behind
// the dispatcher's: a reservation only from a listed store, a circuit only
// to one.
type listACL map[peer.ID]bool

func (l listACL) AllowReserve(p peer.ID, _ ma.Multiaddr) bool { return l[p] }

func (l listACL) AllowConnect(_ peer.ID, _ ma.Multiaddr, dest peer.ID) bool { return l[dest] }

// recorder keeps what is read through it.
type recorder struct {
	r   io.Reader
	got []byte
}

func (r *recorder) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	r.got = append(r.got, b[:n]...)
	return n, err
}

// replay is a stream whose first bytes, already read, are read again.
type replay struct {
	network.Stream
	pre []byte
}

func (r *replay) Read(b []byte) (int, error) {
	if len(r.pre) > 0 {
		n := copy(b, r.pre)
		r.pre = r.pre[n:]
		return n, nil
	}
	return r.Stream.Read(b)
}

// Scope is the stream's scope, already in the relay service: the relay's
// own SetService of it is a no-op (dispatch attached it).
func (r *replay) Scope() network.StreamScope { return attached{r.Stream.Scope()} }

type attached struct{ network.StreamScope }

func (a attached) SetService(svc string) error {
	if svc == relay.ServiceName {
		return nil
	}
	return a.StreamScope.SetService(svc)
}

// stopGrace is how long past a circuit's life its stop stream may last.
// A var only so a test can shorten it; New reads it once.
var stopGrace = time.Minute

// maxHop is the largest hop message (the relay's own maxMessageSize).
const maxHop = 4096

// hopReadTimeout is how long the dispatcher waits for the first message
// (the relay's own StreamTimeout). A var only so a test can shorten it;
// New reads it once.
var hopReadTimeout = relay.StreamTimeout

// dispatch reads a hop stream's first message, unbuffered, and hands the
// stream to the relay it is for, with the message in front of it again.
// As go-libp2p's relay does, the stream is in the relay service scope,
// and the message's memory reserved, before a byte is read (review 3b,
// L3), so a silent hop stream counts where it did with no list.
func (s *Service) dispatch(st network.Stream) {
	if err := st.Scope().SetService(relay.ServiceName); err != nil {
		_ = st.Reset()
		return
	}
	if err := st.Scope().ReserveMemory(maxHop, network.ReservationPriorityAlways); err != nil {
		_ = st.Reset()
		return
	}
	_ = st.SetReadDeadline(time.Now().Add(s.hopWait))
	rec := &recorder{r: st}
	rd := util.NewDelimitedReader(rec, maxHop)
	var msg pbv2.HopMessage
	err := rd.ReadMsg(&msg)
	rd.Close()
	st.Scope().ReleaseMemory(maxHop)
	if err != nil {
		// What the relay itself answers a message it cannot read.
		refuse(st, pbv2.Status_MALFORMED_MESSAGE)
		return
	}
	_ = st.SetReadDeadline(time.Time{})
	rs := &replay{Stream: st, pre: rec.got}
	switch msg.GetType() {
	case pbv2.HopMessage_RESERVE:
		if s.listed[st.Conn().RemotePeer()] {
			s.storeHop(rs)
			return
		}
	case pbv2.HopMessage_CONNECT:
		if dest, err := util.PeerToPeerInfoV2(msg.GetPeer()); err == nil && s.listed[dest.ID] {
			s.connect(rs, dest.ID)
			return
		}
	}
	s.ordHop(rs)
}

// connect is a circuit to a listed store: admitted under the pool's counts
// and budgets, then carried by the store pool's relay through metered. A
// circuit the admission displaced is reset here, outside the lock.
func (s *Service) connect(rs *replay, dest peer.ID) {
	key, ok := "", false
	if s.cfg.ClientKey != nil {
		key, ok = s.cfg.ClientKey(rs.Conn())
	} else {
		key, ok = AddrKey(rs.Conn().RemoteMultiaddr())
	}
	if !ok {
		refuse(rs, pbv2.Status_PERMISSION_DENIED)
		return
	}
	m := &metered{replay: rs, s: s, hop: int64(len(rs.pre))}
	m.p = &place{key: key, dest: dest, m: m}
	ok, victim := s.take(m.p)
	if !ok {
		refuse(rs, pbv2.Status_RESOURCE_LIMIT_EXCEEDED)
		return
	}
	if victim != nil && victim.m != nil {
		_ = victim.m.Reset()
	}
	// Made stopped and then set, so the timer never runs before m.life is.
	m.life = time.AfterFunc(time.Hour, func() { _ = m.Reset() })
	m.life.Reset(s.cfg.CircuitLife)
	s.storeHop(m)
}

// refuse answers a hop request with status and closes the stream.
func refuse(st network.Stream, status pbv2.Status) {
	_ = st.SetWriteDeadline(time.Now().Add(relay.StreamTimeout))
	msg := pbv2.HopMessage{Type: pbv2.HopMessage_STATUS.Enum(), Status: status.Enum()}
	if util.NewDelimitedWriter(st).WriteMsg(&msg) != nil {
		_ = st.Reset()
		return
	}
	_ = st.Close()
}

func (s *Service) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now()
	}
	return time.Now()
}

// utcDay is the UTC day number of t.
func utcDay(t time.Time) int64 { return t.Unix() / 86400 }

// roll starts the day's counts again when the day has turned, and forgets
// every address with no circuit: what the relay keeps of an address lasts
// at most until the UTC day ends (rolling looks every rollEvery). A clock
// stepped back never turns the day (review 3b, L4): the day only goes
// forward. Under s.mu.
func (s *Service) roll(now time.Time) {
	d := utcDay(now)
	if d <= s.day {
		return
	}
	s.day, s.total = d, 0
	for k, a := range s.addrs {
		if a.live == 0 {
			delete(s.addrs, k)
		} else {
			a.day, a.bytes = d, 0
		}
	}
}

// chain is key and its wider networks.
func chain(key string) []netKey { return append([]netKey{{key, 1}}, wider(key)...) }

// use is the entries of key's chain, made if new, under s.mu.
func (s *Service) use(key string, now time.Time) []*addrUse {
	c := chain(key)
	s.makeRoom(len(c))
	out := make([]*addrUse, len(c))
	for i, k := range c {
		a := s.addrs[k.key]
		if a == nil {
			a = &addrUse{day: s.day, mult: k.mult}
			s.addrs[k.key] = a
		}
		a.last = now
		out[i] = a
	}
	return out
}

// makeRoom keeps the table under maxAddrs with n more: idle entries go,
// the least recently seen tenth first. An address forgotten starts its day
// again, which gives it no more than a new address has. Under s.mu.
func (s *Service) makeRoom(n int) {
	if len(s.addrs)+n <= maxAddrs {
		return
	}
	idle := make([]string, 0, len(s.addrs))
	for k, a := range s.addrs {
		if a.live == 0 {
			idle = append(idle, k)
		}
	}
	sort.Slice(idle, func(i, j int) bool { return s.addrs[idle[i]].last.Before(s.addrs[idle[j]].last) })
	for _, k := range idle[:min(len(idle), max(n, maxAddrs/10))] {
		delete(s.addrs, k)
	}
}

// admit takes a place for a store circuit from key (to no store in
// particular, a session that has said its first words each way), or says
// no: take, for tests of the counts alone.
func (s *Service) admit(key string) bool {
	ok, _ := s.take(&place{key: key, both: true})
	return ok
}

// release gives back one of key's places, the newest, for tests of the
// counts alone.
func (s *Service) release(key string) {
	s.mu.Lock()
	var newest *place
	for p := range s.places {
		if p.key == key && (newest == nil || p.seq > newest.seq) {
			newest = p
		}
	}
	s.mu.Unlock()
	if newest != nil {
		s.give(newest)
	}
}

// netCap is the circuits at once entry a of a key's chain may hold: an
// address's own, or a wider network's multiple of it held to MaxPerNet.
func (s *Service) netCap(a *addrUse) int {
	c := int(a.mult) * s.cfg.MaxPerAddr
	if a.mult > 1 && s.cfg.MaxPerNet > 0 {
		c = min(c, s.cfg.MaxPerNet)
	}
	return c
}

// take admits p, or says no. No when: the pool is closed; key has asked
// for more than ConnectsPerMinute circuits this minute; the day's total,
// or the day of key or a wider network of it, is spent. Then the counts:
// the pool, p's store, key, or a wider network of key, may be at its most
// circuits. If none is, p takes a free place. If one or more is, p may take
// the place of a circuit in every full one (displacement, fix check 3b, N1
// and N3), chosen by pick:
//
//   - when key or one of its own networks is full, the victim is in it:
//     the oldest circuit of its biggest holder, which may be key's own
//     oldest (inside a key, oldest first: one neighbour behind a shared
//     address or in a shared /48 cannot keep the others out on purpose);
//   - when only the pool or the store is full, the victim is the oldest
//     circuit of the biggest holder, by /24 or /48, then /56, then address,
//     and only if p's key holds at least two fewer at the level where they
//     part: a holder gives way to whoever holds less, never to an equal.
//
// A victim that has carried bytes each way is taken only once it is
// displaceAfter old; a bare CONNECT, or a session not yet set up, at once.
// The victim is uncounted here and returned, for the caller to reset.
func (s *Service) take(p *place) (bool, *place) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, nil
	}
	if s.places == nil {
		s.places, s.stores = map[*place]struct{}{}, map[peer.ID]int{}
	}
	s.roll(now)
	us := s.use(p.key, now)
	own := us[0]
	if now.Sub(own.since) >= time.Minute || now.Before(own.since) {
		own.since, own.asked = now, 0
	}
	own.asked++
	if own.asked > s.connectsPerMinute() {
		return false, nil
	}
	if s.total >= s.cfg.DailyBytes {
		return false, nil
	}
	for _, a := range us {
		if a.bytes >= a.mult*s.cfg.AddrDailyBytes {
			return false, nil
		}
	}
	chain := chain(p.key)
	var within []string // full entries of key's own chain
	for i, a := range us {
		if a.live >= s.netCap(a) {
			within = append(within, chain[i].key)
		}
	}
	poolFull := s.live >= s.cfg.MaxCircuits
	storeFull := p.dest != "" && s.cfg.MaxPerStore > 0 && s.stores[p.dest] >= s.cfg.MaxPerStore
	var victim *place
	if len(within) > 0 || poolFull || storeFull {
		var scope []*place
		for q := range s.places {
			if storeFull && q.dest != p.dest {
				continue
			}
			if !inAll(q.key, within) {
				continue
			}
			scope = append(scope, q)
		}
		victim = pick(scope, p.key, len(within) > 0)
		if victim == nil || (victim.both && now.Sub(victim.start) < displaceAfter) {
			return false, nil
		}
		s.uncount(victim)
	}
	s.seq++
	p.start, p.seq, p.counted = now, s.seq, true
	for _, a := range us {
		a.live++
	}
	s.live++
	if p.dest != "" {
		s.stores[p.dest]++
	}
	s.places[p] = struct{}{}
	return true, victim
}

func (s *Service) connectsPerMinute() int {
	if s.cfg.ConnectsPerMinute > 0 {
		return s.cfg.ConnectsPerMinute
	}
	return DefaultConnectsPerMinute
}

// inAll says whether key is in every one of nets (keys of a chain).
func inAll(key string, nets []string) bool {
	for _, n := range nets {
		in := false
		for _, k := range chain(key) {
			if k.key == n {
				in = true
				break
			}
		}
		if !in {
			return false
		}
	}
	return true
}

// path is key's chain widest first: an IPv4 address's /24 and the
// address; an IPv6 /64's /48, /56 and the /64; any other key alone.
func path(key string) []string {
	c := chain(key)
	out := make([]string, len(c))
	for i, k := range c {
		out[len(c)-1-i] = k.key
	}
	return out
}

// pick is the circuit of scope whose place a newcomer from key takes, or
// nil: the biggest holder at the widest level (a /24 or /48, then a /56,
// then an address), ties to the holder of the oldest circuit, and that
// holder's oldest circuit. Where the newcomer is in the biggest holder at
// a level, the choice goes one level down inside it. inside (key or one of
// its networks is full, and scope is in it): the newcomer may take its own
// oldest, and takes from a bigger holder whatever it holds. Otherwise (the
// pool or a store is full) a newcomer that is itself the biggest takes
// nothing, and takes from another only if it holds at least two fewer
// where they part, so two holders never trade a place back and forth.
func pick(scope []*place, key string, inside bool) *place {
	np := path(key)
	at := func(q *place, d int) string {
		qp := path(q.key)
		return qp[min(d, len(qp)-1)]
	}
	biggest := func(set []*place, d int) (string, []*place) {
		groups := map[string][]*place{}
		for _, q := range set {
			groups[at(q, d)] = append(groups[at(q, d)], q)
		}
		var best string
		for g, qs := range groups {
			b := groups[best]
			if best == "" || len(qs) > len(b) || len(qs) == len(b) && oldest(qs).seq < oldest(b).seq {
				best = g
			}
		}
		return best, groups[best]
	}
	set := scope
	for d := 0; len(set) > 0; d++ {
		g, members := biggest(set, d)
		last := d >= len(path(members[0].key))-1
		if d < len(np) && g == np[d] {
			if !last {
				set = members
				continue
			}
			if inside {
				return oldest(members)
			}
			return nil
		}
		if !inside {
			mine := 0
			if d < len(np) {
				for _, q := range set {
					if at(q, d) == np[d] {
						mine++
					}
				}
			}
			if mine+1 >= len(members) {
				return nil
			}
		}
		for set = members; !last; {
			d++
			last = d >= len(path(set[0].key))-1
			_, set = biggest(set, d)
		}
		return oldest(set)
	}
	return nil
}

// oldest is the place of qs taken first.
func oldest(qs []*place) *place {
	var o *place
	for _, q := range qs {
		if o == nil || q.seq < o.seq {
			o = q
		}
	}
	return o
}

// uncount takes p out of the counts, once. Under s.mu.
func (s *Service) uncount(p *place) {
	if !p.counted {
		return
	}
	p.counted = false
	delete(s.places, p)
	s.live--
	if p.dest != "" {
		if s.stores[p.dest]--; s.stores[p.dest] <= 0 {
			delete(s.stores, p.dest)
		}
	}
	for _, k := range chain(p.key) {
		if a := s.addrs[k.key]; a != nil {
			a.live--
		}
	}
}

// give gives back p's place, once.
func (s *Service) give(p *place) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uncount(p)
}

// spend charges n bytes of a circuit that has carried done before them to
// its address and the day, and says whether the circuit may go on: within
// its allowance, and neither its address's day nor the relay's past its
// budget and a tenth.
func (s *Service) spend(key string, done, n int64) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.roll(now)
	ok := done+n <= s.cfg.CircuitBytes
	for _, a := range s.use(key, now) {
		a.bytes += n
		ok = ok && a.bytes <= a.mult*(s.cfg.AddrDailyBytes+s.cfg.AddrDailyBytes/10)
	}
	s.total += n
	return ok && s.total <= s.cfg.DailyBytes+s.cfg.DailyBytes/10
}

// metered is a store circuit's stream from the client: every byte either
// way is charged (spend), and past an allowance or a budget the stream is
// reset, which the relay carries to the store's side. Its place in the
// pool is given back once, at its Close or Reset.
type metered struct {
	*replay
	s    *Service
	p    *place
	life *time.Timer

	mu   sync.Mutex
	done int64
	// The circuit's own words, past the relay's: the client's bytes past
	// its CONNECT (hop, replayed), the store's past the relay's answer
	// (the first write).
	hop        int64
	in         int64
	writes     int
	read, sent bool
	once       sync.Once
}

// charge charges n bytes, the client's (in) or toward it, and notes on
// the place when the circuit has carried its own bytes each way (both:
// displaceAfter protects it).
func (m *metered) charge(n int, in bool) bool {
	m.mu.Lock()
	done := m.done
	m.done += int64(n)
	was := m.read && m.sent
	if in {
		m.in += int64(n)
		m.read = m.read || m.in > m.hop
	} else {
		m.writes++
		m.sent = m.sent || m.writes > 1
	}
	both := !was && m.read && m.sent
	m.mu.Unlock()
	if both {
		m.s.mu.Lock()
		m.p.both = true
		m.s.mu.Unlock()
	}
	return m.s.spend(m.p.key, done, int64(n))
}

func (m *metered) Read(b []byte) (int, error) {
	n, err := m.replay.Read(b)
	if n > 0 && !m.charge(n, true) {
		_ = m.Reset()
		return 0, errSpent
	}
	return n, err
}

func (m *metered) Write(b []byte) (int, error) {
	if len(b) > 0 && !m.charge(len(b), false) {
		_ = m.Reset()
		return 0, errSpent
	}
	return m.replay.Write(b)
}

func (m *metered) end() {
	m.once.Do(func() {
		m.life.Stop()
		m.s.give(m.p)
	})
}

func (m *metered) Close() error { defer m.end(); return m.replay.Close() }

func (m *metered) Reset() error { defer m.end(); return m.replay.Reset() }

// CloseWrite is the relay passing on the store's end of the circuit (its
// stop stream ended: a session the store closed, done or idle). The
// circuit ends both ways then and its place comes back, whatever the
// client does: a client that kept its side open and silent would
// otherwise hold the place until the circuit's life (review 3b, H2).
func (m *metered) CloseWrite() error { defer m.end(); return m.replay.Close() }

// Held is everything the store pool keeps, as text: the listed stores,
// and for each client address ("addr:") and each wider network of one
// ("net:") its bytes today, its circuits now and when it was last seen
// (to the minute); the day's total and the circuits now. It keeps no slot, no content, no
// session key (the relay's host keeps a session's peer id and address
// while it is connected, as it does for every peer). In memory only; an
// address with no circuit is forgotten when the UTC day turns.
func (s *Service) Held() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.listed)+len(s.addrs)+1)
	for p := range s.listed {
		out = append(out, "store:"+p.String())
	}
	for k, a := range s.addrs {
		kind := "addr:"
		if a.mult > 1 {
			kind = "net:"
		}
		out = append(out, fmt.Sprintf("%s%s day=%d bytes=%d live=%d last=%s", kind, k, a.day, a.bytes, a.live, a.last.UTC().Format("2006-01-02T15:04Z")))
	}
	out = append(out, fmt.Sprintf("day:%d bytes=%d live=%d", s.day, s.total, s.live))
	sort.Strings(out)
	return out
}

// Listed reports whether p is a listed store.
func (s *Service) Listed(p peer.ID) bool { return s.listed[p] }

// String names the pool for the node's log.
func (c Config) String() string {
	ids := make([]string, len(c.Stores))
	for i, p := range c.Stores {
		ids[i] = p.String()
	}
	out := fmt.Sprintf("stores %s; %d circuits at once (%d a store, %d an address, %d a /24, /56 or /48; a full pool or share displaces the biggest holder's oldest); %d CONNECTs an address a minute; %d MiB and %s a circuit; %d MiB an address and %.1f GB in all a UTC day",
		strings.Join(ids, ","), c.MaxCircuits, c.MaxPerStore, c.MaxPerAddr, c.MaxPerNet, c.ConnectsPerMinute, c.CircuitBytes>>20, c.CircuitLife, c.AddrDailyBytes>>20, float64(c.DailyBytes)/1e9)
	if c.Fitted != "" {
		out += "; " + c.Fitted
	}
	return out
}
