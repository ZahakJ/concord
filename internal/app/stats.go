package app

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// RTT is measured lazily and cached: pinging every peer on every 2s poll would
// be its own traffic, so we reuse a reading for up to rttTTL and refresh stale
// ones in the background (never blocking the stats call).
const rttTTL = 15 * time.Second

var (
	rttMu    sync.Mutex
	rttCache = map[peer.ID]rttEntry{}
)

type rttEntry struct {
	ms int64
	at time.Time
}

// cachedRTT returns the last known RTT in ms (0 if none yet) and kicks off a
// background refresh when the reading is stale.
func (s *Service) cachedRTT(p peer.ID) int64 {
	rttMu.Lock()
	e, ok := rttCache[p]
	fresh := ok && time.Since(e.at) < rttTTL
	if !fresh {
		rttCache[p] = rttEntry{ms: e.ms, at: time.Now()} // claim the refresh slot
	}
	rttMu.Unlock()
	if fresh {
		return e.ms
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
		defer cancel()
		if d, err := s.host.PingRTT(ctx, p); err == nil {
			rttMu.Lock()
			rttCache[p] = rttEntry{ms: d.Milliseconds(), at: time.Now()}
			rttMu.Unlock()
		}
	}()
	return e.ms
}

// stats.go gathers read-only diagnostics for the Stats panel: per-guild storage
// + sync health, and a whole-device network/storage view. Everything here is a
// cheap snapshot safe to poll while the panel is open; nothing writes.

// GuildStatsView is one guild/DM's local footprint and sync health.
type GuildStatsView struct {
	Channels     int    `json:"channels"`
	Messages     int64  `json:"messages"`
	MessageBytes int64  `json:"messageBytes"` // stored (encrypted) message payload
	OldestUnix   int64  `json:"oldestUnix"`   // 0 if empty
	NewestUnix   int64  `json:"newestUnix"`
	Members      int    `json:"members"`
	Epoch        uint64 `json:"epoch"`
	OutOfSync    bool   `json:"outOfSync"`
}

// GuildStats aggregates storage + membership + MLS epoch for one guild/DM.
func (s *Service) GuildStats(guildID string) (GuildStatsView, error) {
	var v GuildStatsView
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return v, fmt.Errorf("app: unknown guild %s", guildID)
	}

	chIDs := make([]string, 0, len(g.Channels))
	for _, c := range g.Channels {
		chIDs = append(chIDs, c.ID)
	}
	v.Channels = len(chIDs)

	st, err := s.store.GuildStorage(chIDs)
	if err != nil {
		return v, err
	}
	v.Messages, v.MessageBytes, v.OldestUnix, v.NewestUnix = st.Messages, st.Bytes, st.Oldest, st.Newest

	if creds, err := s.GuildMembers(guildID); err == nil {
		v.Members = len(creds)
	}
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	if ep, err := s.mls.Epoch(ctx, g.GroupID); err == nil {
		v.Epoch = ep
	}
	cancel()
	v.OutOfSync = s.OutOfSync(guildID)
	return v, nil
}

// PeerStatView describes one live connection.
type PeerStatView struct {
	ID   string `json:"id"`
	Name string `json:"name"` // resolved display name, "" if unknown/infra
	// The ACCOUNT behind the connection. Two peers sharing one fingerprint are
	// one person on two devices, which the list has no other way to tell.
	Fingerprint string `json:"fingerprint"`
	// Self marked another device of THIS account. Kept for compatibility with an
	// older front end; it is now always false, because a device of yours is not
	// in this list at all — see DeviceList.
	Self      bool   `json:"self,omitempty"`
	Role      string `json:"role"`      // "rendezvous" (infra) | "peer"
	Transport string `json:"transport"` // quic | tcp | relay
	Relayed   bool   `json:"relayed"`
	Direction string `json:"direction"` // inbound | outbound
	RTTms     int64  `json:"rttMs"`     // 0 until first measured
	// Conns is every connection open to the peer. The fields above describe
	// the one new streams prefer; a direct link beside a relayed one used to
	// show as whichever libp2p happened to list first.
	Conns []ConnView `json:"conns,omitempty"`
}

