package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// bridgepolicy.go is the record that names a guild's bridge
// (docs/DISCORD-BRIDGE.md 1.3). Only the guild's effective owner can sign it,
// any member may relay it, and the newest seq wins. Every client reads it, and
// what follows from it follows from nothing else: whose `origin` fields are
// honoured (mirror.go), whose persona records are taken, and which channels
// are mirrored.
//
// THE RECORD IS AN ENVELOPE around the exact bytes the owner signed:
//
//	{ "policy": { "v": 1, "guild": …, "seq": 7, "bridge": …, … }, "sig": … }
//
// The signature covers "concord-bridge-policy/v1\x00" followed by the policy
// object's bytes as they appear in the record. Not a re-encoding of a decoded
// struct, because a later slice adds fields to the policy (the relay block
// list of 8.8, for one) and a build that does not know them must still verify
// the record and must not strip them on the way past. Fields a build does not
// know are carried and ignored.
//
// The owner is checked once, when a record is accepted: its signer must be the
// guild's effective owner at that moment. A record accepted under one owner
// stays in force after a transfer until the new owner signs an edition (9.6,
// "When the owner changes"), which is what keeps a running mirror running
// through a handover.

const (
	bridgePolicyVersion  = 1
	bridgePolicyDomain   = "concord-bridge-policy/v1\x00"
	maxBridgePolicyBytes = 128 << 10
	maxBridgeRooms       = 512
	// maxBridgeSeq keeps seq inside what every JSON reader holds exactly.
	maxBridgeSeq = 1 << 53
	// maxBridgeTime bounds the unix-second times in a room (year 36812).
	maxBridgeTime = 1 << 40
	// maxFormerBridges bounds the former bridges a policy keeps believing for
	// their past rows.
	maxFormerBridges = 16
	// maxPolicyNonceTries bounds the search for an edition at the top seq
	// that wins the hash rule over the one held (see SetBridgePolicy).
	maxPolicyNonceTries = 1 << 16
)

// bridgeNets are the networks a policy may name. A closed list: the name is
// drawn into every client, and a network nobody wrote an adapter for has no
// business in a policy.
var bridgeNets = map[string]bool{"discord": true}

// snowflakeRe is a Discord id: a decimal integer of at most 20 digits.
var snowflakeRe = regexp.MustCompile(`^[0-9]{1,20}$`)

// BridgeRoom is one mirrored channel.
type BridgeRoom struct {
	Channel string `json:"channel"`
	Remote  string `json:"remote"`
	Mode    string `json:"mode"` // mirror | twoway | ended
	Local   bool   `json:"local"`
	Since   int64  `json:"since"`
	Until   int64  `json:"until,omitempty"`
	// From is the remote id of the last message the guild's archive holds
	// for this room, read from the archive's newest page on the owner's
	// device (4.4): the mirror starts with the message after it. Empty when
	// the owner wanted only what is new. The bridge reads it once, for a room
	// it has no cursor for; after that its own cursor rules.
	From string `json:"from,omitempty"`
	// Recheck asks the bridge to read the room again from this time (unix
	// seconds) to now and set right what changed there while nobody was
	// listening (4.5, "Re-check this channel"); RecheckAt is when the owner
	// asked, so the bridge does each request once.
	Recheck   int64 `json:"recheck,omitempty"`
	RecheckAt int64 `json:"recheckAt,omitempty"`
}

// FormerBridge is a bridge the owner replaced. Its origins written at or
// before Until (unix seconds) are still honoured, so a room's history keeps
// its Discord authors when the bridge account changes; anything it dates
// later is drawn as its own.
type FormerBridge struct {
	Key   []byte `json:"key"`
	Until int64  `json:"until"`
}

