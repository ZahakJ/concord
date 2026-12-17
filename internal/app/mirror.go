package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// mirror.go is a mirrored message's `origin` field and the persona records
// behind it (docs/DISCORD-BRIDGE.md 3.1 and 3.2).
//
// THE ORIGIN. A message the bridge mirrors from Discord is an ordinary message
// the bridge sends, with one more field saying which Discord message and which
// Discord author it stands for:
//
//	"origin": { "net": "discord", "mid": "…", "pid": "…", "name": "…",
//	            "t": 1797120455123, "bot": false, "part": 0, "sig": "…" }
//
// It carries its own signature, by the sender, over the message's identity
// (id, channel, sender, sent) and every origin field. Its own, rather than a
// field added to the message's signed projection (recordsig.go), so that a
// build that predates the field still verifies the message: such a build drops
// the field and shows the message under the bridge's own name, which is what
// the design promises for an old build (3.1), where folding origin into the
// message signature would make it refuse every mirrored message instead, and
// would make an old peer's relay of one fail verification on every new peer.
// The binding to the message identity is what stops an origin being lifted
// off one message and put on another; the body is not in it, so the bridge's
// edits do not invalidate it.
//
// WHO IS BELIEVED. Every client applies the rules of 3.1 when it DRAWS a row,
// against the policy in force then (MirrorViews):
//
//  1. honoured only when the sender is the policy's bridge, the policy names
//     the origin's net, and the channel is one of its rooms or a thread under
//     one; from anyone else the field is ignored and the row is the sender's;
//  2. an origin from the bridge that fails any check is drawn as the bridge's
//     own message, marked as one that could not be attributed;
//  3. a mirrored row always carries the Discord mark (the client draws it from
//     the view; nothing turns it off).
//
// On receipt an origin from a sender who is not the named bridge is refused
// and logged (screenOrigin); the history-sync lane keeps only an origin whose
// signature verifies, since a relay could otherwise add one.
//
// PERSONAS. A persona is one Discord author as the guild sees them, named by
// an opaque id the bridge derives with a key of its own (PersonaID), never by
// the Discord user id: members never receive a handle that finds the account
// anywhere else. The bridge publishes one record per author, signed with its
// account key; it is taken only from the bridge the policy names.

const (
	originRec          = "origin"
	originBackfillAge  = 2 * time.Minute
	originFutureSkew   = 10 * time.Minute
	discordEpochMillis = 1420070400000
	maxOriginPart      = 63

	personaVersion     = 1
	personaDomain      = "concord-bridge-persona/v1\x00"
	maxPersonaBytes    = 16 << 10
	maxPersonas        = 8192
	maxPersonaAvatar   = 8 << 10
	maxPersonaRoles    = 32
	personaMinInterval = 10 * time.Minute
	// personaBucketLen is how many hex digits of a pid name its sync bucket:
	// 256 buckets, so a guild at the persona cap inventories them in a few
	// kilobytes and a missing persona costs a bucket of about thirty records.
	personaBucketLen = 2
)

// pidRe is a persona id: 16 bytes, lowercase hex.
var pidRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Origin is the decoded field.
type Origin struct {
	Net  string `json:"net"`
	Mid  string `json:"mid"`
	Pid  string `json:"pid"`
	Name string `json:"name"`
	T    int64  `json:"t"` // unix milliseconds, as written on the remote
	Bot  bool   `json:"bot,omitempty"`
	Part int    `json:"part,omitempty"`
	Sig  []byte `json:"sig"`
}

// originSigV1 is what the sender signs. FROZEN, like messageSigV1.
type originSigV1 struct {
	V    int    `json:"v"`
	Rec  string `json:"rec"`
	ID   string `json:"id"`
	Ch   string `json:"ch"`
	Snd  []byte `json:"snd"`
	Sent int64  `json:"sent"`
	Net  string `json:"net"`
	Mid  string `json:"mid"`
	Pid  string `json:"pid"`
	Name string `json:"nm"`
	T    int64  `json:"t"`
	Bot  bool   `json:"bot"`
	Part int    `json:"part"`
	// ReplyTo is the Concord id of the message this one answers, when the
	// remote message was a reply to one the bridge mirrored.
	ReplyTo string `json:"replyTo,omitempty"`
}

