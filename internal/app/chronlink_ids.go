package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// Persona ids, their commitments, and consent version 2
// (docs/MIGRATION-DISCORD.md 4.2 and 4.3).
//
// Every archive author has a pid in the table's ids list, made on the
// owner's device from the author map: HMAC under a key only the owner's
// account derives, over the network, the community and the Discord user id
// (or, for an author the export gave no id, the name). Beside it is a
// commitment c to that account, which reveals nothing until its salt is
// published. A mirror author's pid is the bridge's, which it already has.
//
// Consent v2 signs the pid, so a member's consent belongs to one persona and
// no other, whatever names and pictures two personas share. During the
// overlap with builds that know only the v1 claim, a new client signs both
// strings with one id, and puts the pid in the v1 string too, in the place
// the typed Discord name had ("~" and the pid): an owner who strips the v2
// signature still leaves a v1 signature a new build binds to the pid.
//
// Every client keeps the first slot it accepted for each pid of an archive,
// and the first commitment for each pid, and does not take an edition that
// changes either (store.ReplaceLinkTableBound). The rule is kept per
// signer, so it follows the guild's effective owner.

const (
	consentV2Domain   = "concord-persona-consent/v2"
	personaCommitDom  = "concord-persona-commit/v1"
	personaSaltDom    = "concord-persona-salt/v1"
	personaKeyInfo    = "concord-persona-key/v1"
	personaNetDiscord = "discord"

	// evConsent is evidence that rests on a v2 consent alone. A build before
	// it does not know the kind, so the entry has no living evidence there
	// and is drawn with the old name: the safe direction.
	evConsent = "consent"

	bindID    = "id"    // ids: owner pid -> archive author
	bindAlias = "alias" // personas: bridge pid -> archive author
	bindSlot  = "slot"  // mirrorAuthors: bridge pid -> mirror author slot
)

// linkID is one persona's id and commitment.
type linkID struct {
	Author int    `json:"author"`
	Pid    string `json:"pid"`
	C      string `json:"c,omitempty"`
}

// consentSigningBytes is the v2 consent string (4.3). The pid and the offer
// id are signed as their raw bytes; an absent offer is empty.
func consentSigningBytes(guildID string, pid []byte, name string, portrait [32]byte, consentID, key []byte, at int64, offer []byte) []byte {
	var t [8]byte
	binary.BigEndian.PutUint64(t[:], uint64(at))
	return lpString([]byte(consentV2Domain), []byte(guildID), pid, []byte(name), portrait[:], consentID, key, t[:], offer)
}

// personaSalt is r: the first 16 bytes of HMAC(k, salt domain | net |
// community | user), every field length-prefixed.
func personaSalt(k []byte, net, community, user string) []byte {
	b, _ := hex.DecodeString(hmacHex16(k, personaSaltDom, net, community, user))
	return b
}

// personaCommit is c = SHA-256(commit domain | r | net | community | user),
// every field length-prefixed.
func personaCommit(r []byte, net, community, user string) string {
	sum := sha256.Sum256(lpString([]byte(personaCommitDom), r, []byte(net), []byte(community), []byte(user)))
	return hex.EncodeToString(sum[:])
}

// pidMarker is what a new client signs in the v1 claim's typed-name field.
func pidMarker(pid string) string { return "~" + pid }

// markerPid is the pid a v1 typed-name field binds, or "".
func markerPid(typed string) string {
	if p, ok := strings.CutPrefix(typed, "~"); ok && pidRe.MatchString(p) {
		return p
	}
	return ""
}

func pidBytes(pid string) []byte { b, _ := hex.DecodeString(pid); return b }

// pidIndex is each author's pid as the table names it, against an archive
// of n authors: the ids list for the archive's own authors, the mirror
// authors' pids for the slots after them. A pid or an author named twice
// has no pid, so nothing pid-bound can draw it.
func (t linkTable) pidIndex(n int) map[int]string {
	out := map[int]string{}
	pc, ac := map[string]int{}, map[int]int{}
	for _, x := range t.IDs {
		if validLinkID(x, n) {
			pc[x.Pid]++
			ac[x.Author]++
		}
	}
	for i, a := range t.MirrorAuthors {
		if pidRe.MatchString(a.Pid) && validMirrorName(a.Name) {
			pc[a.Pid]++
			ac[n+i]++
		}
	}
	for _, x := range t.IDs {
		if validLinkID(x, n) && pc[x.Pid] == 1 && ac[x.Author] == 1 {
			out[x.Author] = x.Pid
		}
	}
	for i, a := range t.MirrorAuthors {
		if pidRe.MatchString(a.Pid) && validMirrorName(a.Name) && pc[a.Pid] == 1 && ac[n+i] == 1 {
			out[n+i] = a.Pid
		}
	}
	return out
}

