package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// Direct messages are ordinary MLS groups tagged kind="dm", rendered without
// server chrome. The simplest is the self-DM ("Notes") — a dm group with a
// single member (you) — a private, end-to-end-encrypted scratchpad that syncs
// across your own devices once device-linking lands. Peer DMs (a 2-person dm
// group set up via the friend handshake) build on this same shape.

const notesGuildName = "Notes"

// dmStateKey is the settings-table key holding persisted DM lifecycle state.
const dmStateKey = "dm.state"

// dmState is the persisted shape of the DM bookkeeping that must survive a
// restart: which conversations are closed (hidden), who each 1:1 DM is FOR,
// and which invitees are still pending delivery.
type dmState struct {
	Hidden  []string            `json:"hidden,omitempty"`
	Peers   map[string]string   `json:"peers,omitempty"`
	Pending map[string][]string `json:"pending,omitempty"`
	// Links: DMs made by "Invite by link", to the account that redeemed the
	// code ("" while unredeemed).
	Links map[string]string `json:"links,omitempty"`
	// Open: group DMs this device shared on purpose with a code of their own.
	Open []string `json:"open,omitempty"`
	// Door is the version of the DM door this state was written under; below
	// dmDoorVersion, loadDMState carries older DMs over once (migrateDMDoor).
	Door int `json:"door,omitempty"`
	// DoorLeft: DMs the carry-over could not read yet, the only ones a later
	// start looks at again; DoorTries counts those later starts.
	DoorLeft  []string `json:"doorLeft,omitempty"`
	DoorTries int      `json:"doorTries,omitempty"`
}

// dmDoorTries bounds how many starts the carry-over retries an unreadable DM.
const dmDoorTries = 10

// dmDoorVersion is the DM door's state version: 1 since every DM refuses a
// newcomer at a device that holds no reason to admit them (dmDoorRefusal).
const dmDoorVersion = 1

// persistDMState snapshots hiddenDMs/dmPeers/pendingDMInvites into the settings
// table. Called after every mutation; cheap (one small JSON row).
func (s *Service) persistDMState() {
	var st dmState
	s.mu.RLock()
	for id := range s.hiddenDMs {
		st.Hidden = append(st.Hidden, id)
	}
	if len(s.dmPeers) > 0 {
		st.Peers = make(map[string]string, len(s.dmPeers))
		for id, f := range s.dmPeers {
			st.Peers[id] = f
		}
	}
	s.mu.RUnlock()
	s.dmInviteMu.Lock()
	if len(s.pendingDMInvites) > 0 {
		st.Pending = make(map[string][]string, len(s.pendingDMInvites))
		for id, set := range s.pendingDMInvites {
			for f := range set {
				st.Pending[id] = append(st.Pending[id], f)
			}
		}
	}
	if len(s.linkDMs) > 0 {
		st.Links = make(map[string]string, len(s.linkDMs))
		for id, f := range s.linkDMs {
			st.Links[id] = f
		}
	}
	for id := range s.openDMs {
		st.Open = append(st.Open, id)
	}
	st.Door = s.dmDoor
	st.DoorLeft, st.DoorTries = s.dmDoorLeft, s.dmDoorTries
	s.dmInviteMu.Unlock()
	if raw, err := json.Marshal(st); err == nil {
		_ = s.store.SetSetting(dmStateKey, string(raw))
	}
}

// loadDMState restores persisted DM lifecycle state at startup, dropping
// entries for guilds that no longer exist locally.
func (s *Service) loadDMState() {
	raw, err := s.store.GetSetting(dmStateKey)
	if err != nil || raw == "" {
		return
	}
	var st dmState
	if json.Unmarshal([]byte(raw), &st) != nil {
		return
	}
	s.mu.Lock()
	for _, id := range st.Hidden {
		if _, ok := s.guilds[id]; ok {
			s.hiddenDMs[id] = true
		}
	}
	for id, f := range st.Peers {
		if _, ok := s.guilds[id]; ok {
			s.dmPeers[id] = f
		}
	}
	known := make(map[string]bool, len(s.guilds))
	for id := range s.guilds {
		known[id] = true
	}
	s.mu.Unlock()
	s.dmInviteMu.Lock()
	for id, fprs := range st.Pending {
		if !known[id] {
			continue
		}
		set := map[string]bool{}
		for _, f := range fprs {
			if f != "" {
				set[f] = true
			}
		}
		if len(set) > 0 {
			s.pendingDMInvites[id] = set
		}
	}
	for id, f := range st.Links {
		if known[id] {
			s.linkDMs[id] = f
		}
	}
	for _, id := range st.Open {
		if known[id] {
			s.openDMs[id] = true
		}
	}
	s.dmDoor = st.Door
	s.dmDoorLeft, s.dmDoorTries = st.DoorLeft, st.DoorTries
	s.dmInviteMu.Unlock()
}

// hideDM closes a DM conversation: it disappears from the UI but stays fully
// alive underneath, so history is kept and a new message reopens it.
func (s *Service) hideDM(guildID string) {
	s.mu.Lock()
	s.hiddenDMs[guildID] = true
	s.mu.Unlock()
	s.persistDMState()
	s.emitGuildUpdate()
}

// unhideDM reopens a closed DM. Reports whether it was hidden (so callers can
// skip redundant UI refreshes).
func (s *Service) unhideDM(guildID string) bool {
	s.mu.Lock()
	was := s.hiddenDMs[guildID]
	if was {
		delete(s.hiddenDMs, guildID)
	}
	s.mu.Unlock()
	if was {
		s.persistDMState()
		s.emitGuildUpdate()
	}
	return was
}

// dmOtherAccounts returns the deduped ACCOUNT fingerprints of a group's members
// besides ourselves. Linked devices collapse into their account, so a peer with
// a phone and a desktop counts as ONE other person — every "how many people are
// in this DM" decision must use this, never the raw leaf count. ok=false means
// membership couldn't be resolved (transient MLS trouble) — callers must treat
// that as "unknown", never as "empty".
func (s *Service) dmOtherAccounts(groupID []byte) (others []string, ok bool) {
	creds, err := s.mls.Members(s.ctx, groupID)
	if err != nil {
		return nil, false
	}
	self := s.id.Fingerprint()
	seen := map[string]bool{}
	for _, c := range creds {
		if f := accountFingerprintOf(c); f != self && !seen[f] {
			seen[f] = true
			others = append(others, f)
		}
	}
	return others, true
}

// findNotesDM returns this account's Notes group if it already has one: when
// this device holds more than one, the canonical one (see notesBefore).
//
// The predicate is the definition of "the Notes group" and it lives here alone
// so the two other places that need to recognise one (read-state flushing, and
// the startup mint) cannot drift from it.
//
// The record (kind, name, owner) is what any inviter hands over, so it is not
// enough: every leaf of the group must also be a device of this account
// (notesSeatsOnlyUs). Hides, pins, the receipts and typing settings, read
// markers and the notes themselves are encrypted to this group.
func (s *Service) findNotesDM() (domain.Guild, bool) {
	s.mu.RLock()
	var cands []domain.Guild
	for _, g := range s.guilds {
		if isNotesGuild(*g, s.PublicKey()) {
			cands = append(cands, g.Clone())
		}
	}
	s.mu.RUnlock()
	var best *domain.Guild
	for i := range cands {
		g := &cands[i]
		if (best == nil || notesBefore(*g, *best)) && s.notesSeatsOnlyUs(g.GroupID) {
			best = g
		}
	}
	if best == nil {
		return domain.Guild{}, false
	}
	return *best, true
}

