package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// syncdigest.go makes anti-entropy conditional.
//
// The catch-up request used to say only "I am at epoch N and my newest message
// per channel is T". Everything else in the answer — the guild icon and banner,
// EVERY member's avatar and profile banner, every custom emoji, the whole
// governance log, the events, the GIF records — was rebuilt and re-encrypted
// from scratch on every request, whether or not a single byte of it had
// changed. Two idle peers reconciling each other on the sixty-second beat
// therefore traded megabytes an hour to establish that nothing had happened.
//
// So the requester now states what it already HOLDS, as content hashes, and the
// responder leaves out everything that matches. The hashes are over content,
// never timestamps: a peer that re-saved the same avatar has not changed it.
//
// Compatibility runs both ways, which is why the digests ride in one optional
// field rather than a protocol version:
//
//   - an OLD responder does not know the field, ignores it, and answers exactly
//     as it always did; every filter here is an omission, so a full answer is
//     still correct — the applier is idempotent;
//   - a NEW responder receiving an OLD request sees no digests at all (Have is
//     nil) and serves the full snapshot, byte for byte as before.

// digestBytes is how much of each SHA-256 travels. Eight bytes is 2^64 — a
// collision would mean silently believing a peer holds state it does not, and
// at the few-thousand-item scale of a guild the odds of that are nil, while the
// full 32 would put a member roster's worth of hex in every request.
const digestBytes = 8

// digestRaw hashes bytes that are already canonical (a marshalled op).
func digestRaw(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:digestBytes])
}

// digestOf hashes any value through its JSON encoding. Both sides reach it
// through the SAME accessor (s.CustomEmoji, s.govOpsFor, profileRoster…), so
// the encoding is canonical by construction rather than by convention.
func digestOf(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return digestRaw(raw)
}

// setDigest hashes a collection order-independently: two peers holding the same
// rows in a different order hold the same set. An empty set hashes to "", which
// is also what an absent field decodes to, so "I have none" needs no wire bytes.
func setDigest(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts)
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:digestBytes])
}

// syncDigest is the requester's inventory. Every field is a hash of what the
// requester already holds, so the responder can answer with the difference.
//
// The three guild fields are separate hashes rather than one, so an icon that
// fits the byte budget and a banner that does not are decided independently —
// with a single combined hash the banner that never fits would keep the icon
// looking stale forever and both would be re-sent on every beat.
type syncDigest struct {
	GuildText   string `json:"guild,omitempty"`  // name + description
	GuildIcon   string `json:"icon,omitempty"`   // ≤512 KiB image
	GuildBanner string `json:"banner,omitempty"` // ≤512 KiB image
	// Profiles is per-member (fingerprint -> hash): one member changing their
	// avatar must not re-ship the other forty. It carries every fingerprint the
	// requester holds a profile for, INCLUDING ones it only knows as a blank
	// name, because its presence is also how the responder learns that an
	// overwrite would be refused (see buildSyncPayload).
	Profiles map[string]string `json:"profiles,omitempty"`
	// Emoji is per-name for the same reason: one added emoji must not re-ship
	// every other 256 KiB image in the set.
	Emoji map[string]string `json:"emoji,omitempty"`
	// The rest are cheap text records, so one hash per collection is enough:
	// when it differs the whole (small) collection travels.
	Categories string `json:"cats,omitempty"`
	Gifs       string `json:"gifs,omitempty"`
	Events     string `json:"events,omitempty"`
	Stories    string `json:"stories,omitempty"`
	// GovOps is per-op: the log is append-only and must converge exactly, so the
	// responder sends the ops we lack rather than the whole log. A hash per op
	// costs ~6% of an op's own size, which is what buys the incremental replay.
	GovOps []string `json:"govOps,omitempty"`
	// Chronicles is per-archive, and per-archive costs nothing to be: a
	// chronicle id is already the sha256 of its own manifest, so the inventory
	// is a truncation rather than a hash — the same eight bytes every other
	// entry here spends. One archive is nineteen bytes on the wire, which is
	// what an idle guild pays for the whole feature.
	Chronicles []string `json:"chron,omitempty"`
	// LinkTable is the held link table's digest; LinkClaims and LinkUnlinks
	// inventory the claims and unlinks held, one digest each, so a responder
	// sends only what the requester lacks. Claims are capped at 256 a guild.
	// Unlinks are not (a withdrawal of something held is stored past every
	// cap), so past maxDigestLinkUnlinks the inventory is LinkUnlinkBuckets
	// instead: one digest for each of linkUnlinkBuckets fixed buckets, and the
	// responder sends every unlink in a bucket that differs. The request stays
	// the same size however many unlinks a guild holds.
	LinkTable string `json:"lnkT,omitempty"`
	// LinkFork is the held fork record's digest (chronlink_fork.go).
	LinkFork          string   `json:"lnkF,omitempty"`
	LinkClaims        []string `json:"lnkC,omitempty"`
	LinkUnlinks       []string `json:"lnkU,omitempty"`
	LinkUnlinkBuckets []string `json:"lnkUB,omitempty"`
	// BridgePolicies is per-record, like Chronicles: a guild holds one policy
	// per network. BridgePersonas is per bucket of persona ids (mirror.go):
	// a guild may hold thousands of personas, and an inventory of each would
	// cost more than the records it saves.
	BridgePolicies []string          `json:"bpol,omitempty"`
	BridgePersonas map[string]string `json:"bper,omitempty"`
	// LinkLooks inventories the members' look records the same way, with
	// the same bound and buckets.
	LinkLooks       []string `json:"lnkL,omitempty"`
	LinkLookBuckets []string `json:"lnkLB,omitempty"`
}

