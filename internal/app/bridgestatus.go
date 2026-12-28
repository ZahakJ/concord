package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// The bridge status (docs/DISCORD-BRIDGE.md 1.3): a small record the bridge
// sends on the meta topic saying whether the mirror works. It is accepted
// only from the policy's bridge, grants nothing, and decides nothing but
// what is drawn, and the bridge's own instance guard: a bridge that starts
// and sees a fresh status from another instance refuses to run.

const (
	bridgeStatusVersion  = 1
	bridgeStatusDomain   = "concord-bridge-status/v1\x00"
	maxBridgeStatusBytes = 64 << 10
	// BridgeStatusFresh is how long a status counts: older is offline, and
	// another instance's status younger than this blocks a start.
	BridgeStatusFresh = 12 * time.Minute
	// bridgeStatusSkew is how far in the future a status may be dated.
	bridgeStatusSkew = 5 * time.Minute
)

// bridgeStates and bridgeNeeds are the closed lists a status may use; the
// interface maps each to words (9.5). Never free text.
var (
	bridgeStates = map[string]bool{"live": true, "waiting": true, "catching-up": true, "paused": true, "stopped": true, "problem": true}
	bridgeNeeds  = map[string]bool{
		"became-private": true, "bridge-kicked": true, "discord-down": true, "disk-full": true,
		"file-too-large": true, "flood": true, "intent-content": true, "intent-members": true,
		"no-access": true, "no-webhook-perm": true, "old-members": true, "out-blocked": true,
		"out-rate": true, "out-refused": true, "out-too-large": true, "pool-full": true,
		"rate-limited": true, "removed": true, "second-instance": true, "token-invalid": true,
		"webhook-missing": true, "passed-over": true,
	}
	instanceRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// BridgeRoomStatus is one room's line in a status.
type BridgeRoomStatus struct {
	State  string `json:"state"`
	Last   int64  `json:"last,omitempty"`
	Behind int    `json:"behind,omitempty"`
	// Caught is how many messages the catch-up in progress has applied.
	Caught int `json:"caught,omitempty"`
	// Stuck, on a room catching up, is since when (unix seconds) its
	// catch-up has applied nothing for longer than the bridge waits: the
	// room is named here, and the bridge's own state is not held by it.
	Stuck int64 `json:"stuck,omitempty"`
}

// BridgeNewRoom is a remote channel the policy neither names nor declined:
// made on Discord since the mirror started (9.3). The owner's device adds
// it (AdoptBridgeRoom), by itself when the policy's Auto is "public" and
// the channel is not private.
type BridgeNewRoom struct {
	Remote  string `json:"remote"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // text | announcement | forum
	Private bool   `json:"private,omitempty"`
	// Tags are a forum's tag names, made into its palette here.
	Tags []string `json:"tags,omitempty"`
	// Threads are a few of a forum's thread ids on the remote, so the
	// owner's device can find the forum an import already made for it: the
	// one its imported posts sit under (DISCORD-BRIDGE 15.7).
	Threads []string `json:"threads,omitempty"`
}

// MaxBridgeNewThreads bounds the thread ids a new forum is reported with.
const MaxBridgeNewThreads = 5

// MaxBridgeNewName bounds a new room's name, in runes.
const MaxBridgeNewName = 100

// maxBridgeNewRooms bounds the list in one status.
const maxBridgeNewRooms = 50

// BridgeStatus is the record.
type BridgeStatus struct {
	V        int                         `json:"v"`
	Guild    string                      `json:"guild"`
	Instance string                      `json:"instance"` // 8 random bytes, hex, per start
	At       int64                       `json:"at"`       // unix seconds
	State    string                      `json:"state"`
	Queue    int                         `json:"queue,omitempty"`
	Last     int64                       `json:"last,omitempty"`
	Rooms    map[string]BridgeRoomStatus `json:"rooms,omitempty"`
	Need     []string                    `json:"need,omitempty"`
	New      []BridgeNewRoom             `json:"new,omitempty"`
}

type bridgeStatusRecord struct {
	Status json.RawMessage `json:"status"`
	By     []byte          `json:"by"`
	Sig    []byte          `json:"sig"`
}

// ErrTargetNotHeld: an edit, delete or other action names a message this
// device does not hold in that channel. Receivers would refuse it, so it is
// not sent. The bridge runner takes it as "done": the target was never
// mirrored (it is older than the mirror, was passed over, or was removed on
// Concord's side).
var ErrTargetNotHeld = errors.New("app: that message is not in this channel")

var (
	errStatusShape     = errors.New("app: bridge status failed validation")
	errStatusSig       = errors.New("app: bridge status signature does not verify")
	errStatusNotBridge = errors.New("app: bridge status is not from the guild's bridge")
	errStatusStale     = errors.New("app: bridge status is older than the one held")
)

func validBridgeStatus(st BridgeStatus, guildID string) bool {
	if st.V != bridgeStatusVersion || st.Guild != guildID || !instanceRe.MatchString(st.Instance) {
		return false
	}
	if st.At <= 0 || st.At > maxBridgeTime || !bridgeStates[st.State] {
		return false
	}
	if st.Queue < 0 || st.Queue > 1<<30 || st.Last < 0 || st.Last > maxBridgeTime {
		return false
	}
	if len(st.Rooms) > maxBridgeRooms || len(st.Need) > len(bridgeNeeds) {
		return false
	}
	for ch, r := range st.Rooms {
		if !validEntityID(ch) || !bridgeStates[r.State] || r.Last < 0 || r.Last > maxBridgeTime || r.Behind < 0 || r.Behind > 1<<30 ||
			r.Caught < 0 || r.Caught > 1<<30 || r.Stuck < 0 || r.Stuck > maxBridgeTime || (r.Stuck > 0 && r.State != "catching-up") {
			return false
		}
	}
	if len(st.New) > maxBridgeNewRooms {
		return false
	}
	seenNew := map[string]bool{}
	for _, n := range st.New {
		if !snowflakeRe.MatchString(n.Remote) || seenNew[n.Remote] || (n.Kind != "text" && n.Kind != "announcement" && n.Kind != "forum") {
			return false
		}
		if len(n.Tags) > maxForumTags || (n.Kind != "forum" && len(n.Tags) > 0) {
			return false
		}
		if len(n.Threads) > MaxBridgeNewThreads || (n.Kind != "forum" && len(n.Threads) > 0) {
			return false
		}
		for _, t := range n.Threads {
			if !snowflakeRe.MatchString(t) {
				return false
			}
		}
		for _, t := range n.Tags {
			if t == "" || BridgeTagName(t) != t {
				return false
			}
		}
		if n.Name == "" || utf8.RuneCountInString(n.Name) > MaxBridgeNewName || chronimport.SanitizeName(n.Name) != n.Name {
			return false
		}
		seenNew[n.Remote] = true
	}
	seen := map[string]bool{}
	for _, n := range st.Need {
		if !bridgeNeeds[n] || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

func decodeBridgeStatus(guildID string, raw []byte) (BridgeStatus, []byte, error) {
	var st BridgeStatus
	if len(raw) == 0 || len(raw) > maxBridgeStatusBytes {
		return st, nil, errStatusShape
	}
	var rec bridgeStatusRecord
	if err := json.Unmarshal(raw, &rec); err != nil || len(rec.Status) == 0 {
		return st, nil, errStatusShape
	}
	if err := json.Unmarshal(rec.Status, &st); err != nil || !validBridgeStatus(st, guildID) {
		return BridgeStatus{}, nil, errStatusShape
	}
	if len(rec.By) != ed25519.PublicKeySize || len(rec.Sig) != ed25519.SignatureSize ||
		!identity.Verify(rec.By, append([]byte(bridgeStatusDomain), rec.Status...), rec.Sig) {
		return BridgeStatus{}, nil, errStatusSig
	}
	return st, rec.By, nil
}

// bridgeStatusCache is the newest status per guild, as decoded, with the
// key that signed it.
type bridgeStatusCache struct {
	mu sync.Mutex
	by map[string]heldStatus
}

type heldStatus struct {
	st  BridgeStatus
	key []byte
}

func (c *bridgeStatusCache) put(guildID string, st BridgeStatus, key []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string]heldStatus{}
	}
	c.by[guildID] = heldStatus{st, key}
}

// ingestBridgeStatus takes a status from the meta lane or from this
// bridge's own publish. Only from the bridge the policy names; only newer
// than the one held; never dated far ahead.
func (s *Service) ingestBridgeStatus(guildID string, raw []byte, now time.Time) (bool, error) {
	st, by, err := decodeBridgeStatus(guildID, raw)
	if err != nil {
		return false, err
	}
	if pol := s.bridgePolicyByKey(guildID, by); pol == nil {
		return false, errStatusNotBridge
	}
	if time.Unix(st.At, 0).After(now.Add(bridgeStatusSkew)) {
		return false, errStatusShape
	}
	// A held status dated past now (a clock that ran fast once) is no bar:
	// otherwise the bridge would be silenced until real time caught up
	// with it (review 21, E3).
	held, ok := s.BridgeStatusFor(guildID)
	if ok && st.At <= held.At && !time.Unix(held.At, 0).After(now.Add(bridgeStatusSkew)) {
		return false, errStatusStale
	}
	if err := s.store.SaveBridgeStatus(store.BridgeStatusRow{GuildID: guildID, At: st.At, Raw: raw}); err != nil {
		return false, err
	}
	s.bridgeStatuses.put(guildID, st, by)
	return true, nil
}

// bridgePolicyByKey is the policy whose bridge in force is key: a former
// bridge sends no status that counts.
func (s *Service) bridgePolicyByKey(guildID string, key []byte) *BridgePolicy {
	for net := range bridgeNets {
		if p := s.bridgePolicy(guildID, net); p != nil && bytes.Equal(p.Bridge, key) {
			return p
		}
	}
	return nil
}

// BridgeStatusFor returns the newest status held for a guild, from memory or
// the store, rechecked against the policy in force each time: a status the
// bridge it came from no longer stands behind does not count.
func (s *Service) BridgeStatusFor(guildID string) (BridgeStatus, bool) {
	s.bridgeStatuses.mu.Lock()
	h, ok := s.bridgeStatuses.by[guildID]
	s.bridgeStatuses.mu.Unlock()
	if !ok {
		row, held, err := s.store.BridgeStatus(guildID)
		if err != nil || !held {
			return BridgeStatus{}, false
		}
		if h.st, h.key, err = decodeBridgeStatus(guildID, row.Raw); err != nil {
			return BridgeStatus{}, false
		}
		s.bridgeStatuses.put(guildID, h.st, h.key)
	}
	if s.bridgePolicyByKey(guildID, h.key) == nil {
		return BridgeStatus{}, false
	}
	return h.st, true
}

func (s *Service) applyBridgeStatusMeta(guildID string, m guildMeta) {
	if len(m.BridgeStatus) == 0 {
		return
	}
	ok, err := s.ingestBridgeStatus(guildID, m.BridgeStatus, time.Now())
	if errors.Is(err, errStatusNotBridge) && s.bridgePolicyCount(guildID) == 0 {
		// No policy here yet, so nobody to check the signer against: the
		// policy may simply not have reached this device (a member whose
		// catch-up has not run). Held, not refused for good: the policy's
		// arrival puts it through the ordinary gate again (retryHeldStatus).
		// Only a status dated within its freshness and not ahead of the
		// clock, and per signer only the newest, so a member who signs junk
		// cannot push the bridge's own status out.
		if s.heldStatuses.hold(guildID, m.BridgeStatus, time.Now()) {
			histDiagState.note(histStatusHeld, guildID, "no mirror policy held yet")
		}
		// The policy may have been taken between the refusal and the hold.
		if s.bridgePolicyCount(guildID) > 0 {
			s.retryHeldStatus(guildID)
		}
		return
	}
	if err != nil && !errors.Is(err, errStatusStale) {
		histDiagState.note(histStatusRefused, guildID, statusRefusalReason(err))
	}
	if ok {
		s.emitGuildUpdate()
		go s.autoAdoptBridgeRooms(guildID)
	}
}

// bridgePolicyCount is how many networks' policies are in force for a guild.
func (s *Service) bridgePolicyCount(guildID string) int {
	n := 0
	for net := range bridgeNets {
		if s.bridgePolicy(guildID, net) != nil {
			n++
		}
	}
	return n
}

// retryHeldStatus runs a held status through the ordinary gate again, now
// that a policy has been taken: accepted only if the policy names its signer,
// and only while it is still fresh.
func (s *Service) retryHeldStatus(guildID string) {
	for _, raw := range s.heldStatuses.take(guildID, time.Now()) {
		accepted, err := s.ingestBridgeStatus(guildID, raw, time.Now())
		switch {
		case accepted:
			histDiagState.note(histStatusReapplied, guildID, "its policy arrived")
			s.emitGuildUpdate()
			go s.autoAdoptBridgeRooms(guildID)
		case err != nil && !errors.Is(err, errStatusStale):
			histDiagState.note(histStatusRefused, guildID, statusRefusalReason(err))
		}
	}
}

// statusRefusalReason is the closed list the diagnostics show.
func statusRefusalReason(err error) string {
	switch {
	case errors.Is(err, errStatusNotBridge):
		return "not signed by the bridge the mirror policy names"
	case errors.Is(err, errStatusSig):
		return "signature does not verify"
	case errors.Is(err, errStatusShape):
		return "malformed or dated ahead"
	default:
		return "could not be stored"
	}
}

// heldStatusCache keeps, per guild, the newest status from each of a few
// signers that came before the guild's policy, each only while it is fresh by
// its own date. A status is never trusted here: retryHeldStatus runs each
// through ingestBridgeStatus against the policy in force by then.
type heldStatusCache struct {
	mu sync.Mutex
	by map[string][]heldRaw
}

type heldRaw struct {
	raw []byte
	key string // signer
	at  int64  // the status's own date, unix seconds
}

const (
	// maxHeldStatusGuilds bounds the cache: a device is in a few hundred
	// guilds at most.
	maxHeldStatusGuilds = 512
	// maxHeldSigners is how many signers' statuses one guild holds: the
	// bridge's among a few members' junk. Past it the oldest goes.
	maxHeldSigners = 4
)

func heldFresh(at int64, now time.Time) bool {
	t := time.Unix(at, 0)
	return !t.After(now.Add(bridgeStatusSkew)) && now.Sub(t) <= BridgeStatusFresh
}

// hold keeps raw if it decodes, verifies under its own key and is fresh, and
// is the newest held from its signer. Reports whether a new signer was held.
func (c *heldStatusCache) hold(guildID string, raw []byte, now time.Time) bool {
	st, key, err := decodeBridgeStatus(guildID, raw)
	if err != nil || !heldFresh(st.At, now) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string][]heldRaw{}
	}
	for id, hs := range c.by {
		kept := hs[:0]
		for _, h := range hs {
			if heldFresh(h.at, now) {
				kept = append(kept, h)
			}
		}
		if len(kept) == 0 {
			delete(c.by, id)
		} else {
			c.by[id] = kept
		}
	}
	hs, ok := c.by[guildID]
	if !ok && len(c.by) >= maxHeldStatusGuilds {
		return false
	}
	k := string(key)
	for i, h := range hs {
		if h.key == k {
			if st.At > h.at {
				hs[i] = heldRaw{raw: append([]byte(nil), raw...), key: k, at: st.At}
			}
			return false
		}
	}
	if len(hs) >= maxHeldSigners {
		oldest := 0
		for i, h := range hs {
			if h.at < hs[oldest].at {
				oldest = i
			}
		}
		hs = append(hs[:oldest], hs[oldest+1:]...)
	}
	c.by[guildID] = append(hs, heldRaw{raw: append([]byte(nil), raw...), key: k, at: st.At})
	return true
}

// take hands back every fresh held status of a guild, oldest first, and
// forgets them.
func (c *heldStatusCache) take(guildID string, now time.Time) [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	hs := c.by[guildID]
	delete(c.by, guildID)
	sort.Slice(hs, func(i, j int) bool { return hs[i].at < hs[j].at })
	var out [][]byte
	for _, h := range hs {
		if heldFresh(h.at, now) {
			out = append(out, h.raw)
		}
	}
	return out
}

func (c *heldStatusCache) has(guildID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for _, h := range c.by[guildID] {
		if heldFresh(h.at, now) {
			return true
		}
	}
	return false
}

// PublishBridgeStatus signs and sends this bridge's status. Only the
// guild's bridge may.
func (s *Service) PublishBridgeStatus(st BridgeStatus) error {
	if s.bridgePolicyByKey(st.Guild, s.PublicKey()) == nil {
		return fmt.Errorf("app: this account is not the guild's bridge")
	}
	st.V = bridgeStatusVersion
	if !validBridgeStatus(st, st.Guild) {
		return errStatusShape
	}
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(bridgeStatusRecord{Status: body, By: s.PublicKey(), Sig: s.id.Sign(append([]byte(bridgeStatusDomain), body...))})
	if err != nil {
		return err
	}
	if len(raw) > maxBridgeStatusBytes {
		return errStatusShape
	}
	if _, err := s.ingestBridgeStatus(st.Guild, raw, time.Now()); err != nil {
		return err
	}
	s.mu.RLock()
	g, tracked := s.guilds[st.Guild]
	s.mu.RUnlock()
	if tracked {
		s.publishMeta(g.GroupID, guildMeta{Type: "bridge_status", BridgeStatus: raw})
	}
	return nil
}

// MirrorPolicy is the policy in force for this account as a guild's bridge,
// whole: the runner needs the Discord server id the member view leaves out.
// nil when this account is not the bridge it names.
func (s *Service) MirrorPolicy(guildID, net string) *BridgePolicy {
	p := s.bridgePolicy(guildID, net)
	if p == nil || !bytes.Equal(p.Bridge, s.PublicKey()) {
		return nil
	}
	cp := *p
	cp.Rooms = append([]BridgeRoom(nil), p.Rooms...)
	cp.Former = append([]FormerBridge(nil), p.Former...)
	return &cp
}

// OnceMessageID is the id SendMessageOnce and SendMirrored give the message
// for sendID in channelID, from this account: the runner names a reply's
// target, or the message an edit or delete is for, without a lookup (4.2).
func (s *Service) OnceMessageID(channelID, sendID string) (string, error) {
	if sendID == "" || len(sendID) > 128 {
		return "", fmt.Errorf("app: bad send id")
	}
	key, err := s.sendOnceSecret()
	if err != nil {
		return "", err
	}
	return onceMessageID(key, s.PublicKey(), channelID, sendID), nil
}

// MirrorState is the part of the store the bridge runner keeps its own
// state in: its secrets, cursors and sent rows (store/bridge.go), and
// nothing else of the account's.
type MirrorState interface {
	MirrorSecret(name string) ([]byte, bool, error)
	SetMirrorSecret(name string, v []byte) error
	MirrorCursor(guild, net, room string) (string, error)
	SetMirrorCursor(guild, net, room, cursor string) error
	MirrorSent(guild, net, mid string) (store.MirrorSentRow, bool, error)
	MirrorCommit(r store.MirrorSentRow, cursor string) error
	MirrorSentInRoom(guild, net, room, after, upto string) ([]store.MirrorSentRow, error)
	PruneMirrorSent(cutoff int64) error
	AddMirrorSkipped(k store.MirrorSkip) error
	MirrorSkipped(guild string) ([]store.MirrorSkip, error)
	AddMirrorBytes(guild, day, author string, n int64) error
	MirrorBytes(guild, day, author string) (total, mine int64, err error)
	MirrorState(guild, net, mid string) (store.MirrorStateRow, bool, error)
	SetMirrorState(r store.MirrorStateRow) error
	MirrorPinnedInRoom(guild, net, room string) ([]string, error)
	PruneMirrorState(cutoff int64) error
}

// BridgeState is the bridge runner's state, in this account's sealed store.
// Only the bridge process calls it.
func (s *Service) BridgeState() MirrorState { return s.store }
