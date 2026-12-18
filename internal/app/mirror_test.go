package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// The Discord bridge's slice S1 (docs/DISCORD-BRIDGE.md 13): the owner-signed
// policy, the signed origin on mirrored messages, and personas. None of it
// touches the network or MLS, so the records are driven directly against a
// Service with a real store and real identities, as the chronicle tests do.

const (
	mgGuild  = "0123456789abcdef0123456789abcdef"
	mgRoom   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	mgOther  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	mgSpace  = "1101234567890123456"
	mgRemote = "1101234567890999999"
)

type mirrorWorld struct {
	owner, bridge, member *identity.Identity
	s                     *Service // a member's device
}

func newMirrorWorld(t *testing.T) *mirrorWorld {
	t.Helper()
	w := &mirrorWorld{owner: mustID(t), bridge: mustID(t), member: mustID(t)}
	st, err := store.Open(filepath.Join(t.TempDir(), "concord.db"), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	w.s = &Service{
		store:          st,
		id:             w.member,
		guilds:         map[string]*domain.Guild{mgGuild: {ID: mgGuild, OwnerID: w.owner.PublicKey()}},
		govOps:         map[string][]govOp{},
		govState:       map[string]GuildState{},
		channelToGuild: map[string]string{mgRoom: mgGuild, mgOther: mgGuild},
	}
	return w
}

func (w *mirrorWorld) policy(seq int64) BridgePolicy {
	return BridgePolicy{
		V: 1, Guild: mgGuild, Seq: seq, Bridge: w.bridge.PublicKey(), Net: "discord",
		Space: mgSpace, SpaceName: "Benzene", State: "on",
		Rooms: []BridgeRoom{{Channel: mgRoom, Remote: mgRemote, Mode: "mirror", Since: 1797120400}},
		Auto:  "ask", Signer: w.owner.Fingerprint(), SignerKey: w.owner.PublicKey(),
	}
}

// signPolicy builds the record as SetBridgePolicy does, signed by by.
func signPolicy(t *testing.T, by *identity.Identity, p BridgePolicy) []byte {
	t.Helper()
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bridgePolicyRecord{Policy: body, Sig: by.Sign(bridgePolicySigningBytes(body))})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (w *mirrorWorld) install(t *testing.T, seq int64) {
	t.Helper()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, w.policy(seq))); !ok || err != nil {
		t.Fatalf("the owner's policy was refused: %v", err)
	}
}

func goodOrigin() MirrorInput {
	return MirrorInput{Net: "discord", Mid: "1201234567890123456", Pid: strings.Repeat("ab", 16),
		Name: "Malikovnikov's Rule", T: time.Now().Add(-10 * time.Second).UnixMilli()}
}

// mirrored builds a message as sendWithOrigin would, signed by signer, sent by
// sender.
func mirrored(t *testing.T, sender, signer *identity.Identity, channel string, in MirrorInput) domain.Message {
	t.Helper()
	m := domain.Message{ID: domain.NewID(), ChannelID: channel, Sender: sender.PublicKey(),
		Name: "Concord Bridge", Content: "hello from discord", Sent: time.UnixMilli(in.T).UTC()}
	o := Origin{Net: in.Net, Mid: in.Mid, Pid: in.Pid, Name: in.Name, T: in.T, Bot: in.Bot, Part: in.Part}
	o.Sig = signer.Sign(originSigningBytes(m, o))
	m.Origin, _ = json.Marshal(o)
	m.Sig = sender.Sign(messageSigningBytes(m))
	return m
}

// receive runs the live lane's origin screen and stores the row.
func (w *mirrorWorld) receive(t *testing.T, m domain.Message) domain.Message {
	t.Helper()
	w.s.screenOrigin(mgGuild, &m, true)
	if _, err := w.s.store.SaveMessage(m); err != nil {
		t.Fatal(err)
	}
	return m
}

// drawn is what a client is told about the stored row.
func (w *mirrorWorld) drawn(t *testing.T, id string) *MirrorView {
	t.Helper()
	m, ok, err := w.s.store.MessageByID(id)
	if err != nil || !ok {
		t.Fatalf("row %s not stored: %v", id, err)
	}
	return w.s.MirrorOf(m)
}