// notesSeatsOnlyUs reports whether every leaf of a group is a device of this
// account (ownAccountLeaf). An unreadable tree proves nothing and fails.
func (s *Service) notesSeatsOnlyUs(groupID []byte) bool {
	if s.mls == nil || len(groupID) == 0 {
		return false
	}
	leaves, err := s.mls.Leaves(s.ctx, groupID)
	if err != nil || len(leaves) == 0 {
		return false
	}
	for _, l := range leaves {
		if !s.ownAccountLeaf(l) {
			return false
		}
	}
	return true
}

// notesBefore orders an account's Notes groups: the one created first, then
// the smaller guild id. The earliest is THE Notes, on every device.
//
// An account can hold more than one. A device that holds none mints one, and
// a device cannot always know that the account already has one elsewhere (an
// original device restored from a backup taken before it had Notes is the
// case nothing can prevent; see Start). Every device offers its siblings every
// group it holds, so from then on all of them hold all the copies. Before this
// order the Notes was whichever an unordered map yielded first: each tap on
// either "Notes" row could open either group, notes went into whichever was
// picked, and read markers were published into a random one.
//
// Both keys travel with the group: Created is set once by the device that
// minted it and handed unchanged to every joiner in the invite response, and
// the id is the group's. So every device of the account, this build or an old
// one, holds the same two values for every copy, and every device on this
// build computes the same answer without exchanging anything. The earliest
// is the one the account had first, which is the one its other devices have
// been writing into; the copy that loses is the one minted by mistake.
func notesBefore(a, b domain.Guild) bool {
	if ta, tb := a.Created.UnixNano(), b.Created.UnixNano(); ta != tb {
		return ta < tb
	}
	return a.ID < b.ID
}

// NotesCopy reports whether a guild is one of this account's Notes groups but
// not the canonical one. Such a copy is kept, with every note in it, and stays
// a working group of the account's own devices (an older device may still
// write into it). It is never shown as Notes; a copy that holds notes is shown
// as a separate conversation so they stay readable. Nothing is moved or
// re-posted: every device would do it, and a copy of a copy is not a merge.
func (s *Service) NotesCopy(guildID string) bool {
	if !s.IsNotesGroup(guildID) {
		return false
	}
	canon, ok := s.findNotesDM()
	return ok && canon.ID != guildID
}

// IsNotesGroup reports whether a guild is one of this account's Notes groups,
// the canonical one or a copy: a record of the Notes shape (isNotesGuild) on a
// group whose every leaf is a device of this account (notesSeatsOnlyUs), the
// same test findNotesDM applies.
func (s *Service) IsNotesGroup(guildID string) bool {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok && isNotesGuild(*g, s.PublicKey()) {
		groupID = append([]byte(nil), g.GroupID...)
	}
	s.mu.RUnlock()
	return groupID != nil && s.notesSeatsOnlyUs(groupID)
}

// isNotesGuild: a one-member DM you own, called Notes. It reads the record
// alone; IsNotesGroup adds the leaves.
func isNotesGuild(g domain.Guild, self []byte) bool {
	return g.Kind == "dm" && len(g.OwnerID) > 0 && string(g.OwnerID) == string(self) && g.Name == notesGuildName
}

// ensureNotesDM returns this account's Notes group, minting it if there is not
// one yet. It does NOT surface a hidden Notes: this is the path startup takes,
// and a scratchpad somebody deliberately closed must stay closed.
//
// Idempotent, and the single place a Notes group is ever created.
func (s *Service) ensureNotesDM() (domain.Guild, error) {
	if g, ok := s.findNotesDM(); ok {
		return g, nil
	}
	id, gid, err := s.foundGroup()
	if err != nil {
		return domain.Guild{}, fmt.Errorf("app: create notes group: %w", err)
	}
	g := domain.NewGuildWithID(id, notesGuildName, gid, s.PublicKey())
	g.Kind = "dm"
	g.Channels[0].Name = "notes"
	if err := s.store.SaveGuild(g); err != nil {
		return domain.Guild{}, err
	}
	s.trackGuild(&g)
	return g, nil
}

// ErrNotesArriving: this device holds no Notes yet, and for a few seconds
// after it starts it waits for its other devices to hand it the account's
// rather than starting a second. Only the user's own "open Notes" sees it.
var ErrNotesArriving = errors.New("Your notes are still coming from your other device. Try again in a few seconds.")

// notesGrace is how long after Start a linked device that holds no Notes, and
// has heard nothing from its siblings, waits before it starts a Notes of its
// own when the user opens Notes. A sibling that is online greets within a few
// seconds of Start (the hello is the first thing exchanged; measured at about
// four seconds even across a network change), and the handover's own joins
// run before the app is shown at all. Past that, waiting longer cannot help:
// the sibling is a closed laptop, lost, or unlinked. A Notes started here is
// harmless if the account's turns up later: that one is older, so it becomes
// the Notes and this one the other copy, with nothing hidden (notesBefore).
// A variable so a test can shorten it.
var notesGrace = 15 * time.Second

// NotesDM returns your personal self-DM, and is what OPENING Notes calls: it
// surfaces the conversation if it had been closed, which is what asking for it
// means. It also lists again any other copy of Notes that holds notes, so no
// note can be closed out of reach.
//
// It no longer creates one in the ordinary case, because by the time anything
// can call this the group already exists — Start mints it. Creating on first
// use is what put two Notes groups on one account: a device linked before its
// owner had ever opened the scratchpad inherited no Notes, minted its own the
// first time it was asked, and left the account holding two groups of the same
// name with nothing to merge them. Read state travels on the Notes meta topic
// and nowhere else, so the two devices then published markers into groups
// neither could decrypt and stopped converging at all. The mint stays here as
// the fallback for a service whose startup mint failed (a locked MLS store,
// a full disk) rather than as the normal path.
func (s *Service) NotesDM() (domain.Guild, error) {
	g, err := s.notesGroup(true)
	if err != nil {
		return domain.Guild{}, err
	}
	s.unhideDM(g.ID) // opening Notes always surfaces it
	s.unhideNotesCopies()
	return g, nil
}

