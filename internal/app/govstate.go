package app

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"

	"github.com/ZahakJ/concord/internal/identity"
)

// govstate.go is the pure (I/O-free) core of guild governance: the permission
// model, named roles, the signed-operation format, and the deterministic replay
// that folds a log of ops into a GuildState. Keeping it pure makes the
// security-critical rules — who may define/assign roles, who may ban, and the
// anti-escalation guarantees — exhaustively unit-testable without networks.
//
// Trust anchor: the guild owner implicitly holds every permission and outranks
// every role. Everyone else's power comes from named roles the owner (or a
// delegate holding ManageRoles) defines and assigns. guild.OwnerID stays the
// immutable FOUNDING key and replay seed; the CURRENT owner is computed by
// replay — a valid transfer_owner chain (each link signed by the then-current
// owner) moves it without touching MLS membership at all.

// Permission is a capability bit. Each maps to a concrete action in the P2P
// system, so a role grants exactly the powers it names — not a blanket "mod".
type Permission uint32

const (
	// PermManageMembers: invite, kick, ban. This is the bit the MLS committer
	// gate consults — a holder's membership commits are accepted by honest peers.
	PermManageMembers Permission = 1 << iota
	// PermManageMessages: delete anyone's messages and pin/unpin (moderation).
	PermManageMessages
	// PermManageChannels: create, rename, move, delete channels and categories.
	PermManageChannels
	// PermManageGuild: rename the guild and manage custom emoji.
	PermManageGuild
	// PermManageRoles: define, edit, delete, and assign roles (bounded by rank).
	PermManageRoles
	// PermMuteMembers: mute/time-out a member (advisory — honest clients drop a
	// muted member's messages until it lifts).
	PermMuteMembers
	// PermSyncHost: a designated always-on history-sync/relay host for the guild,
	// preferred as a re-add and backfill source.
	PermSyncHost
)

const permAll = PermManageMembers | PermManageMessages | PermManageChannels |
	PermManageGuild | PermManageRoles | PermMuteMembers | PermSyncHost

// Has reports whether the bitmask includes every bit of p.
func (perm Permission) Has(p Permission) bool { return perm&p == p }

// Role is a named, colored bundle of permissions with a hierarchy position
// (higher = more senior). A member may hold several; effective permission is
// the union.
type Role struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Color    string     `json:"color"`
	Perms    Permission `json:"perms"`
	Position int        `json:"position"`
}

// govOp is one signed governance mutation. Ops form a per-guild log; replaying
// them in canonical order yields the GuildState. The signature covers every
// field except Sig, binding the op to its author's account key.
type govOp struct {
	Seq    uint64 `json:"seq"`
	Signer []byte `json:"signer"` // author's Ed25519 account public key
	// Type discriminates the op. Two families:
	//   ENFORCING — role_upsert | role_delete | role_assign | ban | unban |
	//     mute | unmute | remove_member | readmit | transfer_owner | set_heir |
	//     claim_heir | slow_mode | retention | door
	//   AUDIT-ONLY — channel_create | channel_rename | channel_delete |
	//     channel_move | channel_topic | channel_view | channel_type | channel_position |
	//     channel_links | forum_tags | forum_banner | post_meta |
	//     category_create | category_rename | category_delete |
	//     guild_rename | emoji_add | emoji_remove | link_add | link_remove |
	//     persona_hold | persona_open | persona_offer | persona_mode
	// An audit-only op records that an authorized member did something whose
	// EFFECT travels on the guild-meta lane; replay checks the authority and
	// changes no state. It exists so the moderation log can answer "who deleted
	// #introductions", which is the first question asked after a bad night.
	//
	// Adding a new TYPE is safe on the wire: a build that does not know it folds
	// it to nothing (see the default arm) and still relays it byte-for-byte.
	// Adding a new FIELD is not — govOpsFor re-marshals from this struct, so an
	// older peer relaying a newer op would strip the field and break its
	// signature for everyone downstream. Every type below reuses fields that
	// already exist.
	Type string `json:"type"`

	// role_upsert
	RoleID   string `json:"roleId,omitempty"`
	Name     string `json:"name,omitempty"`
	Color    string `json:"color,omitempty"`
	Perms    uint32 `json:"perms,omitempty"`
	Position int    `json:"position,omitempty"`

	// role_assign (Add=false removes) — Target is a member fingerprint;
	// ban/unban/mute/unmute/remove_member/readmit also use Target,
	// transfer_owner names the NEW owner's account fingerprint in it, and
	// set_heir names the designated heir (empty = revoke the designation).
	Target string `json:"target,omitempty"`
	Add    bool   `json:"add,omitempty"`
	Until  int64  `json:"until,omitempty"` // mute: muted-until (unix seconds)

	// slow_mode — per-channel posting interval. Seconds <= 0 turns it off.
	// The channel_* audit ops name their channel here, and carry its name (the
	// one AFTER the change, for a rename) in Name; the category_* ops name
	// their CATEGORY here for the same reason — reusing a field that already
	// exists is the only wire-safe way to add a type.
	ChannelID string `json:"channelId,omitempty"`
	Seconds   int64  `json:"seconds,omitempty"`

	Time int64  `json:"t"`   // author wall-clock (unix nanos), ordering tiebreak
	Sig  []byte `json:"sig"` // signature over the op with Sig zeroed
}