func TestBridgePolicyOwnerOnly(t *testing.T) {
	w := newMirrorWorld(t)

	// A member signs a policy naming a bridge of their choosing.
	p := w.policy(1)
	p.Signer, p.SignerKey = w.member.Fingerprint(), w.member.PublicKey()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.member, p)); ok || !errors.Is(err, errBridgePolicyNotOwner) {
		t.Fatalf("a member's policy: ok=%v err=%v, want refused as not the owner's", ok, err)
	}
	// The owner's key named as signer, signed by somebody else.
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.member, w.policy(1))); ok || !errors.Is(err, errBridgePolicySig) {
		t.Fatalf("a policy claiming the owner but signed by a member: ok=%v err=%v", ok, err)
	}
	// The owner's record, altered after signing.
	raw := signPolicy(t, w.owner, w.policy(1))
	tampered := bytes.Replace(raw, []byte(`"Benzene"`), []byte(`"Benzenf"`), 1)
	if ok, err := w.s.ingestBridgePolicy(mgGuild, tampered); ok || !errors.Is(err, errBridgePolicySig) {
		t.Fatalf("a tampered policy: ok=%v err=%v", ok, err)
	}
	// The owner may not name himself: a bridge must not be a person who chats.
	self := w.policy(1)
	self.Bridge = w.owner.PublicKey()
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, self)); ok {
		t.Fatal("a policy naming the owner as the bridge was accepted")
	}
	// Signed for one guild, replayed into another.
	w.s.guilds["fedcba9876543210fedcba9876543210"] = &domain.Guild{ID: "fedcba9876543210fedcba9876543210", OwnerID: w.owner.PublicKey()}
	if ok, _ := w.s.ingestBridgePolicy("fedcba9876543210fedcba9876543210", raw); ok {
		t.Fatal("a policy signed for one guild was accepted into another")
	}
	// A dethroned founder: the effective owner is somebody else.
	w.s.govState[mgGuild] = GuildState{owner: w.member.Fingerprint()}
	if ok, err := w.s.ingestBridgePolicy(mgGuild, raw); ok || !errors.Is(err, errBridgePolicyNotOwner) {
		t.Fatalf("the former owner's policy: ok=%v err=%v", ok, err)
	}
	delete(w.s.govState, mgGuild)
	// And while the guild's owner is unverified, nobody's.
	w.s.ownerUnverified = map[string]bool{mgGuild: true}
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, raw); ok {
		t.Fatal("a policy was accepted while the owner is unverified")
	}
	w.s.ownerUnverified = nil

	if ok, err := w.s.ingestBridgePolicy(mgGuild, raw); !ok || err != nil {
		t.Fatalf("the owner's own policy was refused: %v", err)
	}
	if got := w.s.BridgePolicyFor(mgGuild, "discord"); got == nil || got.Bridge != w.bridge.Fingerprint() || got.Seq != 1 {
		t.Fatalf("policy in force: %+v", got)
	}
}

func TestBridgePolicyNewestSeqWins(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 2)
	older := signPolicy(t, w.owner, w.policy(1))
	if ok, err := w.s.ingestBridgePolicy(mgGuild, older); ok || !errors.Is(err, errBridgePolicyStale) {
		t.Fatalf("an older policy: ok=%v err=%v", ok, err)
	}
	cur, _, _ := w.s.store.BridgePolicy(mgGuild, "discord")
	if ok, err := w.s.ingestBridgePolicy(mgGuild, cur.Raw); ok || err != nil {
		t.Fatalf("a replay of the policy in force: ok=%v err=%v, want a silent no-op", ok, err)
	}
	// The newer edition takes the room away.
	p3 := w.policy(3)
	p3.Rooms = []BridgeRoom{}
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p3)); !ok || err != nil {
		t.Fatalf("a newer policy was refused: %v", err)
	}
	if got := w.s.bridgePolicy(mgGuild, "discord"); got.Seq != 3 || len(got.Rooms) != 0 {
		t.Fatalf("policy in force after seq 3: %+v", got)
	}
	// Replaying seq 2 now is stale too.
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, cur.Raw); ok {
		t.Fatal("a replayed older policy displaced the newer one")
	}
	// Two different records with one seq settle the same way on every peer.
	a := w.policy(4)
	b := w.policy(4)
	b.State = "paused"
	ra, rb := signPolicy(t, w.owner, a), signPolicy(t, w.owner, b)
	other := newMirrorWorld(t)
	other.owner, other.bridge = w.owner, w.bridge
	other.s.guilds[mgGuild].OwnerID = w.owner.PublicKey()
	w.s.ingestBridgePolicy(mgGuild, ra)
	w.s.ingestBridgePolicy(mgGuild, rb)
	other.s.ingestBridgePolicy(mgGuild, rb)
	other.s.ingestBridgePolicy(mgGuild, ra)
	x, _, _ := w.s.store.BridgePolicy(mgGuild, "discord")
	y, _, _ := other.s.store.BridgePolicy(mgGuild, "discord")
	if !bytes.Equal(x.Raw, y.Raw) {
		t.Fatal("two peers settled two same-seq policies differently")
	}
}

