package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/ZahakJ/concord/internal/chanseal"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
	"github.com/ZahakJ/concord/internal/store"
)

// errSyncDeclined marks a peer that answered our catch-up with an empty body:
// it does not believe we belong to the guild. Distinct from a transport error
// because it means "ask someone else", not "retry this one".
var errSyncDeclined = errors.New("app: peer declined to sync")

// History sync (v2): when a peer (re)connects, we ask it — per guild — for
// everything we missed while offline:
//
//  1. MLS COMMITS. Membership changes must be applied gaplessly; a member that
//     misses one is stranded at an old epoch and can decrypt nothing newer. So
//     the request carries our current epoch and the responder replays, from its
//     commit log, the exact commits that bridge us to its epoch. This is the
//     part that makes offline catch-up possible at all.
//  2. A STATE PAYLOAD, MLS-encrypted at the responder's current epoch: the
//     guild snapshot (name, channels created while we were away), the member
//     profile roster, and per-channel message rows — including edits, deletes,
//     pins, and reactions of messages we already hold (state snapshots, not
//     action replay).
//
// Trust note: the payload is the responding member's local copies, and the
// responder attests nothing about who produced any of it. What used to follow
// from that — "not re-verified against each original sender" — is no longer true
// of the parts that carry an author's own signature. Messages, stories, pack
// records and archive manifests each prove themselves on arrival against the key
// that signed them, so the member serving the payload is a courier rather than a
// witness (recordsig.go). What is still taken on their word is the guild
// snapshot, the profile roster, categories and events, and the destructive
// reconcile of rows we already hold — which is why that last one is gated on the
// owner and designated sync hosts rather than on any member.
// Message saves are idempotent by ID and state adoption is newest-wins, so
// overlapping syncs against several members are harmless.

// syncOverlap is subtracted from the per-channel time cursor (the floor, see
// store/syncmarks.go), which is only what a peer we hold no mark for is asked
// from. Its ONLY job is sender clock skew: the floor is a send time, so a
// message we never received from a peer whose clock runs behind ours would
// otherwise fall below it and stay invisible forever. A peer we hold a mark for
// is asked by its own change numbers, where clocks do not enter into it.
//
// It was five minutes, which meant every reconcile re-shipped the last five
// minutes of every active channel — and a chat message can carry an inline
// base64 image, so on a busy channel that was megabytes an hour to re-send rows
// the peer already had. A minute absorbs any clock a phone or laptop keeps
// (NTP-disciplined devices sit inside a second, and a device further out than a
// minute is not saved by five either — that just moves the cliff), while
// costing a fifth of the traffic.
const syncOverlap = time.Minute

// maxSyncPayload caps the marshalled payload well below the transport's 1 MiB
// frame limit (inline base64 images make single messages large). Truncation is
// safe: the rows served are a prefix of what was asked for, the requester's
// mark (or, against an older peer, its floor) advances over exactly that
// prefix, so the next round continues where this one stopped — and
// syncResponse.More asks for that round now rather than on the next beat.
const maxSyncPayload = 700 * 1024

// syncMessagesPerChannel bounds one channel's contribution to a single response.
const syncMessagesPerChannel = 200

// heldPerChannel and heldPerRequest bound the digests a request carries to say
// which rows the requester already holds (syncMarks.Held): sixteen hex
// characters each, so the whole allowance is under 80 KiB, and only the first
// sync with a peer comes anywhere near it. Leaving digests out is always safe —
// the responder simply sends those rows.
const (
	heldPerChannel = 1000
	heldPerRequest = 4000
)

// maxSyncRounds bounds one peer's catch-up. Two rounds were always needed when
// applied commits moved our epoch (history encrypted beyond our old reach
// becomes readable); the third covers a payload the budget truncated.
const maxSyncRounds = 3

type syncRequest struct {
	GuildID string           `json:"guildId"`
	Epoch   uint64           `json:"epoch"`           // requester's current MLS epoch
	Since   map[string]int64 `json:"since,omitempty"` // channelID -> UnixNano cursor (overlap already applied)
	// Have is what the requester already holds, as content hashes (syncdigest.go).
	// Absent from older peers, which reads as nil: serve the full snapshot, as
	// this protocol always did.
	Have *syncDigest `json:"have,omitempty"`
	// OwnerChain says the requester owns the guild and reads a commit chain
	// it is not seated in for what it is (ownerchain.go): a responder whose
	// tree does not seat it may answer with the commits alone. Absent from
	// older peers, which a responder whose tree does not seat them declines,
	// as it always did.
	OwnerChain bool `json:"ownerChain,omitempty"`
	// Marks is where the requester stands in the responder's own change
	// numbering (store/syncmarks.go). Its presence is what says the requester
	// keeps marks at all; an older peer sends none and is answered by Since in
	// send order, exactly as before. An older responder ignores it and answers
	// Since, which is why Since is still always sent.
	Marks *syncMarks `json:"marks,omitempty"`
	// Panels: this build takes panel cells, and holds these (panelsync.go).
	PanelsOK bool                 `json:"pno,omitempty"`
	Panels   map[string]panelHave `json:"pn,omitempty"`
	// PanelSkip: panels whose cells this requester dropped from this
	// responder's last answers for want of the anchor; not to be sent again.
	PanelSkip []string `json:"pskip,omitempty"`
	// NeedKeys: channel and audience keys this requester holds sealed frames
	// for and no grant of (chanlane.go, keysWaited). A responder that holds
	// such a grant, wrapped to the requester, sends it. Older responders
	// ignore it.
	NeedKeys []keyAsk `json:"needKeys,omitempty"`
}

// syncMarks is the marked half of a request.
type syncMarks struct {
	// Space is the responder numbering the marks below were issued in. A
	// responder whose numbering is different answers as if there were none.
	Space string `json:"space,omitempty"`
	// After is the change number reached per channel; a channel with no entry
	// is asked by its Since instead.
	After map[string]int64 `json:"after,omitempty"`
	// Held is, per channel, store.RowDigest of rows the requester already
	// holds and changed since it last synced with this peer — what the
	// responder would otherwise send straight back.
	Held map[string][]string `json:"held,omitempty"`
}

type syncResponse struct {
	// Commits bridge the requester from its epoch to ours, in order. They are
	// carried in the clear — the same bytes travel the public control topic —
	// and MLS itself authenticates and orders them on apply.
	Commits [][]byte `json:"commits,omitempty"`
	// EpochGap is set when our commit log cannot bridge the requester's epoch
	// (e.g. we joined later than they diverged). No payload accompanies it —
	// they couldn't decrypt one.
	EpochGap bool `json:"epochGap,omitempty"`
	// Epoch is the responder's current MLS epoch. It lets the requester tell a
	// payload it cannot read because the RESPONDER is far behind (their
	// problem) from one it cannot read at an epoch it supposedly shares (a
	// fork — the requester's problem, curable only by a re-add). Absent from
	// older peers, which reads as 0: "responder behind", the harmless verdict.
	Epoch uint64 `json:"myEpoch,omitempty"`
	// Payload is an MLS ciphertext (our current epoch) of syncPayload.
	Payload []byte `json:"payload,omitempty"`
	// More says the byte budget cut the payload short and there is more to
	// serve. The requester asks again straight away instead of waiting out the
	// reconcile beat; its own cursor and digests, which advanced over whatever
	// it just ingested, are what make the next answer a continuation rather
	// than a repeat. Absent from older peers, which reads as false — exactly
	// the old behaviour, one round and wait.
	More bool `json:"more,omitempty"`
}