func validLinkID(x linkID, n int) bool {
	return pidRe.MatchString(x.Pid) && x.Author >= 0 && x.Author < n && (x.C == "" || hex64Re.MatchString(x.C))
}

// tableBindings is every binding an edition makes, for the first-seen
// check: ids, the bridge aliases and the mirror slots, each kept only where
// the edition names it once.
func tableBindings(t linkTable) ([]store.LinkBinding, []store.LinkCommit) {
	var bs []store.LinkBinding
	var cs []store.LinkCommit
	once := func(kind string, pids []string, slots []string) {
		pc, sc := map[string]int{}, map[string]int{}
		for i := range pids {
			pc[pids[i]]++
			sc[slots[i]]++
		}
		for i := range pids {
			if pc[pids[i]] == 1 && sc[slots[i]] == 1 {
				bs = append(bs, store.LinkBinding{Kind: kind, Pid: pids[i], Slot: slots[i]})
			}
		}
	}
	var pids, slots []string
	for _, x := range t.IDs {
		if validLinkID(x, maxChronicleAuthors) {
			pids = append(pids, x.Pid)
			slots = append(slots, strconv.Itoa(x.Author))
			// A commitment is checked for every pid the edition names, once
			// or not: a second entry for a pid cannot carry another c.
			cs = append(cs, store.LinkCommit{Pid: x.Pid, C: x.C})
		}
	}
	once(bindID, pids, slots)
	pids, slots = nil, nil
	for _, p := range t.Personas {
		if pidRe.MatchString(p.Pid) && p.Author >= 0 && p.Author < maxChronicleAuthors {
			pids = append(pids, p.Pid)
			slots = append(slots, strconv.Itoa(p.Author))
		}
	}
	once(bindAlias, pids, slots)
	pids, slots = nil, nil
	for i, a := range t.MirrorAuthors {
		if pidRe.MatchString(a.Pid) {
			pids = append(pids, a.Pid)
			slots = append(slots, strconv.Itoa(i))
		}
	}
	once(bindSlot, pids, slots)
	return bs, cs
}

// boundOf is an edition's part in the first-seen rule (store.LinkBound):
// its bindings, recorded only for an archive the guild holds, and its
// commitments, always checked. reason is set when the edition contradicts
// itself, giving one pid two commitments, absent included.
func (s *Service) boundOf(guildID string, t linkTable) (b store.LinkBound, reason string) {
	bs, cs := tableBindings(t)
	seen := map[string]string{}
	for _, c := range cs {
		if was, ok := seen[c.Pid]; ok && was != c.C {
			return b, "gives one persona id two commitments"
		}
		seen[c.Pid] = c.C
	}
	b = store.LinkBound{Signer: t.Signer, Bindings: bs, Commits: cs}
	if _, held := s.chronicleByID(guildID, t.Chronicle); held {
		b.Chronicle = t.Chronicle
	}
	return b, ""
}

// LinkRefusal is the last edition by the effective owner this device did
// not take for the first-seen rule, and how many it has refused.
type LinkRefusal struct {
	Count  int    `json:"count"`
	Seq    uint64 `json:"seq"`
	Reason string `json:"reason"`
	At     int64  `json:"at"`
}

func linkRefusalSetting(guildID string) string { return "chronlink.refused." + guildID }

// noteRefusal records and logs an edition refused for its persona ids.
func (s *Service) noteRefusal(guildID string, t linkTable, reason string) {
	log.Printf("link table: an edition of %s by %s at seq %d %s; not taken", guildID, t.Signer, t.Seq, reason)
	r := s.editionRefusal(guildID)
	r.Count++
	r.Seq, r.Reason, r.At = t.Seq, reason, time.Now().Unix()
	if b, err := json.Marshal(r); err == nil {
		_ = s.store.SetSetting(linkRefusalSetting(guildID), string(b))
	}
}

func (s *Service) editionRefusal(guildID string) LinkRefusal {
	var r LinkRefusal
	if v, err := s.store.GetSetting(linkRefusalSetting(guildID)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &r)
	}
	return r
}