func TestBridgePolicyBounds(t *testing.T) {
	w := newMirrorWorld(t)
	bad := map[string]func(p *BridgePolicy){
		"unknown network":     func(p *BridgePolicy) { p.Net = "matrix" },
		"space not an id":     func(p *BridgePolicy) { p.Space = "benzene" },
		"name with controls":  func(p *BridgePolicy) { p.SpaceName = "Ben‮zene" },
		"name too long":       func(p *BridgePolicy) { p.SpaceName = strings.Repeat("b", 300) },
		"empty name":          func(p *BridgePolicy) { p.SpaceName = "" },
		"bad state":           func(p *BridgePolicy) { p.State = "maybe" },
		"bad auto":            func(p *BridgePolicy) { p.Auto = "always" },
		"zero seq":            func(p *BridgePolicy) { p.Seq = 0 },
		"short bridge key":    func(p *BridgePolicy) { p.Bridge = p.Bridge[:31] },
		"room not an id":      func(p *BridgePolicy) { p.Rooms[0].Channel = "general" },
		"remote not an id":    func(p *BridgePolicy) { p.Rooms[0].Remote = "x" },
		"bad mode":            func(p *BridgePolicy) { p.Rooms[0].Mode = "both" },
		"ended without until": func(p *BridgePolicy) { p.Rooms[0].Mode = "ended" },
		"until while live":    func(p *BridgePolicy) { p.Rooms[0].Until = 1797120500 },
		"duplicate room": func(p *BridgePolicy) {
			p.Rooms = append(p.Rooms, BridgeRoom{Channel: mgRoom, Remote: "2", Mode: "mirror"})
		},
		"too many rooms": func(p *BridgePolicy) {
			p.Rooms = nil
			for i := 0; i <= maxBridgeRooms; i++ {
				id := domain.NewID()
				p.Rooms = append(p.Rooms, BridgeRoom{Channel: id, Remote: string(rune('1'+i%9)) + strings.Repeat("0", 5) + itoa(i), Mode: "mirror"})
			}
		},
	}
	for name, f := range bad {
		p := w.policy(1)
		p.Rooms = append([]BridgeRoom(nil), p.Rooms...)
		f(&p)
		if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); ok || err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Over the byte cap, whatever is inside.
	huge := append([]byte(`{"pad":"`), bytes.Repeat([]byte("x"), maxBridgePolicyBytes)...)
	huge = append(huge, `"}`...)
	if ok, err := w.s.ingestBridgePolicy(mgGuild, huge); ok || !errors.Is(err, errBridgePolicyShape) {
		t.Fatalf("an oversized policy: ok=%v err=%v", ok, err)
	}
	if rows, _ := w.s.store.BridgePolicies(mgGuild); len(rows) != 0 {
		t.Fatalf("a refused policy left %d rows", len(rows))
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func TestOriginHonouredFromTheNamedBridge(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin()))
	v := w.drawn(t, m.ID)
	if v == nil || v.Unattributed || v.Name != "Malikovnikov's Rule" || v.Net != "discord" || v.Space != "Benzene" {
		t.Fatalf("a mirrored message from the named bridge: %+v", v)
	}
	if v.T != m.Sent.UnixMilli() {
		t.Fatalf("original time %d, sent %d", v.T, m.Sent.UnixMilli())
	}
	// A thread under a mirrored room is mirrored too.
	thread := domain.NewThreadID(mgRoom)
	w.s.channelToGuild[thread] = mgGuild
	tm := w.receive(t, mirrored(t, w.bridge, w.bridge, thread, goodOrigin()))
	if v := w.drawn(t, tm.ID); v == nil || v.Unattributed {
		t.Fatalf("a mirrored message in a thread of a room: %+v", v)
	}
}