type syncPayload struct {
	Guild      domain.Guild                `json:"guild"`
	Profiles   map[string]Profile          `json:"profiles,omitempty"`
	Categories []domain.Category           `json:"categories,omitempty"`
	Emoji      []domain.CustomEmoji        `json:"emoji,omitempty"`
	Gifs       []GuildGif                  `json:"gifs,omitempty"`     // GIF-pack records (references, not bytes)
	Events     []domain.Event              `json:"events,omitempty"`   // calendar events, RSVPs included
	GovOps     []json.RawMessage           `json:"govOps,omitempty"`   // signed governance log (roles/bans)
	Messages   map[string][]domain.Message `json:"messages,omitempty"` // channelID -> changed rows
	// Stories are AUTHOR-SIGNED records (story.go), so unlike the rest of this
	// payload they are NOT taken on the responder's word: the applier verifies
	// each signature and the author's membership before storing.
	Stories []storyRecord `json:"stories,omitempty"`
	// StoryDels are author-signed retractions, verified exactly like Stories —
	// a peer who slept through a delete hears it from whoever answers.
	StoryDels []storyDelete `json:"storyDels,omitempty"`
	// Chronicles are OWNER-signed history-archive manifests (chronicle.go),
	// carried raw. Raw is load-bearing twice over: the signature covers these
	// exact bytes, and this is the field most likely to grow one — decoding and
	// re-encoding on the way past would silently strip whatever a newer peer
	// added and leave a manifest nobody could verify again.
	Chronicles []json.RawMessage `json:"chronicles,omitempty"`
	// LinkTable, LinkClaims and LinkUnlinks are the archive-link records
	// (chronlink.go), raw, each self-proving. Older builds ignore them.
	LinkTable   json.RawMessage   `json:"linkTable,omitempty"`
	LinkClaims  []json.RawMessage `json:"linkClaims,omitempty"`
	LinkUnlinks []json.RawMessage `json:"linkUnlinks,omitempty"`
	// LinkFork is the held fork record of the link table (chronlink_fork.go),
	// raw and self-proving. Older builds ignore it.
	LinkFork json.RawMessage `json:"linkFork,omitempty"`
	// BridgePolicies (owner-signed) and BridgePersonas (bridge-signed) are the
	// Discord bridge's records (bridgepolicy.go, mirror.go), raw for the
	// reason Chronicles is. Older builds ignore both.
	BridgePolicies []json.RawMessage `json:"bpol,omitempty"`
	BridgePersonas []json.RawMessage `json:"bper,omitempty"`
	// LinkLooks are members' look records (chronlink_look.go), raw.
	LinkLooks []json.RawMessage `json:"linkLooks,omitempty"`
	// Panel cells the requester lacked, and the panels whose resume point it
	// should keep, at most panelCutMax (panelsync.go).
	Cells    []panel.Cell `json:"cells,omitempty"`
	PanelCut []string     `json:"pcut,omitempty"`
	// SealedCells: a restricted channel's cells, sealed under its key; the
	// grant that opens it rides in Grants.
	SealedCells map[string][]byte `json:"scells,omitempty"`
	// servedBy: the account whose MLS leaf encrypted this payload, as
	// openSyncSealed judges restricted rows by. Not on the wire.
	servedBy string
	// eph: the keys the responder wrapped to this account alone for this
	// answer (audience.go, sealServer), for its gated channels' rows and
	// cells. Not on the wire, never stored.
	eph map[chanseal.ID]ephKey
	// Space names the responder's change numbering, and Through says, per
	// channel, how far through it this payload reached (see syncMarks). Sent
	// only to a requester that keeps marks; absent from older responders.
	Space   string                 `json:"space,omitempty"`
	Through map[string]syncThrough `json:"through,omitempty"`
	// Sealed carries a restricted channel's rows (channelID -> a chanseal
	// frame of the JSON rows), served only to a requester allowed in it, and
	// Grants the grants that open them (chanlane.go). Older builds ignore both.
	Sealed map[string][]byte            `json:"sealed,omitempty"`
	Grants map[string][]json.RawMessage `json:"grants,omitempty"`
	// MinReader is the lowest syncReaderFormat that reads this payload in
	// full (histsync.go). A reader below it says "update Concord" instead of
	// showing what it could parse as if it were everything. Absent from older
	// responders, which reads as 0: anything reads it.
	MinReader int `json:"minReader,omitempty"`
	// HistPending: the responder is itself still waiting for this guild's
	// history (histsync.go), so its answer having run to the end says nothing
	// about whether the requester now holds the guild's history.
	HistPending bool `json:"hpend,omitempty"`
	// RowsDone: every channel's message rows the requester lacked are in this
	// answer; whatever More still promises is pictures, emoji and the like.
	// A guild with megabytes of custom emoji answers More for minutes after
	// its last message row has arrived, and its channels are not loading.
	RowsDone bool `json:"rowsDone,omitempty"`
}

// syncThrough is one channel's position after a payload: every change up to Seq
// has been offered. Done says nothing after it existed when the answer was
// built, which is what lets the requester also move its floor.
type syncThrough struct {
	Seq  int64 `json:"s"`
	Done bool  `json:"d,omitempty"`
}

// handleSyncRequest serves a peer's catch-up request from local state.
func (s *Service) handleSyncRequest(ctx context.Context, from peer.ID, request []byte) ([]byte, error) {
	var req syncRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	s.mu.RLock()
	g, ok := s.guilds[req.GuildID]
	var guild domain.Guild
	if ok {
		guild = g.Clone()
	}
	s.mu.RUnlock()
	if !ok {
		return []byte{}, nil // not in that guild; nothing to serve
	}
	// Only serve guild history to a current member. The payload is MLS-encrypted
	// (members-only anyway), but the commit list is plaintext and MLS Add commits
	// embed joiners' key packages (account pubkeys) — serving them to a non-member
	// who merely knows the guild ID (e.g. a removed/banned member) would leak the
	// membership roster. Membership is checked against the authenticated PeerID.
	// The one exception is the guild's owner, which is served the commits alone
	// (serveOwnerChain), so a device removed while it was away can read its
	// own removal and ask back in.
	if fpr := s.presence(from).Fingerprint; !s.guildHasMember(req.GuildID, fpr) {
		return s.serveOwnerChain(ctx, req, guild, from, fpr)
	}

	var resp syncResponse
	myEpoch, err := s.mls.Epoch(ctx, guild.GroupID)
	if err != nil {
		return []byte{}, nil
	}
	resp.Epoch = myEpoch
	// A member that stands AHEAD of us just asked for catch-up. That request is
	// the one moment we are told, on the record, that our own ratchet is behind,
	// and nothing used to act on it: the stale side of a split kept serving
	// happily and re-examined itself only on the 60-second anti-entropy beat,
	// against whichever single member answered first — which on a fork is very
	// often somebody on our own dead branch, who answers readably and teaches us
	// nothing. Pull from the peer that just told us. In the ordinary case it is
	// the missed-commit backfill we needed anyway; on a fork it is how the
	// stranded half finally gets a verdict. Only the behind side reciprocates,
	// so this cannot ping-pong.
	if req.Epoch > myEpoch && s.claimReciprocalSync(req.GuildID, from) {
		go s.syncGuildFromPeer(req.GuildID, from)
	}
	// A copy that CannotRepairHere answers no one. Its payload is encrypted to
	// the tree it was restored to, which can still seat a member removed since,
	// and whatever it holds is served to whoever that tree seats. The empty
	// body is the ordinary "declined" (errSyncDeclined): the requester asks the
	// next member. The pull above still runs; it is how this copy learns more.
	if s.CannotRepairHere(req.GuildID) {
		return []byte{}, nil
	}
	if req.Epoch < myEpoch {
		rows, err := s.store.CommitsAfter(guild.GroupID, req.Epoch)
		if err != nil || !bridges(rows, req.Epoch, myEpoch) {
			resp.EpochGap = true
			return json.Marshal(resp)
		}
		for _, r := range rows {
			resp.Commits = append(resp.Commits, r.Commit)
		}
	}
	// A requester *ahead* of us gets no commits but still gets the payload: MLS
	// tolerates decrypting a few epochs back, and the mirror-image sync running
	// in the other direction lifts us to their epoch.

	// Gather everything this guild could contribute, then let the requester's
	// digests and the byte budget decide what actually travels (syncdigest.go).
	// Gathering is cheap next to serving: the expensive part of the old
	// behaviour was not reading the icon, it was encrypting and shipping it to
	// somebody who already had it.
	src := s.syncSourceFor(guild.ID, guild, time.Now().Unix())
	src.reqFpr = s.presence(from).Fingerprint
	// Whether WE are a trusted history source for this guild, judged by our own
	// governance state. The requester judges the same question on its own state
	// when it applies what we send; if the two ever disagree the cost is a
	// profile refresh withheld (it still reaches them from the owner, a
	// SyncHost, or its author), never a wrong write.
	src.selfTrusted = s.trustedSyncSource(guild.ID, src.selfFpr)
	src.bridgePersonas = s.personasForSync(guild.ID, req.Have)
	var space string
	if req.Marks != nil {
		space, _ = s.store.SyncSpace()
	}
	// A grant minted against governance this node has not folded means its
	// view of who may read restricted channels may be stale: serve none of
	// them until it catches up (chankeys.go, review P1).
	for _, ch := range guild.Channels {
		// A restricted channel is served only to a requester this node's strict
		// fold allows, and only by a node allowed itself (chanlane.go).
		if s.channelSealed(guild.ID, ch.ID) &&
			(!s.headsClear(guild.ID, ch.ID) || !s.canSeeChannel(guild.ID, ch.ID, src.reqFpr) || !s.canSeeChannel(guild.ID, ch.ID, src.selfFpr)) {
			continue
		}
		sealed := s.channelSealed(guild.ID, ch.ID)
		if req.Marks == nil || space == "" {
			// A requester from before marks: rows changed since its time cursor,
			// in send order, as this protocol always served them.
			msgs, err := s.store.MessagesChangedSince(ch.ID, req.Since[ch.ID], syncMessagesPerChannel)
			if err != nil || len(msgs) == 0 {
				continue
			}
			msgs, _ = botFromFilter(msgs, nil, s.botHistoryFrom(guild.ID, ch.ID, src.reqFpr))
			s.attachOrigins(msgs)
			src.channels = append(src.channels, syncChannelRows{id: ch.ID, rows: msgs, sealed: sealed})
			continue
		}
		// Marked: everything that changed here after the requester's mark, in
		// change order, whatever its stamps say. With no mark for this channel
		// (or one from a numbering this database no longer uses) the requester's
		// time cursor filters instead, still in change order, so the answer
		// still ends at a mark it can keep.
		after, since := int64(0), req.Since[ch.ID]
		if req.Marks.Space == space {
			if a, ok := req.Marks.After[ch.ID]; ok {
				after, since = a, 0
			}
		}
		head, err := s.store.ChannelSeqHead(ch.ID)
		if err != nil {
			continue
		}
		page, err := s.store.MessagesAfterSeq(ch.ID, after, since, syncMessagesPerChannel)
		if err != nil {
			continue
		}
		// A bot granted the channel from a time gets nothing older (BOT-ACCESS.md
		// §3.4). The rows are left out, and the requester's mark still moves
		// past them: they are never for it.
		page.Msgs, page.Seqs = botFromFilter(page.Msgs, page.Seqs, s.botHistoryFrom(guild.ID, ch.ID, src.reqFpr))
		s.attachOrigins(page.Msgs)
		var held map[string]bool
		if hs := req.Marks.Held[ch.ID]; len(hs) > 0 {
			held = make(map[string]bool, len(hs))
			for _, h := range hs {
				held[h] = true
			}
		}
		src.channels = append(src.channels, syncChannelRows{
			id: ch.ID, rows: page.Msgs, marked: true, seqs: page.Seqs,
			after: after, head: head, lastRead: page.LastRead, full: page.Full, held: held, sealed: sealed,
		})
	}
	// The answer must fit one frame of the transport (1 MiB), and the payload
	// travels base64'd inside it beside the commits. An answer past that was
	// never written: the requester saw a closed stream, asked the same
	// question a minute later and got the same nothing, for ever (a new
	// member of a mirrored guild, 28 Dec). The budget is what keeps it in,
	// and this is the backstop if anything in it was under-counted: ask
	// again with half the budget, which only ever means fewer rows, picked up
	// on the next round.
	commitBytes := 0
	for _, c := range resp.Commits {
		commitBytes += base64.StdEncoding.EncodedLen(len(c)) + 4
	}
	budget := maxSyncPayload
	for attempt := 0; ; attempt++ {
		payload, truncated := buildSyncPayloadWithin(src, req.Have, budget)
		payload.Space = space
		payload.MinReader = syncReaderFormat
		// Only the join's own mark (HistoryPending) is advertised: a device
		// that merely never finished a catch-up says so on its own screen
		// (HistoryLoading), but telling others would make two such members
		// call each other's answers incomplete for ever.
		payload.HistPending = s.HistoryPending(guild.ID)
		if v := s.testMinReader.Load(); v != 0 {
			payload.MinReader = int(v)
		} else if v := e2eMinReader(); v != 0 {
			payload.MinReader = v
		}
		z := s.newSealServer(guild.ID, src.reqFpr)
		if s.sealSyncPayload(guild.ID, &payload, z) {
			truncated = true
			payload.RowsDone = false // a gated channel's rows were left for later
		}
		if req.PanelsOK {
			used, _ := json.Marshal(payload)
			var more bool
			var sealed map[string][]panel.Cell
			payload.Cells, sealed, payload.PanelCut, more = s.servePanelCells(guild, src.reqFpr, req.Panels, req.PanelSkip, syncSealedCap-len(used)-4096)
			if s.sealPanelCells(guild.ID, &payload, sealed, z) || more {
				truncated = true
			}
		}
		s.serveAskedGrants(guild.ID, src.reqFpr, req.NeedKeys, &payload)
		raw, err := json.Marshal(payload)
		if err != nil {
			resp.More = false
			return json.Marshal(resp)
		}
		// The ciphertext is the plaintext and a few hundred bytes; base64
		// makes it four thirds of that.
		if fits := base64.StdEncoding.EncodedLen(len(raw)+syncCipherOverhead)+commitBytes+syncFrameSlack <= maxSyncFrame; !fits && attempt < maxSyncShrinks {
			noteSyncShrunk(guild.ID, len(raw), budget)
			budget /= 2
			continue
		}
		resp.More = truncated
		// Encrypt to the group: only members can read the served history.
		if ct, err := s.mls.Encrypt(ctx, guild.GroupID, raw); err == nil {
			resp.Payload = ct
		}
		out, err := json.Marshal(resp)
		if err == nil && len(out) > maxSyncFrame {
			// Still too large (commits alone, or a payload that would not
			// shrink): say so, and answer with what can travel, the commits
			// and the epoch, rather than with nothing.
			noteSyncTooLarge(guild.ID, len(out))
			resp.Payload, resp.More = nil, false
			return json.Marshal(resp)
		}
		return out, err
	}
}

