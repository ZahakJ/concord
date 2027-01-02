package app

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// Archive links: a member shown as the archived author they were
// (docs/MIGRATION-DISCORD.md 2, docs/PERSONAL-INVITES.md 8.2 and 8.3).
//
// Three records, and who may make each is the whole of the security:
//
//   - A CLAIM is signed by a member's account key: "I accept being shown as
//     the archived author with this name and this portrait, in this guild."
//     Any member may relay it; each client checks the signature, that the key
//     is seated now, and that the archive's author at the hinted index has the
//     signed name and portrait.
//   - The LINK TABLE is signed by the guild's effective owner and says which
//     author is which member, and on what basis. Every entry must carry a
//     member's claim signature over that author's name and portrait, so the
//     owner cannot attach anyone without their consent, and cannot move a
//     consent to another author.
//   - An UNLINK is signed by a member's account key and kills the one piece
//     of evidence it names, for that key, for good: whatever any later table
//     says. It never passes through the owner.
//
// A link changes how nothing is drawn but the link mark and the card; it
// confers no permission and never touches a profile.
//
// The table is stored, served and verified as the exact bytes the owner
// signed: its signature covers everything before the final "sig" member, so a
// field this build does not know is still under the signature and still
// travels. Claims and unlinks are signed over fixed length-prefixed strings,
// and the rest of their JSON is an unsigned hint.

const (
	linkClaimDomain  = "concord-archive-link-claim/v1"
	linkCodeDomain   = "concord-archive-link-code/v1"
	linkUnlinkDomain = "concord-discord-unlink/v2"
	linkTableDomain  = "concord-archive-link-table/v1"

	linkVersion = 1

	maxLinkClaimBytes  = 4 << 10
	maxLinkUnlinkBytes = 2 << 10
	maxLinkTableBytes  = maxChronicleManifestBytes
	// linkTableReserve is the room ids never take, so the owner can still
	// link, hold and decline on a history whose ids would fill the table.
	// It holds 64 offers in force (about 106 KiB with their seals) and the
	// links.
	linkTableReserve = 160 << 10

	maxLinkPendingPerAccount = 4
	maxLinkPendingPerGuild   = 256
	maxLinkUnlinksPerAccount = 16
	maxLinkUnlinksPerGuild   = 8192
	maxLinkEvidence          = 4
	maxLinkDeclined          = 256
	// A claim is good for 90 days from the time it signs (and no more than a
	// day ahead of this clock). Past that no client stores it, so a declined
	// claim can leave the table's list once it has expired without any
	// client ever taking it back in.
	maxLinkClaimAge  = 90 * 24 * 3600
	maxLinkClaimSkew = 24 * 3600
	// A claim past its 90 days is kept a few days more, unserved and out of
	// the pending set, so the owner's queue can say it expired. Nothing about
	// expiry is ever recorded: it is worked out again from the signed time
	// on every read, so a device whose clock once ran ahead loses nothing.
	linkExpiredShown = 3 * 24 * 3600
	// An account with this many declines still fresh on the table's list
	// can make no new claim, on any client: that bounds what one account can
	// cost the list, as the unlink cap bounds withdrawals.
	maxLinkDeclinesPerAccount = 8
	// An account's unlinks, pending claims and living evidence together stay
	// below this (a claim that would bring them to 16 is refused), so every
	// pending claim and link has an unlink in reserve and no account ever
	// holds more than 16 unlinks anywhere.
	maxLinkCommitmentsPerAccount = maxLinkUnlinksPerAccount
	maxLinkRoles                 = 16
	maxLinkRoleBytes             = 64
	maxDiscordNameBytes          = 64
	maxDiscordIDBytes            = 32
	maxLinkPostBytes             = 100
	maxLinkGuildIDBytes          = 128

	// Evidence kinds. Hand and invite are produced and honoured by this
	// build; claim is parsed and never counts as living evidence.
	evHand   = "hand"
	evInvite = "invite"
	evClaim  = "claim"

	basisPost = "post"
	basisWord = "word"
	basisSelf = "self"
)

// ---- signed strings ----

// lpAppend appends p with a four-byte big-endian length, the DeviceCert
// encoding every signed string here uses.
func lpAppend(b, p []byte) []byte {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(p)))
	return append(append(b, n[:]...), p...)
}

func lpString(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = lpAppend(b, p)
	}
	return b
}

// portraitHash is SHA-256 of an author's portrait as the manifest has it, the
// data URI string, or of nothing.
func portraitHash(avatar string) [32]byte { return sha256.Sum256([]byte(avatar)) }

// claimSigningBytes is the string a member signs to claim a persona (2.2).
func claimSigningBytes(guildID, name string, portrait [32]byte, claimID, key []byte, discord string, at int64) []byte {
	var t [8]byte
	binary.BigEndian.PutUint64(t[:], uint64(at))
	return lpString([]byte(linkClaimDomain), []byte(guildID), []byte(name), portrait[:], claimID, key, []byte(discord), t[:])
}

// claimFresh: a claim made at `at` may still be stored at now.
func claimFresh(at, now int64) bool {
	return at > 0 && at <= now+maxLinkClaimSkew && now-at <= maxLinkClaimAge
}

// fprRe is an account fingerprint as identity.FingerprintOf writes it.
var fprRe = regexp.MustCompile(`^[A-Z2-7]{4}( [A-Z2-7]{4}){7}$`)

// linkCode is the short code a claimant posts in Discord: the first 100 bits
// of SHA-256 over the code domain, guild id, claim id and account key, in
// RFC 4648 base32 without padding, grouped by five.
func linkCode(guildID string, claimID, key []byte) string {
	sum := sha256.Sum256(lpString([]byte(linkCodeDomain), []byte(guildID), claimID, key))
	enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:13])[:20]
	return enc[0:5] + "-" + enc[5:10] + "-" + enc[10:15] + "-" + enc[15:20]
}

// unlinkSigningBytes is PERSONAL-INVITES 8.2's unlink string. The evidence id
// is signed as its bytes: the 16 raw bytes of a hand claim id or an invite
// iid, the post id's text for claim evidence.
func unlinkSigningBytes(guildID, discordID string, key []byte, kind string, evidence []byte) []byte {
	return lpString([]byte(linkUnlinkDomain), []byte(guildID), []byte(discordID), key, []byte(kind), evidence)
}

// ---- field checks ----

// lowerHex matches exactly n lowercase hex digits, as ^[0-9a-f]{n}$ does. A
// link table checks thousands of ids per edition, and the regexp was a
// sizeable part of reading one.
type lowerHex int

func (n lowerHex) MatchString(s string) bool {
	if len(s) != int(n) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

var (
	hex32Re       = lowerHex(32)
	hex64Re       = lowerHex(64)
	discordIDRe   = regexp.MustCompile(`^[0-9A-Za-z_]{1,32}$`)
	linkPostRe    = regexp.MustCompile(`^[0-9]{1,20}/[0-9]{1,20}/[0-9]{1,20}$`)
	roleColorRe   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	claimPostIDRe = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// validDiscordName: what a member typed, lower-cased and bounded. A hint for
// the owner, shown as text, never matched against anything.
func validDiscordName(s string) bool {
	if len(s) > maxDiscordNameBytes || !utf8.ValidString(s) || strings.ToLower(s) != s || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == ' ' || r == ' ' || unicode.Is(unicode.Bidi_Control, r) {
			return false
		}
	}
	return true
}

// cleanDiscordName is the form a typed username is signed in.
func cleanDiscordName(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "@")
	if !validDiscordName(s) {
		return "", fmt.Errorf("app: that Discord username has characters or a length a username cannot have")
	}
	return s, nil
}

func validGuildIDField(g string) bool {
	return g != "" && len(g) <= maxLinkGuildIDBytes && utf8.ValidString(g)
}

// ---- the claim ----

// linkClaim is a member's claim on a persona (2.2). Chronicle and Author are
// unsigned hints: each client checks that the author there has the signed
// name and portrait.
type linkClaim struct {
	V         int    `json:"v"`
	Guild     string `json:"guild"`
	ID        string `json:"id"`
	Key       []byte `json:"key"`
	Name      string `json:"name"`
	Portrait  string `json:"portrait"`
	Discord   string `json:"discord"`
	Chronicle string `json:"chronicle"`
	Author    int    `json:"author"`
	// At is when the claim was made, in unix seconds, under the signature.
	At  int64  `json:"at"`
	Sig []byte `json:"sig"`
	// Pid and Sig2 are consent v2 (chronlink_ids.go): the persona's id and
	// the signature over the v2 string, with the same id and time. A build
	// before v2 reads neither and verifies Sig as it always did.
	Pid  string `json:"pid,omitempty"`
	Sig2 []byte `json:"sig2,omitempty"`
	// Offer is the id of the blind offer this consent accepts (hex), under
	// Sig2 (chronlink_offer.go). A build before offers carries it unread.
	Offer string `json:"offer,omitempty"`
}

func (c linkClaim) idBytes() []byte { b, _ := hex.DecodeString(c.ID); return b }

func (c linkClaim) portraitBytes() [32]byte {
	var p [32]byte
	b, _ := hex.DecodeString(c.Portrait)
	copy(p[:], b)
	return p
}

func (c linkClaim) signingBytes() []byte {
	return claimSigningBytes(c.Guild, c.Name, c.portraitBytes(), c.idBytes(), c.Key, c.Discord, c.At)
}

func (c linkClaim) code() string { return linkCode(c.Guild, c.idBytes(), c.Key) }

// decodeLinkClaim checks a claim's shape and signature. Membership and the
// archive check need the guild and are the caller's.
func decodeLinkClaim(raw []byte) (linkClaim, error) {
	var c linkClaim
	if len(raw) == 0 || len(raw) > maxLinkClaimBytes {
		return c, errors.New("app: link claim size")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("app: link claim is not readable: %w", err)
	}
	if c.V != linkVersion || !validGuildIDField(c.Guild) || !hex32Re.MatchString(c.ID) ||
		len(c.Key) != 32 || len(c.Sig) != 64 ||
		len(c.Name) > maxChronicleNameLen || !utf8.ValidString(c.Name) ||
		!hex64Re.MatchString(c.Portrait) || !validDiscordName(c.Discord) ||
		!hex64Re.MatchString(c.Chronicle) || c.Author < 0 || c.Author >= maxChronicleAuthors || c.At <= 0 {
		return linkClaim{}, errors.New("app: link claim failed validation")
	}
	if !identity.Verify(c.Key, c.signingBytes(), c.Sig) {
		return linkClaim{}, errors.New("app: link claim signature does not verify")
	}
	if !c.v2OK() {
		return linkClaim{}, errors.New("app: link claim's v2 consent does not verify")
	}
	return c, nil
}

// ---- the unlink ----

// linkUnlink withdraws one piece of evidence, for the key that signed it.
type linkUnlink struct {
	V         int    `json:"v"`
	Guild     string `json:"guild"`
	DiscordID string `json:"discordId"`
	Key       []byte `json:"key"`
	Kind      string `json:"kind"`
	Evidence  string `json:"evidence"`
	Sig       []byte `json:"sig"`
}

// evidenceBytes is the evidence id as it is signed, or nil if malformed.
func evidenceBytes(kind, id string) []byte {
	switch kind {
	case evHand, evInvite:
		if !hex32Re.MatchString(id) {
			return nil
		}
		b, _ := hex.DecodeString(id)
		return b
	case evClaim:
		if !claimPostIDRe.MatchString(id) {
			return nil
		}
		return []byte(id)
	}
	return nil
}

func (u linkUnlink) signingBytes() []byte {
	return unlinkSigningBytes(u.Guild, u.DiscordID, u.Key, u.Kind, evidenceBytes(u.Kind, u.Evidence))
}

func decodeLinkUnlink(raw []byte) (linkUnlink, error) {
	var u linkUnlink
	if len(raw) == 0 || len(raw) > maxLinkUnlinkBytes {
		return u, errors.New("app: unlink size")
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return u, fmt.Errorf("app: unlink is not readable: %w", err)
	}
	if u.V != linkVersion || !validGuildIDField(u.Guild) || len(u.Key) != 32 || len(u.Sig) != 64 ||
		evidenceBytes(u.Kind, u.Evidence) == nil {
		return linkUnlink{}, errors.New("app: unlink failed validation")
	}
	// A hand claim never signed a Discord id, so its unlink names none.
	if u.Kind == evHand && u.DiscordID != "" {
		return linkUnlink{}, errors.New("app: a hand unlink names no Discord id")
	}
	if u.Kind != evHand && !discordIDRe.MatchString(u.DiscordID) {
		return linkUnlink{}, errors.New("app: unlink failed validation")
	}
	if !identity.Verify(u.Key, u.signingBytes(), u.Sig) {
		return linkUnlink{}, errors.New("app: unlink signature does not verify")
	}
	return u, nil
}

// ---- the table ----