func TestOriginIgnoredFromNonBridge(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	before := refusedOrigins.count()
	// A member signs a perfectly good origin with their own key.
	m := w.receive(t, mirrored(t, w.member, w.member, mgRoom, goodOrigin()))
	if refusedOrigins.count() != before+1 {
		t.Fatal("an origin from a non-bridge sender was not flagged")
	}
	if v := w.drawn(t, m.ID); v != nil {
		t.Fatalf("an origin from a non-bridge sender was honoured: %+v", v)
	}
	if got, _ := w.s.store.MessageOrigins([]string{m.ID}); len(got) != 0 {
		t.Fatal("a non-bridge sender's origin was stored")
	}
	// Even arriving before any policy (kept, then ignored when drawn).
	w2 := newMirrorWorld(t)
	m2 := w2.receive(t, mirrored(t, w2.member, w2.member, mgRoom, goodOrigin()))
	w2.install(t, 1)
	if v := w2.drawn(t, m2.ID); v != nil {
		t.Fatalf("an origin kept from before the policy was honoured for a non-bridge sender: %+v", v)
	}
}

func TestOriginForgedOrLiftedIsUnattributed(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	// The bridge's message, but its origin signed by somebody else.
	forged := w.receive(t, mirrored(t, w.bridge, w.member, mgRoom, goodOrigin()))
	if v := w.drawn(t, forged.ID); v == nil || !v.Unattributed {
		t.Fatalf("a forged origin on the bridge's message: %+v", v)
	}
	// An honest origin lifted off one bridge message onto another.
	a := mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin())
	b := mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin())
	b.Origin = a.Origin
	b.Sig = w.bridge.Sign(messageSigningBytes(b))
	b = w.receive(t, b)
	if v := w.drawn(t, b.ID); v == nil || !v.Unattributed {
		t.Fatalf("a lifted origin: %+v", v)
	}
	// From history sync, a forged origin is not even kept.
	c := mirrored(t, w.bridge, w.member, mgRoom, goodOrigin())
	w.s.screenOrigin(mgGuild, &c, false)
	if len(c.Origin) != 0 {
		t.Fatal("a forged origin was kept from history sync")
	}
	good := mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin())
	w.s.screenOrigin(mgGuild, &good, false)
	if len(good.Origin) == 0 {
		t.Fatal("a signed origin was dropped from history sync")
	}
}

func TestOriginIgnoredOutsideRooms(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgOther, goodOrigin()))
	if v := w.drawn(t, m.ID); v != nil {
		t.Fatalf("an origin in a channel the policy does not mirror was honoured: %+v", v)
	}
	// A thread whose id was not made under the room is not under it.
	fake := domain.NewThreadID(mgOther)
	w.s.channelToGuild[fake] = mgGuild
	f := w.receive(t, mirrored(t, w.bridge, w.bridge, fake, goodOrigin()))
	if v := w.drawn(t, f.ID); v != nil {
		t.Fatalf("an origin in a thread of an unmirrored channel was honoured: %+v", v)
	}
}

func TestOriginBadShapeDrawnUnattributed(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	cases := map[string]func(in *MirrorInput){
		"name with a bidi override": func(in *MirrorInput) { in.Name = "evil‮username" },
		"name that pings":           func(in *MirrorInput) { in.Name = "@everyone" },
		"name too long":             func(in *MirrorInput) { in.Name = strings.Repeat("n", 300) },
		"empty name":                func(in *MirrorInput) { in.Name = "" },
		"mid not an id":             func(in *MirrorInput) { in.Mid = "12ab" },
		"mid too long":              func(in *MirrorInput) { in.Mid = strings.Repeat("1", 21) },
		"pid is a discord user id":  func(in *MirrorInput) { in.Pid = "80351110224678912" },
		"pid upper case":            func(in *MirrorInput) { in.Pid = strings.Repeat("AB", 16) },
		"unknown network":           func(in *MirrorInput) { in.Net = "slack" },
		"before discord existed":    func(in *MirrorInput) { in.T = 1000 },
		"in the future":             func(in *MirrorInput) { in.T = time.Now().Add(time.Hour).UnixMilli() },
		"negative part":             func(in *MirrorInput) { in.Part = -1 },
		"huge part":                 func(in *MirrorInput) { in.Part = 64 },
	}
	for name, f := range cases {
		in := goodOrigin()
		f(&in)
		m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, in))
		if v := w.drawn(t, m.ID); v == nil || !v.Unattributed {
			t.Errorf("%s: drawn as %+v, want the bridge's own row marked unattributed", name, v)
		}
	}
	// Sent and t disagree: the row would sort somewhere the origin does not say.
	m := mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin())
	m.Sent = m.Sent.Add(time.Hour)
	m = w.receive(t, m)
	if v := w.drawn(t, m.ID); v == nil || !v.Unattributed {
		t.Errorf("sent and t disagree: %+v", v)
	}
	// Oversized: kept as a marker, never as the bytes.
	big := mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin())
	big.Origin = append(big.Origin[:len(big.Origin)-1], []byte(`,"pad":"`+strings.Repeat("x", 2000)+`"}`)...)
	big = w.receive(t, big)
	if got, _ := w.s.store.MessageOrigins([]string{big.ID}); len(got[big.ID]) > store.MaxOriginBytes {
		t.Fatal("an oversized origin was stored")
	}
	if v := w.drawn(t, big.ID); v == nil || !v.Unattributed {
		t.Errorf("oversized origin: %+v", v)
	}
	// Not even JSON of the right type: the message itself still reads.
	var junk domain.Message
	if err := json.Unmarshal([]byte(`{"id":"x","channelId":"c","content":"hi","origin":{"t":"soon"}}`), &junk); err != nil {
		t.Fatalf("a malformed origin made the whole message unreadable: %v", err)
	}
}