// BridgePolicy is the decoded policy. Bridge and SignerKey are account public
// keys.
type BridgePolicy struct {
	V         int    `json:"v"`
	Guild     string `json:"guild"`
	Seq       int64  `json:"seq"`
	Bridge    []byte `json:"bridge"`
	Net       string `json:"net"`
	Space     string `json:"space"`
	SpaceName string `json:"spaceName"`
	State     string `json:"state"` // on | paused | off
	// OffAt is when the owner turned the bridge off (unix seconds), set with
	// state "off" and only then. Origins dated after it are not honoured.
	OffAt int64 `json:"offAt,omitempty"`
	// PausedAt is when the owner paused the mirror (unix seconds), kept
	// across editions while it stays paused; zero otherwise, and in a
	// paused edition signed before it existed. Shown on the chip.
	PausedAt int64 `json:"pausedAt,omitempty"`
	// Skip names remote channels the owner declined to mirror, so a
	// channel made on Discord is offered once, not at every status.
	Skip      []string       `json:"skip,omitempty"`
	Rooms     []BridgeRoom   `json:"rooms"`
	Former    []FormerBridge `json:"former,omitempty"`
	Auto      string         `json:"auto"` // ask | public | never
	Signer    string         `json:"signer"`
	SignerKey []byte         `json:"signerKey"`
	// Nonce varies an edition's bytes, and so its hash, when the owner signs
	// at the top seq (SetBridgePolicy). Means nothing else.
	Nonce uint32 `json:"nonce,omitempty"`
}

// bridgePolicyRecord is the envelope that travels and is stored.
type bridgePolicyRecord struct {
	Policy json.RawMessage `json:"policy"`
	Sig    []byte          `json:"sig"`
}

var (
	errBridgePolicyShape    = errors.New("app: bridge policy failed validation")
	errBridgePolicySig      = errors.New("app: bridge policy signature does not verify")
	errBridgePolicyNotOwner = errors.New("app: bridge policy is not signed by the guild's owner")
	errBridgePolicyStale    = errors.New("app: bridge policy is not newer than the one in force")
)

func bridgePolicySigningBytes(body []byte) []byte {
	return append([]byte(bridgePolicyDomain), body...)
}

// validBridgePolicy is the shape gate, for records built here and received
// alike.
func validBridgePolicy(p BridgePolicy, guildID string) bool {
	if p.V != bridgePolicyVersion || p.Guild != guildID || !validEntityID(p.Guild) {
		return false
	}
	if p.Seq < 1 || p.Seq > maxBridgeSeq {
		return false
	}
	if len(p.Bridge) != ed25519.PublicKeySize || len(p.SignerKey) != ed25519.PublicKeySize {
		return false
	}
	if identity.FingerprintOf(p.SignerKey) != p.Signer {
		return false
	}
	// The bridge is a member of its own, never the owner's account: "honour an
	// origin only from the named bridge" needs a sender that is not also a
	// person who chats (1.2).
	if bytes.Equal(p.Bridge, p.SignerKey) {
		return false
	}
	if !bridgeNets[p.Net] || !snowflakeRe.MatchString(p.Space) {
		return false
	}
	if p.SpaceName == "" || chronimport.SanitizeName(p.SpaceName) != p.SpaceName {
		return false
	}
	if p.PausedAt < 0 || p.PausedAt > maxBridgeTime || (p.State != "paused" && p.PausedAt != 0) {
		return false
	}
	switch p.State {
	case "on", "paused":
		if p.OffAt != 0 {
			return false
		}
	case "off":
		if p.OffAt <= 0 || p.OffAt > maxBridgeTime {
			return false
		}
	default:
		return false
	}
	if len(p.Former) > maxFormerBridges {
		return false
	}
	for i, f := range p.Former {
		if len(f.Key) != ed25519.PublicKeySize || bytes.Equal(f.Key, p.Bridge) || bytes.Equal(f.Key, p.SignerKey) {
			return false
		}
		if f.Until <= 0 || f.Until > maxBridgeTime {
			return false
		}
		for _, g := range p.Former[:i] {
			if bytes.Equal(g.Key, f.Key) {
				return false
			}
		}
	}
	switch p.Auto {
	case "ask", "public", "never":
	default:
		return false
	}
	if len(p.Rooms) > maxBridgeRooms || len(p.Skip) > maxBridgeRooms {
		return false
	}
	seenSkip := make(map[string]bool, len(p.Skip))
	for _, id := range p.Skip {
		if !snowflakeRe.MatchString(id) || seenSkip[id] {
			return false
		}
		seenSkip[id] = true
	}
	seenCh := make(map[string]bool, len(p.Rooms))
	seenRemote := make(map[string]bool, len(p.Rooms))
	for _, r := range p.Rooms {
		if !validEntityID(r.Channel) || seenCh[r.Channel] {
			return false
		}
		if !snowflakeRe.MatchString(r.Remote) || seenRemote[r.Remote] || seenSkip[r.Remote] {
			return false
		}
		if r.Since < 0 || r.Since > maxBridgeTime {
			return false
		}
		if r.From != "" && !snowflakeRe.MatchString(r.From) {
			return false
		}
		if (r.Recheck == 0) != (r.RecheckAt == 0) || r.Recheck < 0 || r.Recheck > r.RecheckAt || r.RecheckAt > maxBridgeTime {
			return false
		}
		switch r.Mode {
		case "mirror", "twoway":
			if r.Until != 0 {
				return false
			}
		case "ended":
			if r.Until <= 0 || r.Until < r.Since || r.Until > maxBridgeTime {
				return false
			}
		default:
			return false
		}
		seenCh[r.Channel] = true
		seenRemote[r.Remote] = true
	}
	return true
}