type linkRole struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// linkEvidence is one piece of evidence of any kind; the fields a kind does
// not use stay empty.
type linkEvidence struct {
	Kind string `json:"kind"`
	// hand
	ID           string `json:"id,omitempty"`
	DiscordTyped string `json:"discordTyped,omitempty"`
	Basis        string `json:"basis,omitempty"`
	// hand and invite. For hand evidence At is the claim's own signed time,
	// which the acceptance signature covers.
	Accept      []byte `json:"accept,omitempty"`
	At          int64  `json:"at,omitempty"`
	Confirmed   int64  `json:"confirmed,omitempty"`
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	// invite
	IID string `json:"iid,omitempty"`
	// claim (and hand: the Discord message the owner saw)
	Claim    string `json:"claim,omitempty"`
	Post     string `json:"post,omitempty"`
	PostedAt int64  `json:"postedAt,omitempty"`
	// hand evidence that binds a pid, and consent: the v2 signature, and
	// the name and portrait hash (hex) the member signed, which may differ
	// from the author's after a re-import renamed it (chronlink_ids.go).
	Accept2  []byte `json:"accept2,omitempty"`
	Name     string `json:"name,omitempty"`
	Portrait string `json:"portrait,omitempty"`
	// Of is, on a re-consent the owner's device folded in, the claim id of
	// the piece the owner confirmed, whose code a recorded post carries.
	Of string `json:"of,omitempty"`
	// Offer is, on a link the owner's device made from an accepted offer,
	// the offer id the member's v2 consent cites (chronlink_offer.go).
	Offer string `json:"offer,omitempty"`
}

type linkEntry struct {
	Author    int            `json:"author"`
	Discord   string         `json:"discord,omitempty"`
	DiscordID string         `json:"discordId,omitempty"`
	Key       []byte         `json:"key"`
	Evidence  []linkEvidence `json:"evidence"`
	Roles     []linkRole     `json:"roles,omitempty"`
	// Picture is the full-size picture the owner attached (2.9 source 1):
	// an attachment token. The member's client checks what it fetches as it
	// would any picture a peer handed it.
	Picture string `json:"picture,omitempty"`
}

// linkTable is the decoded view of the owner's signed table. The record is
// the bytes; see encodeLinkTable.
type linkTable struct {
	V             int           `json:"v"`
	Guild         string        `json:"guild"`
	Chronicle     string        `json:"chronicle"`
	DiscordServer string        `json:"discordServer,omitempty"`
	Seq           uint64        `json:"seq"`
	Links         []linkEntry   `json:"links"`
	Declined      []linkDecline `json:"declined,omitempty"`
	// Look was the owner's guild-wide switch to keep the archive's names
	// (2.10 until 16 December 2026). It is carried from edition to edition
	// so an older build reads what it always did, and no longer read here.
	Look string `json:"look,omitempty"`
	// Personas and MirrorAuthors are the mirror's correspondence
	// (DISCORD-BRIDGE 15.2, chronlink_mirror.go).
	Personas      []linkPersona  `json:"personas,omitempty"`
	MirrorAuthors []mirrorAuthor `json:"mirrorAuthors,omitempty"`
	// IDs is each archive author's pid and commitment (4.2); Prev is the
	// content id of the signer's previous edition (4.5). Both are carried
	// untouched by builds before them, under the signature.
	IDs  []linkID `json:"ids,omitempty"`
	Prev string   `json:"prev,omitempty"`
	// Custody is the register (chronlink_custody.go), kept as its bytes so
	// that one that cannot be read costs the table nothing: it holds every
	// name instead.
	Custody   json.RawMessage `json:"custody,omitempty"`
	Signer    string          `json:"signer"`
	SignerKey []byte          `json:"signerKey"`
}

// linkDecline is one claim the owner turned down: the claimant's account
// fingerprint and the claim id, so that one key's decline never touches
// another key's claim, and the claim's signed time, after which the entry may
// be dropped (claimFresh refuses the claim everywhere by then).
type linkDecline struct {
	Member string `json:"member"`
	ID     string `json:"id"`
	At     int64  `json:"at"`
}

func (d linkDecline) key() string { return d.Member + "|" + d.ID }

var sigMember = []byte(`,"sig":"`)

// encodeLinkTable signs a table: the signature is over the domain label and
// the table's bytes without the sig member, and the sig member is appended
// last. Whoever verifies takes the bytes before it exactly as they are.
func encodeLinkTable(t linkTable, sign func([]byte) []byte) ([]byte, error) {
	if t.Links == nil {
		t.Links = []linkEntry{}
	}
	// Invite evidence is named by its iid on the wire; the decoded view
	// copies it into ID so every rule keyed by evidence id reads one field.
	links := make([]linkEntry, len(t.Links))
	for i, e := range t.Links {
		evs := make([]linkEvidence, len(e.Evidence))
		for j, ev := range e.Evidence {
			if ev.Kind == evInvite {
				ev.ID = ""
			}
			evs[j] = ev
		}
		e.Evidence = evs
		links[i] = e
	}
	t.Links = links
	body, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	sig := sign(lpString([]byte(linkTableDomain), body))
	out := make([]byte, 0, len(body)+100)
	out = append(out, body[:len(body)-1]...)
	out = append(out, sigMember...)
	out = append(out, base64.StdEncoding.EncodeToString(sig)...)
	out = append(out, '"', '}')
	if len(out) > maxLinkTableBytes {
		return nil, fmt.Errorf("app: the link table would be %d bytes, over %d", len(out), maxLinkTableBytes)
	}
	return out, nil
}

// splitLinkTable separates a raw table into the signed body and the
// signature. The sig member must be the top-level object's last: the raw
// must end `"}`, and a string cannot hold an unescaped quote, so the last
// `,"sig":"` before that end is the top-level member.
func splitLinkTable(raw []byte) (body, sig []byte, ok bool) {
	if len(raw) < 4 || raw[len(raw)-1] != '}' || raw[len(raw)-2] != '"' {
		return nil, nil, false
	}
	i := bytes.LastIndex(raw, sigMember)
	if i <= 0 {
		return nil, nil, false
	}
	enc := raw[i+len(sigMember) : len(raw)-2]
	sig, err := base64.StdEncoding.Strict().DecodeString(string(enc))
	if err != nil || len(sig) != 64 || base64.StdEncoding.EncodeToString(sig) != string(enc) {
		return nil, nil, false
	}
	body = make([]byte, 0, i+1)
	body = append(append(body, raw[:i]...), '}')
	if !json.Valid(body) {
		return nil, nil, false
	}
	return body, sig, true
}

// decodeLinkTable checks a table's size, signature and table-level shape.
// Entries are checked one by one against the archive in linkView, where a bad
// one is dropped alone.
func decodeLinkTable(raw []byte) (linkTable, error) {
	var t linkTable
	if len(raw) == 0 || len(raw) > maxLinkTableBytes {
		return t, errors.New("app: link table size")
	}
	body, sig, ok := splitLinkTable(raw)
	if !ok {
		return t, errors.New("app: link table is not a signed record")
	}
	if err := json.Unmarshal(body, &t); err != nil {
		return linkTable{}, fmt.Errorf("app: link table is not readable: %w", err)
	}
	if t.V != linkVersion || !validGuildIDField(t.Guild) || !hex64Re.MatchString(t.Chronicle) ||
		t.Seq == 0 || len(t.SignerKey) != 32 || identity.FingerprintOf(t.SignerKey) != t.Signer {
		return linkTable{}, errors.New("app: link table failed validation")
	}
	if t.DiscordServer != "" && !discordIDRe.MatchString(t.DiscordServer) {
		return linkTable{}, errors.New("app: link table failed validation")
	}
	if len(t.Links) > maxChronicleAuthors+maxMirrorAuthors || len(t.Declined) > maxLinkDeclined ||
		len(t.Personas) > maxChronicleAuthors || len(t.MirrorAuthors) > maxMirrorAuthors || len(t.IDs) > maxChronicleAuthors {
		return linkTable{}, errors.New("app: link table over its caps")
	}
	// A malformed prev is no prev: the chain is a record, and no rule here
	// turns on it, so it costs no edition its standing.
	if !hex64Re.MatchString(t.Prev) {
		t.Prev = ""
	}
	for _, d := range t.Declined {
		if !hex32Re.MatchString(d.ID) || !fprRe.MatchString(d.Member) || d.At <= 0 {
			return linkTable{}, errors.New("app: link table failed validation")
		}
	}
	if !identity.Verify(t.SignerKey, lpString([]byte(linkTableDomain), body), sig) {
		return linkTable{}, errors.New("app: link table signature does not verify")
	}
	for i := range t.Links {
		for j := range t.Links[i].Evidence {
			if ev := &t.Links[i].Evidence[j]; ev.Kind == evInvite && ev.ID == "" {
				ev.ID = ev.IID
			}
		}
	}
	return t, nil
}

func linkTableIDOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// entryShapeOK is the per-entry shape gate, before any signature.
func entryShapeOK(e linkEntry, authors int) bool {
	if e.Author < 0 || e.Author >= authors || len(e.Key) != 32 {
		return false
	}
	if e.Discord != "" && !validDiscordName(e.Discord) {
		return false
	}
	if e.DiscordID != "" && !discordIDRe.MatchString(e.DiscordID) {
		return false
	}
	if len(e.Evidence) == 0 || len(e.Evidence) > maxLinkEvidence || len(e.Roles) > maxLinkRoles {
		return false
	}
	for _, r := range e.Roles {
		if len(r.Name) > maxLinkRoleBytes || !utf8.ValidString(r.Name) || (r.Color != "" && !roleColorRe.MatchString(r.Color)) {
			return false
		}
	}
	return true
}

// handShapeOK is the shape gate for one piece of hand evidence.
func handShapeOK(ev linkEvidence, selfLink bool) bool {
	if !hex32Re.MatchString(ev.ID) || len(ev.Accept) != 64 || !validDiscordName(ev.DiscordTyped) {
		return false
	}
	if ev.Of != "" && !hex32Re.MatchString(ev.Of) {
		return false
	}
	// A link from an accepted offer rests on the owner's word that he
	// offered it, as any word link does, with the member's consent to it.
	if ev.Offer != "" && (!hex32Re.MatchString(ev.Offer) || ev.Basis != basisWord) {
		return false
	}
	if ev.ConfirmedBy != "owner" || ev.Confirmed <= 0 || ev.At <= 0 {
		return false
	}
	switch ev.Basis {
	case basisSelf:
		if !selfLink || ev.Post != "" {
			return false
		}
	case basisPost:
		if selfLink || (ev.Post != "" && !linkPostRe.MatchString(ev.Post)) {
			return false
		}
	case basisWord:
		if selfLink || ev.Post != "" {
			return false
		}
	case basisBot:
		// Checked by the mirror (DISCORD-BRIDGE 15.5): always with the post.
		if selfLink || !linkPostRe.MatchString(ev.Post) {
			return false
		}
	default:
		return false
	}
	return true
}

// inviteShapeOK is the shape gate for one piece of invite evidence. The
// confirmation is the owner's word; absent, the link is unconfirmed.
func inviteShapeOK(ev linkEvidence) bool {
	if !hex32Re.MatchString(ev.IID) || ev.ID != ev.IID || len(ev.Accept) != 64 || ev.At <= 0 {
		return false
	}
	if ev.Basis != "" || ev.DiscordTyped != "" || ev.Post != "" || ev.Claim != "" {
		return false
	}
	switch ev.ConfirmedBy {
	case "":
		return ev.Confirmed == 0
	case "discord", "owner":
		return ev.Confirmed > 0
	}
	return false
}

// evidenceLives checks one piece of evidence of entry e against author a: its
// shape, that its member has not withdrawn it, and its member's signature.
// Hand evidence is the claim the owner confirmed (MIGRATION-DISCORD 2.4);
// invite evidence is the consent the member signed after redeeming
// (PERSONAL-INVITES 1.5), over the Discord account and the author's name
// and portrait, so the owner can move it to no other author and no other
// account.
//
// pid is the persona's id as the table names it, or "": a piece that binds a
// pid (a v1 claim made beside v2, or a v2 consent) lives only for that pid.
func evidenceLives(guildID string, t linkTable, e linkEntry, a chronicleAuthor, pid string, ev linkEvidence, fpr string, declined, unlinked map[string]bool) bool {
	ph := portraitHash(a.Avatar)
	switch ev.Kind {
	case evHand:
		if !handShapeOK(ev, bytes.Equal(e.Key, t.SignerKey)) || declined[fpr+"|"+ev.ID] || unlinked[fpr+"|"+evHand+"|"+ev.ID] {
			return false
		}
		return handLives(guildID, e.Key, pid, a, ev)
	case evConsent:
		if !consentShapeOK(ev, bytes.Equal(e.Key, t.SignerKey)) || declined[fpr+"|"+ev.ID] || unlinked[fpr+"|"+evHand+"|"+ev.ID] {
			return false
		}
		return consentLives(guildID, e.Key, pid, ev)
	case evInvite:
		if !inviteShapeOK(ev) || unlinked[fpr+"|"+evInvite+"|"+ev.ID] {
			return false
		}
		if t.DiscordServer == "" || e.DiscordID == "" || e.Discord == "" {
			return false
		}
		iid, _ := hex.DecodeString(ev.IID)
		return identity.Verify(e.Key, acceptSigningBytes(guildID, t.DiscordServer, e.DiscordID, e.Discord, a.Name, ph, iid, e.Key), ev.Accept)
	}
	// claim evidence is parsed and never living in this build.
	return false
}