func TestOriginOldTimeIsBackfill(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	now := time.Now()
	old := goodOrigin()
	old.T = now.Add(-5 * time.Minute).UnixMilli()
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, old))
	if !mirrorBackfill(w.s.MirrorOf(m), now) {
		t.Fatal("a mirrored message written five minutes ago was treated as news")
	}
	fresh := goodOrigin()
	fresh.T = now.Add(-5 * time.Second).UnixMilli()
	f := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, fresh))
	if mirrorBackfill(w.s.MirrorOf(f), now) {
		t.Fatal("a mirrored message written seconds ago was treated as backfill")
	}
	if mirrorBackfill(&MirrorView{Unattributed: true}, now) || mirrorBackfill(nil, now) {
		t.Fatal("an unattributed or plain row was treated as mirrored backfill")
	}
}

func TestOldBuildIgnoresOrigin(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	m := mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin())
	wire, _ := json.Marshal(m)
	// A build that predates the field decodes the message without it.
	type oldMessage struct {
		ID        string    `json:"id"`
		ChannelID string    `json:"channelId"`
		Sender    []byte    `json:"sender"`
		Name      string    `json:"name"`
		Kind      string    `json:"kind"`
		ReplyTo   string    `json:"replyTo"`
		Content   string    `json:"content"`
		Dir       string    `json:"dir,omitempty"`
		Sent      time.Time `json:"sent"`
		Sig       []byte    `json:"sig,omitempty"`
	}
	var old oldMessage
	if err := json.Unmarshal(wire, &old); err != nil {
		t.Fatal(err)
	}
	seen := domain.Message{ID: old.ID, ChannelID: old.ChannelID, Sender: old.Sender, Name: old.Name,
		Kind: old.Kind, ReplyTo: old.ReplyTo, Content: old.Content, Dir: old.Dir, Sent: old.Sent, Sig: old.Sig}
	// It still verifies the message: the origin is not in the message's signed
	// projection, so an old build keeps the row and shows it under the bridge.
	if !verifyMessageSig(seen) {
		t.Fatal("an old build would refuse a mirrored message: the origin broke the message signature")
	}
	// And when such a build relays it on, the row without its origin is the
	// bridge's own message, marked as unattributed: its Discord author is
	// unknown, and its words are not the bridge's.
	seen = w.receive(t, seen)
	if v := w.drawn(t, seen.ID); v == nil || !v.Unattributed || v.Name != "" {
		t.Fatalf("a row without its origin was drawn as %+v", v)
	}
	// The origin arrives later from a copy that carries it, and is taken.
	full := m
	if added, err := w.s.store.AddMessageOrigin(full); err != nil || !added {
		t.Fatalf("a later copy's origin was not added: %v", err)
	}
	if v := w.drawn(t, seen.ID); v == nil || v.Unattributed {
		t.Fatalf("after the origin arrived: %+v", v)
	}
}