// ConnView is one open connection, as the peer and device lists show it.
type ConnView struct {
	Transport string `json:"transport"` // quic | tcp | relay | p2p
	Relayed   bool   `json:"relayed"`
	Direction string `json:"direction"` // inbound | outbound
	Limited   bool   `json:"limited,omitempty"`
}

// connViews describes each of conns.
func connViews(conns []network.Conn) []ConnView {
	out := make([]ConnView, 0, len(conns))
	for _, c := range conns {
		addr := c.RemoteMultiaddr().String()
		out = append(out, ConnView{
			Transport: transportOf(addr), Relayed: isRelayed(addr),
			Direction: directionOf(c), Limited: c.Stat().Limited,
		})
	}
	return out
}

// primaryConn is the connection new streams prefer: libp2p picks a direct
// connection over a relayed one, and an unlimited one over a limited one.
func primaryConn(all []ConnView) ConnView {
	best := all[0]
	for _, c := range all[1:] {
		if (best.Relayed && !c.Relayed) || (best.Relayed == c.Relayed && best.Limited && !c.Limited) {
			best = c
		}
	}
	return best
}

// NetworkStatsView is a whole-device network + storage snapshot.
type NetworkStatsView struct {
	DBSizeBytes      int64          `json:"dbSizeBytes"`
	AttachmentCount  int64          `json:"attachmentCount"`
	AttachmentBytes  int64          `json:"attachmentBytes"`
	Peers            int            `json:"peers"`       // all libp2p connections
	MemberPeers      int            `json:"memberPeers"` // excluding rendezvous/relay infra
	HasBootstrap     bool           `json:"hasBootstrap"`
	BootstrapReached bool           `json:"bootstrapReached"`
	OutOfSyncGuilds  int            `json:"outOfSyncGuilds"`
	RateIn           float64        `json:"rateIn"`  // bytes/sec, live
	RateOut          float64        `json:"rateOut"` // bytes/sec, live
	TotalIn          int64          `json:"totalIn"` // cumulative bytes
	TotalOut         int64          `json:"totalOut"`
	PeerList         []PeerStatView `json:"peerList"`
	// DeviceList is THIS account's own devices — a separate list, not rows in
	// PeerList. See LinkedDeviceView.
	DeviceList []LinkedDeviceView `json:"deviceList"`
	// Connections that never identified themselves as a Concord account: the
	// Kademlia DHT's own mesh. Counted, not listed — see NetworkStats.
	BackgroundPeers int `json:"backgroundPeers"`
	// RelayReserved reports whether this device holds a circuit-relay slot, i.e.
	// whether it advertises an address a peer behind a different NAT can dial.
	// Without one, a machine on a home connection is reachable only by peers who
	// can hole-punch to it — and a phone on mobile data usually cannot. It is the
	// single most useful answer to "why does my other device never come online",
	// and until now the panel could only say "offline".
	RelayReserved bool `json:"relayReserved"`
	// DirectlyReachable: this node has a routable public address, so peers dial
	// it straight and it needs no relay reservation. Either this OR RelayReserved
	// means "reachable from outside"; only NEITHER is a real problem.
	DirectlyReachable bool `json:"directlyReachable"`
	// DialableAddrs is how many addresses this device is advertising at all.
	DialableAddrs int `json:"dialableAddrs"`
}

