package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/domain"
)

// voiceEars records the presence and signals one service hands its page.
type voiceEars struct {
	mu       sync.Mutex
	presence map[string]int // "from action" -> times heard
	signals  map[string]int // from -> blobs
	channels []string       // the verified channel each blob came with
}

func listenVoice(s *Service, channel string) *voiceEars {
	e := &voiceEars{presence: map[string]int{}, signals: map[string]int{}}
	s.OnVoicePresence(func(from, _, ch, action, _, _ string) {
		if ch == channel {
			e.mu.Lock()
			e.presence[from+" "+action]++
			e.mu.Unlock()
		}
	})
	s.OnVoiceSignal(func(from, ch string, _ []byte) {
		e.mu.Lock()
		e.signals[from]++
		e.channels = append(e.channels, ch)
		e.mu.Unlock()
	})
	return e
}

func (e *voiceEars) heard(from, action string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.presence[from+" "+action]
}

func (e *voiceEars) signalsFrom(from string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.signals[from]
}

// The presence topic's name is a hash of ids any past member knows, and what
// is published on it is plaintext signed by whatever key sent it. Somebody
// who is not in the guild announcing themselves into its call must not appear
// in it, must not be offered media, and must not make this node look them up
// and dial them. The same holds for a signalling blob sent straight at us.
func TestAStrangerCannotAnnounceIntoACallOrSignalIt(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	c := startService(t, ctx) // never invited
	g, err := a.CreateGuild("members-only")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	channel := g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B join: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)

	ears := listenVoice(a, channel)
	var reaches []peer.ID
	var rmu sync.Mutex
	a.callReach.attempt = func(p peer.ID) error {
		rmu.Lock()
		reaches = append(reaches, p)
		rmu.Unlock()
		return errors.New("test: not dialled")
	}
	if err := a.JoinVoice(channel); err != nil {
		t.Fatalf("A JoinVoice: %v", err)
	}

	// The stranger reaches the topic through B, a member it is connected to;
	// A holds no connection to it, which is when A would go looking.
	if err := c.host.Connect(ctx, b.host.AddrInfo()); err != nil {
		t.Fatalf("C connect to B: %v", err)
	}
	groupID, err := a.groupForChannel(channel)
	if err != nil {
		t.Fatal(err)
	}
	topic := domain.VoiceTopicID(groupID, channel)
	join, _ := json.Marshal(voiceAnnounce{ChannelID: channel, Action: "join"})
	held, _ := json.Marshal(voiceAnnounce{ChannelID: channel, Action: "held", Target: "some-tab"})

	// B, a member, announces the same way: the control that the topic carries.
	if err := b.JoinVoice(channel); err != nil {
		t.Fatalf("B JoinVoice: %v", err)
	}
	waitUntil(t, 20*time.Second, func() bool { return ears.heard(b.PeerID(), "join") > 0 }, "A did not hear B, a member, join")

	for i := 0; i < 15; i++ {
		_ = c.ps.Publish(ctx, topic, join)
		_ = c.ps.Publish(ctx, topic, held)
		time.Sleep(200 * time.Millisecond)
	}
	if n := ears.heard(c.PeerID(), "join"); n != 0 {
		t.Fatalf("a stranger's join reached the page %d times", n)
	}
	if n := ears.heard(c.PeerID(), "held"); n != 0 {
		t.Fatalf("a stranger's held notice reached the page %d times", n)
	}
	rmu.Lock()
	for _, p := range reaches {
		if p == c.host.PeerID() {
			t.Fatal("a stranger's presence made this node go and dial it")
		}
	}
	rmu.Unlock()

	// A member's "held" is dropped too: it is local to a node, never sent.
	before := ears.heard(b.PeerID(), "join")
	for i := 0; i < 5; i++ {
		_ = b.ps.Publish(ctx, topic, held)
		time.Sleep(100 * time.Millisecond)
	}
	waitUntil(t, 15*time.Second, func() bool { return ears.heard(b.PeerID(), "join") > before }, "B's heartbeat stopped arriving")
	if n := ears.heard(b.PeerID(), "held"); n != 0 {
		t.Fatalf("a held notice from the network reached the page %d times", n)
	}

	// Signalling: the stranger connects straight to A and offers.
	if err := c.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatalf("C connect to A: %v", err)
	}
	offer := []byte(fmt.Sprintf(`{"channelId":%q,"s":"x","description":{"type":"offer","sdp":"v=0"}}`, channel))
	for i := 0; i < 3; i++ {
		_ = c.host.SendSignal(ctx, a.host.PeerID(), offer)
	}
	// From a member: the blob arrives; without a channel it does not.
	if err := b.host.SendSignal(ctx, a.host.PeerID(), []byte(`{"s":"x","candidate":{}}`)); err != nil {
		t.Fatalf("B signal: %v", err)
	}
	if err := b.host.SendSignal(ctx, a.host.PeerID(), offer); err != nil {
		t.Fatalf("B signal: %v", err)
	}
	waitUntil(t, 10*time.Second, func() bool { return ears.signalsFrom(b.PeerID()) > 0 }, "a member's signal did not arrive")
	time.Sleep(500 * time.Millisecond)
	if n := ears.signalsFrom(c.PeerID()); n != 0 {
		t.Fatalf("%d signalling blobs from a stranger reached the page", n)
	}
	if n := ears.signalsFrom(b.PeerID()); n != 1 {
		t.Fatalf("%d of the member's blobs arrived, want only the one that names its channel", n)
	}

	ears.mu.Lock()
	if len(ears.channels) != 1 || ears.channels[0] != channel {
		t.Fatalf("the blob was handed over for %q, want the channel the node checked (%s)", ears.channels, channel)
	}
	ears.mu.Unlock()

	// Two spellings of the key in one blob: the page reads the exact one and
	// a careless parser the other. A member of one room must not be able to
	// address another that way, so such a blob goes nowhere.
	other, err := a.CreateGuild("another-room")
	if err != nil {
		t.Fatal(err)
	}
	victim := other.Channels[0].ID // B is not in this one
	for _, blob := range []string{
		fmt.Sprintf(`{"channelId":%q,"CHANNELID":%q,"s":"x"}`, victim, channel),
		fmt.Sprintf(`{"CHANNELID":%q,"channelId":%q,"s":"x"}`, channel, victim),
		fmt.Sprintf(`{"channelId":%q,"channelId":%q,"s":"x"}`, victim, channel),
		fmt.Sprintf(`{"channelId":%q,"channelid":%q,"s":"x"}`, channel, channel),
		fmt.Sprintf(`{"decline":%q,"Decline":%q}`, victim, channel),
		fmt.Sprintf(`{"channelId":%q,"decline":%q}`, channel, victim),
	} {
		if err := b.host.SendSignal(ctx, a.host.PeerID(), []byte(blob)); err != nil {
			t.Fatalf("B signal: %v", err)
		}
	}
	// A plain one after them, so "nothing arrived" is not just "not yet".
	if err := b.host.SendSignal(ctx, a.host.PeerID(), offer); err != nil {
		t.Fatalf("B signal: %v", err)
	}
	waitUntil(t, 10*time.Second, func() bool { return ears.signalsFrom(b.PeerID()) >= 2 }, "the member's second plain signal did not arrive")
	time.Sleep(500 * time.Millisecond)
	ears.mu.Lock()
	for _, ch := range ears.channels {
		if ch != channel {
			t.Fatalf("a blob was delivered for %q, a room its sender is not in", ch)
		}
	}
	if n := len(ears.channels); n != 2 {
		t.Fatalf("%d blobs delivered, want the two plain ones only", n)
	}
	ears.mu.Unlock()

	// Kicked: the same account that was just heard is no longer.
	if err := a.KickMember(g.ID, b.Fingerprint(), ""); err != nil {
		t.Fatalf("kick: %v", err)
	}
	waitUntil(t, 20*time.Second, func() bool { return !a.callMember(channel, b.Fingerprint()) }, "B is still a call member after the kick")
	time.Sleep(4 * time.Second) // anything already in flight lands
	was, sigs := ears.heard(b.PeerID(), "join"), ears.signalsFrom(b.PeerID())
	for i := 0; i < 10; i++ {
		_ = b.ps.Publish(ctx, topic, join)
		_ = b.host.SendSignal(ctx, a.host.PeerID(), offer)
		time.Sleep(200 * time.Millisecond)
	}
	if n := ears.heard(b.PeerID(), "join"); n != was {
		t.Fatalf("somebody kicked out of the guild was still announced into its call (%d more times)", n-was)
	}
	if n := ears.signalsFrom(b.PeerID()); n != sigs {
		t.Fatalf("somebody kicked out of the guild could still signal its call (%d more blobs)", n-sigs)
	}
}