func TestOriginStoredSealedAndGoneWithDelete(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin()))
	if got, _ := w.s.store.MessageOrigins([]string{m.ID}); !bytes.Equal(got[m.ID], m.Origin) {
		t.Fatal("the stored origin is not the one that arrived")
	}
	if _, _, err := w.s.store.MarkDeleted(m.ID, w.bridge.PublicKey(), false); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.s.store.MessageOrigins([]string{m.ID}); len(got) != 0 {
		t.Fatal("a deleted row kept its origin")
	}
}

func TestBridgeReplacedUnattributesNothingNew(t *testing.T) {
	// The rule is "the bridge of the CURRENT policy": rows the old bridge
	// sent stop being drawn as mirrored when the owner names another one.
	w := newMirrorWorld(t)
	w.install(t, 1)
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin()))
	p := w.policy(2)
	p.Bridge = mustID(t).PublicKey()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); !ok {
		t.Fatal(err)
	}
	if v := w.drawn(t, m.ID); v != nil {
		t.Fatalf("a former bridge's row is still drawn as mirrored: %+v", v)
	}
}

// ---- personas ----

func signPersona(t *testing.T, by *identity.Identity, p Persona) []byte {
	t.Helper()
	body, _ := json.Marshal(p)
	raw, _ := json.Marshal(personaRecord{Persona: body, By: by.PublicKey(), Sig: by.Sign(append([]byte(personaDomain), body...))})
	return raw
}

func persona(seq int64, name string) Persona {
	return Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: strings.Repeat("ab", 16), Seq: seq, Name: name}
}

func TestPersonaOnlyFromBridge(t *testing.T) {
	w := newMirrorWorld(t)
	now := time.Now()
	// Before any policy there is no bridge to take one from.
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(1, "Malik")), now); ok || !errors.Is(err, errPersonaNotBridge) {
		t.Fatalf("a persona before any policy: ok=%v err=%v", ok, err)
	}
	w.install(t, 1)
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.member, persona(1, "Malik")), now); ok || !errors.Is(err, errPersonaNotBridge) {
		t.Fatalf("a member's persona: ok=%v err=%v", ok, err)
	}
	// The bridge's key claimed, somebody else's signature.
	body, _ := json.Marshal(persona(1, "Malik"))
	forged, _ := json.Marshal(personaRecord{Persona: body, By: w.bridge.PublicKey(), Sig: w.member.Sign(append([]byte(personaDomain), body...))})
	if ok, err := w.s.ingestPersona(mgGuild, forged, now); ok || !errors.Is(err, errPersonaSig) {
		t.Fatalf("a forged persona: ok=%v err=%v", ok, err)
	}
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(1, "Malik the Bold")), now); !ok || err != nil {
		t.Fatalf("the bridge's persona was refused: %v", err)
	}
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, goodOrigin()))
	if v := w.drawn(t, m.ID); v == nil || v.Name != "Malik the Bold" {
		t.Fatalf("the persona's name was not drawn: %+v", v)
	}
}

func TestPersonaCapsAndRate(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	now := time.Now()
	bad := map[string]func(p *Persona){
		"pid not opaque":  func(p *Persona) { p.Pid = "80351110224678912" },
		"name controls":   func(p *Persona) { p.Name = "a\x00b" },
		"svg avatar":      func(p *Persona) { p.Avatar = "data:image/svg+xml;base64,PHN2Zz4=" },
		"avatar too big":  func(p *Persona) { p.Avatar = "data:image/png;base64," + strings.Repeat("A", maxPersonaAvatar) },
		"role not an id":  func(p *Persona) { p.Roles = []string{"admin"} },
		"too many roles":  func(p *Persona) { p.Roles = make([]string, maxPersonaRoles+1) },
		"other guild":     func(p *Persona) { p.Guild = mgOther },
		"unknown network": func(p *Persona) { p.Net = "irc" },
	}
	for name, f := range bad {
		p := persona(1, "Malik")
		f(&p)
		if ok, _ := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, p), now); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	if ok, _ := w.s.ingestPersona(mgGuild, append([]byte(`{"x":"`), bytes.Repeat([]byte("a"), maxPersonaBytes)...), now); ok {
		t.Error("an oversized persona record was accepted")
	}
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(1, "Malik")), now); !ok {
		t.Fatal(err)
	}
	// A rename five minutes later waits; the same rename after ten is taken.
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(2, "Malik 2")), now.Add(5*time.Minute)); ok || !errors.Is(err, errPersonaPace) {
		t.Fatalf("a rename inside ten minutes: ok=%v err=%v", ok, err)
	}
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(2, "Malik 2")), now.Add(11*time.Minute)); !ok || err != nil {
		t.Fatalf("a rename after ten minutes: ok=%v err=%v", ok, err)
	}
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(1, "Malik")), now.Add(time.Hour)); ok || !errors.Is(err, errPersonaStale) {
		t.Fatalf("an older persona replayed: ok=%v err=%v", ok, err)
	}
	// The guild-wide cap.
	// Seeded in one transaction: 8192 commits take minutes under -race.
	rows := make([]store.BridgePersonaRow, 0, maxPersonas)
	for i := 0; i < maxPersonas; i++ {
		pid := hmacHex16([]byte("k"), itoa(i))
		rows = append(rows, store.BridgePersonaRow{GuildID: mgGuild, Net: "discord", PID: pid, Seq: 1,
			Signer: w.bridge.PublicKey(), Raw: []byte("{}"), DG: pid[:16], At: now.Unix()})
	}
	if err := w.s.store.SeedBridgePersonasForTest(rows); err != nil {
		t.Fatal(err)
	}
	p := persona(1, "One Too Many")
	p.Pid = strings.Repeat("cd", 16)
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, p), now); ok || !errors.Is(err, errPersonaCap) {
		t.Fatalf("a persona over the cap: ok=%v err=%v", ok, err)
	}
}