func (o govOp) signingBytes() []byte {
	o.Sig = nil
	b, _ := json.Marshal(o)
	return b
}

func (o govOp) hash() string {
	sum := sha256.Sum256(o.signingBytes())
	return hex.EncodeToString(sum[:])
}

func (o govOp) verifySig() bool {
	if len(o.Signer) != ed25519.PublicKeySize || len(o.Sig) != ed25519.SignatureSize {
		return false
	}
	return identity.Verify(o.Signer, o.signingBytes(), o.Sig)
}

func (o govOp) signerFpr() string { return identity.FingerprintOf(o.Signer) }

// GuildState is the folded result of replaying a guild's governance log.
type GuildState struct {
	Roles       map[string]Role     // roleID -> role definition
	MemberRoles map[string][]string // fingerprint -> assigned role IDs
	Banned      map[string]bool     // barred fingerprints
	// Removed is the KICK TOMBSTONE: fingerprints a moderator threw out, who
	// have not been let back in. It is what makes a kick a fact about the guild
	// rather than a fact about one epoch.
	//
	// Without it a kick undid itself. The MLS Remove commit is real, but the
	// member it evicts cannot APPLY that commit (the key schedule needs the leaf
	// it just blanked), so their client sees a guild it can no longer read,
	// concludes it is stranded, and asks an authorized committer to re-add it —
	// the same request a first-time joiner makes, down the same door. The only
	// thing that door consulted was the banlist, which a kick does not write. So
	// the guild re-admitted them within one heal beat, their next message
	// decrypted because they really were a member again, and the member list
	// showed them back with their roles intact. It looked exactly like the
	// roster being rebuilt from whoever was talking. It was not: the roster is
	// the MLS tree and nothing reads a sender into it. The tree had genuinely
	// taken them back.
	Removed  map[string]bool
	Muted    map[string]int64 // fingerprint -> muted-until (unix seconds)
	SlowMode map[string]int64 // channelID -> seconds between posts (absent = off)
	// Retention: how long messages are kept, in seconds. The "" key is the
	// guild-wide policy; a channelID key overrides it for that channel.
	// Absent = keep forever. Enforcement is local and advisory, like mutes and
	// slow mode: each honest client prunes its own copy, and no client can
	// reach into anyone else's. The UI has to say so.
	Retention map[string]int64
	// Door is who may come in (PERSONAL-INVITES 2.9): "" for anyone holding
	// an invite code, doorInvited for seated accounts and verified personal
	// redemptions only. Only the owner sets it. A build that does not know it
	// does not apply it; what keeps such a build from admitting anyone is the
	// precondition SetGuildDoor enforces (door.go).
	Door string
	// ChanAccess is each restricted channel's access record (chanaccess.go);
	// a channel with no entry is open. Bots is the moderator-set bot mark.
	// Both are folded only from ops bound to this guild (guildID).
	ChanAccess map[string]ChanACL
	Bots       map[string]bool
	// BotDecided holds every account a bot_mark op has named, either way: a
	// moderator's decision, which a bot's own declaration never overrides.
	BotDecided map[string]bool
	// BotOwners: a marked bot -> the owner who marked it as their own bot
	// (the op's Name was the signer's own fingerprint). What draws "Bot ·
	// <owner>" (agentlink.go). It never outlives the mark or the reign.
	BotOwners map[string]string
	// ThreadBinds: thread channel id -> the parents signed thread_bind ops
	// tie it to (chanaccess.go). A thread may be read only by who may read
	// every parent it has, by record or by binding.
	ThreadBinds map[string][]threadBind
	// Held are access records the fold does not count but will not let go
	// open (review O1, L2): a record from an earlier owner's reign that the
	// current owner has not re-signed, or, while the owner is unverified, any
	// channel an access op names. A held channel is restricted and only the
	// current owner reads it. HeldBots are an earlier reign's bot decisions
	// (account -> marked), kept for the new owner to re-sign: a held mark
	// still counts as a bot, a held unmark is no decision.
	Held     map[string]ChanACL
	HeldBots map[string]bool
	// BotAccess is the guild's bot_access record of this reign (botaccess.go),
	// nil with none; BotAccessVer the version its op carried. HeldBotAccess
	// is an earlier reign's record the current owner has not signed again,
	// or, while the owner is unverified or disputed and the log names a
	// record, a deny with no grants. While a record is held and none of this
	// reign is folded, no bot passes the gate (BOT-ACCESS.md §3.3 rule 4).
	// Records are never mutated after parse, so copies share them.
	BotAccess        *BotAccessRec
	BotAccessVer     int64
	HeldBotAccess    *BotAccessRec
	heldBotAccessVer int64
	// handovers are the transfer_owner and claim_heir ops the fold applied,
	// in order, each with the owner it dethroned: what the service pins on
	// first sight (review O2).
	handovers []handover
	// accessOff refuses every access op: a guild whose owner is not pinned
	// by its group id (review L1).
	accessOff bool
	// accessDisputed: this device refused a rewrite of the ownership chain
	// and the user has not resolved it (review G1). Access is held as while
	// the owner is unverified: every named channel closed, to everyone.
	accessDisputed bool
	// guildID is the guild this log belongs to, set by the replay entry point.
	// The channel-access ops carry it and are refused when it does not match,
	// or when the fold was not told (replayGuildOps without a guild).
	guildID string
	// owner is the CURRENT owner's account fingerprint as computed by replay:
	// the founding owner unless a valid transfer_owner chain moved it.
	// Unexported because it is derived — Owner() is the read, and every
	// authority decision must consult it rather than guild.OwnerID.
	owner string
	// heir is the fingerprint the current owner pre-authorized to claim
	// ownership ("" = none). Derived like owner: only a set_heir signed by the
	// then-current owner records it, and it is consumed by a successful
	// claim_heir or cleared by any ownership change.
	heir string
}