// maxDigestOps bounds the op inventory. Past it the oldest ops are left out and
// re-sent (ingest is idempotent and hash-deduped, so that costs bytes, never
// correctness) — a guild with four thousand governance ops is already far
// outside anything this protocol was shaped for.
const maxDigestOps = 4096

// digestProfile hashes a profile's CONTENT. Activity — the now-playing overlay —
// is stripped first: it is ephemeral, never persisted, and travels on live
// announces, so letting it into the hash would make every member's avatar and
// profile banner re-sync each time somebody's music changed track.
//
// Stripping it is only worth anything because nothing ELSE in the profile moves
// with the music either. It used to: the status line a listener broadcast was
// the track title, so their peers hashed a different profile with every song
// while the listener hashed their own stored one, the two never agreed, and
// every anti-entropy beat served the whole profile to settle a difference that
// was already on its way by gossip. The wire status is the user's own now (see
// selfWireProfile), which is what makes this hash stand still.
func digestProfile(p Profile) string {
	p.Activity = nil
	// Mailbox adverts are pinned on arrival and never kept in a stored
	// profile, so our own copy (which carries them) and a peer's copy of it
	// (which does not) must digest alike, or sync would resend it forever.
	p.MailboxPQ = nil
	p.Bot = false // live-only, like Activity
	return digestOf(p)
}

func digestProfiles(m map[string]Profile) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for fpr, p := range m {
		out[fpr] = digestProfile(p)
	}
	return out
}

func digestEmoji(em []domain.CustomEmoji) map[string]string {
	if len(em) == 0 {
		return nil
	}
	out := make(map[string]string, len(em))
	for _, e := range em {
		out[e.Name] = digestOf(e)
	}
	return out
}

func digestCategories(cats []domain.Category) string {
	parts := make([]string, 0, len(cats))
	for _, c := range cats {
		parts = append(parts, digestOf(c))
	}
	return setDigest(parts)
}

func digestGifs(gifs []GuildGif) string {
	parts := make([]string, 0, len(gifs))
	for _, g := range gifs {
		parts = append(parts, digestOf(g))
	}
	return setDigest(parts)
}

func digestEvents(evs []domain.Event) string {
	parts := make([]string, 0, len(evs))
	for _, e := range evs {
		parts = append(parts, digestOf(e))
	}
	return setDigest(parts)
}