// NetworkStats reports DB/blob size and per-peer connection details.
func (s *Service) NetworkStats() NetworkStatsView {
	var v NetworkStatsView
	if n, err := s.store.DBSizeBytes(); err == nil {
		v.DBSizeBytes = n
	}
	if c, b, err := s.store.AttachmentTotals(); err == nil {
		v.AttachmentCount, v.AttachmentBytes = c, b
	}
	ns := s.NetworkStatus()
	v.Peers, v.HasBootstrap, v.BootstrapReached, v.OutOfSyncGuilds =
		ns.Peers, ns.HasBootstrap, ns.BootstrapReached, ns.OutOfSyncGuilds

	bw := s.host.Bandwidth()
	v.RateIn, v.RateOut, v.TotalIn, v.TotalOut = bw.RateIn, bw.RateOut, bw.TotalIn, bw.TotalOut

	// Most connections are infrastructure (the rendezvous/relay node, DHT peers),
	// not friends — so mark the rendezvous nodes explicitly, or "3 peers" with
	// nobody online is baffling.
	infra := map[peer.ID]bool{}
	for _, b := range s.bootstrapPeers() {
		infra[b.ID] = true
	}
	memberPeers := 0

	h := s.host.Libp2p()
	for _, p := range s.host.Peers() {
		conns := h.Network().ConnsToPeer(p)
		if len(conns) == 0 {
			continue
		}
		pv := PeerStatView{ID: p.String(), Direction: "outbound", Role: "peer"}
		if infra[p] {
			pv.Role = "rendezvous"
		} else {
			// Your own devices have their own section (DeviceList / LinkedDevices)
			// and are not "peers" here. Listing them among the connections your
			// rendezvous introduced you to is what produced the "unknown peer" row
			// people reported: your phone, filed under strangers, and then
			// unnameable because s.profiles deliberately holds no row for you.
			// They are not strangers, and the questions you have about them — is
			// it online, when was it last here — are not the questions this list
			// answers. So: out of it entirely.
			if fpr := s.presence(p).Fingerprint; fpr == s.id.Fingerprint() {
				continue
			}
			// Anything that is not SOMEBODY YOU KNOW is the DHT: Kademlia holds
			// connections to whatever shares its keyspace, which with the
			// public-DHT opt-in is hundreds of unrelated nodes. They are counted
			// — "am I connected to anything at all" is a real question — but they
			// do not get a row, because they drowned the handful that mean
			// something.
			//
			// The test has to be knownContact, NOT a non-empty fingerprint: a
			// fingerprint is DERIVED from the peer's public key (see
			// Service.presence, which falls back to identity.FingerprintOf), so
			// every stranger on the DHT has one. Filtering on "has a fingerprint"
			// therefore filtered nothing at all, which is how a first attempt at
			// this shipped without changing what anyone saw.
			fpr := s.presence(p).Fingerprint
			if !s.knownContact(fpr) {
				v.BackgroundPeers++
				continue
			}
			memberPeers++
			// Resolve the connection to a name you'd recognize, so the peer list
			// reads "Alice / Bob", not two anonymous key hashes — and a stray test
			// instance or stranger stands out immediately.
			pv.Fingerprint = fpr
			if name := s.ProfileOf(fpr).Name; name != "" {
				pv.Name = name
			}
		}
		pv.Conns = connViews(conns)
		c := primaryConn(pv.Conns)
		pv.Transport, pv.Relayed, pv.Direction = c.Transport, c.Relayed, c.Direction
		pv.RTTms = s.cachedRTT(p)
		v.PeerList = append(v.PeerList, pv)
	}
	v.MemberPeers = memberPeers
	for _, a := range s.host.Addrs() {
		v.DialableAddrs++
		if strings.Contains(a.String(), "p2p-circuit") {
			v.RelayReserved = true
		}
	}
	v.DirectlyReachable = s.host.DirectlyReachable()
	v.DeviceList = s.LinkedDevices()
	return v
}

// transportOf / isRelayed / directionOf describe one connection, shared by the
// peer list and the device list so both read the same way.
func transportOf(addr string) string {
	switch {
	case strings.Contains(addr, "p2p-circuit"):
		return "relay"
	case strings.Contains(addr, "quic"):
		return "quic"
	case strings.Contains(addr, "tcp"):
		return "tcp"
	default:
		return "p2p"
	}
}

func isRelayed(addr string) bool { return strings.Contains(addr, "p2p-circuit") }

func directionOf(c network.Conn) string {
	if c.Stat().Direction == network.DirInbound {
		return "inbound"
	}
	return "outbound"
}