// decodeBridgePolicy reads a record for guildID and checks its size, its
// shape and its signature. Run on every load, not only on receipt.
func decodeBridgePolicy(guildID string, raw []byte) (BridgePolicy, error) {
	var p BridgePolicy
	if len(raw) == 0 || len(raw) > maxBridgePolicyBytes {
		return p, errBridgePolicyShape
	}
	var rec bridgePolicyRecord
	if err := json.Unmarshal(raw, &rec); err != nil || len(rec.Policy) == 0 {
		return p, errBridgePolicyShape
	}
	if err := json.Unmarshal(rec.Policy, &p); err != nil {
		return BridgePolicy{}, errBridgePolicyShape
	}
	if !validBridgePolicy(p, guildID) {
		return BridgePolicy{}, errBridgePolicyShape
	}
	if len(rec.Sig) != ed25519.SignatureSize || !identity.Verify(p.SignerKey, bridgePolicySigningBytes(rec.Policy), rec.Sig) {
		return BridgePolicy{}, errBridgePolicySig
	}
	return p, nil
}

// bridgePolicyCache holds each guild's decoded policies by network, loaded
// from the store on first use and replaced on every accepted record. A nil
// map for a guild means "looked, none".
type bridgePolicyCache struct {
	mu sync.Mutex
	by map[string]map[string]*BridgePolicy
	// gen counts drops, so a load that read the store before a new record
	// was accepted cannot put the old policy back after the drop.
	gen uint64
}

// get returns the cached policies and the generation a load should carry.
func (c *bridgePolicyCache) get(guildID string) (map[string]*BridgePolicy, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.by[guildID]
	return m, ok, c.gen
}

func (c *bridgePolicyCache) put(guildID string, m map[string]*BridgePolicy, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return // a record was accepted while this one loaded
	}
	if c.by == nil {
		c.by = map[string]map[string]*BridgePolicy{}
	}
	c.by[guildID] = m
}

func (c *bridgePolicyCache) drop(guildID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	delete(c.by, guildID)
}

// bridgePolicy returns the policy in force for a guild and network, or nil.
func (s *Service) bridgePolicy(guildID, net string) *BridgePolicy {
	if guildID == "" {
		return nil
	}
	m, ok, gen := s.bridgePolicies.get(guildID)
	if ok {
		return m[net]
	}
	rows, err := s.store.BridgePolicies(guildID)
	if err != nil {
		return nil // not cached: asked again next time
	}
	m = nil
	for _, r := range rows {
		p, err := decodeBridgePolicy(guildID, r.Raw)
		if err != nil || p.Net != r.Net {
			continue
		}
		if m == nil {
			m = map[string]*BridgePolicy{}
		}
		pp := p
		m[r.Net] = &pp
	}
	s.bridgePolicies.put(guildID, m, gen)
	return m[net]
}