func originSigningBytes(m domain.Message, o Origin) []byte {
	b, _ := json.Marshal(originSigV1{
		V: recordSigVersion, Rec: originRec, ID: m.ID, Ch: m.ChannelID, Snd: m.Sender,
		Sent: m.Sent.UnixNano(), Net: o.Net, Mid: o.Mid, Pid: o.Pid, Name: o.Name,
		T: o.T, Bot: o.Bot, Part: o.Part,
	})
	return b
}

// validMirrorName is the archive author rule (chronimport.SanitizeName), held
// as a refusal rather than a repair: the name is signed, so a cleaned copy
// would be a name nobody signed.
func validMirrorName(n string) bool {
	return n != "" && chronimport.SanitizeName(n) == n
}

// validOriginShape holds every field to its fixed shape.
func validOriginShape(o Origin) bool {
	return bridgeNets[o.Net] &&
		snowflakeRe.MatchString(o.Mid) &&
		pidRe.MatchString(o.Pid) &&
		validMirrorName(o.Name) &&
		o.T >= discordEpochMillis && o.T <= maxBridgeTime*1000 &&
		o.Part >= 0 && o.Part <= maxOriginPart &&
		len(o.Sig) == ed25519.SignatureSize
}

var errOriginBad = errors.New("app: origin failed validation")

// checkOrigin decodes raw and holds it to every rule a client applies before
// honouring it, except who sent it, which is the caller's question.
func checkOrigin(m domain.Message, raw []byte, now time.Time) (Origin, error) {
	var o Origin
	if len(raw) == 0 || len(raw) > store.MaxOriginBytes {
		return o, errOriginBad
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return Origin{}, errOriginBad
	}
	if !validOriginShape(o) {
		return Origin{}, errOriginBad
	}
	// The row sorts by Sent, and Sent is the instant the origin names (3.1).
	if m.Sent.UnixMilli() != o.T || m.Sent.UnixNano()%int64(time.Millisecond) != 0 {
		return Origin{}, errOriginBad
	}
	if time.UnixMilli(o.T).After(now.Add(originFutureSkew)) {
		return Origin{}, errOriginBad
	}
	if len(m.Sender) != ed25519.PublicKeySize || !identity.Verify(m.Sender, originSigningBytes(m, o), o.Sig) {
		return Origin{}, errOriginBad
	}
	return o, nil
}

// originOversize stands in for an origin too large to keep, from a sender MLS
// authenticated: it is that sender's claim, and it fails every check.
var originOversize = json.RawMessage(`{"oversize":true}`)

var refusedOrigins refusalLog

// isGuildBridge reports whether key is the bridge some policy of the guild
// names, or a former bridge it still believes for past rows, and whether the
// guild has a policy at all.
func (s *Service) isGuildBridge(guildID string, key []byte) (bridge, anyPolicy bool) {
	for net := range bridgeNets {
		if p := s.bridgePolicy(guildID, net); p != nil {
			anyPolicy = true
			if ok, _ := bridgeKey(p, key); ok {
				return true, true
			}
		}
	}
	return false, anyPolicy
}

// bridgeKey reports whether key is the policy's bridge or one of its former
// bridges, and for a former one the last unix second its origins may name.
// until is 0 for the bridge in force.
func bridgeKey(p *BridgePolicy, key []byte) (ok bool, until int64) {
	if bytes.Equal(p.Bridge, key) {
		return true, 0
	}
	for _, f := range p.Former {
		if bytes.Equal(f.Key, key) {
			return true, f.Until
		}
	}
	return false, 0
}

// roomOf is the policy's room for channelID: the room itself or the one a
// thread was made under. ThreadOf, not a channel record's Parent: the thread
// id itself proves its parent, and no unsigned record can move it.
func roomOf(p *BridgePolicy, channelID string) *BridgeRoom {
	for i := range p.Rooms {
		r := &p.Rooms[i]
		if r.Channel == channelID || domain.ThreadOf(channelID, r.Channel) {
			return r
		}
	}
	return nil
}

// atOrBefore reports whether t (unix milliseconds) falls at or before the
// unix second sec.
func atOrBefore(t, sec int64) bool { return t < (sec+1)*1000 }