// notesGroup returns this account's Notes, adopting one a sibling offered
// before minting one.
//
// A device that holds no Notes joins the Notes one of its devices offered it.
// If that join fails, or the group turns out not to be a Notes, it mints at
// once: a second copy is harmless now, and a device must never be left
// without Notes. With nothing offered, a linked device waits only while wait
// is set (the user opening Notes), for notesGrace after Start, and until a
// sibling has offered its groups. Callers that are writing into Notes on the
// user's behalf (a booking, an archive import) never wait.
//
// The Messages tab lands on Notes when there is no other conversation, so a
// phone opened right after being linked asked for Notes before the handover
// had joined it, minted its own, and the account had two. The short wait is
// what keeps that case to one.
func (s *Service) notesGroup(wait bool) (domain.Guild, error) {
	if g, ok := s.findNotesDM(); ok {
		return g, nil
	}
	s.joiningMu.Lock()
	code, offered := s.notesOffer, s.siblingOffered
	s.joiningMu.Unlock()
	if code != "" {
		s.joinOfferedInvite(code)
		if g, ok := s.findNotesDM(); ok {
			return g, nil
		}
		// The join failed, or the group was only named Notes: this offer
		// will not give us one.
		s.joiningMu.Lock()
		if s.notesOffer == code {
			s.notesOffer = ""
		}
		s.joiningMu.Unlock()
	} else if wait && s.linkedDevice && !offered && time.Since(s.started) < notesGrace {
		return domain.Guild{}, ErrNotesArriving
	}
	return s.ensureNotesDM()
}

// unhideNotesCopies lists again every other copy of Notes that holds notes.
// The copy is shown as a conversation of its own, and one closed by mistake
// has no other way back: no device on this build writes into it.
func (s *Service) unhideNotesCopies() {
	s.mu.RLock()
	var hidden []domain.Guild
	for id, g := range s.guilds {
		if s.hiddenDMs[id] && isNotesGuild(*g, s.PublicKey()) {
			hidden = append(hidden, g.Clone())
		}
	}
	s.mu.RUnlock()
	for _, g := range hidden {
		if len(g.Channels) == 0 || !s.notesSeatsOnlyUs(g.GroupID) {
			continue
		}
		if _, ok, err := s.store.NewestMessage(g.Channels[0].ID); err == nil && ok {
			s.unhideDM(g.ID)
		}
	}
}

// noteNotesOffer remembers a code one of our devices offered us for a group
// named Notes, so notesGroup can adopt it instead of minting a rival. The
// code does not say what kind of group it is for, so the name is only a
// guess: a group already held here that is not a Notes is never noted, and a
// noted code that fails to give us a Notes is dropped (notesGroup). An offer
// still waiting to be joined is not replaced by a later one.
func (s *Service) noteNotesOffer(code string, ic inviteCode) {
	if ic.GuildName != notesGuildName || s.store.GuildIsLeft(ic.GuildID) {
		return
	}
	if held, notes := s.holdsNotes(ic.GuildID); held && !notes {
		return
	}
	s.joiningMu.Lock()
	prev := s.notesOffer
	s.joiningMu.Unlock()
	if prev != "" && prev != code {
		if pic, err := decodeInviteCode(prev); err == nil {
			if held, _ := s.holdsNotes(pic.GuildID); !held {
				return
			}
		}
	}
	s.joiningMu.Lock()
	s.notesOffer = code
	s.joiningMu.Unlock()
}

// notesGuildIDs is every Notes group this device holds, the copies included
// (IsNotesGroup).
func (s *Service) notesGuildIDs() []string {
	s.mu.RLock()
	var cands []domain.Guild
	for _, g := range s.guilds {
		if isNotesGuild(*g, s.PublicKey()) {
			cands = append(cands, g.Clone())
		}
	}
	s.mu.RUnlock()
	var ids []string
	for _, g := range cands {
		if s.notesSeatsOnlyUs(g.GroupID) {
			ids = append(ids, g.ID)
		}
	}
	return ids
}

// holdsNotes reports whether this device holds a guild, and whether it is a
// Notes group (IsNotesGroup).
func (s *Service) holdsNotes(guildID string) (held, notes bool) {
	s.mu.RLock()
	_, held = s.guilds[guildID]
	s.mu.RUnlock()
	return held, held && s.IsNotesGroup(guildID)
}

// NotesFirst puts the codes for groups named Notes ahead of the rest. A join
// whose owner is unreachable costs up to its dial timeout, and joins run one
// at a time; Notes is the group a device needs first, and the one it would
// otherwise start a copy of.
func NotesFirst(codes []string) []string {
	out := make([]string, 0, len(codes))
	var rest []string
	for _, c := range codes {
		if ic, err := decodeInviteCode(strings.TrimSpace(c)); err == nil && ic.GuildName == notesGuildName {
			out = append(out, c)
		} else {
			rest = append(rest, c)
		}
	}
	return append(out, rest...)
}

type dmInvite struct {
	Code string `json:"code"`
	// Kind "" = a DM invite (auto-redeemed, historic behaviour). Kind "guild" =
	// someone adding you to a SERVER: that is never auto-redeemed. Redeeming an
	// invite is what puts you in the MLS group, so auto-joining and then quietly
	// discarding it would leave a GHOST member in the inviter's roster — they'd
	// see you in the server you never joined. We offer it instead, and only the
	// invitee's "yes" redeems the code.
	Kind  string `json:"kind,omitempty"`
	Guild string `json:"guild,omitempty"` // guild name, for the prompt
}

// NewDMInvite creates a fresh 2-person DM group owned by this peer and returns
// a shareable invite code for it — so you can start a direct conversation with
// someone you DON'T already share a guild with (they paste the code to join, no
// guild required). The code is good once: the first account to redeem it
// becomes the other party, and this device refuses every other account that
// presents it (linkDMRefusal). It used to add them, which quietly turned the
// conversation into a group with whoever came across the code. People are
// still added to a DM on purpose through AddMember or a group DM's own code.
func (s *Service) NewDMInvite() (string, error) {
	code, _, err := s.newDMInvite()
	return code, err
}

// newDMInvite is NewDMInvite that also says which DM it made.
func (s *Service) newDMInvite() (code, guildID string, err error) {
	id, gid, err := s.foundGroup()
	if err != nil {
		return "", "", fmt.Errorf("app: create dm group: %w", err)
	}
	g := domain.NewGuildWithID(id, "Direct message", gid, s.PublicKey())
	g.Kind = "dm"
	g.Channels[0].Name = "dm"
	if err := s.store.SaveGuild(g); err != nil {
		return "", "", err
	}
	s.trackGuild(&g)
	s.dmInviteMu.Lock()
	s.linkDMs[g.ID] = ""
	s.dmInviteMu.Unlock()
	s.persistDMState()
	code, err = s.InviteCode(g.ID)
	return code, g.ID, err
}

// linkDMUsedRefusal answers an account that presents a DM invite code someone
// else has already redeemed.
const linkDMUsedRefusal = "this invite was already used"