// bridges reports whether rows form a gapless commit chain from afterEpoch+1
// through wantEpoch.
func bridges(rows []store.CommitRow, afterEpoch, wantEpoch uint64) bool {
	next := afterEpoch + 1
	for _, r := range rows {
		if r.Epoch != next {
			return false
		}
		next++
	}
	return next > wantEpoch
}

// syncFromPeer pulls missed state for every shared guild from one peer.
// Best-effort; reports whether every attempted guild sync at least reached the
// peer (so the caller can retry once on transport-level failure).
func (s *Service) syncFromPeer(p peer.ID) bool {
	fpr := s.presence(p).Fingerprint
	s.mu.RLock()
	ids := make([]string, 0, len(s.guilds))
	for id := range s.guilds {
		ids = append(ids, id)
	}
	s.mu.RUnlock()

	reachedAll := true
	for _, id := range ids {
		if !s.guildHasMember(id, fpr) {
			continue // not a member (e.g. a rendezvous node): nothing to ask
		}
		if err := s.syncGuildFromPeer(id, p); err != nil {
			reachedAll = false
		}
	}
	return reachedAll
}

// syncGuildFromAnyPeer tries each connected member of a guild until one sync
// completes. Used when a live commit fails to apply — we detected our own
// epoch gap and need backfill right now. Members holding the SyncHost permission
// (designated always-on hosts) are tried first.
func (s *Service) syncGuildFromAnyPeer(guildID string) {
	// The beat starts one of these per guild every minute whether or not the
	// last one finished, and so does every failed live commit. A peer that
	// takes its full timeout to answer used to stack them: each held a request
	// open against the same members, applied the same commits, and fought the
	// others over the same rows. Now they queue behind the one running and are
	// answered together by one more pass (coalesceSync).
	_ = s.coalesceSync("any|"+guildID, func() error {
		s.syncGuildFromAnyPeerOnce(guildID)
		return nil
	})
}

func (s *Service) syncGuildFromAnyPeerOnce(guildID string) {
	peers := s.syncPeerOrder(guildID)
	declined, reached := 0, 0
	for _, p := range peers {
		err := s.syncGuildFromPeer(guildID, p)
		if err == nil {
			if reached++; reached >= syncPeersPerPass {
				break
			}
			continue
		}
		if errors.Is(err, errSyncDeclined) {
			declined++
		}
	}
	// Everyone we could reach says we are not a member. That is either true —
	// we were removed — or their rosters are stale in a way we cannot fix by
	// asking again, and either way it is worth one line rather than a silent
	// retry loop that outlives the problem.
	if reached > 0 {
		// Level with the members that answered: once enough distinct ones
		// have, handovers may be pinned (ownerpin.go, reviews F1, G1).
		s.maybeGovCaughtUp(guildID)
	}
	if reached == 0 && declined > 0 && declined == len(peers) {
		log.Printf("concord/app: guild %s: every peer declined to sync with us (%d asked)", guildID, declined)
	}
}

// syncPeersPerPass is how many members one guild-wide catch-up completes with.
//
// It used to be one: the first member that answered, which on a steady
// network is the same member beat after beat (the owner and sync hosts are
// always tried first). A message that member never had — missed live by
// everyone but its author — was asked about every minute and found never,
// until a reconnect happened to run a catch-up against the author. A catch-up
// against a member we are already level with is now a few hundred bytes
// (the marks and digests in sync.go answer "nothing new"), so asking a few
// members a beat costs little and puts a bound on how long anything held by
// any of them stays missing.
const syncPeersPerPass = 3

// syncPeerOrder is the order a guild-wide catch-up asks members in: one sync
// host first if there is one (it is the member most likely to hold whatever
// we lack, including commits), then everyone else, the member we have gone
// longest without completing a catch-up with first, so a pass that stops at
// syncPeersPerPass still reaches every member in turn.
func (s *Service) syncPeerOrder(guildID string) []peer.ID {
	peers := s.memberPeers(guildID) // sync hosts first
	s.syncFlightMu.Lock()
	last := make(map[peer.ID]time.Time, len(peers))
	for _, p := range peers {
		last[p] = s.syncedAt[guildID+"|"+p.String()]
	}
	s.syncFlightMu.Unlock()
	if len(peers) == 0 {
		return nil
	}
	firstHost := -1
	for i, p := range peers {
		if !s.memberHasPerm(guildID, s.presence(p).Fingerprint, PermSyncHost) {
			break
		}
		if firstHost < 0 || last[p].Before(last[peers[firstHost]]) {
			firstHost = i
		}
	}
	var out []peer.ID
	rest := make([]peer.ID, 0, len(peers))
	for i, p := range peers {
		if i == firstHost {
			out = append(out, p)
			continue
		}
		rest = append(rest, p)
	}
	sort.SliceStable(rest, func(i, j int) bool { return last[rest[i]].Before(last[rest[j]]) })
	return append(out, rest...)
}

// syncRun is one catch-up in flight, and who is waiting for the next.
type syncRun struct {
	again   bool         // somebody asked while this pass was running
	waiters []chan error // ...and wants the result of the pass after it
}

// coalesceSync runs fn as the only catch-up under key. A caller that finds one
// running does not start a second beside it: it waits for one more pass that
// starts AFTER its request — whatever it wanted to learn may have arrived after
// the running pass sent its question — and every caller that queued during the
// same pass shares that one. So at most one request per key is ever on the wire
// and at most one more is owed, however many triggers fire, and a caller that
// returns has always seen a pass that began after it asked.
func (s *Service) coalesceSync(key string, fn func() error) error {
	s.syncFlightMu.Lock()
	if r, ok := s.syncFlight[key]; ok {
		r.again = true
		ch := make(chan error, 1)
		r.waiters = append(r.waiters, ch)
		s.syncFlightMu.Unlock()
		return <-ch
	}
	if s.syncFlight == nil {
		s.syncFlight = map[string]*syncRun{}
	}
	r := &syncRun{}
	s.syncFlight[key] = r
	s.syncFlightMu.Unlock()

	var owed []chan error
	for {
		err := fn()
		for _, ch := range owed {
			ch <- err
		}
		s.syncFlightMu.Lock()
		if !r.again {
			delete(s.syncFlight, key)
			s.syncFlightMu.Unlock()
			return err
		}
		r.again, owed, r.waiters = false, r.waiters, nil
		s.syncFlightMu.Unlock()
	}
}

// ownLostCommit reports whether a commit that this device could not apply is
// one its own leaf made at its current epoch: sent from this device's own leaf
// index in its tree, under this device's own signature key, and verifying
// against that tree (mls VerifyOwnCommit). That is the only commit a device
// can be stuck on for good, since it holds no path secret for its own lost
// commit; another member's it can apply. It is the proof noteBehind requires.
func (s *Service) ownLostCommit(groupID, commit []byte) bool {
	return s.mls.VerifyOwnCommit(s.ctx, groupID, commit) == nil
}