// originInForce reports whether an origin from sender, checked, is honoured
// under p in room: only from the bridge in force, or from a former bridge for
// what it dates at or before it was replaced; in an ended room only for what
// it dates at or before the room's end; under a policy that is off only for
// what it dates at or before it was turned off. Past rows stay mirrored; a
// bridge that goes on after it was stopped is drawn as itself. The bridge
// dates its own rows, so this is the owner's word kept, not a defence against
// a hostile bridge: that one is named away or removed.
func originInForce(p *BridgePolicy, sender []byte, room *BridgeRoom, o Origin) bool {
	ok, until := bridgeKey(p, sender)
	if !ok || room == nil {
		return false
	}
	if until > 0 && !atOrBefore(o.T, until) {
		return false
	}
	if room.Mode == "ended" && !atOrBefore(o.T, room.Until) {
		return false
	}
	if p.State == "off" && !atOrBefore(o.T, p.OffAt) {
		return false
	}
	return true
}

// screenOrigin decides what of a message's origin is kept, on receipt. live
// is the MLS lane, where the sender is authenticated; otherwise the row came
// by history sync from whoever answered.
//
// Live: an origin from a sender who is not the guild's named bridge is refused
// and logged (rule 1); while the guild has no policy at all it is kept, since
// the policy may simply not have arrived yet, and the drawing rules decide.
// The bridge's own malformed origin is kept so the row can be marked (rule 2).
// Sync: kept only when its signature verifies against the row's sender.
func (s *Service) screenOrigin(guildID string, m *domain.Message, live bool) {
	if len(m.Origin) == 0 {
		return
	}
	if m.Deleted || m.Expired {
		m.Origin = nil
		return
	}
	if !live {
		if _, err := checkOrigin(*m, m.Origin, time.Now()); err != nil {
			m.Origin = nil
		}
		return
	}
	if bridge, anyPolicy := s.isGuildBridge(guildID, m.Sender); !bridge && anyPolicy {
		refusedOrigins.noteBecause(1, "Discord origins", accountFingerprintOf(m.Sender),
			"from a sender who is not the guild's named bridge (shown as their own message)")
		m.Origin = nil
		return
	}
	if len(m.Origin) > store.MaxOriginBytes {
		m.Origin = originOversize
	}
}

// inBridgeRooms reports whether channelID is one of the policy's rooms or a
// thread made under one.
func inBridgeRooms(p *BridgePolicy, channelID string) bool {
	return roomOf(p, channelID) != nil
}

// MirrorView is what a client draws for a mirrored row.
type MirrorView struct {
	Net    string       `json:"net"`
	Name   string       `json:"name,omitempty"`
	Avatar string       `json:"avatar,omitempty"`
	Bot    bool         `json:"bot,omitempty"`
	Pid    string       `json:"pid,omitempty"`
	T      int64        `json:"t,omitempty"` // unix milliseconds on the remote
	Space  string       `json:"space,omitempty"`
	Roles  []MirrorRole `json:"roles,omitempty"`
	Gone   bool         `json:"gone,omitempty"`
	// Unattributed: the bridge sent this with an origin that failed a check,
	// or one the policy no longer honours for its time, or with none at all
	// in a room it mirrors (a relay on the sync lane can strip an origin
	// unseen). Drawn as the bridge's own message, with a mark saying so (3.1
	// rule 2).
	Unattributed bool `json:"unattributed,omitempty"`
	// Tally is the count of each reaction on the remote (3.4), drawn beside
	// the reactions of members here.
	Tally map[string]int `json:"tally,omitempty"`
	// Author is the archive author the owner's table says this persona is
	// (DISCORD-BRIDGE 15.2): the row is drawn as that author's, with Name
	// and Avatar the author's, and Remote the persona's own name on Discord
	// now. Link is the author's link, present only when its member chose
	// to have live rows shown as linked (8.5).
	Author *int               `json:"author,omitempty"`
	Remote string             `json:"remote,omitempty"`
	Link   *ChronicleLinkView `json:"link,omitempty"`
}

// MirrorRole is a persona's display role, resolved against the guild's roles.
type MirrorRole struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// MirrorOf is MirrorViews for one message.
func (s *Service) MirrorOf(m domain.Message) *MirrorView {
	return s.MirrorViews([]domain.Message{m})[m.ID]
}

