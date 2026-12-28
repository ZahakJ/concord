package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/compactcode"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/libp2p/go-libp2p/core/peer"
	"golang.org/x/crypto/hkdf"
)

// Personal invites (docs/PERSONAL-INVITES.md 1 and 2): a one-time link the
// guild's owner mints for one archived Discord author. Whoever redeems it
// joins the guild, is told whose persona it is, and may sign their consent;
// the owner's device then publishes a link-table entry resting on that
// consent, marked unconfirmed until the Discord account says "That's me".
//
// What decides who may speak as whom, and where it is enforced:
//
//   - The owner's registry keeps an invite's public key and id, never its
//     secret: a stolen owner machine yields no redeemable invite.
//   - A redemption proof is signed by the invite's key over the guild, the
//     invite, the host's peer id, the joiner's account key and the mode, so a
//     captured proof is good for that key at that host and nowhere else.
//   - The invite is spent before admission, under a striped lock in this
//     process and a compare-and-swap on the registry row across processes:
//     two redeemers cannot both pass, and only the key that spent it may
//     retry.
//   - Consent is the account key's own signature over the Discord account and
//     the archived author's name and portrait, sent only after the host has
//     named them. Every member checks it (chronlink.go); the owner cannot move
//     it to another author or another Discord account.
//   - A member's unlink kills the invite's evidence for good; the owner's
//     unlink, "Not me", revocation and expiry each leave the registry row
//     dead, and a dead row never redeems again.

const (
	pinvKeyInfo      = "concord/personal-invite/v1/key"
	pinvIDDomain     = "concord/personal-invite/v1/id"
	pinvRedeemDomain = "concord-personal-invite-redeem/v1"
	pinvAcceptDomain = "concord-archive-link-accept/v1"
	pinvSASDomain    = "concord-personal-invite-sas/v1"

	personalPrefix = "CP1"
	pinvCodeV1     = 1

	pinvModeJoin = "join"
	pinvModeBind = "bind"

	pinvIssued   = "issued"
	pinvRedeemed = "redeemed"
	pinvRevoked  = "revoked"

	pinvUnconfirmed = "unconfirmed"
	pinvConfirmed   = "confirmed"
	pinvDisputed    = "disputed"

	pinvDefaultLife = 30 * 24 * time.Hour
	pinvMaxLife     = 90 * 24 * time.Hour
	pinvMinLife     = time.Hour
	// An expired invite that was never redeemed is forgotten this long after
	// it expired. Every other row is kept for the life of the guild: it is
	// what keeps a dead invite dead.
	pinvPurgeAfter = 30 * 24 * time.Hour

	// Failures (an unknown id, a bad proof) a peer id may make in a minute
	// before it is refused without being looked at. Peer ids cost nothing,
	// so this bounds an honest client's mistakes, not an attacker, who buys
	// one signature check per request. Failures against an invite are
	// recorded too but never consulted: a budget per invite would let anyone
	// who learned an id lock its holder out, so a valid proof is never
	// refused for any budget.
	pinvFailBudget = 8

	maxPinvAvatarBytes = 8 << 10
	maxPinvCodeLen     = 2048

	// PersonalLinkBase is where a personal invite's link points unless the
	// owner names another host: the project's own page, which reads the
	// fragment locally and hands the code to the app (PERSONAL-INVITES 4.1).
	PersonalLinkBase = "https://zahakj.github.io/concord/j"
)

// ---- keys and signed strings ----

type pinvKeys struct {
	isk ed25519.PrivateKey
	ipk ed25519.PublicKey
	iid [16]byte
}

// derivePinvKeys is 1.2: the invite key from the seed, and its id from the key.
func derivePinvKeys(seed []byte) (pinvKeys, error) {
	if len(seed) != 32 {
		return pinvKeys{}, errors.New("app: an invite seed is 32 bytes")
	}
	kseed := make([]byte, ed25519.SeedSize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, seed, nil, []byte(pinvKeyInfo)), kseed); err != nil {
		return pinvKeys{}, err
	}
	k := pinvKeys{isk: ed25519.NewKeyFromSeed(kseed)}
	k.ipk = k.isk.Public().(ed25519.PublicKey)
	k.iid = pinvIDOf(k.ipk)
	return k, nil
}

func pinvIDOf(ipk []byte) [16]byte {
	h := sha256.New()
	h.Write([]byte(pinvIDDomain))
	h.Write(ipk)
	var id [16]byte
	copy(id[:], h.Sum(nil))
	return id
}

// redeemSigningBytes is the proof's string (1.4).
func redeemSigningBytes(guildID string, iid, hostPeer, account []byte, mode string) []byte {
	return lpString([]byte(pinvRedeemDomain), []byte(guildID), iid, hostPeer, account, []byte(mode))
}

// acceptSigningBytes is the consent's string (1.5).
func acceptSigningBytes(guildID, discordServer, discordUser, discordName, authorName string, portrait [32]byte, iid, account []byte) []byte {
	return lpString([]byte(pinvAcceptDomain), []byte(guildID), []byte(discordServer), []byte(discordUser),
		[]byte(strings.ToLower(discordName)), []byte(authorName), portrait[:], iid, account)
}

// pinvSAS is the four-digit code of 2.2.
func pinvSAS(ipk, account []byte) string {
	m := hmac.New(sha256.New, ipk)
	m.Write([]byte(pinvSASDomain))
	m.Write(account)
	n := binary.BigEndian.Uint32(m.Sum(nil)[:4]) % 10000
	return fmt.Sprintf("%04d", n)
}