// ---- insights -------------------------------------------------------------

// The Stats panel promised "activity & diagnostics" and delivered diagnostics:
// MLS epoch, sync state, libp2p peer ids, transport names, a props tally. There
// was no per-channel breakdown, no activity over time, no sense of which rooms
// were alive and which had gone quiet — which is exactly what an organizer
// decides from. Every number below is a query over rows already on this device.
// Nothing is transmitted and no other member is asked, which is why a panel
// like this is cheap here and expensive everywhere else.

// InsightChannel is one room's share of the traffic.
type InsightChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Messages int64  `json:"messages"`
	// LastUnix is when the room last had something said in it, 0 for never.
	// "Quietest channels" is not a ranking by count — a room made yesterday
	// with two messages is not quiet, it is new.
	LastUnix int64 `json:"lastUnix"`
}

// InsightPerson is one member's share, resolved to a name where the roster
// still knows them. Counting keys on the account key rather than the display
// name: two members can pick the same name and one member can change theirs.
type InsightPerson struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	Messages    int64  `json:"messages"`
	// Mirrored: some or all of these came through the mirror. A person known
	// only on the other side has no account here: Fingerprint is then
	// "mirror:<net>:<persona id>", a key and never a fingerprint.
	Mirrored bool `json:"mirrored,omitempty"`
}

// mirroredAuthors takes the mirrored rows in the window off the bridge
// accounts' counts in senders and returns them credited as they are drawn
// (MirrorViews): to the linked member when a link is drawn, else to the
// persona, by its name here. A row drawn as the bridge's own (unattributed)
// stays the bridge's. Batched, since each row's origin is checked.
func (s *Service) mirroredAuthors(guildID string, channelIDs []string, sinceNano int64, senders map[string]int64) []InsightPerson {
	var batch []domain.Message
	credit := map[string]*InsightPerson{}
	flush := func() {
		views := s.MirrorViews(batch)
		for _, m := range batch {
			mv := views[m.ID]
			if mv == nil || mv.Unattributed {
				continue
			}
			var key, name string
			switch {
			case mv.Link != nil && mv.Link.Look && mv.Link.Member != "":
				key, name = mv.Link.Member, s.govActorName(guildID, mv.Link.Member)
			case mv.Pid != "":
				key, name = "mirror:"+mv.Net+":"+mv.Pid, mv.Name
			default:
				continue
			}
			senders[hex.EncodeToString(m.Sender)]--
			p := credit[key]
			if p == nil {
				p = &InsightPerson{Fingerprint: key, Name: name, Mirrored: true}
				credit[key] = p
			}
			p.Messages++
		}
		batch = batch[:0]
	}
	_ = s.store.OriginRowsSince(channelIDs, sinceNano, func(r store.OriginRow) {
		if senders[hex.EncodeToString(r.Sender)] <= 0 {
			return
		}
		batch = append(batch, domain.Message{ID: r.ID, ChannelID: r.ChannelID, Sender: r.Sender,
			Sent: time.Unix(0, r.Sent), Origin: r.Origin})
	})
	for len(batch) > 0 {
		n := min(len(batch), 512)
		rest := append([]domain.Message(nil), batch[n:]...)
		batch = batch[:n]
		flush()
		batch = rest
	}
	out := make([]InsightPerson, 0, len(credit))
	for _, p := range credit {
		out = append(out, *p)
	}
	return out
}

// GuildInsightsView is the Insights half of the panel.
type GuildInsightsView struct {
	Channels []InsightChannel `json:"channels"` // busiest first
	People   []InsightPerson  `json:"people"`   // busiest first, capped
	// PerWeek is oldest-first, one bucket per week, ending with the week in
	// progress. WeekStartUnix is the first bucket's start.
	PerWeek       []int64 `json:"perWeek"`
	WeekStartUnix int64   `json:"weekStartUnix"`
	Weeks         int     `json:"weeks"`
	// Total counts live messages; Archived counts what an imported chronicle
	// carries. Reporting 67 messages with 120 imported was a number that
	// contradicted the archive panel three rows away.
	Total    int64 `json:"total"`
	Archived int64 `json:"archived"`
}