// MirrorViews decides, for each message, whether it is drawn as mirrored. Only
// rows whose sender is a guild's named bridge are looked at, so a guild with
// no bridge pays one map lookup a row.
func (s *Service) MirrorViews(msgs []domain.Message) map[string]*MirrorView {
	type cand struct {
		m       domain.Message
		guildID string
		pol     map[string]*BridgePolicy
	}
	var cands []cand
	s.mu.RLock()
	guildOf := make(map[string]string, 4)
	for _, m := range msgs {
		if g, ok := s.channelToGuild[m.ChannelID]; ok {
			guildOf[m.ChannelID] = g
		}
	}
	s.mu.RUnlock()
	pols := map[string]map[string]*BridgePolicy{}
	for _, m := range msgs {
		if m.Deleted || m.Expired || m.ID == "" {
			continue
		}
		g := guildOf[m.ChannelID]
		if g == "" {
			continue
		}
		ps, ok := pols[g]
		if !ok {
			ps = map[string]*BridgePolicy{}
			for net := range bridgeNets {
				if p := s.bridgePolicy(g, net); p != nil {
					ps[net] = p
				}
			}
			pols[g] = ps
		}
		for _, p := range ps {
			if ok, _ := bridgeKey(p, m.Sender); ok && inBridgeRooms(p, m.ChannelID) {
				cands = append(cands, cand{m: m, guildID: g, pol: ps})
				break
			}
		}
	}
	if len(cands) == 0 {
		return nil
	}
	ids := make([]string, 0, len(cands))
	need := map[string]bool{}
	for _, c := range cands {
		if len(c.m.Origin) == 0 {
			ids = append(ids, c.m.ID)
			need[c.m.ID] = true
		}
	}
	stored := map[string][]byte{}
	if len(ids) > 0 {
		if got, err := s.store.MessageOrigins(ids); err == nil {
			stored = got
		}
	}
	now := time.Now()
	out := make(map[string]*MirrorView, len(cands))
	personas := map[string]*Persona{}
	type linkContext struct {
		v linkView
	}
	linkCtx := map[string]linkContext{}
	for _, c := range cands {
		raw := []byte(c.m.Origin)
		if need[c.m.ID] {
			raw = stored[c.m.ID]
		}
		if len(raw) == 0 {
			// No origin. From the bridge in force, in a room it mirrors and
			// since the room was named, that is a row whose author is unknown,
			// not the bridge's own words: an origin can be stripped on the
			// sync lane without a trace (it is outside the message's
			// signature). A former bridge's rows, and the bridge's from before
			// the room was named, are its own.
			for _, p := range c.pol {
				if !bytes.Equal(p.Bridge, c.m.Sender) {
					continue
				}
				if r := roomOf(p, c.m.ChannelID); r != nil && c.m.Sent.Unix() >= r.Since {
					out[c.m.ID] = &MirrorView{Net: p.Net, Unattributed: true}
					break
				}
			}
			continue
		}
		o, err := checkOrigin(c.m, raw, now)
		var p *BridgePolicy
		if err == nil {
			p = c.pol[o.Net]
		}
		if p == nil || !originInForce(p, c.m.Sender, roomOf(p, c.m.ChannelID), o) || s.bridgeExpelled(c.guildID, c.m.Sender) {
			out[c.m.ID] = &MirrorView{Net: "discord", Unattributed: true}
			continue
		}
		v := &MirrorView{Net: o.Net, Name: o.Name, Bot: o.Bot, Pid: o.Pid, T: o.T, Space: p.SpaceName}
		key := c.guildID + "\x00" + o.Net + "\x00" + o.Pid
		per, seen := personas[key]
		if !seen {
			per = s.personaFor(c.guildID, o.Net, o.Pid, c.m.Sender)
			personas[key] = per
		}
		if per != nil {
			v.Name, v.Avatar, v.Bot, v.Gone = per.Name, per.Avatar, per.Bot, per.Gone
			v.Roles = s.mirrorRoles(c.guildID, per.Roles)
		}
		// The archive author this persona is, by the owner's table (15.3):
		// drawn by that author's name and portrait, and, once a member's
		// link holds, as that member, exactly as the author's archived rows.
		lc, seen := linkCtx[c.guildID]
		if !seen {
			lc.v = s.guildLinkView(c.guildID)
			linkCtx[c.guildID] = lc
		}
		if ix, a, ok := lc.v.mirrorAuthorFor(v.Pid); ok {
			v.Remote, v.Name = v.Name, a.Name
			if a.Avatar != "" {
				v.Avatar = a.Avatar
			}
			author := ix
			v.Author = &author
			if l, ok := lc.v.Links[ix]; ok && s.linkDrawn(c.guildID, lc.v, l) {
				v.Link = s.linkViewFor(c.guildID, chronicleManifest{Authors: lc.v.Authors}, lc.v, l)
			}
		}
		out[c.m.ID] = v
	}
	s.mirrorTallies(out)
	return out
}