// bridgePoliciesForSync returns a guild's stored policy records, raw.
func (s *Service) bridgePoliciesForSync(guildID string) []json.RawMessage {
	rows, err := s.store.BridgePolicies(guildID)
	if err != nil {
		return nil
	}
	out := make([]json.RawMessage, 0, len(rows))
	for _, r := range rows {
		out = append(out, json.RawMessage(r.Raw))
	}
	return out
}

// ingestBridgePolicy is the one funnel for a policy from any source: our own
// SetBridgePolicy, the meta lane, history sync. It reports whether the record
// is now the one in force.
func (s *Service) ingestBridgePolicy(guildID string, raw []byte) (bool, error) {
	p, err := decodeBridgePolicy(guildID, raw)
	if err != nil {
		return false, err
	}
	// THE OWNER GATE. The effective owner, never the founding key, and nobody
	// at all while the guild's owner is unverified (effectiveOwner is "").
	owner := s.effectiveOwner(guildID)
	if owner == "" || p.Signer != owner {
		return false, errBridgePolicyNotOwner
	}
	// The highest seq seen from each signer. An edition below it is refused,
	// whatever is held: after ownership goes A -> B -> A every device holds
	// B's record, which any edition of A's replaces, so without this whoever
	// kept an old edition of A's would choose which is in force. Read before
	// the note below raises it. And this device, if it becomes the owner or
	// is one of the owner's, numbers its next edition past every one of its
	// own it has seen, held or not.
	seen, err := s.store.BridgePolicySeqSeen(guildID, p.Net, p.Signer)
	if err != nil {
		return false, err
	}
	if p.Seq < seen {
		return false, errBridgePolicyStale
	}
	if err := s.store.NoteBridgePolicySeq(guildID, p.Net, p.Signer, p.Seq); err != nil {
		return false, err
	}
	cur, held, err := s.store.BridgePolicy(guildID, p.Net)
	if err != nil {
		return false, err
	}
	var prev []byte
	if held {
		if bytes.Equal(cur.Raw, raw) {
			return false, nil // a replay of the record in force
		}
		// A held record that no longer decodes (a damaged disk) is replaced
		// by any valid one, and so is one signed by anyone but the owner now
		// (a former owner's), whatever the two seqs: otherwise a former owner
		// who signed a high seq before a transfer would keep his policy in
		// force on every device that took it. Between two records of the
		// owner now, newest seq wins, and two different records with one seq
		// (the owner's two devices at once, or editions at the top seq) are
		// settled by their hashes, so every member settles them the same way.
		if cp, err := decodeBridgePolicy(guildID, cur.Raw); err == nil && cp.Signer == p.Signer {
			if p.Seq < cp.Seq {
				return false, errBridgePolicyStale
			}
			if p.Seq == cp.Seq {
				a, b := sha256.Sum256(raw), sha256.Sum256(cur.Raw)
				if bytes.Compare(a[:], b[:]) <= 0 {
					return false, errBridgePolicyStale
				}
			}
		}
		prev = cur.Raw
	}
	ok, err := s.store.ReplaceBridgePolicy(store.BridgePolicyRow{GuildID: guildID, Net: p.Net, Seq: p.Seq, Raw: raw}, prev)
	if err != nil || !ok {
		return false, err
	}
	s.bridgePolicies.drop(guildID)
	return true, nil
}

// applyBridgePolicyMeta is the meta-lane arm. The MLS sender is not consulted:
// the record carries the owner's signature, so any member may relay it.
func (s *Service) applyBridgePolicyMeta(guildID string, m guildMeta) {
	if len(m.BridgePolicy) == 0 {
		return
	}
	ok, err := s.ingestBridgePolicy(guildID, m.BridgePolicy)
	if err != nil && !errors.Is(err, errBridgePolicyStale) {
		histDiagState.note(histPolicyRefused, guildID, s.policyRefusalReason(guildID, err))
	}
	if ok {
		s.emitGuildUpdate()
		s.retryHeldStatus(guildID)
	}
}