// Owner is the guild's EFFECTIVE owner fingerprint after replaying the log
// (empty only for a zero GuildState that never saw a replay).
func (st GuildState) Owner() string { return st.owner }

// Heir is the fingerprint the current owner named as their successor
// ("" = none). The heir may claim ownership AT ANY TIME — see set_heir in
// replayGuildOps for why this is deliberately not a liveness-gated switch.
func (st GuildState) Heir() string { return st.heir }

func newGuildState() GuildState {
	return GuildState{
		Roles:       map[string]Role{},
		MemberRoles: map[string][]string{},
		Banned:      map[string]bool{},
		Removed:     map[string]bool{},
		Muted:       map[string]int64{},
		SlowMode:    map[string]int64{},
		Retention:   map[string]int64{},
		ChanAccess:  map[string]ChanACL{},
		Bots:        map[string]bool{},
		BotDecided:  map[string]bool{},
		BotOwners:   map[string]string{},
		ThreadBinds: map[string][]threadBind{},
		Held:        map[string]ChanACL{},
		HeldBots:    map[string]bool{},
	}
}

// permsOf returns a member's effective permission bitmask (union of its roles).
// The owner implicitly holds everything.
func (st GuildState) permsOf(ownerFpr, fpr string) Permission {
	if fpr == ownerFpr {
		return permAll
	}
	var p Permission
	for _, rid := range st.MemberRoles[fpr] {
		if r, ok := st.Roles[rid]; ok {
			p |= r.Perms
		}
	}
	return p
}

// Can reports whether the member holds every bit of need. Owner always passes.
func (st GuildState) Can(ownerFpr, fpr string, need Permission) bool {
	return st.permsOf(ownerFpr, fpr).Has(need)
}

// topPosition is the highest role position a member holds (its rank in the
// hierarchy). The owner outranks everyone; a member with no roles is below all.
func (st GuildState) topPosition(ownerFpr, fpr string) int {
	if fpr == ownerFpr {
		return math.MaxInt
	}
	top := -1
	for _, rid := range st.MemberRoles[fpr] {
		if r, ok := st.Roles[rid]; ok && r.Position > top {
			top = r.Position
		}
	}
	return top
}