// ---- the view every client computes ----

// resolvedLink is one persona's valid link as this client sees it.
type resolvedLink struct {
	Author int
	Key    []byte
	KeyFpr string
	Entry  linkEntry
	// Evidence is the piece the link is shown by: the first living one that
	// is confirmed, else the first living one.
	Evidence linkEvidence
	// Living is every piece that verifies and is not withdrawn.
	Living []linkEvidence
	// Unconfirmed: the link rests only on invites nobody has confirmed
	// (PERSONAL-INVITES 2.7). Silence never confirms.
	Unconfirmed bool
}

// linkView is the table as this device reads it: the living links by author
// index, the personas shown unlinked because of a conflict, and every claim
// id the table names as evidence (Named, for every key) and every claim it
// declines (Declined, by key fingerprint and id), which are out of the
// pending set whatever else is true of them.
type linkView struct {
	TableID   string
	Table     linkTable
	HasTable  bool
	Chronicle string
	Links     map[int]resolvedLink
	Conflicts map[int]bool
	Named     map[string]bool
	Declined  map[string]bool
	// Authors is the archive's authors and the table's mirror authors after
	// them; Personas maps a mirrored persona to one of them (15.2).
	Authors  []chronicleAuthor
	Personas map[string]int
	// Pids is each author's persona id as the table names it (4.2), and
	// ByPid the same the other way.
	Pids  map[int]string
	ByPid map[string]int
	// Fork: the held table's signer signed another edition at its seq, and
	// only the links both editions hold are drawn (4.5).
	Fork bool
	// Reg is the register the table carries (chronlink_custody.go).
	Reg custodyReg
	// StaleOwner: a table is held, but it is a former owner's; the
	// register reads every name closed until the present owner's edition.
	StaleOwner bool
}

// linkViewCache keeps the last view per guild: checking every entry's
// signature is a few hundred microseconds per hundred links, and every page
// of the archive reads it.
type linkViewCache struct {
	mu      sync.Mutex
	version uint64
	views   map[string]cachedLinkView
}

type cachedLinkView struct {
	key  string
	view linkView
}

func (s *Service) bumpLinkVersion() {
	c := &s.linkCache
	c.mu.Lock()
	c.version++
	c.mu.Unlock()
}

// unlinkedSet is the guild's unlinks keyed by key fingerprint, kind and
// evidence id.
func (s *Service) unlinkedSet(guildID string) map[string]bool {
	rows, err := s.store.LinkUnlinks(guildID)
	out := map[string]bool{}
	if err != nil {
		return out
	}
	for _, r := range rows {
		out[r.KeyFpr+"|"+r.Kind+"|"+r.Evidence] = true
	}
	return out
}

// guildLinkView is the current view for a guild against its current archive.
// A table signed by anyone but the effective owner, or for another archive,
// is no table.
func (s *Service) guildLinkView(guildID string) linkView {
	m, chronID, hasArchive := s.guildChronicle(guildID)
	// The id alone for the cache's key: a hit never reads the table's bytes.
	tableID, ok := s.store.LinkTableID(guildID)
	owner := s.effectiveOwner(guildID)
	// Taken before linkCache.mu, which stays a leaf: the token reads s.mu.
	botToken := s.linkBotToken(guildID)
	c := &s.linkCache
	c.mu.Lock()
	// A fork arriving bumps the version, so it needs no part of its own.
	ver := c.version
	key := fmt.Sprintf("%d|%s|%s|%s|%v|%s", ver, tableID, chronID, owner, ok, botToken)
	if v, hit := c.views[guildID]; hit && v.key == key {
		c.mu.Unlock()
		return v.view
	}
	c.mu.Unlock()
	row, ok, _ := s.store.LinkTable(guildID)
	if ok && row.TableID != tableID {
		// Replaced in between: the view is of the table read, under its key.
		key = fmt.Sprintf("%d|%s|%s|%s|%v|%s", ver, row.TableID, chronID, owner, ok, botToken)
	}

	v := linkView{Chronicle: chronID, Links: map[int]resolvedLink{}, Conflicts: map[int]bool{}, Named: map[string]bool{}, Declined: map[string]bool{}}
	if ok && hasArchive {
		t, err := decodeLinkTable(row.Raw)
		if err == nil && t.Guild == guildID && t.Signer != owner {
			v.StaleOwner = true
		}
		if err == nil && t.Guild == guildID && t.Signer == owner {
			v.TableID, v.Table, v.HasTable = row.TableID, t, true
			v.Reg = parseCustody(t.Custody)
			for _, d := range t.Declined {
				v.Declined[d.key()] = true
			}
			for _, e := range t.Links {
				for _, ev := range e.Evidence {
					if isClaimEvidence(ev.Kind) && hex32Re.MatchString(ev.ID) {
						v.Named[ev.ID] = true
					}
				}
			}
			if t.Chronicle == chronID {
				arch, n := m, len(m.Authors)
				extras, byPid := t.mirrorIndex(n)
				m = withMirrorAuthors(m, extras)
				v.Authors, v.Personas, v.Pids = m.Authors, byPid, t.pidIndex(n)
				v.ByPid = make(map[string]int, len(v.Pids))
				for a, p := range v.Pids {
					v.ByPid[p] = a
				}
				pids := pidsByAuthor(byPid)
				refuse := func(author int, fpr string) bool {
					return s.linkBotKeyRefusal(guildID, fpr) != nil || s.botPersonaAuthor(guildID, pids, author)
				}
				unlinked := s.unlinkedSet(guildID)
				resolveLinks(&v, guildID, t, m, unlinked, refuse)
				if eds, _ := s.forkEditions(guildID, t); eds != nil {
					v.Fork = true
					for _, ed := range eds {
						v.Reg.Alt = append(v.Reg.Alt, parseCustody(ed.Custody))
					}
					intersectFork(&v, guildID, eds, arch, unlinked, refuse)
				}
			}
		}
	}
	c.mu.Lock()
	if c.views == nil {
		c.views = map[string]cachedLinkView{}
	}
	c.views[guildID] = cachedLinkView{key: key, view: v}
	c.mu.Unlock()
	return v
}

// resolveLinks applies the per-entry checks of PERSONAL-INVITES 8.2 and
// MIGRATION-DISCORD 2.4 and the conflict rule of 8.3: an entry that fails is
// dropped alone; two entries for one author, one Discord id or one piece of
// evidence leave every persona they touch unlinked. refuse is the bot rule
// (linkbots.go): an entry it refuses is dropped alone, before the conflict
// count, as an entry with no living evidence is.
func resolveLinks(v *linkView, guildID string, t linkTable, m chronicleManifest, unlinked map[string]bool, refuse func(author int, fpr string) bool) {
	pids := v.Pids
	if pids == nil {
		pids = t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
	}
	type cand struct {
		e     linkEntry
		alive []linkEvidence
	}
	var living []cand
	declined := v.Declined
	for _, e := range t.Links {
		if !entryShapeOK(e, len(m.Authors)) {
			continue
		}
		fpr := identity.FingerprintOf(e.Key)
		if refuse != nil && refuse(e.Author, fpr) {
			continue
		}
		a := m.Authors[e.Author]
		var alive []linkEvidence
		for _, ev := range e.Evidence {
			if evidenceLives(guildID, t, e, a, pids[e.Author], ev, fpr, declined, unlinked) {
				alive = append(alive, ev)
			}
		}
		// An entry with no living evidence is no entry (8.3 rule 7).
		if len(alive) > 0 {
			living = append(living, cand{e, alive})
		}
	}
	byAuthor := map[int]int{}
	byDiscord := map[string]int{}
	byEvidence := map[string]int{}
	for _, c := range living {
		byAuthor[c.e.Author]++
		if c.e.DiscordID != "" {
			byDiscord[c.e.DiscordID]++
		}
		for _, ev := range c.e.Evidence {
			if (isClaimEvidence(ev.Kind) || ev.Kind == evInvite) && ev.ID != "" {
				byEvidence[evidenceUnlinkKind(ev.Kind)+"|"+ev.ID]++
			}
		}
	}
	for _, c := range living {
		bad := byAuthor[c.e.Author] > 1 || (c.e.DiscordID != "" && byDiscord[c.e.DiscordID] > 1)
		for _, ev := range c.e.Evidence {
			if (isClaimEvidence(ev.Kind) || ev.Kind == evInvite) && byEvidence[evidenceUnlinkKind(ev.Kind)+"|"+ev.ID] > 1 {
				bad = true
			}
		}
		if bad {
			v.Conflicts[c.e.Author] = true
			continue
		}
	}
	for _, c := range living {
		if v.Conflicts[c.e.Author] {
			continue
		}
		shown, unconfirmed := c.alive[0], true
		for _, ev := range c.alive {
			if evidenceConfirmed(ev) {
				shown, unconfirmed = ev, false
				break
			}
		}
		v.Links[c.e.Author] = resolvedLink{
			Author: c.e.Author, Key: c.e.Key, KeyFpr: identity.FingerprintOf(c.e.Key),
			Entry: c.e, Evidence: shown, Living: c.alive, Unconfirmed: unconfirmed,
		}
	}
}

// ---- seating ----

// linkSeated: the guild seats the account now, and it is neither banned nor
// removed.
func (s *Service) linkSeated(guildID, fpr string) bool {
	return fpr != "" && s.guildHasMember(guildID, fpr) && !s.isBanned(guildID, fpr) && !s.isRemoved(guildID, fpr)
}

// chronicleByID loads one of the guild's archives by id.
func (s *Service) chronicleByID(guildID, id string) (chronicleManifest, bool) {
	rows, err := s.store.ChronicleManifests(guildID)
	if err != nil {
		return chronicleManifest{}, false
	}
	for _, r := range rows {
		if r.ChronicleID != id {
			continue
		}
		m, err := decodeChronicleManifest(r.Raw)
		if err != nil || m.GuildID != guildID {
			return chronicleManifest{}, false
		}
		return m, true
	}
	return chronicleManifest{}, false
}

// ---- ingest: one funnel per record, whatever brought it ----

// ingestLinkTable stores a table if it is the effective owner's and beats the
// one held: a higher seq, or on an equal seq the smaller content id, so that
// two editions the owner's devices made at once settle the same way
// everywhere. A table held from a former owner is replaced by the current
// owner's whatever its seq.
func (s *Service) ingestLinkTable(guildID string, raw []byte) bool {
	t, err := decodeLinkTable(raw)
	if err != nil || t.Guild != guildID {
		return false
	}
	owner := s.effectiveOwner(guildID)
	if owner == "" || t.Signer != owner {
		return false
	}
	id := linkTableIDOf(raw)
	prev, had, err := s.store.LinkTable(guildID)
	if err != nil {
		return false
	}
	prevID := ""
	if had {
		prevID = prev.TableID
		if prev.TableID == id {
			return false
		}
		// Two editions of one seq by one signer: kept as a fork, whichever
		// of them this device goes on to hold (chronlink_fork.go).
		s.noteFork(guildID, prev, raw, t)
		if prev.Signer == owner {
			if t.Seq < prev.Seq || (t.Seq == prev.Seq && id > prev.TableID) {
				return false
			}
		}
	}
	// Whoever holds the guild now, an edition older than one already seen
	// from the same signer is refused: ownership going A, B, A must not let
	// anyone replay an edition A had replaced.
	if bestSeq, bestID, seen := s.store.LinkTableSeq(guildID, t.Signer); seen {
		if t.Seq < bestSeq || (t.Seq == bestSeq && id != bestID && id > bestID) {
			return false
		}
	}
	// A pid keeps its slot and its commitment for good (4.2), checked and
	// recorded in the transaction that stores the edition.
	bound, reason := s.boundOf(guildID, t)
	if reason != "" {
		s.noteRefusal(guildID, t, reason)
		return false
	}
	ok, reason, err := s.store.ReplaceLinkTableBound(store.LinkTableRow{GuildID: guildID, TableID: id, Signer: t.Signer, Seq: t.Seq, Raw: raw}, prevID, bound)
	if reason != "" {
		s.noteRefusal(guildID, t, reason)
	}
	if err != nil || !ok {
		return false
	}
	_ = s.store.NoteLinkTableSeq(guildID, t.Signer, t.Seq, id)
	// Every claim the table names is out of the pending set for good: as
	// evidence it is linked, as declined it was turned down. The owner alone
	// signs tables, so this is his decision to make.
	// A decline spends that key's claim only, and durably: the mark outlives
	// the entry's place on the table's list.
	if len(t.Declined) > 0 {
		s.noteDeclines(guildID, t.Signer, t.Declined)
	}
	for _, d := range t.Declined {
		_ = s.spendClaim(guildID, d.Member, d.ID, "declined")
	}
	for _, e := range t.Links {
		for _, ev := range e.Evidence {
			if isClaimEvidence(ev.Kind) && hex32Re.MatchString(ev.ID) {
				_ = s.spendClaim(guildID, "", ev.ID, "linked")
			}
		}
	}
	s.bumpLinkVersion()
	v := s.guildLinkView(guildID)
	for _, l := range v.Links {
		_ = s.store.NoteLinkKey(guildID, l.KeyFpr)
	}
	// Look records live only as long as their evidence is in the table.
	s.pruneLinkLooks(guildID)
	// The member's device withdraws an older, unbound consent once the link
	// rests on one bound to its pid (chronlink_people.go).
	if s.hasUnboundToRetire(guildID) {
		s.kickCustodyJob(guildID, "retire", s.retireUnbound)
	}
	// The register: kept for an edition that comes without it, compared
	// with the log from now, and, on the owner's device, a ban this table
	// does not yet reflect swept (chronlink_custody.go).
	s.noteCustody(guildID, t)
	s.kickCustodyJob(guildID, "regcheck", s.noteRegisterCheck)
	if s.id != nil && s.effectiveOwner(guildID) == s.id.Fingerprint() && s.bannedLinked(guildID) {
		s.kickCustodyJob(guildID, "ban", s.custodyAfterBan)
	}
	// Offers (chronlink_offer_flow.go): the owner's device folds any
	// accepted one it holds; a member sends its declines again while their
	// offers stand.
	if s.id != nil && len(s.guildLinkView(guildID).Reg.Offers) > 0 {
		if s.effectiveOwner(guildID) == s.id.Fingerprint() {
			s.kickCustodyJob(guildID, "offerfold", s.foldOffers)
		} else {
			s.kickCustodyJob(guildID, "offerresend", s.resendOfferDeclines)
		}
	}
	return true
}