// ---- the owner's side: making the ids ----

// personaKey is the owner's key for persona ids in a guild, derived from
// the account seed so that every device of the account makes the same ids.
func (s *Service) personaKey(guildID string) []byte {
	r := hkdf.New(sha256.New, s.id.Seed(), nil, append([]byte(personaKeyInfo+"\x00"), guildID...))
	k := make([]byte, 32)
	if _, err := io.ReadFull(r, k); err != nil {
		return nil
	}
	return k
}

// authorUser is the user field an author's pid and commitment are made
// over: the Discord id, or for an author the export gave none, its name.
func authorUser(e authorMapEntry, name string) string {
	if id := e.discordID(); id != "" {
		return id
	}
	return "name:" + name
}

// fillIDs gives every archive author of m that next names no pid for its
// id and commitment, from this device's author map of the archive. reuse
// maps an author-map user to the id an earlier archive gave it, so that a
// re-import keeps each account's pid and commitment. Nothing is made for an
// author whose pid would collide with another's.
func (s *Service) fillIDs(guildID string, next *linkTable, m chronicleManifest, reuse map[string]linkID) {
	amap, _ := s.loadAuthorMap(guildID)
	if amap == nil || amap.Chronicle != next.Chronicle {
		return
	}
	n := len(m.Authors)
	have := map[int]bool{}
	taken := map[string]bool{}
	for _, x := range next.IDs {
		if validLinkID(x, n) {
			have[x.Author] = true
			taken[x.Pid] = true
		}
	}
	k := s.personaKey(guildID)
	if k == nil {
		return
	}
	type made struct {
		id   linkID
		user string
	}
	var adds []made
	count := map[string]int{}
	for i := 0; i < n; i++ {
		if have[i] {
			continue
		}
		e, ok := amap.author(i)
		if !ok {
			continue
		}
		user := authorUser(e, m.Authors[i].Name)
		x, ok := reuse[user]
		if !ok {
			x = linkID{Pid: PersonaID(k, personaNetDiscord, amap.DiscordServer, user),
				C: personaCommit(personaSalt(k, personaNetDiscord, amap.DiscordServer, user), personaNetDiscord, amap.DiscordServer, user)}
		}
		x.Author = i
		count[x.Pid]++
		adds = append(adds, made{x, user})
	}
	// Bots, deleted accounts and twins first: when a large history gets
	// only as many new ids as fit, these are the names whose consent most
	// needs a pid, and the ones the register holds by default (review 11).
	// Nothing new: no edition-time cost (re-review N3).
	if len(adds) == 0 {
		return
	}
	// Twins: portraits hashed only within a group of one name.
	byName := map[string][]int{}
	for i := 0; i < n; i++ {
		byName[m.Authors[i].Name] = append(byName[m.Authors[i].Name], i)
	}
	twin := map[int]bool{}
	for _, ix := range byName {
		if len(ix) < 2 {
			continue
		}
		seen := map[[32]byte][]int{}
		for _, i := range ix {
			h := portraitHash(m.Authors[i].Avatar)
			seen[h] = append(seen[h], i)
		}
		for _, same := range seen {
			if len(same) > 1 {
				for _, i := range same {
					twin[i] = true
				}
			}
		}
	}
	first := func(i int) bool {
		e, _ := amap.author(i)
		return e.Bot || deletedUserRe.MatchString(m.Authors[i].Name) || twin[i]
	}
	sort.SliceStable(adds, func(x, y int) bool { return first(adds[x].id.Author) && !first(adds[y].id.Author) })
	for _, a := range adds {
		if count[a.id.Pid] != 1 || taken[a.id.Pid] {
			continue
		}
		next.IDs = append(next.IDs, a.id)
	}
}

// reuseIDs maps each user of the earlier archive's author map to the id the
// earlier table gave its author.
func reuseIDs(cur linkTable, prevMap *authorMap, prev chronicleManifest) map[string]linkID {
	out := map[string]linkID{}
	if prevMap == nil {
		return out
	}
	for author, pid := range cur.pidIndex(len(prev.Authors)) {
		if author >= len(prev.Authors) {
			continue
		}
		e, ok := prevMap.author(author)
		if !ok {
			continue
		}
		c := ""
		for _, x := range cur.IDs {
			if x.Pid == pid {
				c = x.C
			}
		}
		out[authorUser(e, prev.Authors[author].Name)] = linkID{Pid: pid, C: c}
	}
	return out
}