// insightWeeks is the window the sparkline covers: a quarter, which is long
// enough to show a community's shape and short enough that the buckets stay
// legible in a panel.
const insightWeeks = 13

// GuildInsights derives a guild's activity from the local store.
func (s *Service) GuildInsights(guildID string) (GuildInsightsView, error) {
	var v GuildInsightsView
	chans := s.channelsOf(guildID)
	if len(chans) == 0 {
		return v, nil
	}
	ids := make([]string, 0, len(chans))
	for _, c := range chans {
		ids = append(ids, c.ID)
	}

	// The window starts at the MONDAY of the week `insightWeeks-1` weeks back,
	// in local time, so every bucket is a whole calendar week and the last one
	// is the week in progress.
	now := time.Now()
	wd := (int(now.Weekday()) + 6) % 7 // Monday = 0
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).
		AddDate(0, 0, -wd-7*(insightWeeks-1))
	act, err := s.store.GuildActivitySince(ids, start.UnixNano(), insightWeeks)
	if err != nil {
		return v, err
	}
	v.PerWeek, v.WeekStartUnix, v.Weeks = act.PerWeek, start.Unix(), insightWeeks

	for _, c := range chans {
		// Forum posts and threads roll into their parent: a board with forty
		// posts is one busy room, not forty rooms with one message each.
		if c.Parent != "" {
			continue
		}
		n := act.PerChannel[c.ID]
		for _, k := range chans {
			if k.Parent == c.ID {
				n += act.PerChannel[k.ID]
			}
		}
		v.Total += n
		v.Channels = append(v.Channels, InsightChannel{
			ID: c.ID, Name: c.Name, Type: c.ChannelType(),
			Messages: n, LastUnix: s.ChannelLastActivity(c.ID) / 1e9,
		})
	}
	sort.Slice(v.Channels, func(i, j int) bool {
		if v.Channels[i].Messages != v.Channels[j].Messages {
			return v.Channels[i].Messages > v.Channels[j].Messages
		}
		return v.Channels[i].Name < v.Channels[j].Name
	})

	// A mirrored row is the bridge's key on the store, but somebody on the
	// other side wrote it: credited to them where the row is drawn as theirs.
	mirroredTo := s.mirroredAuthors(guildID, ids, start.UnixNano(), act.Senders)
	for keyHex, n := range act.Senders {
		raw, err := hex.DecodeString(keyHex)
		if err != nil || len(raw) == 0 || n <= 0 {
			continue
		}
		fpr := accountFingerprintOf(raw)
		v.People = append(v.People, InsightPerson{
			Fingerprint: fpr, Name: s.govActorName(guildID, fpr), Messages: n,
		})
	}
	v.People = append(v.People, mirroredTo...)
	// One person, one row: a member with linked devices signs from several
	// keys and would otherwise appear once per device.
	merged := map[string]InsightPerson{}
	for _, p := range v.People {
		e := merged[p.Fingerprint]
		e.Fingerprint, e.Mirrored = p.Fingerprint, e.Mirrored || p.Mirrored
		if e.Name == "" || !p.Mirrored {
			e.Name = p.Name
		}
		e.Messages += p.Messages
		merged[p.Fingerprint] = e
	}
	v.People = v.People[:0]
	for _, p := range merged {
		v.People = append(v.People, p)
	}
	sort.Slice(v.People, func(i, j int) bool {
		if v.People[i].Messages != v.People[j].Messages {
			return v.People[i].Messages > v.People[j].Messages
		}
		return v.People[i].Fingerprint < v.People[j].Fingerprint
	})
	if len(v.People) > 12 {
		v.People = v.People[:12]
	}

	// The archive, counted honestly beside the live history rather than left
	// out of a total that then disagreed with the Archive panel.
	if m, _, ok := s.guildChronicle(guildID); ok {
		v.Archived = m.Messages
	}
	return v, nil
}