// spendClaim takes keyFpr's claim out of the pending set for good; an empty
// keyFpr spends the id for every key.
func (s *Service) spendClaim(guildID, keyFpr, claimID, why string) error {
	if s.store.LinkSpent(guildID, keyFpr, claimID) != "" {
		return nil
	}
	return s.store.SpendLinkClaim(guildID, keyFpr, claimID, why)
}

// ingestLinkClaim stores a member's claim if all the checks of 2.2 hold.
func (s *Service) ingestLinkClaim(guildID string, raw []byte) bool {
	c, err := decodeLinkClaim(raw)
	if err != nil || c.Guild != guildID {
		return false
	}
	return s.storeCheckedClaim(guildID, c, raw) == nil
}

var (
	errClaimNotSeated   = errors.New("app: only a member the guild seats now can claim an archived author")
	errClaimAuthor      = errors.New("app: that archived author does not have the name and picture the claim signed")
	errClaimSpent       = errors.New("app: that claim is no longer pending")
	errClaimAccountCap  = errors.New("app: you have 4 link requests waiting in this guild already")
	errClaimGuildCap    = errors.New("app: this guild has 256 link requests waiting already")
	errClaimUnlinkedCap = errors.New("app: you have withdrawn 16 links in this guild, which is the limit")
	errClaimExpired     = errors.New("app: that claim is too old (or dated ahead): a claim is good for 90 days")
	errClaimDeclined    = errors.New("app: this guild's owner has declined 8 of your link requests in the last 90 days; you can ask again when they expire")
	errClaimCommitted   = errors.New("app: your link requests, links and withdrawals in this guild would reach 16, the limit")
)

func (s *Service) storeCheckedClaim(guildID string, c linkClaim, raw []byte) error {
	fpr := identity.FingerprintOf(c.Key)
	if !s.linkSeated(guildID, fpr) {
		return errClaimNotSeated
	}
	m, ok := s.chronicleByID(guildID, c.Chronicle)
	if lm, id, has := s.linkChronicle(guildID); ok && has && id == c.Chronicle {
		m = lm // the current archive: its mirror authors are claimable too (15.4)
	}
	if !ok || c.Author >= len(m.Authors) {
		return errClaimAuthor
	}
	if err := s.linkRefusal(guildID, s.guildLinkView(guildID), c.Author, fpr); err != nil {
		return err
	}
	a := m.Authors[c.Author]
	ph := portraitHash(a.Avatar)
	if a.Name != c.Name || hex.EncodeToString(ph[:]) != c.Portrait {
		return errClaimAuthor
	}
	// A v2 consent names its persona by id: the table must give the
	// claimed author that id. Two authors of one name and portrait are two
	// consents (MIGRATION-DISCORD 3.3 a).
	// (Against an archive the table no longer names, the id is checked where
	// the claim is carried, and again by every client on the evidence.)
	if c.Pid != "" {
		if v := s.guildLinkView(guildID); v.HasTable && v.Table.Chronicle == c.Chronicle && v.pid(c.Author) != c.Pid {
			return errClaimAuthor
		}
	}
	if !claimFresh(c.At, time.Now().Unix()) {
		return errClaimExpired
	}
	if s.store.LinkSpent(guildID, fpr, c.ID) != "" || s.store.HasLinkUnlink(guildID, fpr, evHand, c.ID) {
		return errClaimSpent
	}
	if v := s.guildLinkView(guildID); v.Named[c.ID] || v.Declined[fpr+"|"+c.ID] {
		return errClaimSpent
	}
	if _, ok, _ := s.store.LinkClaim(guildID, fpr, c.ID); ok {
		return nil // already held
	}
	if s.store.CountLinkUnlinks(guildID, fpr) >= maxLinkUnlinksPerAccount {
		return errClaimUnlinkedCap
	}
	// Before the register: an account already declined its share is refused
	// without another decline, so no account can fill the list (review 2).
	if s.freshDeclines(guildID, fpr) >= maxLinkDeclinesPerAccount {
		return errClaimDeclined
	}
	// The register: a request on a name that is not open is not stored. On
	// the owner's device it is declined in the next edition, for the member
	// whose older build stored it and waits (chronlink_custody.go).
	{
		v := s.guildLinkView(guildID)
		if author, pid := claimPersona(v, c); s.custodyClosedClaim(guildID, v, author, pid, c) {
			s.noteStray(guildID, c)
			return errClaimHeld
		}
		// A consent that cites an offer is an answer to that offer and
		// nothing else: with the offer gone it is not kept as a request.
		if author, pid := claimPersona(v, c); c.Offer != "" && (author < 0 || !v.offerAccepts(pid, c)) {
			return errClaimHeld
		}
	}
	// Stale rows of this account leave first (not a mark: the claim is
	// refused again from its own date wherever it comes back), so asking
	// again after an expiry is never blocked by the old claim.
	s.dropStaleClaims(guildID, fpr)
	if s.linkCommitments(guildID, fpr)+1 >= maxLinkCommitmentsPerAccount {
		return errClaimCommitted
	}
	saved, err := s.store.SaveLinkClaim(store.LinkClaimRow{ClaimID: c.ID, GuildID: guildID, KeyFpr: fpr, Raw: raw, Created: time.Now().Unix()},
		maxLinkPendingPerAccount, maxLinkPendingPerGuild)
	if err != nil {
		return err
	}
	if !saved {
		mine, all, _ := s.store.CountLinkClaims(guildID, fpr)
		if mine >= maxLinkPendingPerAccount {
			return errClaimAccountCap
		}
		if all >= maxLinkPendingPerGuild {
			return errClaimGuildCap
		}
		return errClaimSpent
	}
	_ = s.store.NoteLinkKey(guildID, fpr)
	// A consent that accepts an offer: the owner's device publishes the
	// link by itself, for his decision was the offer (chronlink_offer.go).
	if c.Offer != "" && s.id != nil && s.effectiveOwner(guildID) == s.id.Fingerprint() {
		s.kickCustodyJob(guildID, "offerfold", s.foldOffers)
	}
	// A holder's re-consent: the owner's device folds it into the link by
	// itself (chronlink_people.go).
	if s.id != nil && s.effectiveOwner(guildID) == s.id.Fingerprint() {
		if v := s.guildLinkView(guildID); s.isReconsent(v, c) {
			s.kickCustodyJob(guildID, "fold", s.foldReconsents)
		}
	}
	return nil
}

// ingestLinkUnlink stores a member's unlink if it verifies and its key
// belongs to an account the guild seats or has seated. A hand unlink also
// takes the claim it names out of the pending set, but only that key's claim:
// an unlink by one key never touches another key's evidence.
func (s *Service) ingestLinkUnlink(guildID string, raw []byte) bool {
	u, err := decodeLinkUnlink(raw)
	if err != nil || u.Guild != guildID {
		return false
	}
	fpr := identity.FingerprintOf(u.Key)
	if !s.linkSeated(guildID, fpr) && !s.store.LinkKeyKnown(guildID, fpr) {
		return false
	}
	// An invite unlink names the Discord account it was given for; the table
	// must not hold that evidence under another account.
	row := store.LinkUnlinkRow{GuildID: guildID, KeyFpr: fpr, Kind: u.Kind, Evidence: u.Evidence, Raw: raw}
	var saved bool
	if s.unlinkNamesHeld(guildID, fpr, u.Kind, u.Evidence) {
		// A withdrawal of something this guild holds under that key is the
		// one promise made to the member, and is stored whatever the caps:
		// they bound only unlinks that name nothing, which is all an
		// attacker with fresh keys can mint.
		saved, err = s.store.SaveLinkUnlinkExempt(row)
	} else {
		saved, err = s.store.SaveLinkUnlink(row, maxLinkUnlinksPerAccount, maxLinkUnlinksPerGuild)
	}
	if err != nil || !saved {
		return false
	}
	if u.Kind == evHand {
		if _, ok, _ := s.store.LinkClaim(guildID, fpr, u.Evidence); ok {
			_ = s.spendClaim(guildID, fpr, u.Evidence, "withdrawn")
		}
	}
	if u.Kind == evInvite {
		// On the owner's host this invite is now dead for good too.
		s.noteInviteWithdrawn(guildID, u.Evidence, fpr)
	}
	// Withdrawn evidence is dead for good, and so is any choice about it.
	_ = s.store.DropLinkLook(guildID, fpr, u.Kind, u.Evidence)
	_ = s.store.NoteLinkKey(guildID, fpr)
	s.bumpLinkVersion()
	return true
}

// unlinkNamesHeld: the unlink names evidence the held table carries under
// that key, or a claim held from that key. Such an unlink is exempt from the
// caps; how many there can be is bounded by what the guild holds.
func (s *Service) unlinkNamesHeld(guildID, fpr, kind, evidence string) bool {
	if kind != evHand && kind != evInvite {
		return false
	}
	if kind == evHand {
		if _, ok, _ := s.store.LinkClaim(guildID, fpr, evidence); ok {
			return true
		}
	}
	v := s.guildLinkView(guildID)
	if !v.HasTable {
		return false
	}
	for _, e := range v.Table.Links {
		if len(e.Key) != 32 || identity.FingerprintOf(e.Key) != fpr {
			continue
		}
		for _, ev := range e.Evidence {
			if evidenceUnlinkKind(ev.Kind) == kind && ev.ID == evidence {
				return true
			}
		}
	}
	return false
}

// ---- pending claims ----

// pendingClaim is a stored claim still in the pending set.
type pendingClaim struct {
	Claim   linkClaim
	Raw     []byte
	Created int64
}

// pendingClaims is the guild's pending set against its current archive: a
// claim leaves it when the table names it, when it is withdrawn, or when its
// account is no longer seated (the row is then dropped, not spent).
func (s *Service) pendingClaims(guildID string) []pendingClaim {
	pend, _ := s.claimSets(guildID)
	return pend
}

// claimSets is the pending set, and the claims that expired unanswered in
// the last few days (for the owner's queue). A claim's expiry is read from
// its signed time on every read; a stale row is dropped (never spent) once
// it is past the few days it is shown.
func (s *Service) claimSets(guildID string) (pend, expired []pendingClaim) {
	rows, err := s.store.LinkClaims(guildID)
	if err != nil {
		return nil, nil
	}
	v := s.guildLinkView(guildID)
	now := time.Now().Unix()
	var curM chronicleManifest
	var curID string
	var haveCur bool
	for _, r := range rows {
		c, err := decodeLinkClaim(r.Raw)
		if err != nil || c.Guild != guildID || c.ID != r.ClaimID || identity.FingerprintOf(c.Key) != r.KeyFpr {
			_ = s.store.DropLinkClaim(guildID, r.KeyFpr, r.ClaimID)
			continue
		}
		if !s.linkSeated(guildID, r.KeyFpr) {
			_ = s.store.DropLinkClaim(guildID, r.KeyFpr, r.ClaimID)
			continue
		}
		if v.Named[c.ID] || v.Declined[r.KeyFpr+"|"+c.ID] || s.store.HasLinkUnlink(guildID, r.KeyFpr, evHand, c.ID) {
			continue
		}
		if c.Chronicle != v.Chronicle {
			// Made against an archive this guild no longer shows: kept only
			// if that archive was this guild's and the current one has the
			// claimed persona, byte for byte (chronlink_carry.go).
			if !haveCur {
				curM, curID, haveCur = s.guildChronicle(guildID)
			}
			moved, ok := c, false
			if haveCur && curID == v.Chronicle {
				moved, ok = s.carriedClaim(guildID, c, curM, curID)
			}
			if !ok {
				continue
			}
			c = moved
		}
		// Stored before the register closed its name: no longer a request
		// anyone answers but the owner's device, which declines it.
		if author, pid := claimPersona(v, c); s.custodyClosedClaim(guildID, v, author, pid, c) {
			if claimFresh(c.At, now) {
				s.noteStray(guildID, c)
			}
			continue
		}
		p := pendingClaim{Claim: c, Raw: r.Raw, Created: r.Created}
		switch {
		case claimFresh(c.At, now):
			pend = append(pend, p)
		case c.At > now:
			// Dated ahead of this clock: neither pending nor expired here.
		case now-c.At <= maxLinkClaimAge+linkExpiredShown:
			expired = append(expired, p)
		default:
			_ = s.store.DropLinkClaim(guildID, r.KeyFpr, r.ClaimID)
		}
	}
	return pend, expired
}