// bridgeExpelled reports whether a bridge account, in force or former, was
// removed from the guild or banned. None of its rows is drawn as mirrored
// then, past or future: a bridge dates its own rows, so one thrown out for
// being untrusted could otherwise go on writing the room's past, on the sync
// lane through any member who serves it, where removal does not refuse a
// row. Decided at drawing time from the guild's governance state, so it
// holds for rows that arrive by any lane, before or after the removal.
func (s *Service) bridgeExpelled(guildID string, key []byte) bool {
	fpr := identity.FingerprintOf(key)
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	return ok && (st.Removed[fpr] || st.Banned[fpr])
}

// mirrorBackfill reports whether a mirrored message is catch-up rather than
// news: written on the remote more than two minutes before now (3.1).
func mirrorBackfill(v *MirrorView, now time.Time) bool {
	return v != nil && !v.Unattributed && v.T > 0 && now.Sub(time.UnixMilli(v.T)) > originBackfillAge
}

// mirrorRoles resolves a persona's role ids to names and colours, highest
// first. Display only.
func (s *Service) mirrorRoles(guildID string, ids []string) []MirrorRole {
	if len(ids) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return nil
	}
	type rr struct {
		r   Role
		pos int
	}
	var got []rr
	for _, id := range ids {
		if r, ok := st.Roles[id]; ok {
			got = append(got, rr{r, r.Position})
		}
	}
	sort.SliceStable(got, func(i, j int) bool { return got[i].pos > got[j].pos })
	out := make([]MirrorRole, 0, len(got))
	for _, g := range got {
		out = append(out, MirrorRole{Name: g.r.Name, Color: g.r.Color})
	}
	return out
}