// linkDMRefusal is the admission gate for a DM made by "Invite by link". The
// first account to reach it takes the DM, under dmInviteMu so that of two
// redeemers racing, one takes it and the other is refused; the claim is
// persisted before the answer. Passed as well: this account's own devices,
// the account that holds the claim (a retry, a heal, its other device), an
// account seated already, and one this device invited on purpose
// (pendingDMInvites, AddMember). Any other account is refused.
//
// release hands the claim back when the admission it was taken for fails, so
// a redeemer whose join broke halfway does not burn the code; it is nil when
// nothing was taken.
func (s *Service) linkDMRefusal(guildID, fingerprint string) (refusal string, release func()) {
	if fingerprint == "" {
		fingerprint = "?"
	}
	if fingerprint == s.id.Fingerprint() {
		return "", nil
	}
	seated := s.guildHasMember(guildID, fingerprint)
	// Who the group already seats besides us. An unclaimed link DM that seats
	// another account has been used whatever the claim says: a claim can be
	// handed back by a failed request while the same account's other request
	// got in, or lost to a settings write. The seat is the fact; the claim only
	// orders the race before anyone is seated.
	var others []string
	s.mu.RLock()
	g, known := s.guilds[guildID]
	var groupID []byte
	if known {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if known {
		others, _ = s.dmOtherAccounts(groupID)
	}
	s.dmInviteMu.Lock()
	claim, ok := s.linkDMs[guildID]
	switch {
	case !ok || claim == fingerprint || seated || s.pendingDMInvites[guildID][fingerprint]:
		s.dmInviteMu.Unlock()
		return "", nil
	case claim != "" || len(others) > 0:
		s.dmInviteMu.Unlock()
		return linkDMUsedRefusal, nil
	}
	s.linkDMs[guildID] = fingerprint
	s.dmInviteMu.Unlock()
	s.persistDMState()
	return "", func() {
		// The same account may be in by another request (its other device,
		// a retry) that passed as the claimant: the claim stays theirs.
		if s.guildHasMember(guildID, fingerprint) {
			return
		}
		s.dmInviteMu.Lock()
		if s.linkDMs[guildID] == fingerprint {
			s.linkDMs[guildID] = ""
		}
		s.dmInviteMu.Unlock()
		s.persistDMState()
	}
}

// openLinkDM lifts the one-use rule from a DM made by "Invite by link", and
// opens the door of any group DM: its owner has deliberately shared it with a
// code of its own (a group DM's).
func (s *Service) openLinkDM(guildID string) {
	s.dmInviteMu.Lock()
	_, link := s.linkDMs[guildID]
	delete(s.linkDMs, guildID)
	was := s.openDMs[guildID]
	s.openDMs[guildID] = true
	s.dmInviteMu.Unlock()
	if link || !was {
		s.persistDMState()
	}
}

// dmDoorRefusal is the admission rule for a direct conversation (kind "dm";
// Notes is judged before it). Our own account and an account the group already
// seats pass at every device. Anyone else passes only at a device that holds a
// reason to let them in: an invite it queued for them, the conversation being
// a one-to-one with them, a group DM it shared on purpose, or an "Invite by
// link" record whose claim they may take (linkDMRefusal). Every honest code for
// a DM names the device that minted it, and that is the device holding the
// reason; a device without one refuses. Before this, a device with no record
// admitted whoever dialled it with a code meant for a sibling device, which
// let a second account into a link DM, or into a one-to-one, through the
// owner's phone.
//
// release is linkDMRefusal's, nil when no claim was taken.
func (s *Service) dmDoorRefusal(guildID, fingerprint string) (refusal string, release func()) {
	s.mu.RLock()
	g, known := s.guilds[guildID]
	isDM := known && g.Kind == "dm"
	notes := isDM && isNotesGuild(*g, s.PublicKey())
	forPeer := s.dmPeers[guildID]
	s.mu.RUnlock()
	if !isDM || notes {
		return "", nil
	}
	if fingerprint == "" {
		fingerprint = "?"
	}
	if fingerprint == s.id.Fingerprint() || s.guildHasMember(guildID, fingerprint) {
		return "", nil
	}
	s.dmInviteMu.Lock()
	_, link := s.linkDMs[guildID]
	reason := s.pendingDMInvites[guildID][fingerprint] || s.openDMs[guildID]
	s.dmInviteMu.Unlock()
	switch {
	case link:
		return s.linkDMRefusal(guildID, fingerprint)
	case reason, forPeer == fingerprint, s.contactDoorAdmits(guildID, fingerprint):
		return "", nil
	}
	return linkDMUsedRefusal, nil
}

// migrateDMDoor carries DMs made before dmDoorRefusal over to it, once per
// device. A group DM that already seats two or more other people, or has
// invitees beside them, may have had its code shared before the door needed a
// mark for that, so it is marked open and those codes keep working. A link DM
// from before records existed is recognised only where it cannot be anything
// else: this device's leaf founded the group, nothing marks it for anyone, it
// seats nobody else and nobody else has ever written in it. It becomes an
// unclaimed link DM, so its code admits one account as a new one would. Every
// other DM without a reason stays closed to newcomers.
func (s *Service) migrateDMDoor() {
	s.dmInviteMu.Lock()
	done := s.dmDoor >= dmDoorVersion
	// A retry looks only at what the first pass could not read: a DM made
	// since then was made under the door and must not be widened by it.
	var only map[string]bool
	if s.dmDoorTries > 0 {
		only = map[string]bool{}
		for _, id := range s.dmDoorLeft {
			only[id] = true
		}
	}
	s.dmInviteMu.Unlock()
	if done {
		return
	}
	type cand struct {
		id      string
		groupID []byte
		chans   []string
		forPeer bool
	}
	var cands []cand
	s.mu.RLock()
	for id, g := range s.guilds {
		if g.Kind != "dm" || isNotesGuild(*g, s.PublicKey()) || (only != nil && !only[id]) {
			continue
		}
		c := cand{id: id, groupID: g.GroupID, forPeer: s.dmPeers[id] != ""}
		for _, ch := range g.Channels {
			c.chans = append(c.chans, ch.ID)
		}
		cands = append(cands, c)
	}
	s.mu.RUnlock()
	self := s.id.Fingerprint()
	open, link := map[string]bool{}, map[string]bool{}
	var unresolved []string
	for _, c := range cands {
		if len(c.groupID) == 0 {
			continue
		}
		others, ok := s.dmOtherAccounts(c.groupID)
		if !ok {
			// Unreadable now: the carry-over looks at it again on the next
			// start rather than leave it closed for good.
			unresolved = append(unresolved, c.id)
			continue
		}
		s.dmInviteMu.Lock()
		pending := len(s.pendingDMInvites[c.id])
		_, linked := s.linkDMs[c.id]
		s.dmInviteMu.Unlock()
		if s.isGroupDM(c.id) {
			open[c.id] = true
			continue
		}
		if linked || c.forPeer || pending > 0 || len(others) > 0 {
			continue
		}
		if leaf, err := s.mls.OwnLeaf(s.ctx, c.groupID); err != nil || leaf != 0 {
			continue
		}
		foreign := false
		for _, ch := range c.chans {
			counts, err := s.store.UnreadBySender(ch, 0)
			if err != nil {
				foreign = true
				break
			}
			for _, sc := range counts {
				if accountFingerprintOf(sc.Sender) != self {
					foreign = true
				}
			}
		}
		if !foreign {
			link[c.id] = true
		}
	}
	s.dmInviteMu.Lock()
	for id := range open {
		s.openDMs[id] = true
	}
	for id := range link {
		if _, ok := s.linkDMs[id]; !ok {
			s.linkDMs[id] = ""
		}
	}
	s.dmDoorTries++
	s.dmDoorLeft = unresolved
	if len(unresolved) == 0 || s.dmDoorTries > dmDoorTries {
		s.dmDoor, s.dmDoorLeft = dmDoorVersion, nil
	}
	s.dmInviteMu.Unlock()
	s.persistDMState()
}

// groupDMMax bounds a group DM so it stays a small conversation, not a guild.
const groupDMMax = 10

// CreateGroupDM opens a group direct message with the given fingerprints. Every
// invitee must be a VERIFIED contact — verification is the trust gate for group
// DMs: you pull people you've confirmed into a private group, and confirming
// them first is the part most group chats do not ask for. The group is an
// ordinary kind="dm" MLS group owned by this peer;
// each reachable invitee is pushed the standard DM invite and auto-redeems it.
// Unreachable invitees simply don't join yet (they can be re-invited later).
func (s *Service) CreateGroupDM(fingerprints []string) (domain.Guild, error) {
	verified, err := s.store.VerifiedFingerprints()
	if err != nil {
		verified = map[string]bool{}
	}
	self := s.id.Fingerprint()
	seen := map[string]bool{}
	var targets []string
	for _, f := range fingerprints {
		if f == "" || f == self || seen[f] {
			continue
		}
		seen[f] = true
		if !verified[f] {
			return domain.Guild{}, fmt.Errorf("app: everyone in a group DM must be a verified contact — verify %s first", shortFpr(f))
		}
		targets = append(targets, f)
	}
	if len(targets) < 2 {
		return domain.Guild{}, fmt.Errorf("app: a group DM needs at least two other people")
	}
	if len(targets) > groupDMMax {
		return domain.Guild{}, fmt.Errorf("app: a group DM tops out at %d people", groupDMMax)
	}

	// If we already have a DM with exactly this set of people, reuse it instead
	// of spawning a duplicate conversation (reopening it if it was closed).
	if g := s.findDMByMembers(targets); g != nil {
		s.unhideDM(g.ID)
		return *g, nil
	}

	id, gid, err := s.foundGroup()
	if err != nil {
		return domain.Guild{}, fmt.Errorf("app: create group dm: %w", err)
	}
	g := domain.NewGuildWithID(id, "Group message", gid, s.PublicKey())
	g.Kind = "dm"
	g.Channels[0].Name = "dm"
	if err := s.store.SaveGuild(g); err != nil {
		return domain.Guild{}, err
	}
	s.trackGuild(&g)

	// Remember everyone we intend to add, then push to whoever's reachable now.
	// Unreachable invitees stay pending (persisted) and are invited when they
	// next connect (see deliverPendingDMInvites) or on the heal tick, so the
	// group eventually gathers everyone.
	for _, f := range targets {
		s.queueDMInvite(g.ID, f)
	}
	return g, nil
}

// retryPendingDMInvites re-pushes group-DM invites to any pending invitee who
// is reachable right now but hasn't joined yet — covering the case where the
// initial push failed while they stayed connected (so no reconnect fires the
// redelivery). Runs on the heal-loop tick.
func (s *Service) retryPendingDMInvites() {
	s.dmInviteMu.Lock()
	type todo struct{ gid, fpr string }
	var pending []todo
	for gid, set := range s.pendingDMInvites {
		for fpr := range set {
			pending = append(pending, todo{gid, fpr})
		}
	}
	s.dmInviteMu.Unlock()

	for _, t := range pending {
		if s.guildHasMember(t.gid, t.fpr) {
			s.clearPendingDMInvite(t.gid, t.fpr)
			continue
		}
		pid, ok := s.peerForFingerprint(t.fpr)
		if !ok {
			continue // still offline
		}
		if code, err := s.InviteCode(t.gid); err == nil {
			s.pushDMInvite(pid, code)
		}
	}
}

// RenameDM sets a custom name for a group DM and syncs it to the other members
// (any member may rename it). An empty name resets to the auto
// member-list name. Reuses the guild_renamed meta lane (advisory, same trust
// model as a channel rename).
func (s *Service) RenameDM(guildID, name string) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	name = strings.TrimSpace(name)
	name = clampBytes(name, maxNameBytes)
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok || g.Kind != "dm" {
		s.mu.Unlock()
		return fmt.Errorf("app: not a group DM")
	}
	if name == "" {
		name = "Group message" // reset sentinel → guildView recomputes from members
	}
	g.Name = name
	groupID := g.GroupID
	gc := g.Clone()
	s.mu.Unlock()

	_ = s.store.SaveGuild(gc)
	s.emitGuildUpdate()
	payload, _ := json.Marshal(guildMeta{Type: "guild_renamed", Name: name})
	if ct, err := s.mls.Encrypt(s.ctx, groupID, payload); err == nil {
		_ = s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct)
	}
	return nil
}