// digestStories covers the records and their retractions together: a payload
// carrying both nets out to deleted, so they converge or diverge as one.
func digestStories(recs []storyRecord, dels []storyDelete) string {
	parts := make([]string, 0, len(recs)+len(dels))
	for _, r := range recs {
		parts = append(parts, digestOf(r))
	}
	for _, d := range dels {
		parts = append(parts, digestOf(d))
	}
	return setDigest(parts)
}

// digestChronicles inventories the archives a peer holds. digestRaw over the
// manifest bytes, which is the leading half of the chronicle id itself — so the
// responder can compare without decoding anything, and a manifest carrying a
// field this build cannot read still compares correctly.
func digestChronicles(raws []json.RawMessage) []string {
	if len(raws) == 0 {
		return nil
	}
	out := make([]string, 0, len(raws))
	for _, raw := range raws {
		out = append(out, digestRaw(raw))
	}
	return out
}

const (
	maxDigestLinkUnlinks = 256
	linkUnlinkBuckets    = 64
)

// linkUnlinkBucket is the bucket an unlink's digest falls in.
func linkUnlinkBucket(digest string) int {
	if len(digest) < 2 {
		return 0
	}
	b, err := hex.DecodeString(digest[:2])
	if err != nil || len(b) == 0 {
		return 0
	}
	return int(b[0]) % linkUnlinkBuckets
}

// digestLinkUnlinks is the unlink inventory: one digest per unlink up to
// maxDigestLinkUnlinks, else nil and the bucket digests.
func digestLinkUnlinks(raws []json.RawMessage) (each, buckets []string) {
	if len(raws) <= maxDigestLinkUnlinks {
		return digestChronicles(raws), nil
	}
	return nil, unlinkBucketDigests(raws)
}

// unlinkBucketDigests hashes each bucket's sorted member digests.
func unlinkBucketDigests(raws []json.RawMessage) []string {
	var members [linkUnlinkBuckets][]string
	for _, raw := range raws {
		d := digestRaw(raw)
		i := linkUnlinkBucket(d)
		members[i] = append(members[i], d)
	}
	out := make([]string, linkUnlinkBuckets)
	for i, m := range members {
		sort.Strings(m)
		out[i] = digestRaw([]byte(strings.Join(m, ",")))
	}
	return out
}

// haveList is the requester's inventory of unlinks or of claims.
func haveList(have *syncDigest, unlinks bool) []string {
	if have == nil {
		return nil
	}
	if unlinks {
		return have.LinkUnlinks
	}
	return have.LinkClaims
}

// digestLinkTable is the held table's digest, or "" for none.
func digestLinkTable(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	return digestRaw(raw)
}

func digestOps(ops []json.RawMessage) []string {
	if len(ops) == 0 {
		return nil
	}
	if len(ops) > maxDigestOps {
		ops = ops[len(ops)-maxDigestOps:]
	}
	out := make([]string, 0, len(ops))
	for _, raw := range ops {
		out = append(out, digestRaw(raw))
	}
	return out
}

// guildText is the guild's cheap, non-image profile — the part the applier
// adopts alongside the images.
func guildText(g domain.Guild) string { return g.Name + "\x00" + g.Description }

// sourceDigest hashes one peer's copy of a guild. Requester and responder both
// reach it with a syncSource gathered from the same accessors, so "we hold the
// same thing" is decided by one function rather than by two that have to be
// kept agreeing.
func sourceDigest(src syncSource) *syncDigest {
	d := &syncDigest{
		GuildText:   digestOf(guildText(src.guild)),
		GuildIcon:   digestOf(src.guild.Icon),
		GuildBanner: digestOf(src.guild.Banner),
		Profiles:    digestProfiles(src.profiles),
		Emoji:       digestEmoji(src.emoji),
		Categories:  digestCategories(src.categories),
		Gifs:        digestGifs(src.gifs),
		Events:      digestEvents(src.events),
		Stories:     digestStories(src.stories, src.storyDels),
		GovOps:      digestOps(src.govOps),
		Chronicles:  digestChronicles(src.chronicles),
		LinkTable:   digestLinkTable(src.linkTable),
		LinkFork:    digestLinkTable(src.linkFork),
		LinkClaims:  digestChronicles(src.linkClaims),
		// Same per-record digest as an archive: raw bytes, raw hash.
		BridgePolicies: digestChronicles(src.bridgePolicies),
	}
	d.LinkUnlinks, d.LinkUnlinkBuckets = digestLinkUnlinks(src.linkUnlinks)
	d.LinkLooks, d.LinkLookBuckets = digestLinkUnlinks(src.linkLooks)
	return d
}