// dropStaleClaims removes fpr's rows whose claims are past their 90 days.
func (s *Service) dropStaleClaims(guildID, fpr string) {
	rows, _ := s.store.LinkClaims(guildID)
	now := time.Now().Unix()
	for _, r := range rows {
		if r.KeyFpr != fpr {
			continue
		}
		if c, err := decodeLinkClaim(r.Raw); err == nil && c.At <= now && !claimFresh(c.At, now) {
			_ = s.store.DropLinkClaim(guildID, r.KeyFpr, r.ClaimID)
		}
	}
}

// freshDeclines counts the declines of fpr's claims still fresh on the
// table's list.
func (s *Service) freshDeclines(guildID, fpr string) int {
	v := s.guildLinkView(guildID)
	if !v.HasTable {
		return 0
	}
	now := time.Now().Unix()
	n := 0
	for _, d := range v.Table.Declined {
		if d.Member == fpr && claimFresh(d.At, now) {
			n++
		}
	}
	return n
}

// linkCommitments is what fpr has withdrawn plus what it could still
// withdraw: its unlinks, its claims held, and the evidence the held table
// carries under its key that it has not withdrawn.
func (s *Service) linkCommitments(guildID, fpr string) int {
	n := s.store.CountLinkUnlinks(guildID, fpr)
	mine, _, _ := s.store.CountLinkClaims(guildID, fpr)
	n += mine
	v := s.guildLinkView(guildID)
	if v.HasTable {
		for _, e := range v.Table.Links {
			if len(e.Key) != 32 || identity.FingerprintOf(e.Key) != fpr {
				continue
			}
			for _, ev := range e.Evidence {
				if (isClaimEvidence(ev.Kind) || ev.Kind == evInvite) && !s.store.HasLinkUnlink(guildID, fpr, evidenceUnlinkKind(ev.Kind), ev.ID) {
					n++
				}
			}
		}
	}
	return n
}

// ---- sync and gossip ----

// linkRecordsForSync is what a responder serves: the table, every unlink and
// every stored claim, raw.
func (s *Service) linkRecordsForSync(guildID string) (table json.RawMessage, claims, unlinks, looks []json.RawMessage) {
	if row, ok, _ := s.store.LinkTable(guildID); ok {
		table = json.RawMessage(row.Raw)
	}
	if rows, err := s.store.LinkClaims(guildID); err == nil {
		now := time.Now().Unix()
		for _, r := range rows {
			// A claim past its days is not served: every client would refuse it.
			if c, err := decodeLinkClaim(r.Raw); err == nil && claimFresh(c.At, now) {
				claims = append(claims, json.RawMessage(r.Raw))
			}
		}
	}
	if rows, err := s.store.LinkUnlinks(guildID); err == nil {
		for _, r := range rows {
			unlinks = append(unlinks, json.RawMessage(r.Raw))
		}
	}
	if rows, err := s.store.LinkLooks(guildID); err == nil {
		for _, r := range rows {
			looks = append(looks, json.RawMessage(r.Raw))
		}
	}
	return
}

// applySyncedLinks folds a sync payload's link records in. The table first,
// then unlinks, then claims, so a claim already withdrawn is refused rather
// than stored and dropped. The responder attests nothing.
func (s *Service) applySyncedLinks(guildID string, table json.RawMessage, claims, unlinks, looks []json.RawMessage) {
	changed := false
	if len(table) > 0 && s.ingestLinkTable(guildID, table) {
		changed = true
	}
	for i, raw := range unlinks {
		// Exempt unlinks may stand past the guild cap; what they name bounds them.
		if i >= maxLinkUnlinksPerGuild+maxLinkPendingPerGuild+maxChronicleAuthors*maxLinkEvidence {
			break
		}
		if s.ingestLinkUnlink(guildID, raw) {
			changed = true
		}
	}
	for i, raw := range claims {
		if i >= maxLinkPendingPerGuild {
			break
		}
		if s.ingestLinkClaim(guildID, raw) {
			changed = true
		}
	}
	// Looks after the table and the unlinks: each must name evidence the
	// table holds under its key and the key has not withdrawn.
	for i, raw := range looks {
		if i >= maxLinkLooksPerGuild {
			break
		}
		if s.ingestLinkLook(guildID, raw) {
			changed = true
		}
	}
	if changed {
		s.emitGuildUpdate()
	}
}

// applyLinkMeta is the gossip arm. The MLS sender is not consulted: each
// record carries the signature that authorizes it, so any member may relay.
func (s *Service) applyLinkMeta(guildID string, m guildMeta) {
	ok := false
	switch m.Type {
	case "link_table":
		ok = len(m.LinkRecord) > 0 && s.ingestLinkTable(guildID, m.LinkRecord)
	case "link_claim":
		ok = len(m.LinkRecord) > 0 && s.ingestLinkClaim(guildID, m.LinkRecord)
	case "link_unlink":
		ok = len(m.LinkRecord) > 0 && s.ingestLinkUnlink(guildID, m.LinkRecord)
	case "link_look":
		ok = len(m.LinkRecord) > 0 && s.ingestLinkLook(guildID, m.LinkRecord)
	case "link_fork":
		ok = len(m.LinkRecord) > 0 && s.ingestLinkFork(guildID, m.LinkRecord)
	case "link_offer_decline":
		// Checked and kept only by the owner's device; nothing to draw.
		_ = len(m.LinkRecord) > 0 && s.ingestOfferDecline(guildID, m.LinkRecord)
	}
	if ok {
		s.emitGuildUpdate()
	}
}

func (s *Service) publishLinkRecord(guildID, typ string, raw []byte) {
	s.mu.RLock()
	g, tracked := s.guilds[guildID]
	var groupID []byte
	if tracked {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if tracked && s.mls != nil && s.ps != nil {
		s.publishMeta(groupID, guildMeta{Type: typ, LinkRecord: raw})
	}
}

// ---- the member's side ----

// ChronicleAuthorView is one archived author, for the list under Link my
// Discord history and for the card.
type ChronicleAuthorView struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
	// Link is the persona's link, when it has a valid one.
	Link *ChronicleLinkView `json:"link,omitempty"`
	// Conflict: the table names this persona twice, and it is shown unlinked.
	Conflict bool `json:"conflict,omitempty"`
	// Closed: the register closes the name to this viewer's request (held,
	// retired, or offered): the card has nothing to press.
	Closed bool `json:"closed,omitempty"`
	// AKA: the other names the same account stands under in the list (an
	// archive name and the mirror's name for it, personGroups). Name is the
	// latest of them; Index is the archive's slot, where its messages are.
	AKA []string `json:"aka,omitempty"`
	// Bot: the register holds the name as a bot and no member is linked to
	// it. Find my name leaves it out, and People lists it apart.
	Bot bool `json:"bot,omitempty"`
}

// ChronicleLinkView is one persona's link as every member is shown it.
type ChronicleLinkView struct {
	Author int    `json:"author"`
	Name   string `json:"name"`
	// Member is the linked account's fingerprint.
	Member    string `json:"member"`
	Basis     string `json:"basis"`
	Confirmed int64  `json:"confirmed"`
	// Post is "<server>/<channel>/<message>" of the Discord post the owner
	// saw, when he recorded one.
	Post   string `json:"post,omitempty"`
	Seated bool   `json:"seated"`
	// Evidence is the claim id the link rests on; only its member uses it,
	// to leave the persona.
	Evidence string `json:"evidence"`
	// Look: the persona's rows are drawn as the member's, with their live
	// name and picture (2.10, all three rules of linkDrawn hold). The
	// archive's name stays on the row.
	Look bool `json:"look,omitempty"`
	// Picture: the owner attached the full-size picture to this link (2.9).
	Picture bool `json:"picture,omitempty"`
	// Kind is the evidence the link is shown by: hand or invite. Basis is
	// "invite" for an invite.
	Kind string `json:"kind"`
	// Unconfirmed: the link rests only on a personal invite that nobody has
	// confirmed in Discord or by hand (PERSONAL-INVITES 2.7). Every member
	// sees it marked wherever the member's name is drawn in the guild.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// ConfirmedBy is "discord" (the bot saw That's me) or "owner" (by hand)
	// for an invite; "owner" for hand evidence.
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	// Unbound: the link rests on no consent bound to the name's pid, while
	// the name has one, so its member may sign again (Let everyone check
	// this link). Recheck: the member has, and the owner's device has not
	// folded it in yet. Both are for the member's own card.
	Unbound bool `json:"unbound,omitempty"`
	Recheck bool `json:"recheck,omitempty"`
}

func (s *Service) linkViewFor(guildID string, m chronicleManifest, v linkView, l resolvedLink) *ChronicleLinkView {
	name := ""
	if l.Author < len(m.Authors) {
		name = m.Authors[l.Author].Name
	}
	basis := l.Evidence.Basis
	if l.Evidence.Kind == evInvite {
		basis = evInvite
	}
	out := &ChronicleLinkView{
		Author: l.Author, Name: name, Member: l.KeyFpr, Kind: l.Evidence.Kind,
		Unconfirmed: l.Unconfirmed, ConfirmedBy: l.Evidence.ConfirmedBy,
		Basis: basis, Confirmed: l.Evidence.Confirmed, Post: l.Evidence.Post,
		Seated: s.linkSeated(guildID, l.KeyFpr), Evidence: l.Evidence.ID,
		Look:    s.linkDrawn(guildID, v, l),
		Picture: linkPictureRe.MatchString(l.Entry.Picture),
	}
	// The viewer's own link only; compared by key, which costs nothing on a
	// page of other members' links.
	if s.id != nil && !l.Unconfirmed && bytes.Equal(l.Key, s.id.PublicKey()) && v.pid(l.Author) != "" && !pidBound(l) {
		out.Unbound = true
		if rows, err := s.store.LinkClaims(guildID); err == nil {
			for _, r := range rows {
				if r.KeyFpr != l.KeyFpr {
					continue
				}
				if c, err := decodeLinkClaim(r.Raw); err == nil && s.isReconsent(v, c) && claimFresh(c.At, time.Now().Unix()) {
					out.Recheck = true
				}
			}
		}
	}
	return out
}