// SetDMIcon sets a group DM's photo and syncs it to the other members. Any
// member may set it, as any member may rename the group. An empty dataURI
// clears it, and the client goes back to the member collage. The picture is
// held to the avatar's rules: cleaned of metadata, a base64 png/jpeg/gif/webp
// data URI, at most maxAvatarBytes, because it is drawn exactly where an
// avatar is and travels the same gossip lane.
func (s *Service) SetDMIcon(guildID, dataURI string) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	icon, err := cleanImageURI(strings.TrimSpace(dataURI))
	if err != nil {
		return err
	}
	if len(icon) > maxAvatarBytes {
		return fmt.Errorf("app: group photo too large (max %d KB)", maxAvatarBytes/1024)
	}
	if icon != "" && !validImageDataURI(icon, maxAvatarBytes) {
		return fmt.Errorf("app: group photo must be a png/jpeg/gif/webp data URI")
	}
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok || g.Kind != "dm" {
		s.mu.Unlock()
		return fmt.Errorf("app: not a group DM")
	}
	g.Icon = icon
	groupID := g.GroupID
	gc := g.Clone()
	s.mu.Unlock()

	_ = s.store.SaveGuild(gc)
	s.emitGuildUpdate()
	payload, _ := json.Marshal(guildMeta{Type: "guild_icon", GuildIcon: icon})
	if ct, err := s.mls.Encrypt(s.ctx, groupID, payload); err == nil {
		_ = s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct)
	}
	return nil
}

// applyDMIcon takes a peer's guild_icon. Only a group DM accepts it, only from
// someone in the group (MLS authenticates the actor; a removed or banned
// member is refused), and the picture is checked exactly as a local set is.
func (s *Service) applyDMIcon(guildID, actor, icon string) {
	if icon != "" && !validImageDataURI(icon, maxAvatarBytes) {
		return
	}
	if !s.dmMemberActor(guildID, actor) {
		return
	}
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok || g.Kind != "dm" || g.Icon == icon {
		s.mu.Unlock()
		return
	}
	g.Icon = icon
	gc := g.Clone()
	s.mu.Unlock()
	_ = s.store.SaveGuild(gc)
	s.emitGuildUpdate()
}