func TestPersonaIDIsOpaque(t *testing.T) {
	k := bytes.Repeat([]byte{9}, 32)
	user := "80351110224678912"
	a := PersonaID(k, "discord", mgSpace, user)
	if !pidRe.MatchString(a) || strings.Contains(a, user) {
		t.Fatalf("persona id %q", a)
	}
	if a != PersonaID(k, "discord", mgSpace, user) {
		t.Fatal("persona id is not stable")
	}
	if a == PersonaID(bytes.Repeat([]byte{8}, 32), "discord", mgSpace, user) {
		t.Fatal("persona id does not depend on the key")
	}
	if a == PersonaID(k, "discord", "1", user) {
		t.Fatal("persona id does not depend on the server")
	}
	// Length prefixes: moving a digit across the field boundary is a new id.
	if PersonaID(k, "discord", "12", "3") == PersonaID(k, "discord", "1", "23") {
		t.Fatal("persona id fields are not separated")
	}
	if pidRe.MatchString(user) {
		t.Fatal("a Discord user id passes as a persona id")
	}
}

func TestBridgeRecordsTravelBySync(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	now := time.Now()
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, persona(1, "Malik")), now); !ok {
		t.Fatal(err)
	}
	src := syncSource{bridgePolicies: w.s.bridgePoliciesForSync(mgGuild), bridgePersonas: w.s.personasForSync(mgGuild, nil)}
	out, _ := buildSyncPayload(src, nil)
	if len(out.BridgePolicies) != 1 || len(out.BridgePersonas) != 1 {
		t.Fatalf("a fresh requester was served %d policies and %d personas", len(out.BridgePolicies), len(out.BridgePersonas))
	}
	// A requester that holds both is served neither.
	have := &syncDigest{BridgePolicies: digestChronicles(src.bridgePolicies), BridgePersonas: w.s.personaBucketDigests(mgGuild)}
	src.bridgePersonas = w.s.personasForSync(mgGuild, have)
	out, _ = buildSyncPayload(src, have)
	if len(out.BridgePolicies) != 0 || len(out.BridgePersonas) != 0 {
		t.Fatalf("a requester holding everything was served %d policies and %d personas", len(out.BridgePolicies), len(out.BridgePersonas))
	}
	// And what is served is taken by a peer that had nothing.
	other := newMirrorWorld(t)
	other.s.guilds[mgGuild].OwnerID = w.owner.PublicKey()
	full, _ := buildSyncPayload(syncSource{bridgePolicies: w.s.bridgePoliciesForSync(mgGuild), bridgePersonas: w.s.personasForSync(mgGuild, nil)}, nil)
	other.s.applySyncedBridgePolicies(mgGuild, full.BridgePolicies)
	other.s.applySyncedPersonas(mgGuild, full.BridgePersonas)
	if other.s.bridgePolicy(mgGuild, "discord") == nil || other.s.personaFor(mgGuild, "discord", strings.Repeat("ab", 16), w.bridge.PublicKey()) == nil {
		t.Fatal("the synced policy and persona were not taken")
	}
}