// ChronicleAuthors lists the archive's authors whose name holds query,
// alphabetically, with each one's link.
func (s *Service) ChronicleAuthors(guildID, query string, limit int) ([]ChronicleAuthorView, error) {
	out := []ChronicleAuthorView{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	q := strings.ToLower(strings.TrimSpace(query))
	v := s.guildLinkView(guildID)
	self := s.id.Fingerprint()
	// One row an account (personGroups): the group's lowest slot, under the
	// latest name, with the others as AKA.
	groups := map[int][]int{}
	folded := map[int]bool{}
	if v.HasTable {
		if arch, chronID, ok := s.guildChronicle(guildID); ok && v.Table.Chronicle == chronID {
			groups = v.Table.personGroups(len(arch.Authors), len(m.Authors))
		}
	}
	for r, ms := range groups {
		// A slot that carries a link or a conflict of its own keeps its row:
		// folding it would hide that state under the archive name's.
		keep := true
		for _, ix := range ms {
			if _, linked := v.Links[ix]; ix != r && (linked || v.Conflicts[ix]) {
				keep = false
			}
		}
		if !keep {
			delete(groups, r)
			continue
		}
		for _, ix := range ms {
			if ix != r {
				folded[ix] = true
			}
		}
	}
	shown := func(i int) (string, []string) {
		ms := groups[i]
		if len(ms) == 0 {
			return m.Authors[i].Name, nil
		}
		name := ""
		for j := len(ms) - 1; j >= 0 && name == ""; j-- {
			name = m.Authors[ms[j]].Name
		}
		var aka []string
		seen := map[string]bool{name: true}
		for _, ix := range ms {
			if n := m.Authors[ix].Name; n != "" && !seen[n] {
				seen[n] = true
				aka = append(aka, n)
			}
		}
		return name, aka
	}
	idx := make([]int, 0, len(m.Authors))
	for i := range m.Authors {
		if folded[i] {
			continue
		}
		name, aka := shown(i)
		hit := q == "" || strings.Contains(strings.ToLower(name), q)
		for _, n := range aka {
			hit = hit || strings.Contains(strings.ToLower(n), q)
		}
		if hit {
			idx = append(idx, i)
		}
	}
	sort.SliceStable(idx, func(i, j int) bool {
		a, _ := shown(idx[i])
		b, _ := shown(idx[j])
		return strings.ToLower(a) < strings.ToLower(b)
	})
	for _, i := range idx {
		if len(out) >= limit {
			break
		}
		a := m.Authors[i]
		name, aka := shown(i)
		av := ChronicleAuthorView{Index: i, Name: name, AKA: aka, Avatar: a.Avatar, Conflict: v.Conflicts[i]}
		av.Closed = s.custodyClosed(guildID, v, i, v.pid(i), self)
		if l, ok := v.Links[i]; ok {
			av.Link = s.linkViewFor(guildID, m, v, l)
		} else if v.HasTable {
			_, kind, _, _ := v.stateOf(i, v.pid(i))
			av.Bot = kind == custodyKindBot
		}
		out = append(out, av)
	}
	return out, nil
}

// ChronicleLinks is every valid link in the guild, for the cards, the link
// mark and the roster line. Pending claims are not here: only the claimant
// and the owner are shown those.
func (s *Service) ChronicleLinks(guildID string) ([]ChronicleLinkView, error) {
	out := []ChronicleLinkView{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	v := s.guildLinkView(guildID)
	for _, l := range v.Links {
		out = append(out, *s.linkViewFor(guildID, m, v, l))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Author < out[j].Author })
	return out, nil
}

// LinkClaimResult is what a member is handed after claiming.
type LinkClaimResult struct {
	ClaimID string `json:"claimId"`
	Code    string `json:"code"`
}

// ChronicleLinkClaim signs and sends a claim on one archived author.
func (s *Service) ChronicleLinkClaim(guildID, chronicleID string, author int, discordName string) (LinkClaimResult, error) {
	if err := s.mintBarred(guildID); err != nil {
		return LinkClaimResult{}, err
	}
	m, curID, ok := s.linkChronicle(guildID)
	if !ok || curID != chronicleID {
		return LinkClaimResult{}, fmt.Errorf("app: that archive is not the one this guild shows")
	}
	if author < 0 || author >= len(m.Authors) {
		return LinkClaimResult{}, fmt.Errorf("app: no such archived author")
	}
	discord, err := cleanDiscordName(discordName)
	if err != nil {
		return LinkClaimResult{}, err
	}
	self := s.id.Fingerprint()
	if !s.linkSeated(guildID, self) {
		return LinkClaimResult{}, errClaimNotSeated
	}
	v := s.guildLinkView(guildID)
	if l, ok := v.Links[author]; ok && l.KeyFpr == self {
		return LinkClaimResult{}, fmt.Errorf("app: you are already linked to that author")
	}
	if deletedHeld(v, m, author) {
		return LinkClaimResult{}, errClaimDeleted
	}
	if err := s.linkRefusal(guildID, v, author, self); err != nil {
		return LinkClaimResult{}, err
	}
	// The owner links himself with no evidence (2.5), so one old name is
	// all he gets: a second would be anyone's he chose.
	if s.IsGuildOwner(guildID, self) {
		if err := ownerLinkedElsewhere(v, author, self); err != nil {
			return LinkClaimResult{}, err
		}
	}
	if v.HasTable && v.Table.Chronicle == curID && s.custodyClosed(guildID, v, author, v.pid(author), self) {
		return LinkClaimResult{}, errClaimHeld
	}
	for _, p := range s.pendingClaims(guildID) {
		if identity.FingerprintOf(p.Claim.Key) == self && p.Claim.Author == author {
			return LinkClaimResult{}, fmt.Errorf("app: you have already asked to be linked to that author")
		}
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return LinkClaimResult{}, err
	}
	a := m.Authors[author]
	if a.Name == "" {
		return LinkClaimResult{}, fmt.Errorf("app: no such archived author")
	}
	ph := portraitHash(a.Avatar)
	c := linkClaim{
		V: linkVersion, Guild: guildID, ID: hex.EncodeToString(id), Key: s.id.PublicKey(),
		Name: a.Name, Portrait: hex.EncodeToString(ph[:]), Discord: discord,
		Chronicle: curID, Author: author, At: time.Now().Unix(),
	}
	// Consent v2 beside v1, with one id, when the table gives the persona
	// an id; the v1 string then binds the pid where the typed name was.
	// Without an id a consent binds only a name and a picture, so none is
	// signed for a persona another one could pass for (chronlink_ids.go).
	pid := ""
	if v.HasTable && v.Table.Chronicle == curID {
		pid = v.pid(author)
	}
	if pid == "" {
		if err := unboundRefusal(v, v.HasTable && v.Table.Chronicle == curID, m, author); err != nil {
			return LinkClaimResult{}, err
		}
	} else {
		c.Pid, c.Discord = pid, pidMarker(pid)
		c.Sig2 = s.id.Sign(consentSigningBytes(guildID, pidBytes(pid), c.Name, ph, id, c.Key, c.At, nil))
	}
	c.Sig = s.id.Sign(c.signingBytes())
	raw, err := json.Marshal(c)
	if err != nil {
		return LinkClaimResult{}, err
	}
	if err := s.storeCheckedClaim(guildID, c, raw); err != nil {
		return LinkClaimResult{}, err
	}
	_ = s.store.KeepOwnLinkClaim(guildID, c.ID, raw, time.Now().Unix())
	s.publishLinkRecord(guildID, "link_claim", raw)
	s.emitGuildUpdate()
	return LinkClaimResult{ClaimID: c.ID, Code: c.code()}, nil
}

// MyLinkClaim is one of the viewer's own claims, as their card shows it.
type MyLinkClaim struct {
	ClaimID string `json:"claimId"`
	Author  int    `json:"author"`
	Name    string `json:"name"`
	Avatar  string `json:"avatar,omitempty"`
	// State: pending, linked, declined, other (declined, and the owner
	// linked the name to someone else), unlinked (by the owner), withdrawn,
	// or expired (not answered in 90 days).
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Discord string `json:"discord,omitempty"`
}

// ChronicleLinkMine is the viewer's claims in a guild: pending ones with
// their code, and what became of the rest.
func (s *Service) ChronicleLinkMine(guildID string) ([]MyLinkClaim, error) {
	out := []MyLinkClaim{}
	m, curID, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	self := s.id.Fingerprint()
	v := s.guildLinkView(guildID)
	seen := map[string]bool{}
	// Every piece a link of ours rests on is that link, whichever piece its
	// card shows: a re-consent folded in is not a claim of its own.
	for _, l := range v.Links {
		if l.KeyFpr == self {
			for _, ev := range l.Living {
				if ev.Kind != evInvite && ev.ID != l.Evidence.ID {
					seen[ev.ID] = true
				}
			}
		}
	}
	for _, p := range s.pendingClaims(guildID) {
		if identity.FingerprintOf(p.Claim.Key) != self || s.isReconsent(v, p.Claim) {
			continue
		}
		seen[p.Claim.ID] = true
		mc := MyLinkClaim{ClaimID: p.Claim.ID, Author: p.Claim.Author, Name: p.Claim.Name, State: "pending", Code: p.Claim.code(), Discord: typedName(p.Claim.Discord)}
		if p.Claim.Author < len(m.Authors) {
			mc.Avatar = m.Authors[p.Claim.Author].Avatar
		}
		out = append(out, mc)
	}
	for _, l := range v.Links {
		if l.KeyFpr != self || seen[l.Evidence.ID] {
			continue
		}
		seen[l.Evidence.ID] = true
		discord := typedName(l.Evidence.DiscordTyped)
		if l.Evidence.Kind == evInvite {
			discord = l.Entry.Discord
		}
		out = append(out, MyLinkClaim{ClaimID: l.Evidence.ID, Author: l.Author, Name: m.Authors[l.Author].Name, Avatar: m.Authors[l.Author].Avatar, State: "linked", Discord: discord})
	}
	// What became of the rest: the claims this device made or held for us.
	for _, mine := range s.ownClaimLog(guildID) {
		if seen[mine.ID] || mine.Chronicle != curID || mine.Author >= len(m.Authors) {
			continue
		}
		if l, ok := v.Links[mine.Author]; ok && l.KeyFpr == self && (mine.Pid != "" || s.store.HasLinkUnlink(guildID, self, evHand, mine.ID)) {
			// An earlier consent of a link we hold now: the older one we
			// withdrew when the link was bound to its pid, or a re-consent.
			continue
		}
		seen[mine.ID] = true
		state := ""
		switch {
		case s.store.HasLinkUnlink(guildID, self, evHand, mine.ID):
			state = "withdrawn"
		case v.Declined[self+"|"+mine.ID]:
			state = "declined"
		case s.store.LinkSpent(guildID, self, mine.ID) == "declined":
			state = "declined"
		case s.store.LinkSpent(guildID, self, mine.ID) == "linked":
			state = "unlinked"
		case mine.At <= time.Now().Unix() && !claimFresh(mine.At, time.Now().Unix()):
			state = "expired" // not answered in 90 days
		default:
			continue
		}
		if state == "declined" {
			if l, ok := v.Links[mine.Author]; ok && l.KeyFpr != self {
				state = "other" // the owner linked this name to someone else
			}
		}
		out = append(out, MyLinkClaim{ClaimID: mine.ID, Author: mine.Author, Name: m.Authors[mine.Author].Name, Avatar: m.Authors[mine.Author].Avatar, State: state, Discord: typedName(mine.Discord)})
	}
	return out, nil
}

// ownClaimLog is every claim this account made in the guild that this
// device knows of.
func (s *Service) ownClaimLog(guildID string) []linkClaim {
	var out []linkClaim
	rows, _ := s.store.OwnLinkClaims(guildID)
	self := s.id.Fingerprint()
	for _, r := range rows {
		c, err := decodeLinkClaim(r)
		if err != nil || c.Guild != guildID || identity.FingerprintOf(c.Key) != self {
			continue
		}
		out = append(out, c)
	}
	return out
}

// ChronicleLinkWithdraw signs an unlink for one of the viewer's claims:
// pending, linked, or unlinked by the owner (who could otherwise restore it).
// Final: that claim is dead everywhere for good.
//
// When the claim is living evidence of the viewer's own drawn link, this is
// Leave this persona (2.8), and it withdraws every living piece of evidence
// the viewer's entry for that author holds, hand and invite alike, each with
// the viewer's own signed unlink. Withdrawing only the piece the card showed
// left the persona drawn on the next one.
func (s *Service) ChronicleLinkWithdraw(guildID, claimID string) error {
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if !hex32Re.MatchString(claimID) {
		return fmt.Errorf("app: no such claim")
	}
	self := s.id.Fingerprint()
	if living := s.ownLivingSiblings(guildID, claimID); len(living) > 0 {
		return s.leaveEvidence(guildID, living)
	}
	// A personal invite's evidence is left the same way, under its own kind.
	if discordID, ok := s.ownInviteEvidence(guildID, claimID); ok {
		return s.leaveInvite(guildID, claimID, discordID)
	}
	mine := false
	if _, ok, _ := s.store.LinkClaim(guildID, self, claimID); ok {
		mine = true
	}
	if !mine {
		v := s.guildLinkView(guildID)
		for _, e := range v.Table.Links {
			if !bytes.Equal(e.Key, s.id.PublicKey()) {
				continue
			}
			for _, ev := range e.Evidence {
				if isClaimEvidence(ev.Kind) && ev.ID == claimID {
					mine = true
				}
			}
		}
	}
	if !mine {
		for _, c := range s.ownClaimLog(guildID) {
			if c.ID == claimID {
				mine = true
			}
		}
	}
	if !mine {
		return fmt.Errorf("app: that is not a claim of yours")
	}
	if s.store.HasLinkUnlink(guildID, self, evHand, claimID) {
		return nil
	}
	if !s.unlinkNamesHeld(guildID, self, evHand, claimID) && s.store.CountLinkUnlinks(guildID, self) >= maxLinkUnlinksPerAccount {
		return errClaimUnlinkedCap
	}
	return s.signLinkUnlink(guildID, evHand, claimID, "")
}

// livingPiece is one piece of the viewer's living evidence, as its unlink
// names it.
type livingPiece struct {
	Kind, ID, DiscordID string
}

// ownLivingSiblings: when claimID is living evidence of the viewer's own
// resolved link, every living piece of that link's entry; else nothing.
func (s *Service) ownLivingSiblings(guildID, claimID string) []livingPiece {
	self := s.id.Fingerprint()
	v := s.guildLinkView(guildID)
	for _, l := range v.Links {
		if l.KeyFpr != self {
			continue
		}
		hit := false
		for _, ev := range l.Living {
			if ev.ID == claimID {
				hit = true
			}
		}
		if !hit {
			continue
		}
		out := make([]livingPiece, 0, len(l.Living))
		for _, ev := range l.Living {
			switch ev.Kind {
			case evHand, evConsent:
				out = append(out, livingPiece{Kind: evHand, ID: ev.ID})
			case evInvite:
				out = append(out, livingPiece{Kind: evInvite, ID: ev.ID, DiscordID: l.Entry.DiscordID})
			}
		}
		return out
	}
	return nil
}

// leaveEvidence signs the viewer's unlink of each piece, all of them or, if
// the cap refuses one, none of them.
func (s *Service) leaveEvidence(guildID string, pieces []livingPiece) error {
	self := s.id.Fingerprint()
	todo := pieces[:0:0]
	extra := 0
	for _, p := range pieces {
		if s.store.HasLinkUnlink(guildID, self, p.Kind, p.ID) {
			continue
		}
		if !s.unlinkNamesHeld(guildID, self, p.Kind, p.ID) {
			extra++
		}
		todo = append(todo, p)
	}
	if extra > 0 && s.store.CountLinkUnlinks(guildID, self)+extra > maxLinkUnlinksPerAccount {
		return errClaimUnlinkedCap
	}
	for _, p := range todo {
		if err := s.signLinkUnlink(guildID, p.Kind, p.ID, p.DiscordID); err != nil {
			return err
		}
	}
	return nil
}

// signLinkUnlink signs, stores and publishes the viewer's unlink of one
// piece of evidence. The caller has checked that it is the viewer's and the
// cap.
func (s *Service) signLinkUnlink(guildID, kind, evidence, discordID string) error {
	u := linkUnlink{V: linkVersion, Guild: guildID, DiscordID: discordID, Key: s.id.PublicKey(), Kind: kind, Evidence: evidence}
	u.Sig = s.id.Sign(u.signingBytes())
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	_ = s.store.NoteLinkKey(guildID, s.id.Fingerprint())
	if !s.ingestLinkUnlink(guildID, raw) {
		return fmt.Errorf("app: the withdrawal could not be stored")
	}
	s.publishLinkRecord(guildID, "link_unlink", raw)
	s.emitGuildUpdate()
	return nil
}

// ---- the owner's side ----

// LinkRequestView is one row of the owner's Link requests.
type LinkRequestView struct {
	ClaimID string `json:"claimId"`
	// The member.
	Member       string `json:"member"`
	MemberName   string `json:"memberName"`
	MemberAvatar string `json:"memberAvatar,omitempty"`
	Mine         bool   `json:"mine"`
	// The persona.
	Author int    `json:"author"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
	// What the member typed, and what the author map says.
	DiscordTyped    string `json:"discordTyped,omitempty"`
	MapDiscordID    string `json:"mapDiscordId,omitempty"`
	MapDiscordName  string `json:"mapDiscordName,omitempty"`
	MapMessages     int64  `json:"mapMessages,omitempty"`
	MapFirst        int64  `json:"mapFirst,omitempty"`
	MapDiscordGuild string `json:"mapDiscordServer,omitempty"`
	Code            string `json:"code"`
	Asked           int64  `json:"asked"`
	// Warnings: the persona or that Discord account already has a link or
	// another pending claim. Confirm is refused while any stands.
	Warnings []string `json:"warnings,omitempty"`
	// Expired: the claim went unanswered for 90 days. Shown for a few days,
	// and nothing can be done with it; the member may ask again.
	Expired bool `json:"expired,omitempty"`
	// Checked: the mirror saw this claim's code posted from the claimed
	// author's Discord account (DISCORD-BRIDGE 15.5).
	Checked *LinkCheckView `json:"checked,omitempty"`
}

func (s *Service) requireOwner(guildID string) error {
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return fmt.Errorf("app: only the guild's owner can do that")
	}
	return nil
}

// ChronicleLinkQueue is the owner's queue of pending claims, his own first.
func (s *Service) ChronicleLinkQueue(guildID string) ([]LinkRequestView, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	// The ids, if this device can give some the table lacks, before members
	// sign against it (chronlink_ids.go).
	s.ensureLinkIDs(guildID)
	out := []LinkRequestView{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	amap, _ := s.loadAuthorMap(guildID)
	pend, expired := s.claimSets(guildID)
	self := s.id.Fingerprint()
	qv := s.guildLinkView(guildID)
	var asks []pendingClaim
	for _, p := range pend {
		// A holder's re-consent asks for nothing: it is folded in by itself.
		if !s.isReconsent(qv, p.Claim) {
			asks = append(asks, p)
		}
	}
	pend = asks
	all := append(append([]pendingClaim(nil), pend...), expired...)
	for i, p := range all {
		fpr := identity.FingerprintOf(p.Claim.Key)
		prof := s.ProfileOf(fpr)
		name := prof.Name
		if nick := s.NickOf(guildID, fpr); nick != "" {
			name = nick
		}
		if fpr == self {
			name = s.selfStoredProfile().Name
		}
		r := LinkRequestView{
			ClaimID: p.Claim.ID, Member: fpr, MemberName: name, MemberAvatar: prof.Avatar, Mine: fpr == self,
			Author: p.Claim.Author, Name: p.Claim.Name, DiscordTyped: typedName(p.Claim.Discord), Code: p.Claim.code(), Asked: p.Created,
		}
		if fpr == self {
			r.MemberAvatar = s.selfStoredProfile().Avatar
		}
		if p.Claim.Author < len(m.Authors) {
			r.Avatar = m.Authors[p.Claim.Author].Avatar
		}
		if amap != nil {
			r.MapDiscordGuild = amap.DiscordServer
			if ma, ok := amap.author(p.Claim.Author); ok {
				r.MapDiscordID, r.MapDiscordName, r.MapMessages, r.MapFirst = ma.discordID(), ma.Name, ma.Messages, ma.First
			}
		}
		if i < len(pend) {
			r.Warnings = s.confirmConflicts(guildID, p.Claim, pend, amap)
			r.Checked = s.checkFor(guildID, p.Claim.ID)
		} else {
			r.Expired = true
		}
		out = append(out, r)
	}
	// Live requests first (his own first among them), the expired after.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Expired != out[j].Expired {
			return !out[i].Expired
		}
		if out[i].Mine != out[j].Mine {
			return out[i].Mine
		}
		return out[i].Asked < out[j].Asked
	})
	return out, nil
}

// confirmConflicts names what would make confirming c a conflict under
// PERSONAL-INVITES 8.3: another key linked to the persona or to its Discord
// account, another pending claim on the persona, or a persona already in
// conflict.
func (s *Service) confirmConflicts(guildID string, c linkClaim, pend []pendingClaim, amap *authorMap) []string {
	var w []string
	v := s.guildLinkView(guildID)
	fpr := identity.FingerprintOf(c.Key)
	if v.Conflicts[c.Author] {
		w = append(w, "The link table names this archived author twice. Unlink it first.")
	}
	if l, ok := v.Links[c.Author]; ok && l.KeyFpr != fpr {
		w = append(w, "This archived author is already linked to another member.")
	}
	if amap != nil {
		if ma, ok := amap.author(c.Author); ok && ma.discordID() != "" {
			for _, l := range v.Links {
				if l.Entry.DiscordID == ma.discordID() && l.KeyFpr != fpr {
					w = append(w, "That Discord account is already linked to another member.")
					break
				}
			}
		}
	}
	for _, p := range pend {
		// Another member's request: a member's own second request (a claim
		// made again, say after a re-import) is no conflict with itself.
		if !bytes.Equal(p.Claim.Key, c.Key) && p.Claim.Author == c.Author {
			w = append(w, errOtherAsker)
			break
		}
	}
	return w
}

var (
	codeInTextRe = regexp.MustCompile(`(?i)CONCORD-LINK[\s:]+([A-Z2-7]{5}-?[A-Z2-7]{5}-?[A-Z2-7]{5}-?[A-Z2-7]{5})`)
	discordMsgRe = regexp.MustCompile(`^https://(?:(?:ptb|canary)\.)?discord(?:app)?\.com/channels/([0-9]{1,20}|@me)/([0-9]{1,20})/([0-9]{1,20})/?$`)
)

// extractLinkCodes finds every CONCORD-LINK code in pasted text, in the
// grouped form.
func extractLinkCodes(text string) []string {
	var out []string
	for _, m := range codeInTextRe.FindAllStringSubmatch(text, 8) {
		c := strings.ToUpper(strings.ReplaceAll(m[1], "-", ""))
		out = append(out, c[0:5]+"-"+c[5:10]+"-"+c[10:15]+"-"+c[15:20])
	}
	return out
}

// parseDiscordMessageLink reads a Discord message link: post is
// "<server>/<channel>/<message>" for a server message and "" for a direct
// message, which has no server.
func parseDiscordMessageLink(link string) (server, post string, err error) {
	link = strings.TrimSpace(link)
	m := discordMsgRe.FindStringSubmatch(link)
	if m == nil {
		return "", "", fmt.Errorf("app: that is not a Discord message link (Copy Message Link in Discord)")
	}
	if m[1] == "@me" {
		return "", "", nil
	}
	return m[1], m[1] + "/" + m[2] + "/" + m[3], nil
}

// ChronicleLinkConfirm confirms a pending claim by hand on the basis the
// owner gives, and publishes the next edition of the table. The claim is
// named by its member's fingerprint and its id together: two keys may hold
// claims with one id, and only one of them is the one he looked at.
func (s *Service) ChronicleLinkConfirm(guildID, member, claimID, basis, pastedText, messageLink string) error {
	return s.confirmClaim(guildID, member, claimID, basis, pastedText, messageLink, false)
}

// ChronicleLinkPick links one asker of a name and declines every other
// request on it, in one edition: the name's sheet in People, where linking
// one of two askers declines the other.
func (s *Service) ChronicleLinkPick(guildID, member, claimID, basis, pastedText, messageLink string) error {
	return s.confirmClaim(guildID, member, claimID, basis, pastedText, messageLink, true)
}

// errOtherAsker is the warning confirmConflicts gives for another member's
// request on the same name, which a pick declines.
const errOtherAsker = "Another member has also asked for this archived author."

func (s *Service) confirmClaim(guildID, member, claimID, basis, pastedText, messageLink string, pick bool) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	pend := s.pendingClaims(guildID)
	c := findPending(pend, member, claimID)
	if c == nil {
		return fmt.Errorf("app: that claim is not pending (withdrawn, declined, or already confirmed)")
	}
	cv := s.guildLinkView(guildID)
	if err := s.linkRefusal(guildID, cv, c.Claim.Author, identity.FingerprintOf(c.Claim.Key)); err != nil {
		return err
	}
	if s.custodyClosed(guildID, cv, c.Claim.Author, cv.pid(c.Claim.Author), identity.FingerprintOf(c.Claim.Key)) {
		return fmt.Errorf("app: you are holding this name back; release it first")
	}
	selfClaim := bytes.Equal(c.Claim.Key, s.id.PublicKey())
	amap, _ := s.loadAuthorMap(guildID)
	post := ""
	switch {
	case selfClaim:
		if basis != basisSelf {
			return fmt.Errorf("app: your own claim is confirmed as your own, with no post")
		}
		if err := ownerLinkedElsewhere(cv, c.Claim.Author, identity.FingerprintOf(c.Claim.Key)); err != nil {
			return err
		}
	case basis == basisSelf:
		return fmt.Errorf("app: only your own claim can be confirmed as yours")
	case basis == basisWord:
	case basis == basisBot:
		p, err := s.botEvidencePost(guildID, c.Claim)
		if err != nil {
			return err
		}
		post = p
	case basis == basisPost:
		codes := extractLinkCodes(pastedText)
		if len(codes) == 0 {
			return fmt.Errorf("app: the pasted text carries no CONCORD-LINK code")
		}
		want := c.Claim.code()
		for _, got := range codes {
			if got != want {
				return fmt.Errorf("app: the pasted text carries a different code from this claim's")
			}
		}
		// The message link is what lets members follow the post; the sheet
		// may leave it out, and then none is recorded, as for a direct
		// message.
		server, p := "", ""
		if strings.TrimSpace(messageLink) != "" || !pick {
			var err error
			server, p, err = parseDiscordMessageLink(messageLink)
			if err != nil {
				return err
			}
		}
		if amap != nil && amap.DiscordServer != "" && server != "" && server != amap.DiscordServer {
			return fmt.Errorf("app: that message is in another Discord server than the export's")
		}
		post = p
	default:
		return fmt.Errorf("app: choose what you base the link on")
	}
	for _, w := range s.confirmConflicts(guildID, c.Claim, pend, amap) {
		if pick && w == errOtherAsker {
			continue
		}
		return fmt.Errorf("app: %s", strings.TrimSuffix(w, "."))
	}
	var others []linkDecline
	if pick {
		for _, p := range pend {
			if p.Claim.Author == c.Claim.Author && !bytes.Equal(p.Claim.Key, c.Claim.Key) {
				others = append(others, linkDecline{Member: identity.FingerprintOf(p.Claim.Key), ID: p.Claim.ID, At: p.Claim.At})
			}
		}
	}
	if s.store.HasLinkUnlink(guildID, identity.FingerprintOf(c.Claim.Key), evHand, c.Claim.ID) {
		return errClaimSpent
	}
	ev := linkEvidence{
		Kind: evHand, ID: c.Claim.ID, Accept: c.Claim.Sig, DiscordTyped: c.Claim.Discord,
		At: c.Claim.At, Confirmed: time.Now().Unix(), ConfirmedBy: "owner", Basis: basis, Post: post,
	}
	if c.Claim.Pid != "" {
		// v1 hand evidence, read by every build, with the v2 signature and
		// what the member signed beside it for builds that bind the pid.
		ev.Accept2, ev.Name, ev.Portrait = c.Claim.Sig2, c.Claim.Name, c.Claim.Portrait
	}
	// The full-size picture, when the export is located and still holds it
	// (2.9 source 1). Made only here, for the persona being linked.
	// What the entry takes from the export comes from the map the owner
	// adopted, never from one the core found and he has not (signingAuthorMap).
	smap := s.signingAuthorMap(guildID)
	picture := s.ownerLinkPicture(guildID, smap, c.Claim.Author)
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		if len(others) > 0 {
			// The owner's act is never refused for a full list: the oldest
			// declines make room (custody's makeDeclineRoom).
			makeDeclineRoom(t, len(others), time.Now().Unix())
			t.Declined = append(t.Declined, others...)
		}
		// Again on the edition itself, under the publish lock: the view
		// leaves out a link in conflict or in a fork, and two confirms can
		// both pass the check above.
		if selfClaim {
			for _, e := range t.Links {
				if e.Author != c.Claim.Author && bytes.Equal(e.Key, c.Claim.Key) {
					return fmt.Errorf("app: you are already linked to another old name in this archive; unlink it first")
				}
			}
		}
		for i := range t.Links {
			e := &t.Links[i]
			if e.Author == c.Claim.Author && bytes.Equal(e.Key, c.Claim.Key) {
				if len(e.Evidence) >= maxLinkEvidence {
					return fmt.Errorf("app: that link already rests on %d pieces of evidence", maxLinkEvidence)
				}
				e.Evidence = append(e.Evidence, ev)
				if e.Picture == "" {
					e.Picture = picture
				}
				return nil
			}
		}
		e := linkEntry{Author: c.Claim.Author, Key: c.Claim.Key, Evidence: []linkEvidence{ev}, Picture: picture}
		if smap != nil {
			if ma, ok := smap.author(c.Claim.Author); ok && ma.discordID() != "" {
				e.DiscordID = ma.discordID()
				if d, err := cleanDiscordName(ma.Name); err == nil {
					e.Discord = d
				}
			}
		}
		t.Links = append(t.Links, e)
		return nil
	})
	if err != nil {
		return err
	}
	s.logLinkOpPid(guildID, "link_add", member, c.Claim.Name, cv.pid(c.Claim.Author))
	return nil
}