// noteForkedPeer records that p served a payload we could not read while
// standing strictly ahead of our epoch, and flags the guild. See the call site
// for why "strictly ahead" is the whole of the evidence.
func (s *Service) noteForkedPeer(guildID string, p peer.ID) {
	if s.healedRecently(guildID) {
		// A re-add landed moments ago, so this verdict cannot route another one:
		// flag the guild the way an unproven suspicion always has, and let the
		// ordinary sync-everyone recovery run. See forkEvidenceCooldown.
		s.setOutOfSync(guildID, true)
		return
	}
	s.mu.Lock()
	if s.forkedPeers[guildID] == nil {
		s.forkedPeers[guildID] = map[peer.ID]bool{}
	}
	s.forkedPeers[guildID][p] = true
	s.mu.Unlock()
	s.setOutOfSync(guildID, true)
}

// clearForkedPeer withdraws the fork evidence against one peer — its payload
// just decrypted, so whatever divergence we suspected between the two of us is
// over. It reports whether any evidence still stands for the guild.
func (s *Service) clearForkedPeer(guildID string, p peer.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.forkedPeers[guildID]
	if m == nil {
		return false
	}
	delete(m, p)
	if len(m) == 0 {
		delete(s.forkedPeers, guildID)
		return false
	}
	return true
}

// clearForkEvidence drops every fork verdict for a guild. Used after a re-add
// heal, whose Join replaces our group state outright: nothing we believed about
// our old tree survives it.
//
// It also drops the "seen behind" latch and the owner's taken-out latch
// (noteTakenOut). Its callers are the three events that end both: a heal
// Join, an accepted ResolveStranding, and eviction.
func (s *Service) clearForkEvidence(guildID string) {
	s.mu.Lock()
	delete(s.forkedPeers, guildID)
	s.mu.Unlock()
	s.clearBehind(guildID)
	s.clearTakenOut(guildID)
}

// forkedWith lists the peers a guild's fork verdict currently rests on.
func (s *Service) forkedWith(guildID string) []peer.ID {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]peer.ID, 0, len(s.forkedPeers[guildID]))
	for p := range s.forkedPeers[guildID] {
		out = append(out, p)
	}
	return out
}

// pruneForkEvidence forgets fork verdicts against peers that are no longer
// connected members. The verdict's only use is routing a heal at the branch we
// cannot read, and a peer that has gone offline can neither serve one nor be
// re-examined — leaving its verdict standing would keep the "catching up"
// banner lit with nothing able to clear it, and keep this device refusing to
// admit members for a split that may no longer exist.
func (s *Service) pruneForkEvidence(guildID string) {
	live := map[peer.ID]bool{}
	for _, p := range s.memberPeers(guildID) {
		live[p] = true
	}
	s.mu.Lock()
	m := s.forkedPeers[guildID]
	for p := range m {
		if !live[p] {
			delete(m, p)
		}
	}
	if len(m) == 0 {
		delete(s.forkedPeers, guildID)
	}
	// The same for what we saw of a peer's epoch: a peer that went away is
	// looked at afresh when it comes back, by the sync that precedes a heal.
	a := s.seenAhead[guildID]
	for p := range a {
		if !live[p] {
			delete(a, p)
		}
	}
	if len(a) == 0 {
		delete(s.seenAhead, guildID)
	}
	s.mu.Unlock()
}

// reciprocalSyncWindow bounds how often one member's request may make us sync
// back to it. A guild in mid-repair asks constantly; without a floor we would
// answer each of those asks with a catch-up of our own.
const reciprocalSyncWindow = healRetryInterval

// claimReciprocalSync reports whether enough time has passed to pull from this
// peer again on the strength of its own request.
func (s *Service) claimReciprocalSync(guildID string, p peer.ID) bool {
	key := guildID + "|" + p.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastReciprocal == nil {
		s.lastReciprocal = map[string]time.Time{}
	}
	if t, ok := s.lastReciprocal[key]; ok && time.Since(t) < reciprocalSyncWindow {
		return false
	}
	s.lastReciprocal[key] = time.Now()
	return true
}

// trustedSyncSource reports whether a backfill served by this member may perform
// DESTRUCTIVE reconciliation (tombstone/rewrite existing messages, refresh cached
// profiles). The guild owner is always trusted; so is any member holding the
// SyncHost permission — the designated always-on history hosts. An ordinary
// member can still serve gap-fill inserts, just not mutate what we already hold.
func (s *Service) trustedSyncSource(guildID, fpr string) bool {
	if fpr == "" {
		return false
	}
	// The EFFECTIVE owner (not the founding key): destructive-reconciliation
	// trust must follow a transferred crown like every other authority.
	if s.effectiveOwner(guildID) == fpr {
		return true
	}
	return s.memberHasPerm(guildID, fpr, PermSyncHost)
}

// hasProfile reports whether we already hold a cached profile for a fingerprint.
func (s *Service) hasProfile(fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.profiles[fpr]
	return ok
}

// memberSetTTL bounds how long a cached roster answer may be reused.
//
// It is a backstop, not the mechanism: every path that changes a group's
// membership goes through logCommit or a welcome, and both drop the entry
// outright, so a kick is refused on the very next request. The TTL is what
// makes a membership check that we FORGOT to invalidate self-correct in
// seconds instead of never — the cached answers gate serving guild history, and
// "stale forever" is not a failure mode worth risking to save a hash.
const memberSetTTL = 2 * time.Second

// memberSet is one guild's roster, resolved once and reused.
type memberSet struct {
	fprs map[string]bool
	list []string
	// creds is every leaf's credential, one per leaf: two devices of one
	// account are one member above and two leaves here (aloneInGuild).
	creds [][]byte
	// keys maps each account fingerprint to its Ed25519 account key, read
	// from the MLS credentials: the keys channel grants wrap to (chankeys.go).
	keys map[string][]byte
	// unusable: accounts whose key cannot receive a channel key (wrong size,
	// small order). They are left out of every allowed set (review C4).
	unusable map[string]bool
	at       time.Time
}

// guildMemberSet resolves a guild's account fingerprints, from cache when it
// can. Reading the roster means asking the MLS engine, which reloads and
// unmarshals the whole group state (~370µs for a fifty-member group on a fast
// desktop) and then hashing every credential — and this was being done ONCE PER
// PEER PER GUILD in the connect and heal paths, so a dozen guilds and twenty
// connected peers cost a quarter of a second of pure re-derivation on every
// beat. Membership only changes when the epoch does, so the answer is worth
// keeping.
func (s *Service) guildMemberSet(guildID string) *memberSet {
	s.memberSetMu.Lock()
	if c, ok := s.memberSets[guildID]; ok && time.Since(c.at) < memberSetTTL {
		s.memberSetMu.Unlock()
		return c
	}
	s.memberSetMu.Unlock()

	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	creds, err := s.mls.Members(s.ctx, groupID)
	if err != nil {
		return nil
	}
	c := &memberSet{
		fprs:  make(map[string]bool, len(creds)),
		list:  make([]string, 0, len(creds)),
		creds: creds,
		keys:  make(map[string][]byte, len(creds)),
		at:    time.Now(),
	}
	for _, cred := range creds {
		fpr := accountFingerprintOf(cred)
		if fpr == "" || c.fprs[fpr] {
			continue // an account's second device is the same member
		}
		c.fprs[fpr] = true
		c.list = append(c.list, fpr)
		c.keys[fpr] = accountKeyOf(cred)
		if !usableAccountKey(c.keys[fpr]) {
			if c.unusable == nil {
				c.unusable = map[string]bool{}
			}
			c.unusable[fpr] = true
		}
	}
	s.memberSetMu.Lock()
	if s.memberSets == nil {
		s.memberSets = map[string]*memberSet{}
	}
	s.memberSets[guildID] = c
	s.memberSetMu.Unlock()
	s.noteRosterForGovRound(guildID, c)
	return c
}

// forgetMemberSet drops a guild's cached roster. Called wherever the group's
// membership can have moved — every commit we mint or apply, and every welcome
// we accept.
func (s *Service) forgetMemberSet(guildID string) {
	s.forgetMemberSetOnly(guildID)
	// A direct conversation's gossip goes only to its devices (dmgate.go):
	// read them again, now and once more shortly, since some callers drop
	// the entry just before the group itself moves.
	if s.dmGated(guildID) {
		go func() {
			s.refreshDMGate(guildID)
			select {
			case <-s.ctx.Done():
			case <-time.After(dmGateStale):
				s.refreshDMGate(guildID)
			}
		}()
	}
}

func (s *Service) forgetMemberSetOnly(guildID string) {
	s.memberSetMu.Lock()
	delete(s.memberSets, guildID)
	s.memberSetMu.Unlock()
}

// forgetMemberSetForGroup is forgetMemberSet for the paths that hold a group ID
// rather than a guild ID (commit handling works in group IDs).
func (s *Service) forgetMemberSetForGroup(groupID []byte) {
	s.mu.RLock()
	var id string
	for gid, g := range s.guilds {
		if bytes.Equal(g.GroupID, groupID) {
			id = gid
			break
		}
	}
	s.mu.RUnlock()
	if id != "" {
		s.forgetMemberSet(id)
	}
}

// guildHasMember reports whether the fingerprint belongs to a current member
// of the guild's MLS group.
func (s *Service) guildHasMember(guildID, fingerprint string) bool {
	if fingerprint == "" {
		return false
	}
	c := s.guildMemberSet(guildID)
	return c != nil && c.fprs[fingerprint]
}

// GuildHasMember is the exported read of the same question, for the bridge.
func (s *Service) GuildHasMember(guildID, fingerprint string) bool {
	return s.guildHasMember(guildID, fingerprint)
}

