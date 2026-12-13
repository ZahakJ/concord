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
}

// BridgePolicy is the decoded policy. Bridge and SignerKey are account public
// keys.
type BridgePolicy struct {
	V         int          `json:"v"`
	Guild     string       `json:"guild"`
	Seq       int64        `json:"seq"`
	Bridge    []byte       `json:"bridge"`
	Net       string       `json:"net"`
	Space     string       `json:"space"`
	SpaceName string       `json:"spaceName"`
	State     string       `json:"state"` // on | paused | off
	Rooms     []BridgeRoom `json:"rooms"`
	Auto      string       `json:"auto"` // ask | public | never
	Signer    string       `json:"signer"`
	SignerKey []byte       `json:"signerKey"`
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
	switch p.State {
	case "on", "paused", "off":
	default:
		return false
	}
	switch p.Auto {
	case "ask", "public", "never":
	default:
		return false
	}
	if len(p.Rooms) > maxBridgeRooms {
		return false
	}
	seenCh := make(map[string]bool, len(p.Rooms))
	seenRemote := make(map[string]bool, len(p.Rooms))
	for _, r := range p.Rooms {
		if !validEntityID(r.Channel) || seenCh[r.Channel] {
			return false
		}
		if !snowflakeRe.MatchString(r.Remote) || seenRemote[r.Remote] {
			return false
		}
		if r.Since < 0 || r.Since > maxBridgeTime {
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
		// by any valid one; otherwise newest seq wins, and two different
		// records with one seq (the owner's two devices at once) are settled
		// by their hashes, so every member settles them the same way.
		if cp, err := decodeBridgePolicy(guildID, cur.Raw); err == nil {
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
		refusedBridge.noteBecause(1, "bridge policies", guildID, err.Error())
	}
	if ok {
		s.emitGuildUpdate()
	}
}

// applySyncedBridgePolicies folds policies from a history-sync payload. The
// responder attests nothing; each record proves itself or is dropped.
func (s *Service) applySyncedBridgePolicies(guildID string, raws []json.RawMessage) {
	changed := false
	refused := 0
	for _, raw := range raws {
		ok, err := s.ingestBridgePolicy(guildID, raw)
		if err != nil && !errors.Is(err, errBridgePolicyStale) {
			refused++
		}
		changed = changed || ok
	}
	refusedBridge.noteBecause(refused, "backfilled bridge policies", guildID, "that did not verify as the owner's")
	if changed {
		s.emitGuildUpdate()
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
}

// SetBridgePolicy signs and publishes a new edition of the guild's bridge
// policy. Owner only. The seq is one past the newest this device holds.
func (s *Service) SetBridgePolicy(guildID string, in BridgePolicyInput) (BridgePolicy, error) {
	self := s.id.Fingerprint()
	if owner := s.effectiveOwner(guildID); owner == "" || owner != self {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner can name its bridge")
	}
	key := s.memberAccountKey(guildID, in.Bridge)
	if len(key) != ed25519.PublicKeySize {
		return BridgePolicy{}, fmt.Errorf("app: the bridge must be a member of the guild")
	}
	seq := int64(1)
	if cur := s.bridgePolicy(guildID, in.Net); cur != nil {
		seq = cur.Seq + 1
	} else if row, held, err := s.store.BridgePolicy(guildID, in.Net); err == nil && held && row.Seq >= seq {
		seq = row.Seq + 1
	}
	in.SpaceName = chronimport.SanitizeName(in.SpaceName)
	rooms := in.Rooms
	if rooms == nil {
		rooms = []BridgeRoom{}
	}
	p := BridgePolicy{
		V: bridgePolicyVersion, Guild: guildID, Seq: seq, Bridge: key,
		Net: in.Net, Space: in.Space, SpaceName: in.SpaceName, State: in.State,
		Rooms: rooms, Auto: in.Auto, Signer: self, SignerKey: s.id.PublicKey(),
	}
	if !validBridgePolicy(p, guildID) {
		return BridgePolicy{}, errBridgePolicyShape
	}
	body, err := json.Marshal(p)
	if err != nil {
		return BridgePolicy{}, err
	}
	raw, err := json.Marshal(bridgePolicyRecord{Policy: body, Sig: s.id.Sign(bridgePolicySigningBytes(body))})
	if err != nil {
		return BridgePolicy{}, err
	}
	if len(raw) > maxBridgePolicyBytes {
		return BridgePolicy{}, fmt.Errorf("app: the bridge policy is too large")
	}
	if _, err := s.ingestBridgePolicy(guildID, raw); err != nil {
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

// BridgePolicyView is what a client is shown of the policy in force.
type BridgePolicyView struct {
	Seq       int64        `json:"seq"`
	Bridge    string       `json:"bridge"` // fingerprint
	Net       string       `json:"net"`
	SpaceName string       `json:"spaceName"`
	State     string       `json:"state"`
	Rooms     []BridgeRoom `json:"rooms"`
	Auto      string       `json:"auto"`
	Signer    string       `json:"signer"`
}

// BridgePolicyFor returns the policy in force for a guild and network, or nil.
// The Discord server id is left out: it is the owner's to know, and nothing a
// member is shown needs it.
func (s *Service) BridgePolicyFor(guildID, net string) *BridgePolicyView {
	p := s.bridgePolicy(guildID, net)
	if p == nil {
		return nil
	}
	return &BridgePolicyView{
		Seq: p.Seq, Bridge: identity.FingerprintOf(p.Bridge), Net: p.Net, SpaceName: p.SpaceName,
		State: p.State, Rooms: append([]BridgeRoom(nil), p.Rooms...), Auto: p.Auto, Signer: p.Signer,
	}
}

var refusedBridge refusalLog