// dmMemberActor reports whether actor may change a group DM's shared look
// (its name and photo): the guild is a DM and actor is one of its members in
// good standing. In a DM there are no roles, so this, and not ManageGuild, is
// the rule; asking for ManageGuild let only the creator's renames through.
func (s *Service) dmMemberActor(guildID, actor string) bool {
	if actor == "" {
		return false
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	isDM := ok && g.Kind == "dm"
	st := s.govState[guildID]
	s.mu.RUnlock()
	if !isDM || st.Removed[actor] || st.Banned[actor] {
		return false
	}
	return s.guildHasMember(guildID, actor)
}

// PendingDMInvitees returns the fingerprints we've invited to a group DM who
// haven't joined yet, so the UI can show the full intended group (everyone you
// picked) even while some are still offline.
func (s *Service) PendingDMInvitees(guildID string) []string {
	s.dmInviteMu.Lock()
	defer s.dmInviteMu.Unlock()
	set := s.pendingDMInvites[guildID]
	out := make([]string, 0, len(set))
	for fpr := range set {
		out = append(out, fpr)
	}
	return out
}

// clearPendingDMInvite drops a fingerprint from a DM's pending set once
// they've joined (called from the add path). Safe for non-DM guilds (no-op).
func (s *Service) clearPendingDMInvite(guildID, fpr string) {
	s.dmInviteMu.Lock()
	changed := false
	if set, ok := s.pendingDMInvites[guildID]; ok {
		if set[fpr] {
			delete(set, fpr)
			changed = true
		}
		if len(set) == 0 {
			delete(s.pendingDMInvites, guildID)
		}
	}
	s.dmInviteMu.Unlock()
	if changed {
		s.persistDMState()
	}
}

// pushDMInvite fires the standard DM-invite push to a reachable peer; they dial
// back and are added via handleInviteRequest.
// pushGuildInvite offers a server to a peer. Their client shows it as an invite
// they can accept or ignore — we never redeem it for them.
func (s *Service) pushGuildInvite(pid peer.ID, code, guildName string) {
	req, _ := json.Marshal(dmInvite{Code: code, Kind: "guild", Guild: guildName})
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		defer cancel()
		_, _ = s.host.RequestDMInvite(ctx, pid, req)
	}()
}

func (s *Service) pushDMInvite(pid peer.ID, code string) {
	req, _ := json.Marshal(dmInvite{Code: code})
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		defer cancel()
		_, _ = s.host.RequestDMInvite(ctx, pid, req)
	}()
}

// deliverPendingDMInvites is called when a peer connects: if they're an
// outstanding group-DM invitee we couldn't reach earlier, invite them now.
// Entries for peers who have since joined are pruned.
func (s *Service) deliverPendingDMInvites(p peer.ID) {
	fpr := s.presence(p).Fingerprint
	if fpr == "" {
		return
	}
	s.dmInviteMu.Lock()
	var invite []string // guild IDs to (re)push for this peer
	pruned := false
	for gid, set := range s.pendingDMInvites {
		if !set[fpr] {
			continue
		}
		if s.guildHasMember(gid, fpr) {
			delete(set, fpr) // already in — nothing to do
			pruned = true
		} else {
			invite = append(invite, gid)
		}
		if len(set) == 0 {
			delete(s.pendingDMInvites, gid)
		}
	}
	s.dmInviteMu.Unlock()
	if pruned {
		s.persistDMState()
	}

	for _, gid := range invite {
		code, err := s.InviteCode(gid)
		if err != nil {
			continue
		}
		s.pushDMInvite(p, code)
	}
}

// shortFpr abbreviates a fingerprint for user-facing messages.
func shortFpr(f string) string {
	if len(f) > 9 {
		return f[:9]
	}
	return f
}

// StartDM opens (creating if needed) the direct-message conversation with the
// peer identified by fingerprint. Clicking someone's profile → Message calls
// this. Exactly ONE 1:1 conversation exists per peer: an existing DM is reused
// (and reopened if it was closed), even when the peer hasn't joined it yet.
// When a new conversation is created, the invite is pushed immediately if the
// peer is reachable and kept pending otherwise — it is (re)delivered when they
// next connect, so starting a DM with someone offline just works.
func (s *Service) StartDM(fingerprint string) (domain.Guild, error) {
	return s.startDM(fingerprint, false)
}

// StartDMAfterLeave is StartDM for a person who left the 1:1 with us: it
// opens a fresh conversation instead of re-inviting them into the old one.
// That re-invite cannot work, because a node refuses a pushed invite to a
// group it left (the leave tombstone in handleDMInvite), so the conversation
// stayed a group of one however often it was re-extended. Only a person's
// explicit "Message <name>" comes here: the automated callers of StartDM
// (invite notes, bots) keep reusing the old conversation, so a leave still
// keeps them from reaching the leaver without someone deciding to. The old
// conversation stays listed, with its history, marked as left.
func (s *Service) StartDMAfterLeave(fingerprint string) (domain.Guild, error) {
	return s.startDM(fingerprint, true)
}

func (s *Service) startDM(fingerprint string, afterLeave bool) (domain.Guild, error) {
	if fingerprint == "" || fingerprint == s.id.Fingerprint() {
		g, err := s.NotesDM()
		if err == nil {
			s.unhideDM(g.ID)
		}
		return g, err
	}
	if g := s.findPeerDM(fingerprint); g != nil {
		others, ok := s.dmOtherAccounts(g.GroupID)
		left := ok && len(others) == 0 && !s.dmInvitePending(g.ID, fingerprint)
		if !(afterLeave && left) {
			s.unhideDM(g.ID)
			// The peer isn't in the group (their join never completed, or they
			// left): re-extend the invite rather than leaving a dead conversation.
			if ok && len(others) == 0 {
				s.queueDMInvite(g.ID, fingerprint)
			}
			return *g, nil
		}
	}

	id, gid, err := s.foundGroup()
	if err != nil {
		return domain.Guild{}, fmt.Errorf("app: create dm group: %w", err)
	}
	g := domain.NewGuildWithID(id, "Direct message", gid, s.PublicKey())
	g.Kind = "dm"
	g.Channels[0].Name = "dm"
	if err := s.store.SaveGuild(g); err != nil {
		return domain.Guild{}, err
	}
	s.trackGuild(&g)
	s.mu.Lock()
	s.dmPeers[g.ID] = fingerprint
	s.mu.Unlock()
	s.queueDMInvite(g.ID, fingerprint)
	s.emitGuildUpdate()
	return g, nil
}

// queueDMInvite registers fingerprint as a pending invitee of a DM and pushes
// the invite right away when they're reachable. Pending invites persist across
// restarts and are re-pushed on reconnect and on the heal tick until the peer
// joins — this is what makes "my friend never got my DM" impossible short of
// them never coming online.
func (s *Service) queueDMInvite(guildID, fingerprint string) {
	if fingerprint == "" || s.guildHasMember(guildID, fingerprint) {
		return
	}
	s.dmInviteMu.Lock()
	if s.pendingDMInvites[guildID] == nil {
		s.pendingDMInvites[guildID] = map[string]bool{}
	}
	s.pendingDMInvites[guildID][fingerprint] = true
	s.dmInviteMu.Unlock()
	s.persistDMState()
	if pid, ok := s.peerForFingerprint(fingerprint); ok {
		if code, err := s.InviteCode(guildID); err == nil {
			s.pushDMInvite(pid, code)
		}
	}
}