// guildMemberFingerprints lists the account fingerprints in a guild's MLS group.
// guildHasMember answers the same question for one person; this is for callers
// that need the whole set and would otherwise walk the roster once per name.
func (s *Service) guildMemberFingerprints(guildID string) []string {
	c := s.guildMemberSet(guildID)
	if c == nil {
		return nil
	}
	return c.list
}

// sharesGuild reports whether the fingerprint is a member of any guild we are
// in — "is this peer a friend", for decisions that aren't about one guild.
func (s *Service) sharesGuild(fingerprint string) bool {
	if fingerprint == "" {
		return false
	}
	s.mu.RLock()
	ids := make([]string, 0, len(s.guilds))
	for id := range s.guilds {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	for _, id := range ids {
		if s.guildHasMember(id, fingerprint) {
			return true
		}
	}
	return false
}

// syncGuildFromPeer runs one guild's catch-up against one peer: request, apply
// commits, apply payload; when commits moved our epoch, one more round picks up
// history that was encrypted beyond our old reach. The returned error reflects
// transport failure only (no response) — content problems are best-effort.
func (s *Service) syncGuildFromPeer(guildID string, p peer.ID) error {
	// One catch-up per guild per peer at a time. The connect tail, a nudge, a
	// reciprocal pull and the beat can all ask for the same pair at once; a
	// second copy beside the first could only repeat its request and race it
	// over the same commits and rows.
	key := guildID + "|" + p.String()
	return s.coalesceSync(key, func() error {
		err := s.syncGuildFromPeerOnce(guildID, p)
		if err == nil {
			s.syncFlightMu.Lock()
			if s.syncedAt == nil {
				s.syncedAt = map[string]time.Time{}
			}
			s.syncedAt[key] = time.Now()
			s.syncFlightMu.Unlock()
		}
		return err
	})
}

func (s *Service) syncGuildFromPeerOnce(guildID string, p peer.ID) error {
	for round := 0; round < maxSyncRounds; round++ {
		s.mu.RLock()
		g, ok := s.guilds[guildID]
		var guild domain.Guild
		if ok {
			guild = g.Clone()
		}
		s.mu.RUnlock()
		if !ok {
			return nil
		}

		epoch, err := s.mls.Epoch(s.ctx, guild.GroupID)
		if err != nil {
			return nil
		}
		// Where we stand with THIS peer (store/syncmarks.go). Recomputed each
		// round: the last round's answer moved it.
		cur := s.syncCursorFor(guild, p)

		// Say what we already hold, so the responder can answer with the
		// difference instead of rebuilding the whole guild (syncdigest.go).
		// Recomputed each round: the last round's answer is exactly what must
		// not come back again.
		have, skip := s.panelSyncHave(guild, p)
		reqBytes, _ := json.Marshal(syncRequest{
			GuildID: guildID, Epoch: epoch, Since: cur.since,
			Have:       s.syncDigestFor(guildID, guild, time.Now().Unix()),
			Marks:      cur.marks,
			OwnerChain: s.ownsGuild(guildID),
			PanelsOK:   true,
			Panels:     have,
			PanelSkip:  skip,
			NeedKeys:   s.sealedWaiting.keysWaited(guildID),
		})
		if e2eHoldSync() {
			return errors.New("app: catch-up held by the e2e suite")
		}
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		ask := s.host.RequestSync
		if f := s.requestSync.Load(); f != nil {
			ask = *f
		}
		respBytes, err := ask(ctx, p, reqBytes)
		cancel()
		if err != nil {
			// Said, not swallowed: a catch-up that fails the same way every
			// beat is how a member went a day without any history (28 Dec).
			if s.ctx.Err() == nil {
				histDiagState.note(histSyncFailed, guildID, syncFailureReason(err))
			}
			return err
		}
		if len(respBytes) == 0 {
			// An empty body means the peer declined — it does not think we are a
			// member (see handleSyncRequest). Reporting that as success made a
			// single peer with a stale view of the roster stand in for every
			// other member: syncGuildFromAnyPeer stops at the first nil, so we
			// asked one node, were refused, called it done, and repeated that
			// every twenty seconds with nothing in the logs. Say it failed, so
			// the caller moves on to somebody who might answer.
			return errSyncDeclined
		}
		var resp syncResponse
		if json.Unmarshal(respBytes, &resp) != nil {
			return nil
		}

		applied := 0
		// proven is set when a commit our own leaf made at our current epoch
		// verifies against our tree and still cannot be applied
		// (ownLostCommit): evidence of being behind that only this device's
		// own key can have produced (see noteBehind). The epoch numbers in this
		// response are only the peer's word.
		proven := false
		refusedSeat := false
		for _, c := range resp.Commits {
			// Same governance gate as the live control topic: a peer serving us
			// backfill cannot slip in an unauthorized membership change. The
			// author is resolved against our current (pre-apply) member list, so
			// it must be checked before each ApplyCommit as the epoch advances.
			if !s.commitAuthorized(guildID, guild.GroupID, c) {
				break
			}
			// The removal we slept through. A member who was offline for the
			// kick meets it here rather than on the control topic, and it has to
			// be read for what it is before ApplyCommit fails on it — otherwise
			// coming back from a weekend away is indistinguishable from a gap
			// nobody can bridge.
			verdict, seats := s.screenCommit(guildID, guild.GroupID, c)
			switch verdict {
			case commitRemovesThisDevice:
				s.noteEvicted(guildID, evictedKicked)
				return nil
			case commitRefused:
				refusedSeat = true
			}
			if refusedSeat {
				break
			}
			// A commit that does not verify at our epoch cannot apply either,
			// and is no evidence of being behind (ownLostCommit verifies first).
			if verdict == commitUnverified {
				break
			}
			if err := s.mls.ApplyCommit(s.ctx, guild.GroupID, c); err != nil {
				proven = s.ownLostCommit(guild.GroupID, c)
				break
			}
			s.recordCommitSeats(guildID, seats)
			s.logCommit(guild.GroupID, c)
			applied++
		}
		if applied > 0 {
			// Catch-up commits change the roster exactly like live ones do, so
			// re-read which leaves are linked devices — otherwise a device that
			// joined while we were away stays a stranger until the next restart.
			// See the same call on the control topic.
			s.relearnDevices(guild.GroupID)
			// A new device of a contact is news now, not on the next heal tick.
			go s.noteDeviceLeaves()
			s.clearDisprovedEviction(guildID, guild.GroupID)
			s.emitGuildUpdate()
			// The epoch moved: messages that arrived too early for it may be
			// readable now. This is the delivery path for a message that raced
			// its own commit and lost.
			s.retryPendingCiphertexts(guild.GroupID)
		}
		if resp.EpochGap {
			// Nobody reachable can bridge us; surface it rather than dropping
			// messages silently. A later successful sync clears the flag.
			// An EpochGap carries no commit, so it is a claim and never the
			// proven latch: any seated member can send one with any epoch.
			if cur, err := s.mls.Epoch(s.ctx, guild.GroupID); err == nil && resp.Epoch > cur {
				s.noteBehindClaim(guildID, resp.Epoch)
				s.noteAhead(guildID, p)
			}
			s.setOutOfSyncClaim(guildID)
			return nil
		}
		if len(resp.Payload) == 0 {
			// No payload proves nothing about the ratchet: an owner's chain
			// (serveOwnerChain) never carries one, and any responder can send
			// {"epoch":N}. Such an answer never lowers the flag or marks the
			// guild caught up. If we are still behind what it claims, it is
			// what EpochGap is, a claim: the flag goes up, and the heal asks
			// the door, which decides on its own state. That is what moves an
			// owner whose stale governance refuses the chain's first commit.
			if cur, err := s.mls.Epoch(s.ctx, guild.GroupID); err == nil && resp.Epoch > cur {
				s.noteBehindClaim(guildID, resp.Epoch)
				s.noteAhead(guildID, p)
				s.setOutOfSyncClaim(guildID)
			}
			if applied == 0 && !resp.More {
				return nil
			}
			continue
		}
		payloadOK := true
		// complete: this answer is a readable payload from a member that holds
		// the guild's history; newerIn: it carried something this build cannot
		// read. Together they decide the history marks below (histsync.go).
		complete, newerIn, rowsDone := false, false, false
		if len(resp.Payload) > 0 {
			var payload *syncPayload
			var failed map[string]bool
			payloadOK, payload, failed = s.applySyncPayloadFrom(guildID, guild.GroupID, resp.Payload, s.presence(p).Fingerprint)
			if payload != nil {
				complete = !payload.HistPending
				rowsDone = payload.RowsDone
				newerIn = payload.MinReader > syncReaderFormat
				for _, raw := range payload.Chronicles {
					if chronicleFromNewerBuild(raw, guildID, s.effectiveOwner(guildID)) {
						newerIn = true
					}
				}
			}
			if payload != nil && payload.MinReader > syncReaderFormat {
				s.noteNewerFormat(guildID, "history")
			}
			if payload != nil {
				s.advanceSyncCursor(p, cur, payload, failed)
				s.applySyncedCells(guildID, p, payload.Cells, s.openPanelCells(guildID, payload, payload.servedBy), payload.PanelCut)
			}
		}
		// Only a payload we could actually READ proves the ratchet is whole
		// again. Clearing the flag on the epoch numbers alone hid a forked
		// group: both sides at epoch N, different trees, nothing decryptable,
		// banner gone.
		if payloadOK {
			// It proves it about THIS peer, though, and nothing more. Clearing
			// the guild's verdict on any readable answer is what let a fork live
			// forever: both halves of a split are full of members that answer
			// their own side readably, so a verdict set by the far branch was
			// wiped seconds later by somebody on ours, the flag never latched,
			// and no heal was ever attempted. Withdraw the evidence against this
			// peer, and clear the guild only when none stands.
			// A member still at an old epoch answers readably too. While the
			// latch traps this copy, that proves nothing: the flag stays up.
			s.clearBehindIfLevel(guildID, guild.GroupID)
			// A member that a claim said was ahead of us, or any other, has
			// just answered readably: the claim, which nobody proved, goes.
			if len(resp.Payload) > 0 {
				s.dropBehindClaim(guildID)
			}
			s.markCaughtUp(guildID)
			// A catch-up that ran to the end: every channel still empty now is
			// empty, not loading (histsync.go).
			if complete && (rowsDone || !resp.More) {
				histDiagState.caughtUp(guildID)
				s.noteHistoryDone(guildID)
				if s.clearHistoryPending(guildID) {
					s.emitGuildUpdate()
				}
			}
			if complete && !newerIn && s.trustedSyncSource(guildID, s.presence(p).Fingerprint) {
				s.clearNewerFormat(guildID)
			}
			// Nor does it lower the flag for an owner's device whose leaf was
			// taken out (noteTakenOut): a member that has not applied that
			// removal yet still answers readably, at the old epoch.
			if !s.clearForkedPeer(guildID, p) && !s.CannotRepairHere(guildID) && !s.takenOutLatched(guildID) {
				s.setOutOfSync(guildID, false)
			}
		} else if cur, err := s.mls.Epoch(s.ctx, guild.GroupID); err == nil && resp.Epoch >= cur {
			// We stand at (or past) the responder's epoch and still cannot read
			// what they encrypt: no amount of commit bridging fixes that. Forked
			// or corrupted local state — flag it, which is what routes us to the
			// re-add heal.
			if resp.Epoch > cur {
				// Strictly ahead of us, handed us the very commits meant to
				// bridge the gap, and we still cannot read a word: the trees
				// diverged. That is remembered against this peer until its
				// payload decrypts (which is what a repair looks like) or a heal
				// re-joins us, rather than until the next member answers.
				//
				// The strictness matters. At EQUAL epochs both halves of a fork
				// would hold evidence against each other, both would fly the
				// banner, and handleInviteRequest's refuse-while-stranded rule
				// would make each decline the re-add that is the only cure —
				// two committers deadlocked. Only a peer we are demonstrably
				// BEHIND can strand us, so only that verdict is kept; the equal
				// case stays the transient flag it has always been, and the next
				// commit on either branch breaks the tie.
				// The unreadable payload and the epoch are this peer's word
				// too (bytes that decrypt to nothing, and a number). Only a
				// commit that verifies makes it the proven latch, at the one
				// epoch past ours that the commit proves.
				if proven {
					s.noteBehind(guildID, cur+1)
				} else {
					s.noteBehindClaim(guildID, resp.Epoch)
				}
				s.noteAhead(guildID, p)
				s.noteForkedPeer(guildID, p)
			} else {
				s.setOutOfSync(guildID, true)
			}
		}
		if applied == 0 && !resp.More {
			// The epoch didn't move and the responder served everything it had
			// for us: another round would repeat this one.
			return nil
		}
	}
	return nil
}

// applySyncPayload decrypts a served payload and folds it into local state:
// guild snapshot, profile roster, and message rows/state. It reports whether
// the payload could be read at all — false means our group state cannot
// decrypt what a current member encrypted at their epoch, the signature of a
// gap or fork that still needs repair.
func (s *Service) applySyncPayload(guildID string, groupID, ciphertext []byte, srcFpr string) bool {
	ok, _, _ := s.applySyncPayloadFrom(guildID, groupID, ciphertext, srcFpr)
	return ok
}

// applySyncPayloadFrom is applySyncPayload that also hands back the decoded
// payload (nil when there was none to read) and the channels whose rows could
// not all be stored — the two things the sync cursor needs to advance.
func (s *Service) applySyncPayloadFrom(guildID string, groupID, ciphertext []byte, srcFpr string) (bool, *syncPayload, map[string]bool) {
	dec, err := s.mls.Decrypt(s.ctx, groupID, ciphertext)
	if err != nil {
		return false, nil, nil
	}
	var payload syncPayload
	if json.Unmarshal(dec.Plaintext, &payload) != nil {
		return true, nil, nil // readable but malformed: the ratchet itself is fine
	}
	// A backfill is only as trustworthy as its server for anything that MUTATES
	// state we already hold (tombstoning/rewriting messages, overwriting cached
	// profiles). Gap-fill inserts stay open to any member so ordinary catch-up
	// works; destructive reconcile is limited to the guild owner and designated
	// SyncHost members. Forging a brand-new message attributed to another member
	// used to be the residual gap here; it is now the author's own signature that
	// answers it, not this flag (see the message loop at the bottom).
	trusted := s.trustedSyncSource(guildID, srcFpr)

	// Channels created while we were away (addChannel is idempotent and
	// subscribes topics); adopt a rename the same way receiveGuildMeta would.
	for _, ch := range payload.Guild.Channels {
		if !sanitizeChannelRefs(&ch) {
			continue
		}
		ch.GuildID = guildID
		// A view is not taken from a served record: any member may answer a
		// sync, and every view was set by a signed op, so the log in this
		// same payload gives it (settleChannelLayout below) or nobody set it.
		ch.View = ""
		s.addChannel(guildID, ch)
	}
	// Adopt the guild profile (icon/banner/description) the peer served — the
	// catch-up path for a member that was offline when the owner changed the
	// logo, so the gossip'd guild_profile update never reached it. Only
	// non-empty values are taken, so a peer that simply hasn't learned the new
	// image yet can't clobber ours back to blank. Images are validated
	// defensively, same as receiveGuildMeta. The name is settled further down,
	// once the governance log in this payload is in (adoptSyncedGuildName).
	validImg := func(v string) bool {
		return strings.HasPrefix(v, "data:image/") && len(v) <= maxGuildImageBytes
	}
	s.mu.Lock()
	if g, ok := s.guilds[guildID]; ok {
		changed := false
		if payload.Guild.Icon != "" && g.Icon != payload.Guild.Icon && validImageDataURI(payload.Guild.Icon, maxGuildImageBytes) {
			g.Icon = payload.Guild.Icon
			changed = true
		}
		if payload.Guild.Banner != "" && g.Banner != payload.Guild.Banner && validImg(payload.Guild.Banner) {
			g.Banner = payload.Guild.Banner
			changed = true
		}
		if payload.Guild.Description != "" && g.Description != payload.Guild.Description {
			g.Description = payload.Guild.Description
			changed = true
		}
		if changed {
			gc := g.Clone()
			s.mu.Unlock()
			_ = s.store.SaveGuild(gc)
			s.emitGuildUpdate()
		} else {
			s.mu.Unlock()
		}
	} else {
		s.mu.Unlock()
	}

	selfFpr := s.id.Fingerprint()
	for fpr, p := range payload.Profiles {
		if fpr == selfFpr {
			// Our own account's profile, served back to us. Only another device
			// of THIS account may move it (srcFpr is certificate-authenticated);
			// any member can put our fingerprint in a roster, and adopting that
			// would let a neighbor rewrite our identity on our own screen. This
			// is the offline catch-up lane for linked devices — the device hello
			// covers the same ground, sync covers it again for good measure.
			if srcFpr == selfFpr && !s.testNoSyncProfile.Load() {
				s.AdoptLinkedProfile(p)
			}
			continue
		}
		// A guild's roster speaks only for the guild's members. Anyone else's
		// profile in it is a fingerprint the responder chose, and adopting it
		// would let one member seed our cache for strangers.
		if !s.guildHasMember(guildID, fpr) {
			continue
		}
		// A bot declaration only narrows who gets a key, but a false one
		// about a person would keep them out until the owner decides: taken
		// from the account itself or a trusted source only (review L3).
		if p.Bot && (trusted || fpr == srcFpr) {
			s.noteDeclaredBot(fpr)
			s.autoMarkBot(guildID, fpr, false)
		}
		// An untrusted backfill may fill in profiles we don't know yet, but must not
		// overwrite a member's cached identity. Trusted sources (owner/SyncHost) may
		// refresh — and so may the member itself for its OWN row (fpr == srcFpr):
		// the same author-binding the gossip announce enforces, so a returning peer
		// can hand us the fresh status it set while we were apart.
		if !trusted && fpr != srcFpr {
			if s.hasProfile(fpr) {
				continue
			}
			// Even a first fill is taken for its looks only. MailboxPub routes
			// this member's offline mail, and a key a third party supplied would
			// send it to whoever holds the matching private half. The edit stamp
			// goes too: a copy stamped far in the future would win every later
			// comparison in learnProfile and lock the member's own announce —
			// and with it their real key — out for good. Stampless, the real
			// copy replaces it the moment it arrives.
			p.MailboxPub = nil
			p.UpdatedAt = 0
			// Nor its word that the member is a bot (review L3, A3): the
			// sender rule leaves an undecided declared bot out of every key
			// where bots are kept out, and under the bot rule that is every
			// sealed channel, so a third party's "bot" about a person would
			// cut them off from this device's messages.
			p.Bot = false
		}
		s.learnProfile(fpr, p)
	}
	for _, c := range payload.Categories {
		if acceptableCategory(c) {
			c.GuildID = guildID
			_ = s.store.SaveCategory(c)
		}
	}
	// Calendar events ride the snapshot so a member who joins AFTER an event
	// was created still converges on it — the event_upserted gossip they never
	// received is not replayed. Trust and merge rules live in applySyncedEvent.
	for _, ev := range payload.Events {
		s.applySyncedEvent(guildID, ev)
	}
	s.ingestGovOpsRaw(guildID, payload.GovOps)
	s.noteGovResponder(guildID, srcFpr)
	s.noteGovSynced(guildID)
	// A device that could not confirm this guild's founder takes it from any
	// record that verifies against the group id, whoever served it, and from
	// the log that just arrived (founderpin.go).
	if s.OwnerUnverified(guildID) {
		s.auditFounder(guildID, payload.Guild.OwnerID)
	}
	// The name, after the log it is checked against. See adoptSyncedGuildName.
	s.adoptSyncedGuildName(guildID, payload.Guild.Name)
	s.settleMu.Lock()
	logged := s.loggedChannels(guildID)
	s.settleChannelLayoutFrom(guildID, logged)
	s.adoptServedForumBanners(guildID, logged, payload.Guild.Channels)
	s.settleMu.Unlock()

	// Pack records, AFTER the governance ops, for the reason the archives below
	// give: the op that granted somebody Manage Guild may be arriving in this very
	// response, and judging their emoji against a state that predates it would
	// refuse a record that is about to be perfectly legitimate.
	// Custom emoji and GIF-pack records are metadata only (a GIF's bytes are
	// fetched on demand), so a member who joins after one was added still learns
	// it here — the gossiped announcement they missed is not replayed.
	//
	// THE OLD TRUST BOUNDARY, and why it is gone. The gossip path checks that the
	// announcing member holds PermManageGuild; this path could not, because
	// catch-up is served by whichever member answered rather than by the admin
	// who created the record, and requiring the responder to be an admin would
	// stop an ordinary member handing over a pack that is legitimately theirs to
	// relay. The consequence was real: a member without Manage Guild could inject
	// a pack record, or replace an existing emoji's image, by serving a doctored
	// snapshot.
	//
	// The record now carries the creating admin's own signature, so the question
	// is asked of the right person. Both lanes ask the identical thing of the
	// identical member — does the AUTHOR hold Manage Guild — and neither has to
	// trust the messenger. Unlike a message, this one FAILS CLOSED on an absent
	// signature too: a pack record is a claim of authority, not of authorship,
	// and an unsigned claim of authority is precisely the injection that was
	// being blocked. Records added before signatures existed keep working on the
	// devices that already hold them; they simply stop spreading on nobody's
	// word, and an admin re-adding one takes a few seconds.
	packPerm := map[string]bool{}
	packRefused := 0
	for _, e := range payload.Emoji {
		if !s.authorizedPackRecord(guildID, e.Author, e.Sig, emojiSigningBytes(guildID, e), packPerm) {
			packRefused++
			continue
		}
		s.applyCustomEmoji(guildID, e)
	}
	for _, g := range payload.Gifs {
		if !s.authorizedPackRecord(guildID, g.Author, g.Sig, gifSigningBytes(guildID, g), packPerm) {
			packRefused++
			continue
		}
		s.applyGuildGif(guildID, g)
	}
	refusedPacks.note(packRefused, "backfilled pack records", srcFpr)

	// History archives, AFTER the governance ops in the same payload. The order
	// is the whole of the interlock: a manifest is only accepted from the guild's
	// EFFECTIVE owner, and the op that moved the crown may be arriving in this
	// very response. Applying the ops first means a member who slept through a
	// transfer learns of it and of the new owner's archive in one round instead
	// of dropping the archive and waiting a beat to be offered it again.
	//
	// Nothing here is taken on the responder's word — see applySyncedChronicles.
	s.applySyncedChronicles(guildID, payload.Chronicles)
	// Archive links after the archive they point into, for the same reason.
	s.applySyncedLinks(guildID, payload.LinkTable, payload.LinkClaims, payload.LinkUnlinks, payload.LinkLooks)
	if len(payload.LinkFork) > 0 && s.ingestLinkFork(guildID, payload.LinkFork) {
		s.emitGuildUpdate()
	}

	// The bridge policy after the governance ops for the chronicle's reason
	// (it is the effective owner's), and its personas after it, since they are
	// taken only from the bridge it names.
	s.applySyncedBridgePolicies(guildID, payload.BridgePolicies)
	s.applySyncedPersonas(guildID, payload.BridgePersonas)

	// Stories: the responder attests NOTHING for these — this payload is just
	// whatever the serving member's disk says, and "trusted" above only covers
	// mutating state we already hold. Each record must prove itself: the
	// author's signature is verified against our roster's key for them, and
	// the author's membership is re-checked, in applySyncedStory — the same
	// per-record proof the message loop below now applies to chat rows.
	storyChanged := false
	for _, rec := range payload.Stories {
		if s.applySyncedStory(guildID, rec) {
			storyChanged = true
		}
	}
	// Retractions AFTER inserts, so a payload carrying both a story and its
	// own delete nets out to deleted, whatever order the responder built it in.
	for _, d := range payload.StoryDels {
		if s.applyStoryDel(guildID, "", d, 0) {
			storyChanged = true
		}
	}
	if storyChanged {
		s.emitStory(guildID)
	}

	// Who served this, as an account: MLS authenticated the payload's sender
	// leaf, and accountKeyOf folds a linked device onto its account exactly as
	// the live lane does for a frame.
	servedBy := accountKeyOf(dec.SenderID)
	if s.frameFlagged(guildID, dec) {
		// A flagged leaf vouches for nobody's unsigned rows (seatcheck.go).
		servedBy = nil
	}
	self := s.id.Fingerprint()
	// Restricted channels: open what came sealed, refuse what came from a
	// responder not allowed in the channel (chanlane.go).
	s.openSyncSealed(guildID, &payload, accountFingerprintOf(dec.SenderID))
	payload.servedBy = accountFingerprintOf(dec.SenderID)
	anyNew := false
	refused := 0
	failed := map[string]bool{}
	arrived := s.guildArrivedNano(guildID)
	attested := make(map[string][]domain.Message, len(payload.Messages))
	signs := &syncedSigners{}
	for chID, msgs := range payload.Messages {
		// Only this guild's own channels: the payload was read under its group,
		// and trust in it (trustedSyncSource) was judged in this guild.
		s.mu.RLock()
		owner, tracked := s.channelToGuild[chID]
		s.mu.RUnlock()
		if !tracked {
			failed[chID] = true
			continue
		}
		if owner != guildID {
			// Nothing was stored for it, so the cursor does not move over it.
			failed[chID] = true
			continue
		}
		// Signatures first, over the whole payload, so that what its signed
		// rows prove about an account is known before any unsigned row naming
		// that account is judged, whichever channel or order they came in.
		kept := make([]domain.Message, 0, len(msgs))
		for _, m := range msgs {
			// Never accept action kinds through sync (state already snapshotted)
			// or rows claiming a different channel than the one they came under.
			if m.ChannelID != chID || !store.IsSyncedKind(m.Kind) {
				continue
			}
			// THIS is the row §13 named. The responder attests nothing about who
			// wrote these words — the payload is their disk, and their disk is
			// whatever they chose to put in it. A signature that does not verify
			// is refused outright; one that is absent is kept and marked, because
			// refusing it would delete every guild's pre-signature history rather
			// than protect anyone (recordsig.go states the reasoning in full).
			// What "absent" may still claim is unsignedrule.go's, below.
			if !messageAttestationFrom(&m, servedBy) {
				refused++
				continue
			}
			signs.saw(m)
			kept = append(kept, m)
		}
		attested[chID] = kept
	}
	s.noteSyncedSigners(guildID, signs)
	forged := 0
	for chID, kept := range attested {
		accepted := make([]domain.Message, 0, len(kept))
		for _, m := range kept {
			// An unsigned row another member serves under the name of an
			// account that signs, dated since it began to, is not history: it
			// is what the live lane refuses from that account, by the back
			// door (unsignedrule.go). A row already held keeps its updates.
			if m.Unverified && s.unsignedSinceSigning(guildID, m, signs) {
				if _, held, err := s.store.MessageByID(m.ID); err != nil || !held {
					forged++
					continue
				}
			}
			// A room mirrored from Discord takes rows from its bridge and the
			// owner only, by this lane as by the live one (mirrorOnlyRefuses):
			// a member's own disk is otherwise a way into the room for any
			// device that catches up from it. A row already held keeps its
			// place and its updates.
			if s.mirrorOnlyRefuses(guildID, chID, accountFingerprintOf(m.Sender), m.Sent) {
				if _, held, err := s.store.MessageByID(m.ID); err != nil || !held {
					continue
				}
			}
			// A dashboard channel takes panels only, by this lane as by the
			// live one (dashlock.go). A row already held keeps its place, but
			// is not overwritten by a body the live lane would refuse (an
			// anchor turned to text); a tombstone still goes through.
			if !m.Deleted && s.dashboardLocked(chID, m.Kind, m.Content, m.ReplyTo) {
				continue
			}
			// An origin is kept from a relay only when it proves itself.
			s.screenOrigin(guildID, &m, false)
			m.Unprotected = false // live-lane knowledge only (domain.Message)
			accepted = append(accepted, m)
		}
		// Which rows could be news (syncedIsNews), and are new HERE: a row we
		// already hold that sync merely updated (a reaction, an edit) was
		// announced when it arrived, and announcing it again would ping for it
		// twice. Only the handful inside the live window are looked up.
		news := map[string]bool{}
		now := time.Now()
		for _, m := range accepted {
			// A row nobody proved is never news, whatever date it carries:
			// it chimes for nobody, notifies nobody and reaches no bot as a
			// new message. Its date is the serving member's to choose.
			if !m.Unverified && syncedIsNews(m, arrived, now) {
				if _, held, err := s.store.MessageByID(m.ID); err == nil && !held {
					news[m.ID] = true
				}
			}
		}
		// Rows new here, which alone may bring an archived chat back
		// (resurfaceChat): a row already held that sync updates is no new
		// message. Looked up only for an archived direct chat.
		fresh := s.freshInArchivedChat(chID, accepted)
		// One transaction per batch of rows rather than a commit per statement
		// (store.UpsertSyncedMessages), with the same rules row for row.
		changed, err := s.store.UpsertSyncedMessagesWith(accepted, self, store.SyncRules{
			Trusted:   trusted,
			NotBefore: s.retentionCutoff(guildID, chID, now),
		})
		// A row held without its origin (it reached us first from a build
		// that drops the field) takes it from a copy that carries one, signed.
		for _, m := range accepted {
			if len(m.Origin) > 0 {
				_, _ = s.store.AddMessageOrigin(m)
			}
		}
		if err != nil {
			// A batch was lost to its commit: not stored, so not ours to count
			// as reached. The cursor for this channel stays put and the rows
			// are asked for again. What the cursor advances over is what was
			// served and stored, never what was emitted — a row already held is
			// served, stored by nobody and emitted to nobody, and is still
			// reached.
			failed[chID] = true
		}
		for _, full := range changed {
			anyNew = true
			if full.Deleted {
				// A deleted row taken from history sync keeps no body
				// (store.UpsertSyncedMessage), so its blobs go with it.
				s.releaseBlobs(full.ID)
			}
			// History, not news: a listener that notifies must not treat a
			// week-old row that arrived on the catch-up like a message somebody
			// just wrote (domain.Message.Backfill). But see syncedIsNews: the
			// lane a row arrived by is not the answer.
			full.Backfill = !news[full.ID]
			if fresh[full.ID] {
				s.resurfaceChat(full)
			}
			s.emitMessage(full)
			if !full.Backfill {
				s.noteDelivered(full)
			}
			// After the row is shown, so a held delete it releases is shown last.
			s.releaseSyncedTarget(full.ID)
		}
	}
	refusedMessages.note(refused, "backfilled messages", srcFpr)
	refusedUnsigned.noteBecause(forged, "backfilled messages", srcFpr,
		"that carried no author signature, under an account that signs")
	// Activity that arrived while we were offline must reopen a closed DM, same
	// as a live message would — and is refused for a blocked account for the
	// same reason the live path refuses it.
	if anyNew && !s.dmReopenBlocked(guildID) {
		s.unhideDM(guildID)
	}
	// Again, now the rows are in: an author's own op on a forum post settles
	// only once the post's opening message says who its author is.
	if anyNew {
		s.settleChannelLayout(guildID)
	}
	return true, &payload, failed
}

// syncLiveWindow is how recent a row that arrived by sync may be and still be
// news. It is the window the UI already applies to every message before it
// will chime or notify, so a row inside it is one the UI would have treated as
// live had gossip delivered it.
const syncLiveWindow = time.Minute

// syncedIsNews decides whether a row that history sync stored is news to this
// device, from the row itself rather than from the lane it came by.
//
// Labelling every synced row as history made the answer depend on a race. A
// catch-up runs continuously (the beat, the connect tail, reciprocal pulls),
// and when one already in flight stored a message written a second ago, its
// live delivery arrived second, found a duplicate, and was dropped without an
// emit — so the only event the UI ever saw for it said "history", and nothing
// chimed or notified for a message somebody had just written.
//
// A row is news when it was written inside the live window and after the guild
// arrived on this device (arrival.go's floor) — and, decided by the caller, it
// is new to this device rather than an update to a row already announced.
// These are facts about the row and the device, the same whichever lane wins.
// A week of catch-up stays history; so does anything written before a join,
// however recent.
func syncedIsNews(m domain.Message, arrivedNano int64, now time.Time) bool {
	if m.Sent.UnixNano() <= arrivedNano {
		return false
	}
	age := now.Sub(m.Sent)
	return age < syncLiveWindow && age > -syncLiveWindow
}

// syncCursor is where a request to one peer starts from.
type syncCursor struct {
	since map[string]int64 // per channel: floor less syncOverlap (store/syncmarks.go)
	marks *syncMarks
	local int64 // our own change counter when the request was built
}

// syncCursorFor builds the cursor for a request to p: our marks in p's
// numbering, the time floor for anything without one, and the digests of rows
// that reached us since p last answered.
func (s *Service) syncCursorFor(guild domain.Guild, p peer.ID) syncCursor {
	ids := make([]string, 0, len(guild.Channels))
	for _, ch := range guild.Channels {
		ids = append(ids, ch.ID)
	}
	cur := syncCursor{since: map[string]int64{}, marks: &syncMarks{}}
	cur.local, _ = s.store.SyncCounter()
	space, after, local, err := s.store.SyncMarks(p.String(), ids)
	if err == nil && len(after) > 0 {
		cur.marks.Space, cur.marks.After = space, after
	}
	budget := heldPerRequest
	for _, id := range ids {
		if floor, err := s.store.SyncFloor(id); err == nil {
			if c := floor - syncOverlap.Nanoseconds(); c > 0 {
				cur.since[id] = c
			}
		}
		if budget <= 0 {
			continue
		}
		n := heldPerChannel
		if n > budget {
			n = budget
		}
		held, err := s.store.HeldDigests(id, local[id], n)
		if err != nil || len(held) == 0 {
			continue
		}
		if cur.marks.Held == nil {
			cur.marks.Held = map[string][]string{}
		}
		cur.marks.Held[id] = held
		budget -= len(held)
	}
	return cur
}

// advanceSyncCursor moves our position with p over what its payload served.
//
// A responder that keeps marks says how far it got (Through), and that is
// recorded against p as given: it is a prefix of p's own change order, so it
// is safe however the answer was cut short. Only when p reports a channel done
// does the floor move as well, to the newest send time p served — the floor is
// what we ask peers we hold no mark for, and "p had nothing newer" is the most
// it can honestly say.
//
// A responder from before marks serves rows in send order, cut short by a row
// limit or a byte budget but always as a prefix, so the newest send time it
// served above our cursor is a floor we can keep however the answer ended.
// Update stamps never move either: an edit or a reaction on an old row says
// nothing about which new rows we hold.
func (s *Service) advanceSyncCursor(p peer.ID, cur syncCursor, payload *syncPayload, failed map[string]bool) {
	newestSent := func(chID string, above int64) int64 {
		var top int64
		for _, m := range payload.Messages[chID] {
			if t := m.Sent.UnixNano(); t > above && t > top {
				top = t
			}
		}
		return top
	}
	if payload.Space == "" {
		for chID := range payload.Messages {
			if failed[chID] {
				continue
			}
			if top := newestSent(chID, cur.since[chID]); top > 0 {
				_ = s.store.RaiseSyncFloor(chID, top)
			}
		}
		return
	}
	for chID, th := range payload.Through {
		if failed[chID] {
			continue
		}
		_ = s.store.SetSyncMark(p.String(), chID, payload.Space, th.Seq, cur.local)
		if th.Done {
			if top := newestSent(chID, 0); top > 0 {
				_ = s.store.RaiseSyncFloor(chID, top)
			}
		}
	}
}

// adoptSyncedGuildName settles the guild's name after a catch-up.
//
// A snapshot's name is only what the serving member last heard, and it used to
// be taken as it came. A member the rename had not reached yet answered a sync
// with the old name and put it back — on every device that asked them,
// including the one that made the rename, so an owner could rename a guild and
// watch it quietly revert the next time a lagging member was asked for history.
// Any member could also rename the guild on everybody else this way, since a
// snapshot carries no authority at all.
//
// A rename is a signed guild_rename op in the governance log, and the log is
// ordered the same way on every device, so when it holds one, the newest
// authorized rename is the name and the snapshot's is ignored. Only a guild
// whose log has never recorded a rename (a DM's label, or a guild from before
// the log existed) still takes the served name, as before.
func (s *Service) adoptSyncedGuildName(guildID, served string) {
	name, logged := s.loggedGuildName(guildID)
	if !logged {
		name = served
	}
	if strings.TrimSpace(name) == "" {
		return
	}
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok || g.Name == name {
		s.mu.Unlock()
		return
	}
	g.Name = name
	gc := g.Clone()
	s.mu.Unlock()
	_ = s.store.SaveGuild(gc)
	s.emitGuildUpdate()
}

// loggedGuildName is the name the guild's governance log last gave it: the
// newest guild_rename, in the log's canonical order, whose signer held manage-
// guild at that point. logged is false when the log holds no rename, or the
// guild is a DM, whose label travels only on the meta lane (RenameDM).
//
// A log whose every rename was refused still has an answer, and it is not
// "": that sent adoptSyncedGuildName to the served name, so a member could
// sign a rename nobody honours and then serve the name in a snapshot. The
// guild keeps the name it has here, which is the one it was created or
// joined under, or the last one an authorized member gave it; with none
// here, it stays unnamed rather than take the served one.
func (s *Service) loggedGuildName(guildID string) (name string, logged bool) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	if !ok || g.Kind == "dm" {
		s.mu.RUnlock()
		return "", false
	}
	ops := append([]govOp(nil), s.govOps[guildID]...)
	owner := s.foldAnchorLocked(g)
	kept := g.Name
	s.mu.RUnlock()

	renamed := false
	for _, o := range ops {
		if o.Type == "guild_rename" {
			renamed = true
			break
		}
	}
	if !renamed {
		return "", false
	}
	_, verdicts := replayGuildOpsIn(guildID, owner, ops, true, s.govSigs.verify)
	name = kept
	for _, o := range canonicalOps(ops) {
		if o.Type == "guild_rename" && o.Name != "" && verdicts[o.hash()].Applied {
			name = o.Name
		}
	}
	return name, true
}

// botFromFilter drops the rows sent before from (unix seconds; 0 keeps all),
// and their change numbers with them when seqs is parallel to rows.
func botFromFilter(rows []domain.Message, seqs []int64, from int64) ([]domain.Message, []int64) {
	if from <= 0 {
		return rows, seqs
	}
	parallel := len(seqs) == len(rows)
	kr := rows[:0:0]
	var ks []int64
	for i, m := range rows {
		if m.Sent.Unix() < from {
			continue
		}
		kr = append(kr, m)
		if parallel {
			ks = append(ks, seqs[i])
		}
	}
	if !parallel {
		ks = seqs
	}
	return kr, ks
}