// findPending is the pending claim member holds with that id, or nil.
func findPending(pend []pendingClaim, member, claimID string) *pendingClaim {
	for i := range pend {
		if pend[i].Claim.ID == claimID && identity.FingerprintOf(pend[i].Claim.Key) == member {
			return &pend[i]
		}
	}
	return nil
}

// ChronicleLinkDecline turns a pending claim down: the member's fingerprint,
// the claim id and the claim's signed time go on the table's declined list.
// An entry leaves the list only once its claim has expired, so no client can
// take the claim back in; a list full of claims still fresh refuses the
// decline (the claims expire on their own).
func (s *Service) ChronicleLinkDecline(guildID, member, claimID string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	if !hex32Re.MatchString(claimID) {
		return fmt.Errorf("app: no such claim")
	}
	c := findPending(s.pendingClaims(guildID), member, claimID)
	if c == nil {
		return fmt.Errorf("app: that claim is not pending")
	}
	d := linkDecline{Member: member, ID: claimID, At: c.Claim.At}
	return s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
		// Expired declines leave; on a list still full of fresh ones the
		// oldest make room, so the owner's Decline always works. A shed
		// decline stays spent on every device that saw it, the owner's
		// included, so its request cannot come back to him.
		makeDeclineRoom(t, 1, time.Now().Unix())
		t.Declined = append(t.Declined, d)
		return nil
	})
}