// policyRefusalReason says why, in the words the diagnostics show.
func (s *Service) policyRefusalReason(guildID string, err error) string {
	switch {
	case errors.Is(err, errBridgePolicyNotOwner) && s.effectiveOwner(guildID) == "":
		return "the guild's owner is not confirmed on this device yet"
	case errors.Is(err, errBridgePolicyNotOwner):
		return "not signed by the guild's owner"
	default:
		return "malformed, not verifying, or not stored"
	}
}

// applySyncedBridgePolicies folds policies from a history-sync payload. The
// responder attests nothing; each record proves itself or is dropped.
func (s *Service) applySyncedBridgePolicies(guildID string, raws []json.RawMessage) {
	changed := false
	for _, raw := range raws {
		ok, err := s.ingestBridgePolicy(guildID, raw)
		if err != nil && !errors.Is(err, errBridgePolicyStale) {
			histDiagState.note(histPolicyRefused, guildID, "served by catch-up: "+s.policyRefusalReason(guildID, err))
		}
		changed = changed || ok
	}
	if changed {
		s.emitGuildUpdate()
		s.retryHeldStatus(guildID)
	}
}

// BridgePolicyInput is what the owner's client asks for. The bridge is named
// by its account fingerprint and resolved to its key from the guild's own
// roster, so the owner can only name somebody who is in the guild.
type BridgePolicyInput struct {
	Bridge    string       `json:"bridge"`
	Net       string       `json:"net"`
	Space     string       `json:"space"`
	SpaceName string       `json:"spaceName"`
	State     string       `json:"state"`
	Rooms     []BridgeRoom `json:"rooms"`
	Auto      string       `json:"auto"`
	// Forget names bridges, by fingerprint, to stop believing altogether:
	// the bridge being replaced is left out of the former list, and a former
	// one is dropped from it, so none of its rows is drawn as mirrored any
	// more, past or future. For a bridge replaced because it is no longer
	// trusted, which must also be removed from the guild. Without it a
	// replaced bridge stays believed for what it dates before it was
	// replaced, and it dates its own rows.
	Forget []string `json:"forget,omitempty"`
	// Skip: remote channels declined (BridgePolicy.Skip).
	Skip []string `json:"skip,omitempty"`
}

// SetBridgePolicy signs and publishes a new edition of the guild's bridge
// policy. Owner only. The seq is one past the newest this device holds.
func (s *Service) SetBridgePolicy(guildID string, in BridgePolicyInput) (BridgePolicy, error) {
	self := s.id.Fingerprint()
	if owner := s.effectiveOwner(guildID); owner == "" || owner != self {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner can name its bridge")
	}
	// A room is a channel of this guild on the signing device (review 25).
	for _, r := range in.Rooms {
		if (r.Mode == "mirror" || r.Mode == "twoway") && !s.guildHasChannel(guildID, r.Channel) {
			return BridgePolicy{}, fmt.Errorf("app: a mirrored room names a channel this guild does not have")
		}
	}
	key := s.memberAccountKey(guildID, in.Bridge)
	// The end (DISCORD-BRIDGE 14.1) names the bridge in force even when it
	// has left the guild: ending must not depend on the bridge.
	if cur := s.bridgePolicy(guildID, in.Net); len(key) != ed25519.PublicKeySize && in.State == "off" && cur != nil && identity.FingerprintOf(cur.Bridge) == in.Bridge {
		key = cur.Bridge
	}
	if len(key) != ed25519.PublicKeySize {
		return BridgePolicy{}, fmt.Errorf("app: the bridge must be a member of the guild")
	}
	p, raw, err := s.signBridgePolicy(guildID, key, in)
	if err != nil {
		return BridgePolicy{}, err
	}
	s.emitGuildUpdate()
	s.mu.RLock()
	g, tracked := s.guilds[guildID]
	s.mu.RUnlock()
	if tracked {
		s.publishMeta(g.GroupID, guildMeta{Type: "bridge_policy", BridgePolicy: raw})
	}
	return p, nil
}