// linkIDRoom is about what one more id costs a table.
const linkIDRoom = 160

// ensureLinkIDs publishes an edition when this device is the owner's, holds
// the author map and the table lacks ids it could give. Run in the
// background from the owner's own views and after an import or a locate.
func (s *Service) ensureLinkIDs(guildID string) {
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	m, chronID, ok := s.guildChronicle(guildID)
	amap, _ := s.loadAuthorMap(guildID)
	if !ok || amap == nil || amap.Chronicle != chronID {
		return
	}
	v := s.guildLinkView(guildID)
	if v.HasTable && v.Table.Chronicle == chronID {
		// A table already as full of ids as an edition makes it has no room
		// for one more: another edition would add nothing.
		if row, ok, _ := s.store.LinkTable(guildID); ok && len(row.Raw)+linkIDRoom > maxLinkTableBytes-linkTableReserve {
			return
		}
		trial := linkTable{Chronicle: chronID, IDs: append([]linkID(nil), v.Table.IDs...)}
		s.fillIDs(guildID, &trial, m, nil)
		if len(trial.IDs) == len(v.Table.IDs) {
			return
		}
	} else if v.HasTable {
		return // the carry to a new archive is the import's
	}
	if err := s.publishNextTable(guildID, func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		log.Printf("link table ids: %v", err)
	}
}

// ---- evidence ----

// evidenceUnlinkKind is the kind an unlink names a piece of evidence by: a
// v2 consent shares its id with the v1 claim and is withdrawn with it.
func evidenceUnlinkKind(kind string) string {
	if kind == evConsent {
		return evHand
	}
	return kind
}

// isClaimEvidence: hand or consent, the two kinds that rest on a member's
// claim and are named by its id.
func isClaimEvidence(kind string) bool { return kind == evHand || kind == evConsent }

func (ev linkEvidence) signedPortrait() ([32]byte, bool) {
	var p [32]byte
	if !hex64Re.MatchString(ev.Portrait) {
		return p, false
	}
	b, _ := hex.DecodeString(ev.Portrait)
	copy(p[:], b)
	return p, true
}

// signedAs is the name and portrait a pid-bound piece was signed over: its
// own fields when it carries them, else the author's.
func signedAs(ev linkEvidence, a chronicleAuthor) (string, [32]byte, bool) {
	if ev.Name == "" && ev.Portrait == "" {
		return a.Name, portraitHash(a.Avatar), true
	}
	p, ok := ev.signedPortrait()
	if !ok || len(ev.Name) > maxChronicleNameLen {
		return "", p, false
	}
	return ev.Name, p, true
}

// handLives verifies one piece of hand evidence of key for an author with
// this pid (or none). A v1 claim that binds a pid is honoured only for that
// pid, under its signed name; one that binds none only under the author's
// current name and portrait, as before v2.
func handLives(guildID string, key []byte, pid string, a chronicleAuthor, ev linkEvidence) bool {
	id, _ := hex.DecodeString(ev.ID)
	mp := markerPid(ev.DiscordTyped)
	if mp == "" {
		if ev.Name != "" || ev.Portrait != "" || len(ev.Accept2) > 0 {
			return false
		}
		return identity.Verify(key, claimSigningBytes(guildID, a.Name, portraitHash(a.Avatar), id, key, ev.DiscordTyped, ev.At), ev.Accept)
	}
	if pid == "" || mp != pid {
		return false
	}
	// The v1 signature over the marker is the consent to this pid; the v2
	// signature beside it is for builds that read only v2, and is not
	// checked twice here: one verification a piece, as before v2.
	name, ph, ok := signedAs(ev, a)
	if !ok || (len(ev.Accept2) != 0 && len(ev.Accept2) != 64) {
		return false
	}
	// A piece that says it came from an offer carries the v2 consent that
	// cites it, which is checked: the member signed the offer id, so nobody
	// can say an offer was accepted that was not.
	if ev.Offer != "" {
		o, _ := hex.DecodeString(ev.Offer)
		if len(ev.Accept2) != 64 || !identity.Verify(key, consentSigningBytes(guildID, pidBytes(pid), name, ph, id, key, ev.At, o), ev.Accept2) {
			return false
		}
	}
	return identity.Verify(key, claimSigningBytes(guildID, name, ph, id, key, ev.DiscordTyped, ev.At), ev.Accept)
}