// ChronicleLinkRemove is the owner's unlink: the next edition has no entry
// for that author. It ends a link and can make none.
func (s *Service) ChronicleLinkRemove(guildID string, author int) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	var members []string
	persona, pid := "", ""
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		pid = t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))[author]
		kept := t.Links[:0]
		for _, e := range t.Links {
			if e.Author == author {
				if len(e.Key) == 32 {
					members = append(members, identity.FingerprintOf(e.Key))
				}
				continue
			}
			kept = append(kept, e)
		}
		if len(members) == 0 {
			return fmt.Errorf("app: that archived author has no link")
		}
		if author >= 0 && author < len(m.Authors) {
			persona = m.Authors[author].Name
		}
		t.Links = kept
		return nil
	})
	if err != nil {
		return err
	}
	for _, fpr := range members {
		s.logLinkOpPid(guildID, "link_remove", fpr, persona, pid)
	}
	return nil
}

// publishNextTable builds the next edition from the current one, lets edit
// change it, signs it and sends it. What the owner's client carries forward
// is only what still stands: an entry for the current archive, with its
// dead evidence (withdrawn, or no longer verifying) dropped, so the owner's
// own client never re-publishes a withdrawal.
func (s *Service) publishNextTable(guildID string, edit func(*linkTable, chronicleManifest) error) error {
	_, err := s.publishNextTableCarry(guildID, edit)
	return err
}

// publishNextTableCarry is publishNextTable, reporting what it carried from
// a table made for an earlier archive (chronlink_carry.go).
func (s *Service) publishNextTableCarry(guildID string, edit func(*linkTable, chronicleManifest) error) (LinkCarry, error) {
	var carry LinkCarry
	s.linkPublishMu.Lock()
	defer s.linkPublishMu.Unlock()
	m, chronID, ok := s.guildChronicle(guildID)
	if !ok {
		return carry, fmt.Errorf("app: this guild has no archive")
	}
	arch := m // the archive's own authors, without the mirror's
	var reuse map[string]linkID
	next := linkTable{V: linkVersion, Guild: guildID, Chronicle: chronID, Seq: 1,
		Signer: s.id.Fingerprint(), SignerKey: s.id.PublicKey(), Links: []linkEntry{}}
	if amap := s.signingAuthorMap(guildID); amap != nil && amap.Chronicle == chronID {
		next.DiscordServer = amap.DiscordServer
	}
	// The next edition beats both the table held and every edition this
	// signer has published, which a device holding a former owner's table
	// may remember as higher.
	if best, _, seen := s.store.LinkTableSeq(guildID, next.Signer); seen {
		next.Seq = best + 1
	}
	if row, had, _ := s.store.LinkTable(guildID); had {
		next.Seq = max(next.Seq, row.Seq+1)
		if cur, err := decodeLinkTable(row.Raw); err == nil && cur.Guild == guildID {
			next.Declined = append([]linkDecline(nil), cur.Declined...)
			next.Look = cur.Look
			// The register is keyed by pid, and pids outlive an archive and
			// an owner: it passes on as it stands, to a new owner's edition
			// and across a re-import.
			next.Custody = append(json.RawMessage(nil), cur.Custody...)
			// Settling a fork keeps the stricter register of its two
			// editions (review 10).
			if eds, _ := s.forkEditions(guildID, cur); eds != nil {
				doc := custodyDoc(next.Custody)
				for _, ed := range eds {
					if len(ed.Custody) > 0 {
						doc = mergeCustody(doc, custodyDoc(ed.Custody))
					}
				}
				next.Custody = doc.raw()
			}
			if cur.Signer == next.Signer {
				next.Prev = row.TableID // the chain (4.5)
			}
			if cur.Chronicle == chronID {
				// The ids are facts about this archive, whoever signed them:
				// every client holds each pid to its slot, so they pass on
				// as they are, to a new owner's edition too.
				next.IDs = append([]linkID(nil), cur.IDs...)
			}
			if cur.Chronicle == chronID {
				// The correspondence is carried as it is, whoever signed it;
				// mirror authors only ever grow (15.2), so every index keeps
				// its person, and a new owner's first edition contradicts no
				// slot a member's device holds.
				next.Personas = append([]linkPersona(nil), cur.Personas...)
				next.MirrorAuthors = append([]mirrorAuthor(nil), cur.MirrorAuthors...)
				extras, _ := cur.mirrorIndex(len(m.Authors))
				m = withMirrorAuthors(m, extras)
			}
			if cur.Signer == next.Signer && cur.Chronicle == chronID {
				if next.DiscordServer == "" {
					next.DiscordServer = cur.DiscordServer
				}
				unlinked := s.unlinkedSet(guildID)
				for _, e := range cur.Links {
					if !entryShapeOK(e, len(m.Authors)) {
						continue
					}
					fpr := identity.FingerprintOf(e.Key)
					var keep []linkEvidence
					for _, ev := range e.Evidence {
						if (isClaimEvidence(ev.Kind) || ev.Kind == evInvite) && unlinked[fpr+"|"+evidenceUnlinkKind(ev.Kind)+"|"+ev.ID] {
							continue
						}
						keep = append(keep, ev)
					}
					if len(keep) == 0 {
						continue
					}
					e.Evidence = keep
					next.Links = append(next.Links, e)
				}
			} else if cur.Signer == next.Signer {
				// The table names an earlier archive of this guild: this
				// edition is the first for the new one, and carries what can
				// be carried honestly.
				if prev, held := s.chronicleByID(guildID, cur.Chronicle); held {
					// Each account keeps its pid and commitment in the new
					// archive, and its links are carried by pid.
					reuse = reuseIDs(cur, s.prevAuthorMap(guildID, cur.Chronicle), prev)
					s.fillIDs(guildID, &next, arch, reuse)
					links, c, err := s.carryEntries(guildID, cur, prev, m, next)
					if err != nil {
						return carry, err
					}
					next.Links = append(next.Links, links...)
					carry = c
				}
			} else if cur.Chronicle != chronID {
				// A former owner's table of an earlier archive. Its links
				// are not this signer's to carry, but the ids are facts about
				// the accounts, whoever signed them (4.2): each account keeps
				// its pid and commitment, and so every consent bound to it.
				if prev, held := s.chronicleByID(guildID, cur.Chronicle); held {
					reuse = reuseIDs(cur, s.prevAuthorMap(guildID, cur.Chronicle), prev)
				}
			}
		}
	}
	if err := edit(&next, m); err != nil {
		return LinkCarry{}, err
	}
	// Every archive author the author map can name gets its id (4.2).
	carried := len(next.IDs)
	s.fillIDs(guildID, &next, arch, reuse)
	// The register, with bots and deleted accounts held (custody).
	held := s.custodyDefaults(guildID, &next, arch, m)
	raw, err := encodeLinkTable(next, s.id.Sign)
	// Ids never take the room kept for links, the register and declines:
	// trimmed whenever they would, not only when the edition would not fit
	// at all, so a later link, hold or ban is never refused for size
	// (review 6).
	if (err != nil || len(raw) > maxLinkTableBytes-linkTableReserve) && len(next.IDs) > carried {
		// A history too large for every id in one table (about 2,300
		// authors fit beside room for links): as many of the new ids as fit,
		// in author order, with linkTableReserve left for the links, the
		// register and the declines, and the rest wait. An edition is never
		// refused for ids it could leave out.
		all := next.IDs
		lo, hi := carried, len(all)
		for lo < hi {
			mid := (lo + hi + 1) / 2
			next.IDs = all[:mid]
			if b, e := encodeLinkTable(next, func([]byte) []byte { return make([]byte, 64) }); e == nil && len(b) <= maxLinkTableBytes-linkTableReserve {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		next.IDs = all[:lo]
		raw, err = encodeLinkTable(next, s.id.Sign)
	}
	if err != nil {
		return LinkCarry{}, err
	}
	if !s.ingestLinkTable(guildID, raw) {
		return LinkCarry{}, fmt.Errorf("app: the new link table did not verify")
	}
	s.publishLinkRecord(guildID, "link_table", raw)
	for _, h := range held {
		s.logPersonaOp(guildID, opPersonaHold, h.Pid, h.Name)
	}
	s.emitGuildUpdate()
	return carry, nil
}

// archiveLinks is the guild's links by author index, for an archive page,
// when the table points into the archive m is.
func (s *Service) archiveLinks(guildID string, m chronicleManifest) map[int]*ChronicleLinkView {
	v := s.guildLinkView(guildID)
	if len(v.Links) == 0 {
		return nil
	}
	out := make(map[int]*ChronicleLinkView, len(v.Links))
	for ix, l := range v.Links {
		if ix < len(m.Authors) {
			out[ix] = s.linkViewFor(guildID, m, v, l)
		}
	}
	return out
}

// ownerLinkedElsewhere refuses the owner a self link while he is already
// linked to another old name of the archive. A self link rests on nothing
// but his word, so it is one name, the one he chose first; to move it he
// unlinks that one.
func ownerLinkedElsewhere(v linkView, author int, self string) error {
	for a, l := range v.Links {
		if a != author && l.KeyFpr == self {
			return fmt.Errorf("app: you are already linked to another old name in this archive; unlink it first")
		}
	}
	return nil
}