// pinvKeyHash is what Binary's buttons carry to name the redeeming key:
// SHA-256 of it, first 8 bytes, in hex.
func pinvKeyHash(account []byte) string {
	sum := sha256.Sum256(account)
	return hex.EncodeToString(sum[:8])
}

// ---- the code and the link ----

// personalCode is a CP1 code decoded: an ordinary invite plus the seed.
type personalCode struct {
	Invite  inviteCode
	Seed    []byte
	Expires int64
}

func encodePersonalCode(pc personalCode) string {
	b := []byte{pinvCodeV1}
	b = appendInviteBody(b, pc.Invite)
	b = append(b, pc.Seed...)
	b = binary.AppendUvarint(b, uint64(pc.Expires))
	return personalPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func decodePersonalCode(code string) (personalCode, error) {
	bad := errors.New("app: bad personal invite")
	rest, ok := strings.CutPrefix(code, personalPrefix)
	if !ok || len(code) > maxPinvCodeLen {
		return personalCode{}, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return personalCode{}, bad
	}
	r := compactcode.NewReader(raw)
	if r.Byte() != pinvCodeV1 {
		return personalCode{}, bad
	}
	pc := personalCode{Invite: readInviteBody(r, true)}
	pc.Seed = r.Take(32)
	pc.Expires = int64(r.Uvarint())
	if r.Err() != nil || r.More() || pc.Invite.GuildID == "" || pc.Invite.OwnerID == "" || len(pc.Seed) != 32 || pc.Expires < 0 {
		return personalCode{}, bad
	}
	return pc, nil
}

// personalLink is the link that is sent: the code in the fragment, which no
// browser sends to the page's host.
func personalLink(base, code string) string {
	return strings.TrimRight(base, "#") + "#c=" + code
}

// PersonalCodeIn finds a CP1 code in what a person pasted or a link opened:
// the bare code, https://<host>/j#c=<code>, or concord://join?c=<code>.
// "" when there is none.
func PersonalCodeIn(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, personalPrefix) {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	var vals url.Values
	switch {
	case u.Scheme == "concord" && (u.Host == "join" || u.Opaque == "join" || strings.HasPrefix(u.Opaque, "join")):
		vals = u.Query()
	case u.Scheme == "https" && u.Fragment != "":
		vals, _ = url.ParseQuery(u.Fragment)
	default:
		return ""
	}
	if c := vals.Get("c"); strings.HasPrefix(c, personalPrefix) {
		return c
	}
	return ""
}

// GuildCodeIn finds a guild invite code (CI1) in a link that was opened:
// concord://join?c=<code> or https://<host>/j#c=<code>, or the bare code.
// Only a code that decodes whole, at most maxLinkedGuildCode characters long,
// comes back; "" otherwise. Opening the link only fills in the Join dialog:
// joining always takes the person's own press.
func GuildCodeIn(s string) string {
	s = strings.TrimSpace(s)
	c := s
	if !strings.HasPrefix(s, invitePrefix) {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		var vals url.Values
		switch {
		case u.Scheme == "concord" && (u.Host == "join" || u.Opaque == "join" || strings.HasPrefix(u.Opaque, "join")):
			vals = u.Query()
		case u.Scheme == "https" && u.Fragment != "":
			vals, _ = url.ParseQuery(u.Fragment)
		default:
			return ""
		}
		c = vals.Get("c")
	}
	if len(c) > maxLinkedGuildCode || !strings.HasPrefix(c, invitePrefix) || !guildCodeRe.MatchString(c) {
		return ""
	}
	if _, err := decodeInviteCode(c); err != nil {
		return ""
	}
	return c
}

// GuildInviteLink is the link form of a guild invite code: the project's
// invite page with the code in the fragment, which no browser sends to the
// page's host. The page reads it locally and offers to open Concord with it
// (concord://join?c=…), or to copy it for the Join box.
func GuildInviteLink(code string) string {
	return personalLink(PersonalLinkBase, code)
}

// maxLinkedGuildCode bounds a guild code that arrives in a link. A real one
// is a few hundred characters (eight addresses at most, compactcode.MaxAddrs).
const maxLinkedGuildCode = 4096

var guildCodeRe = regexp.MustCompile(`^CI1[A-Za-z0-9_-]+$`)

// ---- the owner's registry ----

// pinvRow is one invite in the owner's registry (1.2). It never holds the seed.
type pinvRow struct {
	IID   string `json:"iid"`
	IPK   []byte `json:"ipk"`
	Guild string `json:"guild"`
	// Host is the peer id of the device that minted it. Proofs bind it, and a
	// registry that finds itself on another device serves none of its rows.
	Host string `json:"host"`

	DiscordServer string     `json:"discordServer"`
	DiscordUser   string     `json:"discordUser"`
	DiscordName   string     `json:"discordName"`
	Display       string     `json:"display,omitempty"`
	AuthorKey     string     `json:"authorKey"`
	Roles         []linkRole `json:"roles,omitempty"`

	MintedAt  int64  `json:"mintedAt"`
	ExpiresAt int64  `json:"expiresAt"`
	State     string `json:"state"`

	RedeemedBy   []byte `json:"redeemedBy,omitempty"`
	RedeemedAt   int64  `json:"redeemedAt,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Device       string `json:"device,omitempty"`
	SeatedBefore bool   `json:"seatedBefore,omitempty"`

	Accepted   []byte `json:"accepted,omitempty"`
	AcceptedAt int64  `json:"acceptedAt,omitempty"`
	// Author is the archive index the consent was checked against, and its
	// name then.
	Author     int    `json:"author,omitempty"`
	AuthorName string `json:"authorName,omitempty"`

	Confirm     string `json:"confirm,omitempty"`
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	ConfirmedAt int64  `json:"confirmedAt,omitempty"`

	Unlinked   int64  `json:"unlinked,omitempty"`
	UnlinkedBy string `json:"unlinkedBy,omitempty"`
	// RemoveWanted: the account is to be put out of the guild over this
	// invite ("Not me" on an account this invite seated, or the owner's
	// revoke --remove). Removed: it was. The registry says what is meant;
	// reconcileInvites does it, and can be run again until it is done.
	RemoveWanted bool `json:"removeWanted,omitempty"`
	Removed      bool `json:"removed,omitempty"`

	Supersedes   string `json:"supersedes,omitempty"`
	SupersededBy string `json:"supersededBy,omitempty"`

	Sent        int64  `json:"sent,omitempty"`
	Delivery    string `json:"delivery,omitempty"`
	Undelivered string `json:"undelivered,omitempty"`
	Declined    int64  `json:"declined,omitempty"`
	// Exported: the redemption went out to Binary (invites watch).
	Exported int64 `json:"exported,omitempty"`
	// Contested counts valid proofs from other keys after the invite was
	// spent: someone else also held the link.
	Contested int `json:"contested,omitempty"`
	// Dead: the row arrived by a restore or a host move and was issued then;
	// it redeems nothing and is listed for re-issue.
	Dead bool `json:"dead,omitempty"`
	// NoRoles: minted by Give to… for someone not here (chronlink_offer_give.go).
	// A link made through it confers no role and no permission by itself,
	// confirmed or not; the owner gives roles afterwards, the ordinary way.
	// A re-issue keeps it.
	NoRoles bool `json:"noRoles,omitempty"`

	// CodeTries counts wrong codes the owner typed for a link he handed out
	// (13.2); the third closes the code box.
	CodeTries int `json:"codeTries,omitempty"`
	// RolesGranted are the roles given on confirmation (13.4), RolesDone
	// that the grant ran to the end, RolesTaken that an unlink took them
	// back.
	RolesGranted []string `json:"rolesGranted,omitempty"`
	RolesDone    bool     `json:"rolesDone,omitempty"`
	RolesTaken   bool     `json:"rolesTaken,omitempty"`
}

// expired: an issued row past its time, by this device's clock.
func (r *pinvRow) expired(now int64) bool { return r.State == pinvIssued && now >= r.ExpiresAt }

// live: the row may still be redeemed (by anyone, or by its own key again).
func (r *pinvRow) dead() bool { return r.Dead || r.State == pinvRevoked || r.Unlinked > 0 }

func (s *Service) pinvLoad(iid string) (pinvRow, int64, bool) {
	sr, ok, err := s.store.PInvite(iid)
	if err != nil || !ok {
		return pinvRow{}, 0, false
	}
	var r pinvRow
	if json.Unmarshal(sr.Plain, &r) != nil || r.IID != iid || r.Guild != sr.GuildID {
		return pinvRow{}, 0, false
	}
	return r, sr.Rev, true
}

func (s *Service) pinvRows(guildID string) []pinvRow {
	rows, _ := s.store.PInvites(guildID)
	out := make([]pinvRow, 0, len(rows))
	for _, sr := range rows {
		var r pinvRow
		if json.Unmarshal(sr.Plain, &r) == nil && r.IID == sr.IID && r.Guild == sr.GuildID {
			out = append(out, r)
		}
	}
	return out
}

var errPinvConflict = errors.New("app: the invite changed meanwhile")

// pinvUpdate changes one row under its lock: read, edit, and write only if
// nobody wrote in between, which another process on the profile may have.
// edit returning an error leaves the row as it was.
func (s *Service) pinvUpdate(iid string, edit func(*pinvRow) error) (pinvRow, error) {
	unlock := s.pinv.lock(iid)
	defer unlock()
	return s.pinvUpdateLocked(iid, edit)
}

func (s *Service) pinvUpdateLocked(iid string, edit func(*pinvRow) error) (pinvRow, error) {
	for i := 0; i < 8; i++ {
		r, rev, ok := s.pinvLoad(iid)
		if !ok {
			return pinvRow{}, errors.New("app: no such invite")
		}
		if err := edit(&r); err != nil {
			return r, err
		}
		plain, err := json.Marshal(r)
		if err != nil {
			return r, err
		}
		done, err := s.store.UpdatePInvite(iid, rev, plain)
		if err != nil {
			return r, err
		}
		if done {
			return r, nil
		}
	}
	return pinvRow{}, errPinvConflict
}

// pinviteState is the host's in-process state.
type pinviteState struct {
	// hostID stands in for the network host's peer id, and kick for
	// KickMember, in tests that run without a network or MLS. Nothing in
	// the product sets them.
	hostID peer.ID
	kick   func(guildID, fpr string) error
	// assign stands in for AssignRole the same way.
	assign func(guildID, fpr, roleID string, add bool) error
	// rolesMu serialises the role pass, so a grant in flight and a
	// take-back never interleave (13.4).
	rolesMu sync.Mutex
	// roles caches each archive author's roles, by archive and the pages
	// held when it was read.
	rolesCache struct {
		mu    sync.Mutex
		chron string
		held  int
		m     map[int][]string
	}
	mu sync.Mutex
	// locks is a fixed set of stripes, an invite's lock chosen by its id.
	// A map with an entry per id asked about grew with every made-up id an
	// outsider sent (review 28 M3); a stripe costs nothing per id. Two ids
	// may share a stripe, so nothing holds one invite's lock while taking
	// another's: the registry's compare-and-swap is what keeps rows right,
	// and the lock only spares this process the swap's retries.
	locks [pinvLockStripes]sync.Mutex
	fails map[string][]time.Time
}

const pinvLockStripes = 64

func (p *pinviteState) lock(iid string) func() {
	h := fnv.New32a()
	h.Write([]byte(iid))
	m := &p.locks[h.Sum32()%pinvLockStripes]
	m.Lock()
	return m.Unlock
}

// overBudget reports whether key has used its failures for the last minute.
func (p *pinviteState) overBudget(key string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.recent(key, now)) >= pinvFailBudget
}

func (p *pinviteState) fail(now time.Time, keys ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fails == nil {
		p.fails = map[string][]time.Time{}
	}
	// Bounded: a flood of made-up ids would otherwise grow this forever.
	if len(p.fails) > 4096 {
		for k := range p.fails {
			if len(p.recent(k, now)) == 0 {
				delete(p.fails, k)
			}
		}
	}
	for _, k := range keys {
		if len(p.fails) > 8192 {
			break
		}
		p.fails[k] = append(p.recent(k, now), now)
	}
}

func (p *pinviteState) recent(key string, now time.Time) []time.Time {
	ts := p.fails[key]
	kept := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(p.fails, key)
		return nil
	}
	p.fails[key] = kept
	return kept
}

// ---- wire ----

// personalRequest rides inviteRequest. A redemption carries Mode and Proof;
// the consent that follows carries Accept and nothing else.
type personalRequest struct {
	IID    string `json:"iid"`
	Mode   string `json:"mode,omitempty"`
	Proof  []byte `json:"proof,omitempty"`
	Device string `json:"device,omitempty"`
	Accept []byte `json:"accept,omitempty"`
}

// personalBlock is what the host tells a redeemer about the persona (1.4).
type personalBlock struct {
	IID           string     `json:"iid"`
	DiscordServer string     `json:"discordServer"`
	DiscordUser   string     `json:"discordUser"`
	DiscordName   string     `json:"discordName"`
	Name          string     `json:"name"`
	Avatar        string     `json:"avatar,omitempty"`
	Portrait      string     `json:"portrait"`
	Messages      int64      `json:"messages,omitempty"`
	First         int64      `json:"first,omitempty"`
	Chronicle     string     `json:"chronicle"`
	Author        int        `json:"author"`
	Roles         []linkRole `json:"roles,omitempty"`
	SAS           string     `json:"sas"`
	Mode          string     `json:"mode"`
	// Confirm is "owner" when the owner handed the link out himself and
	// checks the code by hand (13.2); empty when Binary asks in Discord.
	Confirm string `json:"confirm,omitempty"`
}

// check is the joiner's cap on what it takes from a host (9.1).
func (b *personalBlock) check(iid string) error {
	bad := errors.New("app: the guild's host answered the invite with something unreadable")
	if b == nil || b.IID != iid || !discordIDRe.MatchString(b.DiscordServer) || !discordIDRe.MatchString(b.DiscordUser) ||
		!validDiscordName(b.DiscordName) || len(b.Name) > maxChronicleNameLen || !utf8.ValidString(b.Name) ||
		!hex64Re.MatchString(b.Portrait) || !hex64Re.MatchString(b.Chronicle) || b.Author < 0 || b.Author >= maxChronicleAuthors ||
		len(b.Roles) > maxLinkRoles || len(b.SAS) != 4 || (b.Mode != pinvModeJoin && b.Mode != pinvModeBind) || b.Messages < 0 ||
		(b.Confirm != "" && b.Confirm != pinvConfirmOwner) {
		return bad
	}
	for _, c := range b.SAS {
		if c < '0' || c > '9' {
			return bad
		}
	}
	for _, r := range b.Roles {
		if len(r.Name) > maxLinkRoleBytes || !utf8.ValidString(r.Name) || (r.Color != "" && !roleColorRe.MatchString(r.Color)) {
			return bad
		}
	}
	if b.Avatar != "" {
		if !validImageDataURI(b.Avatar, maxPinvAvatarBytes) {
			return bad
		}
		// What is shown is what is signed.
		if ph := portraitHash(b.Avatar); hex.EncodeToString(ph[:]) != b.Portrait {
			return bad
		}
	}
	return nil
}

// The refusals a redeemer can be given. An unknown invite and a bad proof
// are the same answer, so the host says nothing to someone who has not
// proved they hold the link.
const (
	pinvRefuseInvalid   = "this invite is not valid"
	pinvRefuseUsed      = "this invite was already used"
	pinvRefuseCancelled = "this invite was cancelled"
	pinvRefuseExpired   = "this invite has expired"
	pinvRefuseBusy      = "too many attempts with invites from this device; wait a minute"
	pinvRefuseNotMember = "this account is not a member of the guild yet; open the invite to join"
)

func pinvDevice() string {
	if runtime.GOOS == "android" {
		return "android"
	}
	return "desktop"
}

// ---- the host ----

// pinvSession is a verified redemption under its invite's lock.
type pinvSession struct {
	row     pinvRow
	account []byte
	release func()
}

// personalShape refuses a personal request that is malformed or mixed with
// a heal or a probe; a personal invite is redeemed on its own.
func personalShape(req *inviteRequest) string {
	p := req.Personal
	if req.Heal || req.Probe || !hex32Re.MatchString(p.IID) {
		return pinvRefuseInvalid
	}
	if len(p.Accept) > 0 {
		if len(p.Accept) != 64 || len(p.Proof) != 0 || p.Mode != "" {
			return pinvRefuseInvalid
		}
		return ""
	}
	if (p.Mode != pinvModeJoin && p.Mode != pinvModeBind) || len(p.Proof) != ed25519.SignatureSize {
		return pinvRefuseInvalid
	}
	switch p.Device {
	case "android", "desktop", "web", "":
	default:
		return pinvRefuseInvalid
	}
	return ""
}

// personalBegin is 1.4 steps 1 to 3: look the invite up, check the proof
// and the state, by this device's clock, and hold the invite's lock. The
// caller runs the ordinary gates, then personalSpend, then releases.
func (s *Service) personalBegin(guildID string, req inviteRequest, from string) (*pinvSession, string) {
	now := time.Now()
	p := req.Personal
	if s.pinv.overBudget("peer|"+from, now) {
		return nil, pinvRefuseBusy
	}
	account := accountKeyOf(req.Credential)
	release := s.pinv.lock(p.IID)
	row, _, ok := s.pinvLoad(p.IID)
	iidRaw, _ := hex.DecodeString(p.IID)
	msg := redeemSigningBytes(guildID, iidRaw, []byte(s.pinvHost()), account, p.Mode)
	valid := false
	if ok && row.Guild == guildID && len(row.IPK) == ed25519.PublicKeySize {
		valid = ed25519.Verify(row.IPK, msg, p.Proof)
	} else {
		// The same work for an id that does not exist, so the two failures
		// take the same time as well as giving the same answer.
		_ = ed25519.Verify(pinvDummyKey, msg, p.Proof)
	}
	if !valid {
		release()
		s.pinv.fail(now, "peer|"+from, "iid|"+p.IID)
		return nil, pinvRefuseInvalid
	}
	if refusal := s.pinvAdmissible(&row, account, now.Unix()); refusal != "" {
		if refusal == pinvRefuseUsed {
			// A second key with the real link: the owner is told.
			_, _ = s.pinvUpdateLocked(p.IID, func(r *pinvRow) error { r.Contested++; return nil })
		}
		release()
		return nil, refusal
	}
	return &pinvSession{row: row, account: account, release: release}, ""
}

// pinvHost is the peer id proofs are bound to: this device's.
func (s *Service) pinvHost() peer.ID {
	if s.pinv.hostID != "" {
		return s.pinv.hostID
	}
	return s.host.AddrInfo().ID
}

// pinvGuildInvite is the ordinary invite a personal code carries.
func (s *Service) pinvGuildInvite(guildID string) (inviteCode, error) {
	if s.pinv.hostID != "" {
		s.mu.RLock()
		g, ok := s.guilds[guildID]
		name := ""
		if ok {
			name = g.Name
		}
		s.mu.RUnlock()
		return inviteCode{GuildID: guildID, GuildName: name, OwnerID: s.pinv.hostID.String()}, nil
	}
	code, err := s.InviteCode(guildID)
	if err != nil {
		return inviteCode{}, err
	}
	return decodeInviteCode(code)
}

// pinvKick puts an account out of the guild over an invite.
func (s *Service) pinvKick(guildID, fpr, reason string) error {
	if s.pinv.kick != nil {
		return s.pinv.kick(guildID, fpr)
	}
	return s.KickMember(guildID, fpr, reason)
}

var pinvDummyKey = func() ed25519.PublicKey {
	k := ed25519.NewKeyFromSeed(make([]byte, 32))
	return k.Public().(ed25519.PublicKey)
}()

// pinvAdmissible is step 3: whether row may be redeemed by account now.
func (s *Service) pinvAdmissible(row *pinvRow, account []byte, now int64) string {
	switch {
	case row.Host != s.pinvHost().String() || row.Dead:
		return pinvRefuseCancelled
	case row.State == pinvRevoked:
		return pinvRefuseCancelled
	case row.State == pinvRedeemed && !bytes.Equal(row.RedeemedBy, account):
		return pinvRefuseUsed
	case row.State == pinvRedeemed && row.Unlinked > 0:
		return pinvRefuseCancelled
	case row.State == pinvRedeemed:
		return "" // the same key again: a retry
	case row.State != pinvIssued:
		return pinvRefuseInvalid
	case row.expired(now):
		return pinvRefuseExpired
	}
	return ""
}

// personalSpend is step 5: the invite is spent here, before admission, so
// two racing redeemers cannot both pass. seated says whether the account
// held a seat before this redemption; a retry keeps what the first one
// recorded, since by then the account is seated by this very invite.
func (s *Service) personalSpend(ps *pinvSession, mode, device string, seated bool) string {
	now := time.Now().Unix()
	row, err := s.pinvUpdateLocked(ps.row.IID, func(r *pinvRow) error {
		if refusal := s.pinvAdmissible(r, ps.account, now); refusal != "" {
			return errors.New(refusal)
		}
		if r.State == pinvRedeemed {
			return nil
		}
		r.State, r.RedeemedBy, r.RedeemedAt = pinvRedeemed, append([]byte(nil), ps.account...), now
		r.Mode, r.Device, r.SeatedBefore = mode, device, seated
		if r.Confirm == "" {
			r.Confirm = pinvUnconfirmed
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errPinvConflict) {
			return "the guild's host is busy; try again"
		}
		return err.Error()
	}
	ps.row = row
	return ""
}

// personalJoin is a joining redemption's personal part, run after the
// ordinary gates and before admission: proof, state, spend, and the block
// the joiner is answered with. The invite's lock is held until release.
func (s *Service) personalJoin(req inviteRequest, from string) (*personalBlock, func(), string) {
	ps, refusal := s.personalBegin(req.GuildID, req, from)
	if refusal != "" {
		return nil, nil, refusal
	}
	seated := s.guildHasMember(req.GuildID, accountFingerprintOf(req.Credential))
	if refusal := s.personalSpend(ps, pinvModeJoin, req.Personal.Device, seated); refusal != "" {
		ps.release()
		return nil, nil, refusal
	}
	block, refusal := s.personalBlockFor(ps.row)
	if refusal != "" {
		ps.release()
		return nil, nil, refusal
	}
	return block, ps.release, ""
}

// personalBlockFor is what the redeemer is told, once the proof verified.
func (s *Service) personalBlockFor(row pinvRow) (*personalBlock, string) {
	m, chronID, ok := s.guildChronicle(row.Guild)
	amap, _ := s.loadAuthorMap(row.Guild)
	if !ok || amap == nil {
		return nil, "the guild's archive is not ready on its host; ask the owner"
	}
	ix, entry, found := amap.byKey(row.AuthorKey)
	if !found || ix >= len(m.Authors) {
		return nil, "the guild's archive no longer has this persona; ask the owner"
	}
	a := m.Authors[ix]
	ph := portraitHash(a.Avatar)
	return &personalBlock{
		IID: row.IID, DiscordServer: row.DiscordServer, DiscordUser: row.DiscordUser, DiscordName: row.DiscordName,
		Name: a.Name, Avatar: a.Avatar, Portrait: hex.EncodeToString(ph[:]),
		Messages: entry.Messages, First: entry.First, Chronicle: chronID, Author: ix,
		Roles: row.Roles, SAS: pinvSAS(row.IPK, row.RedeemedBy), Mode: row.Mode, Confirm: confirmOf(row),
	}, ""
}

// pinvConfirmOwner: the block's confirm when the owner checks the code.
const pinvConfirmOwner = "owner"

// confirmOf is who checks a redemption's code: the owner, for a link he
// handed out himself.
func confirmOf(row pinvRow) string {
	if row.Delivery == pinvDeliveryHand {
		return pinvConfirmOwner
	}
	return ""
}

// byKey finds an author by the importer's stable key.
func (m *authorMap) byKey(key string) (int, authorMapEntry, bool) {
	if m == nil || key == "" {
		return 0, authorMapEntry{}, false
	}
	for i, e := range m.Authors {
		if e.Key == key && e.Index == i {
			return i, e, true
		}
	}
	return 0, authorMapEntry{}, false
}

// handlePersonalBind serves a redemption onto an account the guild already
// seats: nothing is admitted, the block is the whole answer.
func (s *Service) handlePersonalBind(guildID string, req inviteRequest, from string, fromPeer bool) inviteResponse {
	if len(req.Credential) == 0 || !fromPeer || !usableAccountKey(accountKeyOf(req.Credential)) {
		return inviteResponse{Error: "credential does not match caller"}
	}
	fpr := accountFingerprintOf(req.Credential)
	if s.isBanned(guildID, fpr) {
		return inviteResponse{Error: bannedRefusal}
	}
	if s.isRemoved(guildID, fpr) {
		return inviteResponse{Error: removedRefusal}
	}
	ps, refusal := s.personalBegin(guildID, req, from)
	if refusal != "" {
		return inviteResponse{Error: refusal}
	}
	defer ps.release()
	if !s.guildHasMember(guildID, fpr) {
		return inviteResponse{Error: pinvRefuseNotMember}
	}
	if refusal := s.personalSpend(ps, pinvModeBind, req.Personal.Device, true); refusal != "" {
		return inviteResponse{Error: refusal}
	}
	block, refusal := s.personalBlockFor(ps.row)
	if refusal != "" {
		return inviteResponse{Error: refusal}
	}
	return inviteResponse{Personal: block}
}

// handlePersonalAccept stores a redeemer's consent and publishes the link
// (1.5). Only the key that redeemed may consent, and only to what the
// archive shows for that author now. The row's host is not consulted: a
// redemption stays good for consent after the registry moved to another
// device (ImportInviteRegistry kills only the rows still issued), so a
// person who redeemed before the move can still say yes to the new host.
// The proof that bound the redemption to the old host was checked then.
func (s *Service) handlePersonalAccept(guildID string, req inviteRequest, fromPeer bool) inviteResponse {
	if len(req.Credential) == 0 || !fromPeer {
		return inviteResponse{Error: "credential does not match caller"}
	}
	account := accountKeyOf(req.Credential)
	p := req.Personal
	unlock := s.pinv.lock(p.IID)
	defer unlock()
	row, _, ok := s.pinvLoad(p.IID)
	if !ok || row.Guild != guildID || row.State != pinvRedeemed || !bytes.Equal(row.RedeemedBy, account) {
		return inviteResponse{Error: pinvRefuseInvalid}
	}
	if row.dead() || row.Confirm == pinvDisputed {
		return inviteResponse{Error: pinvRefuseCancelled}
	}
	if !s.linkSeated(guildID, identity.FingerprintOf(account)) {
		return inviteResponse{Error: "this account is not seated in the guild"}
	}
	block, refusal := s.personalBlockFor(row)
	if refusal != "" {
		return inviteResponse{Error: refusal}
	}
	// The bot rule (linkbots.go): a bot's consent is not taken, and no
	// person's account is linked to a bot persona.
	if err := s.linkRefusal(guildID, s.guildLinkView(guildID), block.Author, identity.FingerprintOf(account)); err != nil {
		return inviteResponse{Error: strings.TrimPrefix(err.Error(), "app: ")}
	}
	ph, _ := hex.DecodeString(block.Portrait)
	var portrait [32]byte
	copy(portrait[:], ph)
	iidRaw, _ := hex.DecodeString(row.IID)
	msg := acceptSigningBytes(guildID, row.DiscordServer, row.DiscordUser, row.DiscordName, block.Name, portrait, iidRaw, account)
	if !identity.Verify(account, msg, p.Accept) {
		return inviteResponse{Error: "the consent does not match this invite's persona"}
	}
	if len(row.Accepted) > 0 && bytes.Equal(row.Accepted, p.Accept) && s.inviteEvidenceIn(guildID, row.IID) {
		return inviteResponse{Personal: block}
	}
	row, err := s.pinvUpdateLocked(row.IID, func(r *pinvRow) error {
		if r.State != pinvRedeemed || !bytes.Equal(r.RedeemedBy, account) || r.dead() {
			return errors.New(pinvRefuseCancelled)
		}
		r.Accepted, r.AcceptedAt, r.Author, r.AuthorName = append([]byte(nil), p.Accept...), time.Now().Unix(), block.Author, block.Name
		return nil
	})
	if err != nil {
		return inviteResponse{Error: err.Error()}
	}
	if err := s.publishInviteLink(row); err != nil {
		return inviteResponse{Error: "the guild's host could not publish the link: " + err.Error()}
	}
	// The invites this one supersedes lost their links in that edition
	// (rule 4); their rows say so, and stay dead.
	for old := range s.supersededIIDs(row) {
		if old == row.IID {
			continue
		}
		// Not under its lock: it may share this invite's stripe. The swap
		// keeps the edit right.
		_, _ = s.pinvUpdateLocked(old, func(r *pinvRow) error {
			if r.State == pinvRedeemed && r.Unlinked == 0 {
				r.Unlinked, r.UnlinkedBy = time.Now().Unix(), "superseded"
			}
			return nil
		})
	}
	s.logLinkOp(guildID, "link_add", identity.FingerprintOf(account), block.Name)
	// A link whose code the owner already checked is given its roles on
	// the consent, and the superseded ones lose theirs. Not here: this
	// holds the invite's lock.
	go func() { _ = s.reconcileInviteRoles(guildID) }()
	return inviteResponse{Personal: block}
}

// inviteEvidenceIn: the held table carries this invite's evidence.
func (s *Service) inviteEvidenceIn(guildID, iid string) bool {
	v := s.guildLinkView(guildID)
	for _, e := range v.Table.Links {
		for _, ev := range e.Evidence {
			if ev.Kind == evInvite && ev.ID == iid {
				return true
			}
		}
	}
	return false
}

// ---- the owner's table edits ----

// supersededIIDs is every invite row replaces, following the chain back.
func (s *Service) supersededIIDs(row pinvRow) map[string]bool {
	out := map[string]bool{}
	cur := row.Supersedes
	for i := 0; cur != "" && i < 64 && !out[cur]; i++ {
		out[cur] = true
		r, _, ok := s.pinvLoad(cur)
		if !ok {
			break
		}
		cur = r.Supersedes
	}
	return out
}

// inviteEvidence is the table's evidence for an accepted row.
func inviteEvidence(row pinvRow) linkEvidence {
	ev := linkEvidence{Kind: evInvite, ID: row.IID, IID: row.IID, Accept: row.Accepted, At: row.AcceptedAt}
	if row.Confirm == pinvConfirmed {
		ev.Confirmed, ev.ConfirmedBy = row.ConfirmedAt, row.ConfirmedBy
	}
	return ev
}

// publishInviteLink adds an accepted invite's evidence to the next edition
// (8.2, 8.3). The same key on the same author gains a piece of evidence
// (rule 1). A superseded invite's evidence goes in the same edition (rule
// 4); an entry that still rests on something else stays, and two keys on
// one persona are then shown unlinked until the owner decides (rule 2).
// Nothing here picks a winner.
func (s *Service) publishInviteLink(row pinvRow) error {
	// The register: an invite links no retired or offered name, whenever
	// it was minted (review of slice 4, 4; re-review N2). A held name is the
	// owner's to hand out, and holding cancels the invites already out.
	if v := s.guildLinkView(row.Guild); s.custodyRefusesInvite(v, row.Author) {
		return errClaimHeld
	}
	gone := s.supersededIIDs(row)
	return s.publishNextTable(row.Guild, func(t *linkTable, m chronicleManifest) error {
		if t.DiscordServer != row.DiscordServer {
			return fmt.Errorf("app: the link table is for Discord server %q, the invite for %q", t.DiscordServer, row.DiscordServer)
		}
		if row.Author < 0 || row.Author >= len(m.Authors) || m.Authors[row.Author].Name != row.AuthorName {
			return fmt.Errorf("app: the archive changed under the invite")
		}
		dropInviteEvidence(t, func(ev linkEvidence) bool { return gone[ev.ID] })
		ev := inviteEvidence(row)
		for i := range t.Links {
			e := &t.Links[i]
			if e.Author != row.Author || !bytes.Equal(e.Key, row.RedeemedBy) {
				continue
			}
			for _, have := range e.Evidence {
				if have.Kind == evInvite && have.ID == row.IID {
					return nil
				}
			}
			if len(e.Evidence) >= maxLinkEvidence {
				return fmt.Errorf("app: that link already rests on %d pieces of evidence", maxLinkEvidence)
			}
			if e.DiscordID == "" {
				e.DiscordID, e.Discord = row.DiscordUser, row.DiscordName
			}
			if e.DiscordID != row.DiscordUser {
				break // the same key for another account on this author: its own entry
			}
			e.Evidence = append(e.Evidence, ev)
			if len(e.Roles) == 0 {
				e.Roles = row.Roles
			}
			return nil
		}
		t.Links = append(t.Links, linkEntry{
			Author: row.Author, Discord: row.DiscordName, DiscordID: row.DiscordUser,
			Key: append([]byte(nil), row.RedeemedBy...), Evidence: []linkEvidence{ev}, Roles: row.Roles,
		})
		return nil
	})
}

// dropInviteEvidence removes the invite evidence drop names, and every entry
// left with none.
func dropInviteEvidence(t *linkTable, drop func(linkEvidence) bool) {
	kept := t.Links[:0]
	for _, e := range t.Links {
		var evs []linkEvidence
		for _, ev := range e.Evidence {
			if ev.Kind == evInvite && drop(ev) {
				continue
			}
			evs = append(evs, ev)
		}
		if len(evs) == 0 {
			continue
		}
		e.Evidence = evs
		kept = append(kept, e)
	}
	t.Links = kept
}

// reconcileInvites brings the guild in line with what the registry says
// (review 28 M2). The owner's remedies write the row first, as the statement
// of what is meant, and leave the rest to this: the table loses every
// invite's evidence whose row is dead or disputed (the owner's unlink, "Not
// me", a superseded or withdrawn invite; rules 4, 6 and 8), it carries every
// confirmation a row holds, and every account a row asks to have removed is
// removed. Each step is idempotent, so a step that failed (a table edition
// colliding with another, a group that was busy) is finished by running it
// again: at the end of every owner command, on every watch pass, and when an
// event finds its row already in the state it asks for.
func (s *Service) reconcileInvites(guildID string) error {
	rows := map[string]pinvRow{}
	for _, r := range s.pinvRows(guildID) {
		rows[r.IID] = r
	}
	gone := func(ev linkEvidence) bool {
		r, ok := rows[ev.ID]
		return ok && (r.dead() || r.Confirm == pinvDisputed)
	}
	unconfirmedIn := func(ev linkEvidence) bool {
		r, ok := rows[ev.ID]
		return ok && r.Confirm == pinvConfirmed && (ev.Confirmed != r.ConfirmedAt || ev.ConfirmedBy != r.ConfirmedBy)
	}
	needs := false
	var dropped []pinvRow
	for _, e := range s.guildLinkView(guildID).Table.Links {
		for _, ev := range e.Evidence {
			if ev.Kind != evInvite {
				continue
			}
			if gone(ev) {
				needs = true
				dropped = append(dropped, rows[ev.ID])
			} else if unconfirmedIn(ev) {
				needs = true
			}
		}
	}
	var firstErr error
	if needs {
		err := s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
			dropInviteEvidence(t, gone)
			for i := range t.Links {
				for j := range t.Links[i].Evidence {
					ev := &t.Links[i].Evidence[j]
					if ev.Kind == evInvite && unconfirmedIn(*ev) {
						r := rows[ev.ID]
						ev.Confirmed, ev.ConfirmedBy = r.ConfirmedAt, r.ConfirmedBy
					}
				}
			}
			return nil
		})
		if err != nil {
			firstErr = err
		} else {
			for _, r := range dropped {
				if r.AuthorName != "" {
					s.logLinkOp(guildID, "link_remove", identity.FingerprintOf(r.RedeemedBy), r.AuthorName)
				}
			}
		}
	}
	for _, r := range rows {
		if !r.RemoveWanted || r.Removed || len(r.RedeemedBy) == 0 {
			continue
		}
		fpr := identity.FingerprintOf(r.RedeemedBy)
		if s.guildHasMember(guildID, fpr) {
			reason := "personal invite unlinked"
			if r.Confirm == pinvDisputed {
				reason = "Not me: the Discord account disowned this join"
			}
			if err := s.pinvKick(guildID, fpr, reason); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		_, _ = s.pinvUpdate(r.IID, func(r *pinvRow) error { r.Removed = true; return nil })
	}
	if err := s.reconcileInviteRoles(guildID); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// noteInviteWithdrawn is the owner's registry hearing a member's unlink of
// an invite's evidence: that invite is dead for good.
func (s *Service) noteInviteWithdrawn(guildID, iid, keyFpr string) {
	r, _, ok := s.pinvLoad(iid)
	if !ok || r.Guild != guildID || identity.FingerprintOf(r.RedeemedBy) != keyFpr || r.Unlinked > 0 {
		return
	}
	_, _ = s.pinvUpdate(iid, func(r *pinvRow) error {
		if r.Unlinked == 0 {
			r.Unlinked, r.UnlinkedBy = time.Now().Unix(), "member"
		}
		return nil
	})
	// What the link was given goes with it now, not at the next command.
	go func() { _ = s.reconcileInviteRoles(guildID) }()
}

// randomSeed is a fresh invite seed from the system's random source; minting
// fails if that fails.
func randomSeed() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("app: no randomness for an invite: %w", err)
	}
	return b, nil
}