// syncSourceFor gathers this peer's copy of a guild. Messages are left to the
// caller: the responder reads them per channel against the requester's cursor,
// and the requester doesn't hash them at all (the cursor already covers them).
// Stories come back unexpired only — filtered here rather than at the applier,
// so a dead record never spends payload budget — newest first, capped per guild.
func (s *Service) syncSourceFor(guildID string, guild domain.Guild, nowUnix int64) syncSource {
	src := syncSource{
		guild:      guild,
		profiles:   s.guildProfileRoster(guildID),
		govOps:     s.govOpsFor(guildID),
		stories:    s.storiesForSync(guildID, nowUnix),
		storyDels:  s.storyDelsForSync(guildID, nowUnix),
		chronicles: s.chroniclesForSync(guildID),
		selfFpr:    s.id.Fingerprint(),
		// Persona records are not gathered here: the responder picks them by
		// the requester's buckets (personasForSync), and the requester's own
		// inventory is read from digests alone (syncDigestFor).
		bridgePolicies: s.bridgePoliciesForSync(guildID),
	}
	if cats, err := s.store.Categories(guildID); err == nil {
		src.categories = cats
	}
	if emoji, err := s.CustomEmoji(guildID); err == nil {
		src.emoji = emoji
	}
	if gifs, err := s.GuildGifs(guildID); err == nil {
		src.gifs = gifs
	}
	if evs, err := s.store.Events(guildID); err == nil {
		src.events = evs
	}
	src.linkTable, src.linkClaims, src.linkUnlinks, src.linkLooks = s.linkRecordsForSync(guildID)
	src.linkFork = s.linkForkForSync(guildID)
	return src
}

// syncDigestFor assembles the inventory the requester sends.
func (s *Service) syncDigestFor(guildID string, guild domain.Guild, nowUnix int64) *syncDigest {
	src := s.syncSourceFor(guildID, guild, nowUnix)
	// guildProfileRoster drops members we only know as a blank name; the
	// inventory must not, because an entry here also says "a row exists for
	// this person, and an untrusted overwrite of it would be refused".
	src.profiles = nil
	d := sourceDigest(src)
	d.Profiles = s.profileDigests(guildID)
	d.BridgePersonas = s.personaBucketDigests(guildID)
	return d
}

// profileDigests hashes the profile we hold for each member of the guild, our
// own included. Unlike guildProfileRoster it does NOT drop members we only
// know as a blank name: the point of an entry here is partly "I already have a
// row for this person", and an untrusted responder may not overwrite such a
// row whatever is in it.
//
// The guild's members only, for the same reason the roster is: the keys of
// this map are fingerprints, and an inventory of every profile we hold, sent
// to whichever member answers a sync, is a list of everyone we know.
func (s *Service) profileDigests(guildID string) map[string]string {
	members := s.guildMemberFingerprints(guildID)
	s.mu.RLock()
	out := make(map[string]string, len(members)+1)
	for _, fpr := range members {
		if p, ok := s.profiles[fpr]; ok {
			out[fpr] = digestProfile(p)
		}
	}
	s.mu.RUnlock()
	out[s.id.Fingerprint()] = digestProfile(s.selfStoredProfile())
	return out
}

// ---- the byte budget ----

// syncBudget charges the WHOLE payload against maxSyncPayload. It used to be
// charged against message rows alone, with the guild snapshot, the roster, the
// emoji set and the governance log all appended before the budget existed —
// which is how a "capped" 700 KiB response reached several megabytes.
type syncBudget struct {
	left      int
	truncated bool
}