// consentShapeOK is the shape gate for v2-only evidence: hand's, with the
// v2 signature in place of the v1 one and the signed name and portrait
// carried.
func consentShapeOK(ev linkEvidence, selfLink bool) bool {
	if !hex32Re.MatchString(ev.ID) || len(ev.Accept2) != 64 || len(ev.Accept) != 0 || ev.DiscordTyped != "" ||
		!hex64Re.MatchString(ev.Portrait) || len(ev.Name) > maxChronicleNameLen {
		return false
	}
	probe := ev
	probe.DiscordTyped = ""
	probe.Accept = make([]byte, 64)
	return handShapeOK(probe, selfLink)
}

// consentLives verifies v2-only evidence for an author with this pid.
func consentLives(guildID string, key []byte, pid string, ev linkEvidence) bool {
	if pid == "" {
		return false
	}
	p, _ := ev.signedPortrait()
	id, _ := hex.DecodeString(ev.ID)
	return identity.Verify(key, consentSigningBytes(guildID, pidBytes(pid), ev.Name, p, id, key, ev.At, nil), ev.Accept2)
}

// ---- the claim ----

// v2OK checks the v2 half of a claim: a pid in the claim is in its
// v1 string too, and its v2 signature verifies. A claim with no pid is a v1
// claim and passes.
func (c linkClaim) v2OK() bool {
	mp := markerPid(c.Discord)
	if c.Pid == "" && len(c.Sig2) == 0 {
		return mp == "" && c.Offer == ""
	}
	if !pidRe.MatchString(c.Pid) || len(c.Sig2) != 64 || mp != c.Pid {
		return false
	}
	if c.Offer != "" && !hex32Re.MatchString(c.Offer) {
		return false
	}
	return identity.Verify(c.Key, consentSigningBytes(c.Guild, pidBytes(c.Pid), c.Name, c.portraitBytes(), c.idBytes(), c.Key, c.At, c.offerBytes()), c.Sig2)
}

// offerBytes is the offer id the consent accepts, or nil.
func (c linkClaim) offerBytes() []byte {
	if c.Offer == "" {
		return nil
	}
	b, _ := hex.DecodeString(c.Offer)
	return b
}

// pid is the pid the view gives author, or "".
func (v linkView) pid(author int) string { return v.Pids[author] }

// pidAuthor is the author the view gives pid, or -1.
func (v linkView) pidAuthor(pid string) int {
	if v.ByPid != nil {
		if a, ok := v.ByPid[pid]; ok {
			return a
		}
		return -1
	}
	for a, p := range v.Pids {
		if p == pid {
			return a
		}
	}
	return -1
}

// equalKeys: one account key, for the fork intersection.
func equalKeys(a, b []byte) bool { return bytes.Equal(a, b) }

// typedName is the Discord name a member typed into a v1 claim, for
// display: a pid marker is not one.
func typedName(s string) string {
	if markerPid(s) != "" {
		return ""
	}
	return s
}

var (
	errClaimTwinNoID = errors.New("app: another archived author has this name and picture, and this guild's link table gives them no ids yet. The owner has to publish the ids first (opening Link requests on his device does it); until then a request could be moved to the other author")
	errClaimSharedID = errors.New("app: this guild's link table gives this author's id to another author too, so a request cannot name it. The owner has to publish a table that gives every author its own id")
)

// unboundRefusal says why a member may not sign a consent with no pid for
// author: another persona of m has its name and picture, so a v1 consent
// would fit both; or the table names a pid for it that is not its alone.
// m is the archive with its mirror authors.
func unboundRefusal(v linkView, current bool, m chronicleManifest, author int) error {
	if v.HasTable && current {
		n := len(m.Authors) - len(v.Table.MirrorAuthors)
		for _, x := range v.Table.IDs {
			if x.Author == author && validLinkID(x, n) {
				return errClaimSharedID
			}
		}
		if i := author - n; i >= 0 && i < len(v.Table.MirrorAuthors) && pidRe.MatchString(v.Table.MirrorAuthors[i].Pid) {
			return errClaimSharedID
		}
	}
	a := m.Authors[author]
	ph := portraitHash(a.Avatar)
	for j, b := range m.Authors {
		if j != author && b.Name == a.Name && portraitHash(b.Avatar) == ph {
			return errClaimTwinNoID
		}
	}
	return nil
}