// handleDMInvite is the recipient side: auto-redeem the pushed invite code so
// the DM appears without any manual step.
func (s *Service) handleDMInvite(_ context.Context, from peer.ID, request []byte) ([]byte, error) {
	var req dmInvite
	if err := json.Unmarshal(request, &req); err != nil {
		return []byte{}, nil
	}
	// Resolve the sender NOW — usually immediate (the fingerprint derives from
	// the authenticated PeerID), making the wait below the rare path.
	senderFpr := s.presence(from).Fingerprint
	if req.Kind == "guild" {
		go func() {
			for i := 0; senderFpr == "" && i < 20; i++ {
				time.Sleep(500 * time.Millisecond)
				senderFpr = s.presence(from).Fingerprint
			}
			// Only someone we VERIFIED may even ring our doorbell about a server.
			// A stranger's invite is dropped without a trace — no prompt to
			// dismiss, no spam surface. A BLOCKED account is likewise dropped even
			// if we'd previously verified them.
			if senderFpr == "" || s.IsBlocked(senderFpr) || !s.VerifiedFingerprints()[senderFpr] {
				return
			}
			s.emitGuildInvite(GuildInvite{
				Code:     req.Code,
				Guild:    req.Guild,
				From:     senderFpr,
				FromName: s.ProfileName(senderFpr),
			})
		}()
		return []byte("ok"), nil
	}
	go func() {
		// Resolving a PeerID to an account can lag a fresh connection (device
		// certs still settling). Wait briefly rather than misjudging — and
		// silently dropping — a legitimate first DM. This has to settle BEFORE we
		// redeem anything: who is asking decides whether we redeem at all.
		for i := 0; senderFpr == "" && i < 20; i++ {
			time.Sleep(500 * time.Millisecond)
			senderFpr = s.presence(from).Fingerprint
		}
		// An unresolvable sender is one we could never authorize below; a blocked
		// one is refused outright. Neither gets so much as a tray row.
		if senderFpr == "" || s.IsBlocked(senderFpr) {
			return
		}
		// A stranger's DM waits in the requests tray (see request.go). Redeeming
		// the code is the disclosure, so declining to redeem it — yet — is the
		// entire gate: they learn nothing until the user says yes.
		if !s.knownContact(senderFpr) {
			s.recordMessageRequest(senderFpr, req.Code)
			return
		}
		// Leave-tombstone veto: an invite pushed AT us — even by a contact we
		// trust — is automatic adoption, and a group the user deliberately left
		// must not ride back in on it. (JoinViaInvite below would CLEAR the
		// tombstone, because it exists for the human paste/accept; this pushed
		// path has to check first.) Strangers' codes above are unaffected:
		// nothing is redeemed until the user says yes, and that yes clears it.
		if ic, derr := decodeInviteCode(strings.TrimSpace(req.Code)); derr == nil &&
			s.store.GuildIsLeft(ic.GuildID) {
			return
		}
		// A guild this device already holds is never undone below: the code
		// named it, and deleting it would let anyone who knows a shared guild's
		// code wipe it from our device.
		code := req.Code
		// Asked for by a contact request (contactout.go): nothing from the
		// other side becomes our bootstrap.
		if s.weSentContactRequestTo(senderFpr) {
			code = stripCodeBootstrap(code)
		}
		g, fresh, err := s.joinFresh(code)
		if err != nil {
			return
		}
		if !fresh {
			if s.isLegitDMWith(g.ID, senderFpr) {
				s.recordDMPeer(g.ID, senderFpr)
				s.unhideDM(g.ID)
				s.emitGuildUpdate()
			}
			return
		}
		// Auto-accept guards against a peer pushing an arbitrary invite code to
		// force us into unsolicited membership (which would disclose our profile +
		// mailbox key). We accept three shapes:
		//   - a genuine 2-person DM whose other member is the sender (like getting
		//     a first text from someone — low harm),
		//   - a GROUP DM whose inviter we already trust: someone we've verified, or
		//     someone we already share a 2-person DM with, or
		//   - a SERVER we were added to by someone we have VERIFIED out-of-band.
		//     Verification is the whole point: you compared safety numbers with
		//     this person, so them dropping you into their guild is a favour, not
		//     an attack. A stranger's server invite still lands nowhere.
		// Anything else is undone immediately. (Hard delete: LeaveGuild would
		// merely close a DM, which must not keep unsolicited membership around.)
		// Blocking is re-checked here, not just above: redeeming dials the sender
		// and can take seconds, and a block landing in that window must still win.
		if s.IsBlocked(senderFpr) {
			_ = s.deleteGuildLocal(g.ID)
			return
		}
		legit := s.isLegitDMWith(g.ID, senderFpr)
		if !legit && !s.isTrustedGroupDMInvite(g.ID, senderFpr) &&
			!s.isVerifiedGuildInvite(g.ID, senderFpr) {
			_ = s.deleteGuildLocal(g.ID)
			return
		}
		// Remember who this 1:1 is with, so the conversation stays identifiable
		// even if the sender later leaves the group.
		if legit {
			s.recordDMPeer(g.ID, senderFpr)
		}
		// A reopened conversation (we closed it, they messaged/re-invited us)
		// must surface again.
		s.unhideDM(g.ID)
		s.emitGuildUpdate()
	}()
	return []byte("ok"), nil
}