// attachOrigins fills in the stored origin of each row a sync response serves,
// so the members it reaches can draw it as mirrored too.
func (s *Service) attachOrigins(msgs []domain.Message) {
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if !m.Deleted {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	got, err := s.store.MessageOrigins(ids)
	if err != nil || len(got) == 0 {
		return
	}
	for i := range msgs {
		if raw, ok := got[msgs[i].ID]; ok {
			msgs[i].Origin = raw
		}
	}
}

// ---- sending ----

// MirrorInput is one remote message's origin, as the bridge runner knows it.
type MirrorInput struct {
	Net  string `json:"net"`
	Mid  string `json:"mid"`
	Pid  string `json:"pid"`
	Name string `json:"name"`
	T    int64  `json:"t"`
	Bot  bool   `json:"bot"`
	Part int    `json:"part"`
	// ReplyTo is the Concord id of the message this one answers, when the
	// remote message was a reply to one the bridge mirrored.
	ReplyTo string `json:"replyTo,omitempty"`
}

// SendMirrored sends content into a mirrored channel as the remote message in
// describes. Only the guild's named bridge may, and only into one of its
// rooms: anyone else's would be ignored by every client, and saying so here is
// kinder than sending it. sendID makes the send safe to repeat (4.2).
func (s *Service) SendMirrored(channelID, content, sendID string, in MirrorInput) (domain.Message, error) {
	guildID, ok := s.channelGuild(channelID)
	if !ok {
		return domain.Message{}, fmt.Errorf("app: unknown channel %s", channelID)
	}
	p := s.bridgePolicy(guildID, in.Net)
	if p == nil || !bytes.Equal(p.Bridge, s.PublicKey()) {
		return domain.Message{}, fmt.Errorf("app: this account is not the guild's bridge")
	}
	room := roomOf(p, channelID)
	if room == nil {
		return domain.Message{}, fmt.Errorf("app: that channel is not mirrored")
	}
	// The bridge's own client keeps the owner's word too: nothing dated after
	// the room ended or the bridge was turned off, which no member would
	// draw as mirrored anyway.
	if !originInForce(p, s.PublicKey(), room, Origin{T: in.T}) {
		return domain.Message{}, fmt.Errorf("app: the owner has stopped mirroring that channel")
	}
	return s.sendWithOrigin(channelID, content, sendID, in)
}

// sendWithOrigin is SendMirrored without the policy check. Tests use it to
// play a member who forges an origin.
func (s *Service) sendWithOrigin(channelID, content, sendID string, in MirrorInput) (domain.Message, error) {
	o := Origin{
		Net: in.Net, Mid: in.Mid, Pid: in.Pid, Name: chronimport.SanitizeName(in.Name),
		T: in.T, Bot: in.Bot, Part: in.Part, Sig: make([]byte, ed25519.SignatureSize),
	}
	if !validOriginShape(o) {
		return domain.Message{}, errOriginBad
	}
	prep := func(m *domain.Message) {
		m.Sent = time.UnixMilli(o.T).UTC()
		signed := o
		signed.Sig = s.id.Sign(originSigningBytes(*m, signed))
		m.Origin, _ = json.Marshal(signed)
	}
	return s.sendOnceAs(channelID, sendID, func(id string) (domain.Message, error) {
		return s.sendCoreWith(channelID, content, "", in.ReplyTo, "", "", nil, false, id, prep)
	})
}

// ---- personas ----

// PersonaID is the opaque id of one remote author (3.2): the first 16 bytes
// of HMAC-SHA256(key, "concord-bridge-persona/v1" | net | space | user), each
// field length-prefixed. key is the bridge's k_persona, made at setup; without
// it the id says nothing about the account.
func PersonaID(key []byte, net, space, user string) string {
	return hmacHex16(key, "concord-bridge-persona/v1", net, space, user)
}

// hmacHex16 is the first 16 bytes of HMAC-SHA256 over fields, each prefixed
// with its length, as hex.
func hmacHex16(key []byte, fields ...string) string {
	h := hmac.New(sha256.New, key)
	var n [4]byte
	for _, f := range fields {
		binary.BigEndian.PutUint32(n[:], uint32(len(f)))
		h.Write(n[:])
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Persona is the decoded persona record.
type Persona struct {
	V      int      `json:"v"`
	Guild  string   `json:"guild"`
	Net    string   `json:"net"`
	Pid    string   `json:"pid"`
	Seq    int64    `json:"seq"`
	Name   string   `json:"name"`
	Avatar string   `json:"avatar,omitempty"`
	Bot    bool     `json:"bot,omitempty"`
	Roles  []string `json:"roles,omitempty"`
	Gone   bool     `json:"gone,omitempty"`
}

// personaRecord is the envelope: the body's exact bytes, the bridge key that
// signed them, and the signature over personaDomain followed by the body.
type personaRecord struct {
	Persona json.RawMessage `json:"persona"`
	By      []byte          `json:"by"`
	Sig     []byte          `json:"sig"`
}

var (
	errPersonaShape     = errors.New("app: persona record failed validation")
	errPersonaSig       = errors.New("app: persona record signature does not verify")
	errPersonaNotBridge = errors.New("app: persona record is not from the guild's bridge")
	errPersonaStale     = errors.New("app: persona record is not newer than the one held")
	errPersonaPace      = errors.New("app: persona updated again too soon")
	errPersonaCap       = errors.New("app: guild holds the most personas it may")
)

func validPersona(p Persona, guildID string) bool {
	if p.V != personaVersion || p.Guild != guildID || !bridgeNets[p.Net] || !pidRe.MatchString(p.Pid) {
		return false
	}
	if p.Seq < 1 || p.Seq > maxBridgeSeq || !validMirrorName(p.Name) {
		return false
	}
	if p.Avatar != "" && !validImageDataURI(p.Avatar, maxPersonaAvatar) {
		return false
	}
	if len(p.Roles) > maxPersonaRoles {
		return false
	}
	seen := map[string]bool{}
	for _, r := range p.Roles {
		if !validEntityID(r) || seen[r] {
			return false
		}
		seen[r] = true
	}
	return true
}

func decodePersona(guildID string, raw []byte) (Persona, []byte, error) {
	var p Persona
	if len(raw) == 0 || len(raw) > maxPersonaBytes {
		return p, nil, errPersonaShape
	}
	var rec personaRecord
	if err := json.Unmarshal(raw, &rec); err != nil || len(rec.Persona) == 0 {
		return p, nil, errPersonaShape
	}
	if err := json.Unmarshal(rec.Persona, &p); err != nil || !validPersona(p, guildID) {
		return Persona{}, nil, errPersonaShape
	}
	if len(rec.By) != ed25519.PublicKeySize || len(rec.Sig) != ed25519.SignatureSize ||
		!identity.Verify(rec.By, append([]byte(personaDomain), rec.Persona...), rec.Sig) {
		return Persona{}, nil, errPersonaSig
	}
	return p, rec.By, nil
}

// ingestPersona takes one persona record from any lane. Only from the bridge
// the policy in force names, or a former bridge it lists; at most maxPersonas per guild; and an update to
// a persona held from the same bridge is taken at most once per ten minutes,
// so a remote user cycling names costs the guild nothing (3.2). A refused
// update is offered again by the next sync, and taken once the time is up.
func (s *Service) ingestPersona(guildID string, raw []byte, now time.Time) (bool, error) {
	p, by, err := decodePersona(guildID, raw)
	if err != nil {
		return false, err
	}
	pol := s.bridgePolicy(guildID, p.Net)
	if pol == nil {
		return false, errPersonaNotBridge
	}
	isBridge, until := bridgeKey(pol, by)
	if !isBridge {
		return false, errPersonaNotBridge
	}
	former := until > 0
	cur, held, err := s.store.BridgePersona(guildID, p.Net, p.Pid)
	if err != nil {
		return false, err
	}
	// A former bridge's records still travel, for the rows it wrote, but
	// never displace a record somebody else signed.
	if former && held && !bytes.Equal(cur.Signer, by) {
		return false, errPersonaNotBridge
	}
	if held && bytes.Equal(cur.Signer, by) {
		if p.Seq <= cur.Seq {
			return false, errPersonaStale
		}
		if now.Sub(time.Unix(cur.At, 0)) < personaMinInterval {
			return false, errPersonaPace
		}
	}
	if !held {
		n, err := s.store.CountBridgePersonas(guildID)
		if err != nil {
			return false, err
		}
		if n >= maxPersonas {
			// The bridge in force makes room by dropping the oldest record
			// another key signed: a replaced bridge that had filled the cap
			// must not leave the new one unable to add any. A former bridge
			// makes no room.
			if former {
				return false, errPersonaCap
			}
			if ok, err := s.store.EvictBridgePersonaNotBy(guildID, [][]byte{by}); err != nil || !ok {
				return false, errPersonaCap
			}
		}
	}
	ok, err := s.store.SaveBridgePersona(store.BridgePersonaRow{
		GuildID: guildID, Net: p.Net, PID: p.Pid, Seq: p.Seq, Signer: by,
		Raw: raw, DG: digestRaw(raw), At: now.Unix(),
	})
	if ok && held && !former && bytes.Equal(cur.Signer, by) {
		s.notePersonaRename(guildID, cur.Raw, by, p, now)
	}
	if ok {
		// A persona's bot flag is part of what a link view honours
		// (linkbots.go), and its name of what the name guard folds: both
		// read this guild's persona generation, and nothing else moves.
		s.bumpPersonaGen(guildID)
	}
	return ok, err
}

// personaFor loads the persona record for pid, as signed by bridge.
func (s *Service) personaFor(guildID, net, pid string, bridge []byte) *Persona {
	r, ok, err := s.store.BridgePersona(guildID, net, pid)
	if err != nil || !ok || !bytes.Equal(r.Signer, bridge) {
		return nil
	}
	p, by, err := decodePersona(guildID, r.Raw)
	if err != nil || !bytes.Equal(by, bridge) || p.Pid != pid || p.Net != net {
		return nil
	}
	return &p
}

func (s *Service) applyPersonaMeta(guildID string, m guildMeta) {
	if len(m.Persona) == 0 {
		return
	}
	ok, err := s.ingestPersona(guildID, m.Persona, time.Now())
	if err != nil && !errors.Is(err, errPersonaStale) && !errors.Is(err, errPersonaPace) {
		refusedBridge.noteBecause(1, "persona records", guildID, err.Error())
	}
	if ok {
		s.emitGuildUpdate()
		s.scheduleMirrorAdopt(guildID) // a new persona may be a new mirror author
	}
}

func (s *Service) applySyncedPersonas(guildID string, raws []json.RawMessage) {
	changed, refused := false, 0
	now := time.Now()
	for _, raw := range raws {
		ok, err := s.ingestPersona(guildID, raw, now)
		if err != nil && !errors.Is(err, errPersonaStale) && !errors.Is(err, errPersonaPace) {
			refused++
		}
		changed = changed || ok
	}
	refusedBridge.noteBecause(refused, "backfilled persona records", guildID, "that were not the bridge's")
	if changed {
		s.emitGuildUpdate()
		s.scheduleMirrorAdopt(guildID)
	}
}

// PersonaInput is one remote author as the bridge runner knows them.
type PersonaInput struct {
	Net    string   `json:"net"`
	Pid    string   `json:"pid"`
	Name   string   `json:"name"`
	Avatar string   `json:"avatar"`
	Bot    bool     `json:"bot"`
	Roles  []string `json:"roles"`
	Gone   bool     `json:"gone"`
	// KeepAvatar: with no Avatar given, the picture of the record this
	// bridge already published stays. For a picture that could not be
	// fetched just now, which is not a picture taken away.
	KeepAvatar bool `json:"keep_avatar,omitempty"`
}

// PublishPersona signs and publishes a persona record. Only the guild's bridge.
func (s *Service) PublishPersona(guildID string, in PersonaInput) error {
	pol := s.bridgePolicy(guildID, in.Net)
	if pol == nil || !bytes.Equal(pol.Bridge, s.PublicKey()) {
		return fmt.Errorf("app: this account is not the guild's bridge")
	}
	seq := int64(1)
	var mine *Persona // the record held for this persona, when this bridge signed it
	if cur, held, err := s.store.BridgePersona(guildID, in.Net, in.Pid); err == nil && held {
		seq = cur.Seq + 1
		if old, by, err := decodePersona(guildID, cur.Raw); err == nil && bytes.Equal(by, s.PublicKey()) {
			mine = &old
		}
	}
	if in.KeepAvatar && in.Avatar == "" && mine != nil {
		in.Avatar = mine.Avatar
	}
	p := Persona{
		V: personaVersion, Guild: guildID, Net: in.Net, Pid: in.Pid, Seq: seq,
		Name: chronimport.SanitizeName(in.Name), Avatar: in.Avatar, Bot: in.Bot, Roles: in.Roles, Gone: in.Gone,
	}
	if !validPersona(p, guildID) {
		return errPersonaShape
	}
	// Nothing changed: no new record. The bridge offers every author it reads
	// again after each start, and a record that says what the last one said
	// would cost every member a write and the guild a broadcast, per author.
	if mine != nil && mine.Name == p.Name && mine.Avatar == p.Avatar && mine.Bot == p.Bot &&
		mine.Gone == p.Gone && slices.Equal(mine.Roles, p.Roles) {
		return nil
	}
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(personaRecord{Persona: body, By: s.PublicKey(), Sig: s.id.Sign(append([]byte(personaDomain), body...))})
	if err != nil {
		return err
	}
	if _, err := s.ingestPersona(guildID, raw, time.Now()); err != nil {
		return err
	}
	s.mu.RLock()
	g, tracked := s.guilds[guildID]
	s.mu.RUnlock()
	if tracked {
		s.publishMeta(g.GroupID, guildMeta{Type: "persona", Persona: raw})
	}
	return nil
}

// ---- sync ----

// personaBucketDigests is this device's persona inventory for a sync request:
// one set digest per bucket of pids.
func (s *Service) personaBucketDigests(guildID string) map[string]string {
	ds, err := s.store.BridgePersonaDigests(guildID)
	if err != nil || len(ds) == 0 {
		return nil
	}
	return personaBuckets(ds)
}

func personaBuckets(ds []store.PersonaDigest) map[string]string {
	parts := map[string][]string{}
	for _, d := range ds {
		if len(d.PID) < personaBucketLen {
			continue
		}
		b := d.PID[:personaBucketLen]
		parts[b] = append(parts[b], d.DG)
	}
	out := make(map[string]string, len(parts))
	for b, p := range parts {
		out[b] = setDigest(p)
	}
	return out
}

// personasForSync returns the persona records a responder serves: those in
// every bucket where the requester's inventory differs from ours.
func (s *Service) personasForSync(guildID string, have *syncDigest) []json.RawMessage {
	mine := s.personaBucketDigests(guildID)
	if len(mine) == 0 {
		return nil
	}
	var want []string
	for b, d := range mine {
		if have == nil || have.BridgePersonas[b] != d {
			want = append(want, b)
		}
	}
	if len(want) == 0 {
		return nil
	}
	sort.Strings(want)
	raws, err := s.store.BridgePersonasWithPrefix(guildID, want)
	if err != nil {
		return nil
	}
	out := make([]json.RawMessage, 0, len(raws))
	for _, r := range raws {
		out = append(out, json.RawMessage(r))
	}
	return out
}