// canonicalOps sorts a log into the deterministic replay order every peer agrees
// on: by Seq, then Time, then op hash. Sorting (not trusting arrival order)
// means peers that received ops differently still fold to the same state.
func canonicalOps(ops []govOp) []govOp {
	out := append([]govOp(nil), ops...)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		if a.Time != b.Time {
			return a.Time < b.Time
		}
		return a.hash() < b.hash()
	})
	return out
}

// replayGuildOps folds a governance log into a GuildState, enforcing at each step
// that the op's signer is authorized AND cannot escalate beyond its own rank:
//   - role_upsert: signer needs ManageRoles (or is owner); the new role's perms
//     must be a subset of the signer's own, and its position strictly below the
//     signer's rank (owner exempt). Editing a role above your rank is refused.
//   - role_delete: ManageRoles (or owner); the role must be below your rank.
//   - role_assign: ManageRoles (or owner); the role must be below your rank;
//     only the OWNER may assign a role to the owner. Note what this
//     combination forbids: a member holding ManageRoles cannot escalate — any
//     role they mint is capped at their own permissions (role_upsert) and any
//     role they assign must rank below them, so "make myself admin" is
//     impossible unless you already are one.
//   - ban/unban: ManageMembers (or owner); the owner cannot be banned; a ban
//     strips the member's roles.
//   - transfer_owner: only the THEN-current owner's signature moves ownership,
//     evaluated in canonical order so every peer agrees on the chain A→B→C and
//     a stale op the dethroned founder signs afterwards is dead on arrival.
//   - set_heir / claim_heir: the involuntary-succession pair. Only the
//     then-current owner names (or, with an empty Target, revokes) an heir;
//     only the named heir's own signature converts the designation into
//     ownership, via the same cur machinery as transfer_owner. Any ownership
//     change voids the designation.
//
// "Owner" everywhere below means the CURRENT owner (cur): it starts at the
// founding key and each valid transfer_owner re-anchors every later op's
// authority check — including who is ban/mute-immune — at the new owner.
//
// Invalidly-signed or unauthorized ops are skipped, not fatal (the log is
// gossiped; a peer may see a stray or malicious op).
func replayGuildOps(owner []byte, ops []govOp) GuildState {
	st, _ := replayGuildOpsRecording(owner, ops, false)
	return st
}

// replayGuildOpsWith is replayGuildOps with the signature check supplied, so a
// caller that folds the same log over and over can remember what it already
// verified (govSigCache). The check itself is never skipped.
func replayGuildOpsWith(owner []byte, ops []govOp, verify func(govOp) bool) GuildState {
	st, _ := replayGuildOpsVerifying(owner, ops, false, verify)
	return st
}

// opVerdict is what the replay decided about one op. It exists because the
// moderation log has to be able to say "this was signed by someone who was not
// allowed to do it, and nothing happened" — a screen whose whole claim is that
// you can check the record yourself must not print a ban that never took.
type opVerdict struct {
	Verified bool // the Ed25519 signature checks out against the signer's key
	Applied  bool // the op was authorized at its point in the order and changed state
}

// replayGuildOpsRecording is replayGuildOps with the verdicts kept. Recording is
// opt-in because the plain replay runs on every ingest and every rebuild, and a
// map allocation per fold is a cost the hot path should not pay for a screen
// almost nobody has open.
func replayGuildOpsRecording(owner []byte, ops []govOp, record bool) (GuildState, map[string]opVerdict) {
	return replayGuildOpsVerifying(owner, ops, record, govOp.verifySig)
}

func replayGuildOpsVerifying(owner []byte, ops []govOp, record bool, verify func(govOp) bool) (GuildState, map[string]opVerdict) {
	return replayGuildOpsIn("", owner, ops, record, verify)
}

// replayGuildOpsIn is the replay with the guild named, which the ops bound to
// a guild (channel_access, bot_mark) need. Every service-level fold goes
// through here; the guild-less forms above remain for tests of the older ops.
func replayGuildOpsIn(guildID string, owner []byte, ops []govOp, record bool, verify func(govOp) bool) (GuildState, map[string]opVerdict) {
	return replayGuildFold(guildID, true, owner, ops, record, verify)
}