// What presence may cost: one reach per peer at a time, a few at once, a
// minute's rest after a failure, and nothing at all for a room announcing more
// nodes than a call has people.
func TestPresenceDrivenReachesAreRationed(t *testing.T) {
	ids := make([]peer.ID, 0, callRoomPlausible+8)
	for i := 0; i < callRoomPlausible+8; i++ {
		ids = append(ids, peer.ID(fmt.Sprintf("peer-%03d", i)))
	}
	now := time.Now()
	var c callReach
	if !c.allow("room", ids[0], now) {
		t.Fatal("the first reach was refused")
	}
	if c.allow("room", ids[0], now) {
		t.Fatal("a second reach for a peer already being reached")
	}
	for i := 1; i < callReachAtOnce; i++ {
		if !c.allow("room", ids[i], now) {
			t.Fatalf("reach %d refused under the limit", i)
		}
	}
	if c.allow("room", ids[callReachAtOnce], now) {
		t.Fatal("more reaches at once than the limit")
	}
	c.done(ids[0], errors.New("unreachable"), now)
	if c.allow("room", ids[0], now.Add(callReachBackoff-time.Second)) {
		t.Fatal("a peer that could not be reached was tried again inside the backoff")
	}
	if !c.allow("room", ids[0], now.Add(callReachBackoff+time.Second)) {
		t.Fatal("a peer was never tried again after the backoff")
	}
	c.done(ids[1], nil, now)
	if !c.allow("room", ids[1], now.Add(callRoomWindow+time.Second)) {
		t.Fatal("a peer that was reached could not be reached again later")
	}

	// A room with more announcers than a call has people: nobody is dialled.
	var big callReach
	allowed := 0
	for _, id := range ids {
		if big.allow("crowd", id, now) {
			allowed++
			big.done(id, nil, now)
		}
	}
	if big.allow("crowd", ids[0], now) || big.allow("crowd", ids[len(ids)-1], now) {
		t.Fatal("a reach was allowed in a room announcing an implausible number of nodes")
	}
	if allowed > callRoomPlausible {
		t.Fatalf("%d reaches in one room, over %d", allowed, callRoomPlausible)
	}
	// The crowd thins out: the room is a call again.
	if !big.allow("crowd", ids[0], now.Add(callRoomWindow+time.Second)) {
		t.Fatal("a room that emptied stayed undiallable")
	}
}