// take charges cost, reporting whether it fit. A refusal marks the payload
// truncated, which becomes syncResponse.More and earns the requester another
// round immediately instead of a sixty-second wait.
func (b *syncBudget) take(cost int) bool {
	if cost > b.left {
		b.truncated = true
		return false
	}
	b.left -= cost
	return true
}

// spend charges something that is not up for negotiation (the guild skeleton).
func (b *syncBudget) spend(cost int) {
	if b.left -= cost; b.left < 0 {
		b.left = 0
	}
}

// jsonCost is what one item will actually cost in the marshalled payload, plus
// a little for the comma and key that carry it. Measuring beats estimating here
// because the expensive items are base64 images whose size is the whole point.
func jsonCost(v any) int {
	raw, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(raw) + 8
}

// syncChannelRows is one channel's changed rows, kept as a slice so the
// per-channel order of the guild (not a map's random walk) decides which
// channel is served first when the budget runs out.
type syncChannelRows struct {
	id   string
	rows []domain.Message
	// The rest is set only for a requester that keeps marks (syncMarks): the
	// rows are then in change order, seqs[i] is rows[i]'s change number, and
	// the payload reports how far through them the requester may now consider
	// itself (syncPayload.Through). A requester from before marks gets the rows
	// in send order and none of this.
	marked   bool
	seqs     []int64
	after    int64           // the mark this page started after
	head     int64           // the channel's newest change number, read before the page
	lastRead int64           // the last change number the page read (store.SeqRows.LastRead)
	full     bool            // the page hit its row limit
	held     map[string]bool // row digests the requester says it already holds
	sealed   bool            // a restricted channel: its rows travel sealed (sealSyncPayload)
}

// syncSource is everything the responder gathered locally for one guild, before
// the requester's digests and the byte budget decide what actually travels.
// Plain data on purpose: the filtering below is where the interesting decisions
// are, and a plain value lets a test exercise them without a network.
type syncSource struct {
	guild      domain.Guild
	profiles   map[string]Profile
	categories []domain.Category
	emoji      []domain.CustomEmoji
	gifs       []GuildGif
	events     []domain.Event
	govOps     []json.RawMessage
	stories    []storyRecord
	storyDels  []storyDelete
	// chronicles are owner-signed history-archive manifests, raw. Raw here and
	// raw all the way out: the signature is over these exact bytes.
	chronicles []json.RawMessage
	// linkTable, linkClaims and linkUnlinks are the archive-link records,
	// raw (chronlink.go).
	linkTable   json.RawMessage
	linkFork    json.RawMessage
	linkClaims  []json.RawMessage
	linkUnlinks []json.RawMessage
	// bridgePolicies are owner-signed, bridgePersonas bridge-signed
	// (bridgepolicy.go, mirror.go), raw. bridgePersonas is already only the
	// buckets the requester lacks.
	bridgePolicies []json.RawMessage
	bridgePersonas []json.RawMessage
	linkLooks      []json.RawMessage
	channels       []syncChannelRows
	// selfFpr is the responder's own account fingerprint, reqFpr the
	// certificate-authenticated fingerprint of whoever asked.
	selfFpr string
	reqFpr  string
	// selfTrusted is whether WE are one of this guild's trusted history sources
	// (owner or a SyncHost holder). It decides whether serving a profile the
	// requester already holds would achieve anything — see below.
	selfTrusted bool
}

// buildSyncPayload assembles one response body: everything the requester does
// not already hold, in priority order, up to maxSyncPayload. It reports whether
// anything was left out.
//
// The order is the answer to "what may a cosmetic image displace?" — nothing.
// Governance goes first because it decides who may do what; then the cheap
// structural records; then messages, which are the point of the application;
// and only then avatars, custom emoji and guild art. Nothing dropped is lost:
// every omission is re-offered on the next request, because the requester's own
// digests and message cursor are what asked for it, and they only advance over
// what it actually ingested.
func buildSyncPayload(src syncSource, have *syncDigest) (syncPayload, bool) {
	return buildSyncPayloadWithin(src, have, maxSyncPayload)
}