// signBridgePolicy builds, signs and takes the next edition, naming key as
// the bridge. The caller has checked that this account is the owner and that
// key is a member's.
func (s *Service) signBridgePolicy(guildID string, key []byte, in BridgePolicyInput) (BridgePolicy, []byte, error) {
	self := s.id.Fingerprint()
	// The seq counts from the highest this device has seen from its own key,
	// never from a record someone else signed: a former owner's high seq is
	// replaced by ours whatever the numbers (ingestBridgePolicy).
	seen, err := s.store.BridgePolicySeqSeen(guildID, in.Net, self)
	if err != nil {
		return BridgePolicy{}, nil, err
	}
	// And from the held record when it is our own, in case the note of its
	// seq was ever lost.
	row, held, err := s.store.BridgePolicy(guildID, in.Net)
	if err != nil {
		return BridgePolicy{}, nil, err
	}
	heldOwn := false
	if held {
		if hp, err := decodeBridgePolicy(guildID, row.Raw); err == nil && hp.Signer == self {
			heldOwn = true
			seen = max(seen, hp.Seq)
		}
	}
	seq := seen + 1
	atTop := seq > maxBridgeSeq
	if atTop {
		seq = maxBridgeSeq
	}
	in.SpaceName = chronimport.SanitizeName(in.SpaceName)
	rooms := in.Rooms
	if rooms == nil {
		rooms = []BridgeRoom{}
	}
	cur := s.bridgePolicy(guildID, in.Net)
	now := time.Now().Unix()
	p := BridgePolicy{
		V: bridgePolicyVersion, Guild: guildID, Seq: seq, Bridge: key,
		Net: in.Net, Space: in.Space, SpaceName: in.SpaceName, State: in.State,
		Rooms: rooms, Skip: in.Skip, Former: formerBridges(cur, key, s.id.PublicKey(), now, in.Forget), Auto: in.Auto,
		Signer: self, SignerKey: s.id.PublicKey(),
	}
	if p.State == "off" {
		// Turned off now, or when the edition in force turned it off.
		p.OffAt = now
		if cur != nil && cur.State == "off" && cur.OffAt > 0 {
			p.OffAt = cur.OffAt
		}
	}
	if p.State == "paused" {
		p.PausedAt = now
		if cur != nil && cur.State == "paused" && cur.PausedAt > 0 {
			p.PausedAt = cur.PausedAt
		}
	}
	if !validBridgePolicy(p, guildID) {
		return BridgePolicy{}, nil, errBridgePolicyShape
	}
	// At the top seq the next edition cannot count up, and an edition of
	// ours with the same seq replaces the one held only if its hash is the
	// greater (ingestBridgePolicy). The nonce changes the bytes until it is.
	// That is bounded, not endless: each edition at the top must out-hash
	// the last, so the room above shrinks by a factor of e per edition on
	// average, and the tries are spent after about ln(2^16), some eleven
	// editions. Past the tries the call fails rather than publish an edition
	// that would not take, and the policy stays as it is. No honest client
	// reaches 2^53; only the owner's own key can put him there. A held record
	// someone else signed needs no win, so there is nothing to search for.
	// Two of the owner's devices both at the top may hold different editions,
	// and one that beats the local edition may lose elsewhere.
	var raw []byte
	for try := 0; ; try++ {
		if try >= maxPolicyNonceTries {
			return BridgePolicy{}, nil, fmt.Errorf("app: could not sign a bridge policy edition that replaces the one in force")
		}
		p.Nonce = uint32(try)
		body, err := json.Marshal(p)
		if err != nil {
			return BridgePolicy{}, nil, err
		}
		raw, err = json.Marshal(bridgePolicyRecord{Policy: body, Sig: s.id.Sign(bridgePolicySigningBytes(body))})
		if err != nil {
			return BridgePolicy{}, nil, err
		}
		if len(raw) > maxBridgePolicyBytes {
			return BridgePolicy{}, nil, fmt.Errorf("app: the bridge policy is too large")
		}
		if !atTop || !heldOwn {
			break
		}
		a, b := sha256.Sum256(raw), sha256.Sum256(row.Raw)
		if bytes.Compare(a[:], b[:]) > 0 {
			break
		}
	}
	if ok, err := s.ingestBridgePolicy(guildID, raw); err != nil {
		return BridgePolicy{}, nil, err
	} else if !ok {
		return BridgePolicy{}, nil, errBridgePolicyStale
	}
	return p, raw, nil
}