// The log line for a signal that was not sent says why in a fixed word. The
// error itself names the peer and every address tried.
func TestALostSignalIsLoggedWithoutAddressesOrPeerIDs(t *testing.T) {
	pid, err := peer.Decode("12D3KooWNuxsyuCtq2dNPnqz3KFH663Vw4t3TVPrNoyygr6BPeEa")
	if err != nil {
		t.Fatal(err)
	}
	addr := multiaddr.StringCast("/ip4/203.0.113.7/udp/4001/quic-v1")
	dial := &swarm.DialError{Peer: pid, DialErrors: []swarm.TransportError{{Address: addr, Cause: errors.New("connection refused")}}}
	cases := map[string]error{
		"dial failed": fmt.Errorf("net: reach signal peer: %w", dial),
		"timeout":     fmt.Errorf("net: open signal stream: %w", context.DeadlineExceeded),
		"no route":    fmt.Errorf("net: reach signal peer: %w", swarm.ErrNoAddresses),
		"failed":      fmt.Errorf("something about %s at %s", pid, addr),
	}
	for want, e := range cases {
		var lines []string
		s := &Service{signalLog: func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }}
		other, _ := peer.Decode("12D3KooWNuxsyuCtq2dNPnqz3KFH663Vw4t3TVPrNoyygr6BPeEa")
		s.noteSignalLost(other, e)
		s.noteSignalLost(other, e) // within ten seconds: said once
		if len(lines) != 1 {
			t.Fatalf("%s: %d log lines, want 1", want, len(lines))
		}
		line := lines[0]
		if !strings.HasSuffix(line, ": "+want) {
			t.Errorf("line %q does not end in the reason %q", line, want)
		}
		for _, leak := range []string{"/ip4", "203.0.113", "4001", "12D3", pid.String(), pid.String()[len(pid.String())-6:], "refused"} {
			if strings.Contains(line, leak) {
				t.Errorf("the log line leaks %q: %s", leak, line)
			}
		}
	}
}

// The channel a blob is checked against is read as the page reads it: exact
// keys, and nothing ambiguous.
func TestSignalChannelIsReadStrictly(t *testing.T) {
	good := map[string]string{
		`{"channelId":"room","s":"n","description":{"type":"offer","sdp":"v=0"}}`: "room",
		`{"s":"n","candidate":{"channelId":"inner"},"channelId":"room"}`:          "room",
		`{"decline":"room"}`:                 "room",
		` {"channelId":"room"} `:             "room",
		`{"channelId":"room","Channel":"x"}`: "room",
	}
	for blob, want := range good {
		if got := signalChannel([]byte(blob)); got != want {
			t.Errorf("signalChannel(%s) = %q, want %q", blob, got, want)
		}
	}
	bad := []string{
		`{"channelId":"a","CHANNELID":"b"}`,
		`{"CHANNELID":"b","channelId":"a"}`,
		`{"channelid":"a"}`,
		`{"ChannelId":"a"}`,
		`{"channelId":"a","channelId":"b"}`,
		`{"channelId":"a","channelId":"a"}`,
		`{"channelId":"a","s":"1","s":"2"}`,
		`{"decline":"a","DECLINE":"b"}`,
		`{"Decline":"a"}`,
		`{"channelId":"a","decline":"b"}`,
		`{"channelId":""}`,
		`{"channelId":7}`,
		`{"channelId":null}`,
		`{"channelId":["a"]}`,
		`{"s":"x"}`,
		`{}`,
		`[{"channelId":"a"}]`,
		`"channelId"`,
		`{"channelId":"a"}{"channelId":"b"}`,
		`{"channelId":"a"} x`,
		`{"channelId":"a"`,
		`not json`,
		``,
	}
	for _, blob := range bad {
		if got := signalChannel([]byte(blob)); got != "" {
			t.Errorf("signalChannel(%s) = %q, want it refused", blob, got)
		}
	}
}