// isLegitDMWith reports whether guildID is a 2-person DM whose other account is
// senderFpr — i.e. a real direct message opened by the peer that invited us.
// Accounts, not leaves: the sender's linked devices don't disqualify the DM.
func (s *Service) isLegitDMWith(guildID, senderFpr string) bool {
	if senderFpr == "" {
		return false
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	isDM := ok && g.Kind == "dm"
	s.mu.RUnlock()
	if !isDM {
		return false
	}
	others, ok := s.dmOtherAccounts(groupID)
	return ok && len(others) == 1 && others[0] == senderFpr
}

// isVerifiedGuildInvite reports whether guildID is a real guild (not a DM) and
// the peer who pushed us into it is one we have VERIFIED. That's the only way an
// invite for a server auto-lands: no verification, no membership.
func (s *Service) isVerifiedGuildInvite(guildID, senderFpr string) bool {
	if senderFpr == "" {
		return false
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	isGuild := ok && g.Kind != "dm"
	s.mu.RUnlock()
	if !isGuild {
		return false
	}
	return s.VerifiedFingerprints()[senderFpr]
}

// isTrustedGroupDMInvite reports whether guildID is a group DM (a kind="dm"
// group with more than two members) that senderFpr is a member of AND whose
// inviter we already have a relationship with — we've verified them, or we
// already share some other group (a guild or an existing DM) with them. That is
// what "approved" means in practice, and it stops a stranger who merely pushed
// an invite code out of nowhere from pulling us into a group.
func (s *Service) isTrustedGroupDMInvite(guildID, senderFpr string) bool {
	if senderFpr == "" {
		return false
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	isDM := ok && g.Kind == "dm"
	s.mu.RUnlock()
	if !isDM {
		return false
	}
	others, ok := s.dmOtherAccounts(groupID)
	if !ok || len(others) < 2 {
		return false // not a group DM (accounts, not device leaves)
	}
	senderIsMember := false
	for _, f := range others {
		if f == senderFpr {
			senderIsMember = true
			break
		}
	}
	if !senderIsMember {
		return false
	}
	if verified, err := s.store.VerifiedFingerprints(); err == nil && verified[senderFpr] {
		return true
	}
	// Accept from someone we already share a group with (a guild or an existing
	// DM). This is consistent with 1:1 DMs, which already auto-accept from any
	// reachable peer. (An audit flagged that a shared *large/public* guild widens
	// this to near-strangers; tightening it to verified-or-existing-DM is a
	// trust-model choice that would require mutual verification for the common
	// "add people from our shared guild" flow — left as a deliberate decision.)
	return s.sharesOtherGroupWith(senderFpr, guildID)
}

// sharesOtherGroupWith reports whether we already share some group — a guild or
// an existing DM — with fingerprint, excluding exclID (the group currently being
// evaluated, which the sender is a member of too and would match trivially).
func (s *Service) sharesOtherGroupWith(fingerprint, exclID string) bool {
	s.mu.RLock()
	type ref struct {
		id  string
		gid []byte
	}
	var groups []ref
	for id, g := range s.guilds {
		if id != exclID {
			groups = append(groups, ref{id, g.GroupID})
		}
	}
	s.mu.RUnlock()
	for _, r := range groups {
		creds, err := s.mls.Members(s.ctx, r.gid)
		if err != nil {
			continue
		}
		for _, c := range creds {
			if accountFingerprintOf(c) == fingerprint {
				return true
			}
		}
	}
	return false
}

// findDMByMembers returns an existing DM whose set of OTHER members (everyone
// but us) exactly equals want, or nil. Used to avoid creating a duplicate DM
// for a group of people we already have a conversation with.
func (s *Service) findDMByMembers(want []string) *domain.Guild {
	wantSet := make(map[string]bool, len(want))
	for _, f := range want {
		wantSet[f] = true
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	var candidates []*domain.Guild
	for _, g := range s.guilds {
		if g.Kind == "dm" {
			candidates = append(candidates, g)
		}
	}
	s.mu.RUnlock()
	for _, g := range candidates {
		creds, err := s.mls.Members(s.ctx, g.GroupID)
		if err != nil {
			continue
		}
		others := make(map[string]bool)
		for _, c := range creds {
			if f := accountFingerprintOf(c); f != self {
				others[f] = true
			}
		}
		if len(others) != len(wantSet) {
			continue
		}
		match := true
		for f := range wantSet {
			if !others[f] {
				match = false
				break
			}
		}
		if match {
			gc := g.Clone()
			return &gc
		}
	}
	return nil
}

// findPeerDM returns the existing 1:1 DM with the given fingerprint, or nil.
// Strict by design: only a conversation whose set of OTHER accounts is exactly
// {fingerprint} counts — a group DM that merely contains the peer must never
// match (that bug once routed "Message X" into an unrelated group chat). A DM
// the peer hasn't joined yet (or has left) is matched via the recorded
// intended peer, so reopening never mints a duplicate conversation. If legacy
// duplicates exist, one the peer is in or invited to beats one they left (see
// StartDM, which opens a fresh conversation after a leave), then an open
// conversation beats a closed one, then the most recently active wins.
func (s *Service) findPeerDM(fingerprint string) *domain.Guild {
	type cand struct {
		g      domain.Guild // copied under mu: writers mutate guilds in place
		hidden bool
		peer   string
	}
	s.mu.RLock()
	var candidates []cand
	for id, g := range s.guilds {
		if g.Kind == "dm" {
			candidates = append(candidates, cand{*g, s.hiddenDMs[id], s.dmPeers[id]})
		}
	}
	s.mu.RUnlock()

	var best *domain.Guild
	bestLive, bestHidden, bestActivity := false, true, int64(-1)
	for i := range candidates {
		c := &candidates[i]
		others, ok := s.dmOtherAccounts(c.g.GroupID)
		if !ok {
			continue // membership unresolvable right now; don't guess
		}
		match := false
		switch len(others) {
		case 1:
			match = others[0] == fingerprint
		case 0:
			// Nobody else in the group (peer never joined, or left): identify the
			// conversation by who it was created for. Notes never matches — it has
			// no recorded peer.
			match = c.peer == fingerprint
		}
		if !match {
			continue
		}
		// A DM received (not created) by this device has no recorded peer yet;
		// note it now so the conversation stays identifiable even if the peer
		// later leaves the group.
		if c.peer == "" && len(others) == 1 {
			s.recordDMPeer(c.g.ID, fingerprint)
		}
		act := s.GuildLastActivity(c.g.ID)
		live := len(others) == 1 || s.dmInvitePending(c.g.ID, fingerprint)
		better := best == nil ||
			(live && !bestLive) ||
			(live == bestLive && ((bestHidden && !c.hidden) || (bestHidden == c.hidden && act > bestActivity)))
		if better {
			best, bestLive, bestHidden, bestActivity = &c.g, live, c.hidden, act
		}
	}
	return best
}

// dmInvitePending reports whether fingerprint has an invite to guildID out.
func (s *Service) dmInvitePending(guildID, fingerprint string) bool {
	s.dmInviteMu.Lock()
	defer s.dmInviteMu.Unlock()
	return s.pendingDMInvites[guildID][fingerprint]
}

// DMRecordedPeer is the account a 1:1 DM was opened with or received from,
// as this device recorded it (dmPeers), or "" for Notes, a group DM, or a
// conversation that predates the record. It is what still names a DM once
// its group no longer does: the peer left, never joined and the invite is no
// longer pending, or the group's state cannot be read on this device.
func (s *Service) DMRecordedPeer(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if p := s.dmPeers[guildID]; p != s.id.Fingerprint() {
		return p
	}
	return ""
}

// recordDMPeer persists which peer a 1:1 DM belongs to (idempotent).
func (s *Service) recordDMPeer(guildID, fingerprint string) {
	s.mu.Lock()
	if s.dmPeers[guildID] == fingerprint {
		s.mu.Unlock()
		return
	}
	s.dmPeers[guildID] = fingerprint
	s.mu.Unlock()
	s.persistDMState()
}

// forgetDMPeer drops a DM's recorded peer, for a 1:1 grown into a group.
func (s *Service) forgetDMPeer(guildID string) {
	s.mu.Lock()
	_, had := s.dmPeers[guildID]
	delete(s.dmPeers, guildID)
	s.mu.Unlock()
	if had {
		s.persistDMState()
	}
}

// peerForFingerprint resolves a connected peer's libp2p ID from its fingerprint.
func (s *Service) peerForFingerprint(fingerprint string) (peer.ID, bool) {
	for _, p := range s.host.Peers() {
		if s.presence(p).Fingerprint == fingerprint {
			return p, true
		}
	}
	return "", false
}