// formerBridges carries the edition in force's former bridges into the next,
// and adds its bridge, ended now, when the owner names another. Only an
// edition the owner signs carries the list: S1 has no other way to keep it. The newest
// are kept when there are more than maxFormerBridges; a key named as the
// bridge again leaves the list.
func formerBridges(cur *BridgePolicy, next, signer []byte, now int64, forget []string) []FormerBridge {
	if cur == nil {
		return nil
	}
	drop := make(map[string]bool, len(forget))
	for _, f := range forget {
		drop[f] = true
	}
	var out []FormerBridge
	for _, f := range cur.Former {
		if !bytes.Equal(f.Key, next) && !bytes.Equal(f.Key, cur.Bridge) && !bytes.Equal(f.Key, signer) && !drop[identity.FingerprintOf(f.Key)] {
			out = append(out, f)
		}
	}
	// A bridge account that became the owner is not kept: the owner is
	// never a bridge, former or not.
	if !bytes.Equal(cur.Bridge, next) && !bytes.Equal(cur.Bridge, signer) && !drop[identity.FingerprintOf(cur.Bridge)] {
		out = append(out, FormerBridge{Key: cur.Bridge, Until: now})
	}
	if len(out) > maxFormerBridges {
		out = out[len(out)-maxFormerBridges:]
	}
	return out
}

// BridgePolicyView is what a client is shown of the policy in force.
type BridgePolicyView struct {
	Seq       int64        `json:"seq"`
	Bridge    string       `json:"bridge"` // fingerprint
	Net       string       `json:"net"`
	SpaceName string       `json:"spaceName"`
	State     string       `json:"state"`
	OffAt     int64        `json:"offAt,omitempty"`
	PausedAt  int64        `json:"pausedAt,omitempty"`
	Rooms     []BridgeRoom `json:"rooms"`
	Skip      []string     `json:"skip,omitempty"`
	Former    []FormerView `json:"former,omitempty"`
	Auto      string       `json:"auto"`
	Signer    string       `json:"signer"`
}

// FormerView is a former bridge, by fingerprint.
type FormerView struct {
	Bridge string `json:"bridge"`
	Until  int64  `json:"until"`
}

// BridgePolicyFor returns the policy in force for a guild and network, or nil.
// The Discord server id is left out: it is the owner's to know, and nothing a
// member is shown needs it.
func (s *Service) BridgePolicyFor(guildID, net string) *BridgePolicyView {
	p := s.bridgePolicy(guildID, net)
	if p == nil {
		return nil
	}
	v := &BridgePolicyView{
		Seq: p.Seq, Bridge: identity.FingerprintOf(p.Bridge), Net: p.Net, SpaceName: p.SpaceName,
		State: p.State, OffAt: p.OffAt, PausedAt: p.PausedAt, Rooms: append([]BridgeRoom(nil), p.Rooms...), Skip: append([]string(nil), p.Skip...), Auto: p.Auto, Signer: p.Signer,
	}
	for _, f := range p.Former {
		v.Former = append(v.Former, FormerView{Bridge: identity.FingerprintOf(f.Key), Until: f.Until})
	}
	return v
}

var refusedBridge refusalLog