// buildSyncPayloadWithin is buildSyncPayload against a budget of its own: the
// responder asks again with a smaller one when an answer would not fit the
// transport's frame (handleSyncRequest).
func buildSyncPayloadWithin(src syncSource, have *syncDigest, budget int) (syncPayload, bool) {
	b := syncBudget{left: budget}
	out := syncPayload{Guild: src.guild, Messages: map[string][]domain.Message{}}
	// The images come back at the end, if they are wanted and if they fit.
	out.Guild.Icon, out.Guild.Banner = "", ""
	if have != nil && have.GuildText == digestOf(guildText(src.guild)) {
		// The applier only ever adopts non-empty values, so blanking a field
		// the requester already agrees with is exactly "no news" — including to
		// an old applier, which is why this needed no version negotiation.
		out.Guild.Name, out.Guild.Description = "", ""
	}
	// The skeleton — ids, group id, the channel list — is what makes the rest
	// applicable at all, and it is a few hundred bytes. Charged, never dropped.
	b.spend(jsonCost(out.Guild))

	// 1. Governance. The signed log decides roles and bans; it converges
	//    exactly or the guild's authority is a matter of opinion.
	if len(src.govOps) > 0 {
		var haveOps map[string]bool
		if have != nil {
			haveOps = make(map[string]bool, len(have.GovOps))
			for _, h := range have.GovOps {
				haveOps[h] = true
			}
		}
		for _, raw := range src.govOps {
			if haveOps[digestRaw(raw)] {
				continue
			}
			if !b.take(jsonCost(raw)) {
				break
			}
			out.GovOps = append(out.GovOps, raw)
		}
	}

	// 2. The cheap structural records. Each is all-or-nothing against one set
	//    hash: they are text, so a few kilobytes settles the whole collection.
	if have == nil || have.Categories != digestCategories(src.categories) {
		for _, c := range src.categories {
			if !b.take(jsonCost(c)) {
				break
			}
			out.Categories = append(out.Categories, c)
		}
	}
	if have == nil || have.Events != digestEvents(src.events) {
		for _, e := range src.events {
			if !b.take(jsonCost(e)) {
				break
			}
			out.Events = append(out.Events, e)
		}
	}
	if have == nil || have.Gifs != digestGifs(src.gifs) {
		for _, g := range src.gifs {
			if !b.take(jsonCost(g)) {
				break
			}
			out.Gifs = append(out.Gifs, g)
		}
	}
	if have == nil || have.Stories != digestStories(src.stories, src.storyDels) {
		for _, r := range src.stories {
			if !b.take(jsonCost(r)) {
				break
			}
			out.Stories = append(out.Stories, r)
		}
		// Retractions are tiny and must not be starved by the records they
		// retract, or a deleted story comes back on every sync.
		for _, d := range src.storyDels {
			if !b.take(jsonCost(d)) {
				break
			}
			out.StoryDels = append(out.StoryDels, d)
		}
	}

	// 3. History-archive manifests. Above messages because a manifest is the
	//    only way a member ever learns the archive EXISTS — the pages themselves
	//    are fetched on demand and never travel here — and because it is a
	//    table of contents, not content: a few hundred kilobytes at the very
	//    worst, once, against an archive it makes readable. Per-manifest against
	//    the requester's inventory, like governance ops, since an archive is
	//    immutable and appending a second one must not re-ship the first.
	if len(src.chronicles) > 0 {
		var haveChron map[string]bool
		if have != nil {
			haveChron = make(map[string]bool, len(have.Chronicles))
			for _, h := range have.Chronicles {
				haveChron[h] = true
			}
		}
		for _, raw := range src.chronicles {
			if haveChron[digestRaw(raw)] {
				continue
			}
			if !b.take(jsonCost(raw)) {
				break
			}
			out.Chronicles = append(out.Chronicles, raw)
		}
	}

	// 3b. Archive links: the owner's table, then unlinks, then claims, each
	//     against the requester's inventory. Small records, and an unlink is
	//     the one thing here that must never be starved: a withdrawal a member
	//     has not heard is a link they still draw.
	if len(src.linkTable) > 0 && (have == nil || have.LinkTable != digestRaw(src.linkTable)) {
		if b.take(jsonCost(src.linkTable)) {
			out.LinkTable = src.linkTable
		}
	}
	if len(src.linkFork) > 0 && (have == nil || have.LinkFork != digestRaw(src.linkFork)) {
		if b.take(jsonCost(src.linkFork)) {
			out.LinkFork = src.linkFork
		}
	}
	var unlinkBuckets, lookBuckets, looksHave []string
	if have != nil {
		unlinkBuckets, lookBuckets, looksHave = have.LinkUnlinkBuckets, have.LinkLookBuckets, have.LinkLooks
	}
	for _, set := range []struct {
		raws    []json.RawMessage
		have    []string
		buckets []string
		dst     *[]json.RawMessage
	}{
		{src.linkUnlinks, haveList(have, true), unlinkBuckets, &out.LinkUnlinks},
		{src.linkLooks, looksHave, lookBuckets, &out.LinkLooks},
		{src.linkClaims, haveList(have, false), nil, &out.LinkClaims},
	} {
		held := make(map[string]bool, len(set.have))
		for _, h := range set.have {
			held[h] = true
		}
		// A requester past the unlink inventory's bound sent bucket digests:
		// an unlink is sent when its bucket differs from ours.
		var theirs, ours []string
		if len(set.buckets) == linkUnlinkBuckets {
			theirs, ours = set.buckets, unlinkBucketDigests(set.raws)
		}
		for _, raw := range set.raws {
			d := digestRaw(raw)
			if theirs != nil {
				if i := linkUnlinkBucket(d); theirs[i] == ours[i] {
					continue
				}
			} else if held[d] {
				continue
			}
			if !b.take(jsonCost(raw)) {
				break
			}
			*set.dst = append(*set.dst, raw)
		}
	}

	// 3c. The bridge policy, then its personas: a client draws a mirrored
	//     row from these, and the policy is what says whether to at all.
	if len(src.bridgePolicies) > 0 {
		havePol := map[string]bool{}
		if have != nil {
			for _, h := range have.BridgePolicies {
				havePol[h] = true
			}
		}
		for _, raw := range src.bridgePolicies {
			if havePol[digestRaw(raw)] {
				continue
			}
			if !b.take(jsonCost(raw)) {
				break
			}
			out.BridgePolicies = append(out.BridgePolicies, raw)
		}
	}
	for _, raw := range src.bridgePersonas {
		if !b.take(jsonCost(raw)) {
			break
		}
		out.BridgePersonas = append(out.BridgePersonas, raw)
	}

	// 4. Messages, per channel in the guild's own order. A row that doesn't fit
	//    stops THIS channel only — a smaller row in the next one may still fit,
	//    and the cursor means neither is lost.
	//
	//    For a requester that keeps marks the rows are in change order, so what
	//    is served is always a prefix of them, and the payload says how far the
	//    prefix reached. A row the requester already holds in exactly this state
	//    is not sent at all, but it still counts as reached. A channel served to
	//    the end of a page that did not fill is done: everything up to the head
	//    read before the page has been offered.
	out.RowsDone = true
	for _, ch := range src.channels {
		var through int64
		cut := false
		for i, m := range ch.rows {
			if ch.marked && ch.held[store.RowDigest(m)] {
				through = ch.seqs[i]
				continue
			}
			// What the row really costs on the wire. This was the text plus
			// 256 bytes, and a mirrored row (signature, row signature, the
			// bridge's signed origin) weighs about 800: a member missing a
			// few hundred of them was answered with ~2 MB, past the 1 MiB an
			// answer may be, and the answer was dropped unsent on every beat.
			cost := jsonCost(m)
			if ch.sealed {
				// A restricted channel's rows travel sealed, base64'd: a
				// third again (sealSyncPayload holds back what overflows).
				cost = cost * 4 / 3
			}
			if !b.take(cost) {
				cut = true
				break
			}
			out.Messages[ch.id] = append(out.Messages[ch.id], m)
			if ch.marked {
				through = ch.seqs[i]
			}
		}
		if cut || ch.full || (!ch.marked && len(ch.rows) >= syncMessagesPerChannel) {
			out.RowsDone = false
		}
		if !ch.marked {
			continue
		}
		if !cut && ch.lastRead > through {
			through = ch.lastRead
		}
		done := !cut && !ch.full
		if done && ch.head > through {
			through = ch.head
		}
		if ch.full && !cut {
			// The page, not the budget, stopped this channel: there is more,
			// and the requester should ask for it now rather than next beat.
			b.truncated = true
		}
		if through > ch.after || done {
			if out.Through == nil {
				out.Through = map[string]syncThrough{}
			}
			if through < ch.after {
				through = ch.after
			}
			out.Through[ch.id] = syncThrough{Seq: through, Done: done}
		}
	}

	// 5. Profiles: avatars up to 64 KiB and profile banners up to 256 KiB, so
	//    the heaviest thing in the payload and the reason it needed a budget.
	//    Cheapest first, so a name-only row is never displaced by somebody's
	//    banner, and whatever didn't fit leads the next round.
	type sized struct {
		key  string
		cost int
	}
	var wanted []sized
	for fpr, p := range src.profiles {
		if fpr == src.reqFpr && src.reqFpr != src.selfFpr {
			// Their own profile, served back to them. They will refuse it
			// unless we are another device of their account — only an account's
			// own devices may move its identity — so sending it is pure cost.
			continue
		}
		if have != nil {
			if have.Profiles[fpr] == digestProfile(p) {
				continue // they hold this exact profile already
			}
			if _, known := have.Profiles[fpr]; known && !src.selfTrusted && fpr != src.selfFpr {
				// They already hold a copy, and an untrusted backfill may not
				// overwrite a cached identity (applySyncPayload drops it, in
				// particular to protect MailboxPub). Our own row is the
				// exception the applier makes, and it is the one that matters:
				// it is how a member whose avatar changed while a friend was
				// offline still reaches that friend.
				continue
			}
		}
		wanted = append(wanted, sized{key: fpr, cost: jsonCost(p)})
	}
	sort.Slice(wanted, func(i, j int) bool {
		if wanted[i].cost != wanted[j].cost {
			return wanted[i].cost < wanted[j].cost
		}
		return wanted[i].key < wanted[j].key
	})
	for _, it := range wanted {
		if !b.take(it.cost) {
			break
		}
		if out.Profiles == nil {
			out.Profiles = make(map[string]Profile, len(wanted))
		}
		out.Profiles[it.key] = src.profiles[it.key]
	}

	// 6. Custom emoji — the other unbounded pile of images, same rule.
	wanted = wanted[:0]
	byName := make(map[string]domain.CustomEmoji, len(src.emoji))
	for _, e := range src.emoji {
		byName[e.Name] = e
		if have != nil && have.Emoji[e.Name] == digestOf(e) {
			continue
		}
		wanted = append(wanted, sized{key: e.Name, cost: jsonCost(e)})
	}
	sort.Slice(wanted, func(i, j int) bool {
		if wanted[i].cost != wanted[j].cost {
			return wanted[i].cost < wanted[j].cost
		}
		return wanted[i].key < wanted[j].key
	})
	for _, it := range wanted {
		if !b.take(it.cost) {
			break
		}
		out.Emoji = append(out.Emoji, byName[it.key])
	}

	// 7. The guild's own art, last because it is the most decorative thing here
	//    and the easiest to be a beat late with.
	if src.guild.Icon != "" && (have == nil || have.GuildIcon != digestOf(src.guild.Icon)) {
		if b.take(len(src.guild.Icon) + 32) {
			out.Guild.Icon = src.guild.Icon
		}
	}
	if src.guild.Banner != "" && (have == nil || have.GuildBanner != digestOf(src.guild.Banner)) {
		if b.take(len(src.guild.Banner) + 32) {
			out.Guild.Banner = src.guild.Banner
		}
	}
	return out, b.truncated
}