// replayGuildFold is replayGuildOpsIn with channel access switched off for a
// guild whose owner its group id does not pin (review L1).
func replayGuildFold(guildID string, access bool, owner []byte, ops []govOp, record bool, verify func(govOp) bool) (GuildState, map[string]opVerdict) {
	cur := identity.FingerprintOf(owner)
	st := newGuildState()
	st.guildID = guildID
	st.accessOff = !access
	var verdicts map[string]opVerdict
	if record {
		verdicts = make(map[string]opVerdict, len(ops))
	}
	for _, o := range canonicalOps(ops) {
		if !verify(o) {
			if record {
				verdicts[o.hash()] = opVerdict{}
			}
			continue
		}
		applied := st.applyGovOp(&cur, o)
		if record {
			verdicts[o.hash()] = opVerdict{Verified: true, Applied: applied}
		}
	}
	st.owner = cur
	if len(owner) == 0 && access {
		st.holdNamedChannels(ops, verify)
	}
	return st, verdicts
}

// applyGovOp folds one verified op into the state, returning whether it was
// authorized and actually changed anything. Every refusal is a `return false`
// so the caller can record it; an op type this build does not know is a refusal
// too, which is the fail-closed reading of a field a stranger chose.
//
// cur is a pointer because ownership moves inside the fold: transfer_owner and
// claim_heir re-anchor every later op's authority check, and they have to do it
// in the same variable the loop reads.
func (st *GuildState) applyGovOp(curp *string, o govOp) bool {
	cur := *curp
	signer := o.signerFpr()
	isOwner := signer == cur
	if !st.bindingOK(o) {
		return false
	}

	switch o.Type {
	case "role_upsert":
		if o.RoleID == "" {
			return false
		}
		if !isOwner && !st.Can(cur, signer, PermManageRoles) {
			return false
		}
		newPerms := Permission(o.Perms) & permAll
		if !isOwner {
			// Can't mint a role more powerful than yourself.
			if !st.permsOf(cur, signer).Has(newPerms) {
				return false
			}
			// Can't create/move a role at or above your own rank.
			if o.Position >= st.topPosition(cur, signer) {
				return false
			}
			// Can't edit an existing role that outranks you.
			if existing, ok := st.Roles[o.RoleID]; ok && existing.Position >= st.topPosition(cur, signer) {
				return false
			}
		}
		st.Roles[o.RoleID] = Role{
			ID: o.RoleID, Name: o.Name, Color: o.Color, Perms: newPerms, Position: o.Position,
		}
	case "role_delete":
		r, ok := st.Roles[o.RoleID]
		if !ok {
			return false
		}
		if !isOwner {
			if !st.Can(cur, signer, PermManageRoles) || r.Position >= st.topPosition(cur, signer) {
				return false
			}
		}
		delete(st.Roles, o.RoleID)
		for fpr := range st.MemberRoles {
			st.MemberRoles[fpr] = removeStr(st.MemberRoles[fpr], o.RoleID)
		}
	case "role_assign":
		r, ok := st.Roles[o.RoleID]
		// Nobody but the owner may hand roles TO the owner — that keeps a
		// moderator from decorating (or re-ranking) them. The owner giving
		// THEMSELVES a role is fine and is how they take the Admin badge;
		// it grants nothing they don't already have.
		if !ok || o.Target == "" || (o.Target == cur && !isOwner) {
			return false
		}
		if !isOwner {
			// Need ManageRoles, and the role must be below your own rank.
			if !st.Can(cur, signer, PermManageRoles) || r.Position >= st.topPosition(cur, signer) {
				return false
			}
		}
		if o.Add {
			if !containsStr(st.MemberRoles[o.Target], o.RoleID) {
				st.MemberRoles[o.Target] = append(st.MemberRoles[o.Target], o.RoleID)
			}
		} else {
			st.MemberRoles[o.Target] = removeStr(st.MemberRoles[o.Target], o.RoleID)
		}
	case "ban":
		if !isOwner && !st.Can(cur, signer, PermManageMembers) {
			return false
		}
		if o.Target == cur || o.Target == "" {
			return false
		}
		st.Banned[o.Target] = true
		st.Removed[o.Target] = true      // a ban is a removal that also bars return
		delete(st.MemberRoles, o.Target) // a banned member forfeits its roles
	case "unban":
		if !isOwner && !st.Can(cur, signer, PermManageMembers) {
			return false
		}
		// Lifting a ban lifts the removal with it. That is what the word means
		// to the person clicking it, and the alternative — someone still locked
		// out after being unbanned, by a tombstone with no visible lever — is a
		// trap. A moderator who wants them out but not barred can kick again.
		delete(st.Banned, o.Target)
		delete(st.Removed, o.Target)
	case "remove_member":
		// The kick. It removes nothing by itself — the MLS Remove commit does
		// that — but it is the record that the removal was DECIDED, and it is
		// what every peer's admission gate consults so the decision outlives the
		// epoch it was made in.
		if !isOwner && !st.Can(cur, signer, PermManageMembers) {
			return false
		}
		if o.Target == cur || o.Target == "" {
			return false // the owner cannot be removed
		}
		st.Removed[o.Target] = true
	case "readmit":
		// Deliberately letting a kicked member back. Same authority as the kick,
		// so whoever could throw them out can bring them back; it does not lift
		// a BAN, which is a separate and louder decision.
		if !isOwner && !st.Can(cur, signer, PermManageMembers) {
			return false
		}
		if o.Target == "" || st.Banned[o.Target] {
			return false
		}
		delete(st.Removed, o.Target)
	case "mute":
		if !isOwner && !st.Can(cur, signer, PermMuteMembers) {
			return false
		}
		if o.Target == cur || o.Target == "" {
			return false // the owner can't be muted
		}
		st.Muted[o.Target] = o.Until
	case "unmute":
		if !isOwner && !st.Can(cur, signer, PermMuteMembers) {
			return false
		}
		delete(st.Muted, o.Target)
	case "slow_mode":
		// A channel setting, so it rides manage-channels. The clamp is part
		// of the REPLAY (not just the issuing UI) so every honest client
		// derives the identical state from a hand-crafted op too.
		if !isOwner && !st.Can(cur, signer, PermManageChannels) {
			return false
		}
		if o.ChannelID == "" {
			return false
		}
		if o.Seconds <= 0 {
			delete(st.SlowMode, o.ChannelID)
		} else if o.Seconds > 21600 {
			st.SlowMode[o.ChannelID] = 21600 // 6h, the ceiling the UI offers
		} else {
			st.SlowMode[o.ChannelID] = o.Seconds
		}
	case "retention":
		// Deleting everyone's history is not a channel tweak, so it rides
		// manage-guild rather than manage-channels. Empty ChannelID is the
		// guild-wide policy; a channel id overrides it for that channel.
		if !isOwner && !st.Can(cur, signer, PermManageGuild) {
			return false
		}
		// Clamped in REPLAY, not just at the point of issue, so a
		// hand-crafted op folds to the same state on every honest client.
		// The floor is an hour: this is housekeeping for old messages, and
		// a policy of seconds would be a foot-gun that eats a conversation
		// as fast as it is typed. Ephemeral-by-design already exists
		// elsewhere as moments.
		switch {
		case o.Seconds <= 0:
			delete(st.Retention, o.ChannelID)
		case o.Seconds < 3600:
			st.Retention[o.ChannelID] = 3600
		case o.Seconds > 31536000:
			st.Retention[o.ChannelID] = 31536000 // a year
		default:
			st.Retention[o.ChannelID] = o.Seconds
		}
	case "door":
		// The owner's alone, and bound to this guild: an op the owner signed
		// for another of his guilds must not shut or open this one.
		if !isOwner || st.guildID == "" || o.Color != guildBinding(st.guildID) {
			return false
		}
		switch o.Name {
		case "":
			if st.Door == "" {
				return false
			}
			st.Door = ""
		case doorInvited:
			if st.Door == doorInvited {
				return false
			}
			st.Door = doorInvited
		default:
			return false
		}
	case "transfer_owner":
		// Only the reigning owner abdicates — nobody else's signature moves
		// the crown, no matter how the op reached us. Transfer-to-self is a
		// no-op, not a state change. (Membership of the target is enforced
		// receive-side at ingest, because MLS membership is a moving fact
		// while this replay must stay a pure function of the log.)
		//
		// A ban on the target does NOT veto the handover, and that is
		// deliberate: the owner outranks every ban and cannot be removed,
		// so "banned owner" is not a state this system can be in. Letting a
		// ban block a transfer also handed an attacker a lever — a ban
		// folded in ahead of the transfer made the transfer skip, leaving
		// the outgoing owner in place. Naming someone owner readmits them.
		if !isOwner || o.Target == "" || o.Target == cur {
			return false
		}
		delete(st.Banned, o.Target)
		delete(st.Removed, o.Target)
		*curp = o.Target
		// A handover voids any standing heir designation: it was the OLD
		// owner's trust decision, and the new owner names their own.
		st.heir = ""
		// And it opens the door (door.go): the door's precondition was
		// checked against the old owner's devices, never the new owner's.
		// The new owner shuts it again from his own client.
		st.Door = ""
		st.cutReign(o, cur)
	case "set_heir":
		// Only the reigning owner pre-authorizes a successor (or revokes
		// the designation with an empty Target). This is the involuntary-
		// succession primitive: the resulting claim is valid WHENEVER the
		// heir uses it, not merely "if the owner goes quiet" — wall-clock
		// liveness is not a fact partitioned peers can agree on, and a
		// liveness gate could crown two owners on two sides of a partition.
		// So the heir holds a permanent, revocable break-glass, and the UI
		// says exactly that at designation time.
		if !isOwner || o.Target == cur || st.Banned[o.Target] {
			return false // self-heir is meaningless; a banned fpr can't inherit
		}
		st.heir = o.Target
	case "claim_heir":
		// The heir cashes the owner's standing authorization: ownership
		// moves through the SAME cur machinery as transfer_owner, so there
		// is exactly one notion of "current owner" for every later rule.
		// Only a signature from the fingerprint the live designation names
		// counts, and a since-banned heir cannot claim. The designation is
		// consumed — the new owner names their own heir.
		//
		// The ban veto STAYS here, unlike transfer_owner: "named an heir,
		// then banned them" is an in-order revocation by the same owner and
		// blocking the claim is the honest reading of it. The fold cannot
		// tell that revocation from the dethroned owner signing the same ban
		// AFTER the claim and dating it before (Seq and Time are his to
		// pick). That is stopped outside the fold, on a device that has
		// pinned the claim: the pin names the owner it dethroned, and that
		// account's authority ops dated before it are refused at ingest, by
		// the live path and by sync alike (rewritesPinLocked). A device that
		// has not pinned the claim yet (not caught up, or the ban reached it
		// first) still folds the ban and keeps the old owner; see
		// docs/DESIGN.md for that split.
		if st.heir == "" || signer != st.heir || st.Banned[signer] {
			return false
		}
		*curp = signer
		st.heir = ""
		st.Door = "" // as for transfer_owner
		st.cutReign(o, cur)
	case "category_create", "category_rename", "category_delete":
		// AUDIT ONLY, and the same shape as the channel ops below: the category
		// travels on the guild-meta lane, this records who decided it. It names
		// the category in ChannelID — an EXISTING field, deliberately, because a
		// new one would be stripped by any older peer relaying the op and would
		// break the signature for everyone downstream (see the note on Type).
		if !isOwner && !st.Can(cur, signer, PermManageChannels) {
			return false
		}
		// Nor from a signer the log has kicked or banned, as the channel arm
		// below: settle reads category_delete's verdict (channelname.go).
		if !isOwner && (st.Removed[signer] || st.Banned[signer]) {
			return false
		}
		if o.ChannelID == "" {
			return false
		}
	case "channel_create", "channel_rename", "channel_delete", "channel_move", "channel_topic", "channel_view", "channel_type",
		"channel_position", "channel_links", "forum_tags", "forum_banner":
		// AUDIT ONLY. The channel itself is created, renamed, moved and deleted
		// over the guild-meta lane, and that stays true — this op does not
		// duplicate the effect, it records the decision. What replay contributes
		// is the verdict: whether the person who signed it held manage-channels
		// AT THAT POINT IN THE LOG, which is the only thing that makes the row
		// worth reading later.
		if !isOwner && !st.Can(cur, signer, PermManageChannels) {
			return false
		}
		// Nor from someone the log has put out of the guild: a kick leaves
		// roles in place, and the meta lane already refuses a removed actor
		// (memberHasPerm). Settle reads these verdicts (channelname.go), so
		// without this a kicked moderator's op still renamed or converted.
		if !isOwner && (st.Removed[signer] || st.Banned[signer]) {
			return false
		}
		if o.ChannelID == "" {
			return false
		}
	case "guild_rename", "emoji_add", "emoji_remove":
		// Audit only, same shape, manage-guild instead. Name carries the new
		// guild name, or the emoji's short name.
		if !isOwner && !st.Can(cur, signer, PermManageGuild) {
			return false
		}
		// Nor from a signer the log has kicked or banned: the guild's name
		// settles from guild_rename's verdict (loggedGuildName).
		if !isOwner && (st.Removed[signer] || st.Banned[signer]) {
			return false
		}
		if o.Name == "" {
			return false
		}
	case "post_meta":
		// Audit only: a forum post's tags, or its pinned, solved or locked
		// mark (forum.go). Name says which, Add the mark's value. Pinning and
		// locking are Manage Messages; tags and the answered mark are also
		// the post's author's, and an author's op says so by naming the
		// signer in Target. Replay cannot read who wrote a post (that is a
		// message, not the log), so it checks only that the claim is the
		// signer's own; settle checks it against the post (loggedPosts).
		if !isOwner && (st.Removed[signer] || st.Banned[signer]) {
			return false
		}
		if o.ChannelID == "" {
			return false
		}
		field, _ := postMetaField(o.Name)
		switch field {
		case "pinned", "locked":
			if o.Target != "" {
				return false
			}
		case "tags", "solved":
		default:
			return false
		}
		if o.Target != "" {
			if o.Target != signer {
				return false
			}
		} else if !isOwner && !st.Can(cur, signer, PermManageMessages) {
			return false
		}
	case "link_add", "link_remove":
		// Audit only (MIGRATION-DISCORD 2.10): the owner linked or unlinked a
		// member to an archived author. The link itself travels in the
		// owner's signed table; this records the decision for the log.
		// Target is the member's fingerprint, Name the persona's name.
		if !isOwner {
			return false
		}
		if !fprRe.MatchString(o.Target) || o.Name == "" {
			return false
		}
	case "persona_hold", "persona_open", "persona_offer":
		// Audit only (MIGRATION-DISCORD 2.18): the owner held back, released
		// or reserved a name of the history. The register itself travels in
		// the owner's signed link table; RoleID is the name's pid and Name
		// its name. persona_offer names no addressee.
		if !isOwner {
			return false
		}
		if !pidRe.MatchString(o.RoleID) || o.Name == "" || o.Target != "" {
			return false
		}
	case "persona_mode":
		// Audit only: what a name nobody held back or released is.
		if !isOwner {
			return false
		}
		if o.Name != "ask" && o.Name != "handed" {
			return false
		}
	case "channel_access", "bot_mark", "thread_bind", "thread_unbind", "bot_access":
		return st.applyChanAccessOp(cur, signer, o)
	default:
		// An op type this build does not know folds to nothing, and says so.
		return false
	}
	return true
}

func containsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func removeStr(s []string, v string) []string {
	out := s[:0]
	for _, x := range s {
		if x != v {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---- guild binding of the membership ops (channel access review P6, N6) ----
//
// govOp names no guild and its signature covers none, so a ban, kick, readmit,
// unban or role grant signed by someone who moderates two guilds could be
// lifted from one into the other. Builds from this one on put the guild in
// Color, which these ops did not use and older builds ignore on them: an old
// build folds a bound op as it always did. The fold here refuses an op bound
// to another guild. An unbound op is accepted, whoever signed it: an account
// can have older devices still signing unbound, and refusing those would
// split the fold by version (review N6). What stays open is an unbound op
// lifted from another guild where its signer also moderates: the exposure
// there was before, no wider.

var boundMembershipOps = map[string]bool{
	"ban": true, "unban": true, "readmit": true, "remove_member": true, "role_assign": true,
	"door": true,
	// The ownership ops, likewise: an owner's set_heir for one of his guilds,
	// lifted into another where the heir is also a member, named the heir
	// there too. Bound from this build on; an unbound one from an older
	// build is still accepted, as for the rest.
	"transfer_owner": true, "set_heir": true, "claim_heir": true,
}

// membershipBinding is what a membership op issued in guildID carries in
// Color; "" for any other op, which keeps its own meaning of the field.
func membershipBinding(guildID, typ string) string {
	if guildID == "" || !boundMembershipOps[typ] {
		return ""
	}
	return guildBinding(guildID)
}

// bindingOK reports whether a membership op may apply in this guild's fold:
// unbound, or bound to this guild. Other ops are not this check's business.
func (st *GuildState) bindingOK(o govOp) bool {
	if !boundMembershipOps[o.Type] || o.Color == "" {
		return true
	}
	return st.guildID != "" && o.Color == guildBinding(st.guildID)
}
