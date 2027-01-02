package app

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// Personal invites the owner hands out himself, from People
// (PERSONAL-INVITES 13): mint a link per name or for every name at once,
// check the four digits the person reads back, and give the person the
// roles they held in the old guild once the link is confirmed.

// pinvDeliveryHand is the delivery of a link the owner copied and sent.
const pinvDeliveryHand = "hand"

// pinvCodeTries is how many wrong codes one invite takes before its code
// box closes (13.2).
const pinvCodeTries = 3

var (
	errPinvCodeWrong  = errors.New("app: that is not the code this account was given")
	errPinvCodeClosed = errors.New("app: three wrong codes for this invite; unlink it, or unlink and send a new link")
	errPinvNotHanded  = errors.New("app: this name cannot be invited")
	errPinvRolesMoot  = errors.New("app: the link no longer stands")
)

// InviteRoleView is a guild role as People names it, with its id for Give.
type InviteRoleView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	// Power: a role given on confirmation that has gained a power since.
	Power bool `json:"power,omitempty"`
}

// InviteHandLine is one link minted from People, shown once to copy.
type InviteHandLine struct {
	Author  int    `json:"author"`
	Name    string `json:"name"`
	IID     string `json:"iid"`
	URL     string `json:"url"`
	Expires string `json:"expires"`
	// ExpiresAt is the same moment in Unix seconds, for the page to write in
	// the reader's own time zone as it does everywhere else (Expires is the
	// UTC date the outbox carries).
	ExpiresAt int64 `json:"expiresAt"`
}

// InviteHandBatch is Invite all's answer.
type InviteHandBatch struct {
	Lines []InviteHandLine `json:"lines"`
	// Out: names that already have a link out, left alone.
	Out int `json:"out"`
	// Failed: names a mint refused, with why.
	Failed []string `json:"failed,omitempty"`
}

// PersonInvite is a name's newest personal invite, as People shows it.
type PersonInvite struct {
	IID      string `json:"iid"`
	Status   string `json:"status"`
	Delivery string `json:"delivery,omitempty"`
	Expires  int64  `json:"expires"`
	Redeemed int64  `json:"redeemed,omitempty"`
	Device   string `json:"device,omitempty"`
	Member   string `json:"member,omitempty"`
	// Code: the owner has a code to ask for (a standing, unconfirmed
	// redemption). Tries is how many wrong ones are left.
	Code  bool `json:"code,omitempty"`
	Tries int  `json:"tries,omitempty"`
	// Mismatch: a wrong code was typed for this invite.
	Mismatch bool `json:"mismatch,omitempty"`
	// Removable: Not them may also remove the account (2.2's rule).
	Removable   bool   `json:"removable,omitempty"`
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	// Granted are the roles given on confirmation; Waiting those with a
	// power, left for the owner's tap.
	Granted []InviteRoleView `json:"granted,omitempty"`
	Waiting []InviteRoleView `json:"waiting,omitempty"`
}

// Why a name cannot be invited from People: a stable code the clients turn
// into words (inviteWhyNot). Each is a fact the owner can see or act on.
const (
	// inviteWhyNoExport: this device has no author map for the archive, so
	// it does not know which Discord account wrote as any name. Locate the
	// export fixes it.
	inviteWhyNoExport = "noexport"
	// inviteWhySearching: no author map yet, and the core is reading the
	// folder the import was made from to make one (chronlink_autolocate.go).
	inviteWhySearching = "searching"
	// inviteWhyNoServer: the map has no Discord server id to bind a link to.
	inviteWhyNoServer = "noserver"
	// inviteWhyMirror: the name is not in the export; it writes in the old
	// guild through the mirror only.
	inviteWhyMirror = "mirror"
	inviteWhyBot    = "bot"
	// inviteWhyDeleted: Discord's name for an account its holder deleted;
	// nobody is left behind it to send a link to.
	inviteWhyDeleted = "deleted"
	// inviteWhyNoID: the export recorded no Discord id for the name.
	inviteWhyNoID   = "noid"
	inviteWhyLinked = "linked"
	// inviteWhyRetired, inviteWhyOffered: the register forbids it.
	inviteWhyRetired = "retired"
	inviteWhyOffered = "offered"
)

// inviteRefused is errPinvNotHanded with its reason, so a client can say
// which one in its own words.
type inviteRefused struct{ why string }

func (e inviteRefused) Error() string   { return errPinvNotHanded.Error() + " (" + e.why + ")" }
func (e inviteRefused) Is(t error) bool { return t == errPinvNotHanded }

// inviteWhyNot is "" when an invite could go to the author from People, else
// the reason it cannot: an exported author with a Discord id, in an export
// that names its server, not a bot, not retired or offered by the register,
// with no link.
func (s *Service) inviteWhyNot(v linkView, amap *authorMap, author int) string {
	if amap == nil {
		return inviteWhyNoExport
	}
	if amap.DiscordServer == "" {
		return inviteWhyNoServer
	}
	e, ok := amap.author(author)
	switch {
	case !ok:
		return inviteWhyMirror
	case e.Bot:
		return inviteWhyBot
	case deletedUserRe.MatchString(strings.TrimSpace(e.Display)) || deletedUserRe.MatchString(strings.TrimSpace(e.Name)):
		return inviteWhyDeleted
	case e.discordID() == "":
		return inviteWhyNoID
	}
	if _, linked := v.Links[author]; linked {
		return inviteWhyLinked
	}
	return custodyInviteWhyNot(v, author)
}

// handInvitable is the author's Discord id when an invite could go to them
// from People, or the reason it cannot.
func (s *Service) handInvitable(v linkView, amap *authorMap, author int) (string, string) {
	if why := s.inviteWhyNot(v, amap, author); why != "" {
		return "", why
	}
	e, _ := amap.author(author)
	return e.discordID(), ""
}

// InvitesWhyNot is "" when the owner can mint the author a personal link
// now, else the reason he cannot (the codes above), for the card's Invite.
// Owner only.
func (s *Service) InvitesWhyNot(guildID string, author int) (string, error) {
	if err := s.requireOwner(guildID); err != nil {
		return "", err
	}
	amap, _ := s.loadAuthorMap(guildID)
	why := s.inviteWhyNot(s.guildLinkView(guildID), amap, author)
	if why == inviteWhyNoExport {
		s.kickAutoLocate(guildID)
		if st, _ := s.exportSearchState(guildID); st == exportSearching {
			why = inviteWhySearching
		}
	}
	return why, nil
}

// personInvites is each author's newest invite, for People.
func (s *Service) personInvites(guildID string, amap *authorMap) map[int]*PersonInvite {
	out := map[int]*PersonInvite{}
	if amap == nil {
		return out
	}
	now := time.Now().Unix()
	newest := map[int]pinvRow{}
	for _, r := range s.pinvRows(guildID) {
		ix, _, ok := amap.byKey(r.AuthorKey)
		if !ok {
			continue
		}
		b, seen := newest[ix]
		if !seen || (r.SupersededBy == "") != (b.SupersededBy == "") && r.SupersededBy == "" ||
			(r.SupersededBy == "") == (b.SupersededBy == "") && r.MintedAt > b.MintedAt {
			newest[ix] = r
		}
	}
	roles := s.guildRolesSnapshot(guildID)
	for ix, r := range newest {
		p := &PersonInvite{
			IID: r.IID, Status: pinvStatus(r, now), Delivery: r.Delivery, Expires: r.ExpiresAt, Redeemed: r.RedeemedAt,
			Device: r.Device, ConfirmedBy: r.ConfirmedBy, Mismatch: r.CodeTries > 0,
		}
		if len(r.RedeemedBy) == 32 {
			p.Member = identity.FingerprintOf(r.RedeemedBy)
		}
		if r.standingUnconfirmed() {
			p.Code = r.CodeTries < pinvCodeTries
			p.Tries = pinvCodeTries - r.CodeTries
			p.Removable = !r.SeatedBefore
		}
		if r.RolesDone || r.RolesTaken || len(r.RolesGranted) > 0 {
			held := map[string]bool{}
			if p.Member != "" {
				held = s.memberRoleSet(guildID, p.Member)
			}
			for _, id := range r.RolesGranted {
				if ro, ok := roles[id]; ok && held[id] {
					// Power: given as a label, and it has gained a power since.
					p.Granted = append(p.Granted, InviteRoleView{ID: id, Name: ro.Name, Color: ro.Color, Power: !s.stillCosmetic(guildID, id)})
				}
			}
		}
		if ix, ok := s.rowAuthor(guildID, r); ok && !r.NoRoles && r.State == pinvRedeemed && r.Confirm == pinvConfirmed && !r.dead() && r.Unlinked == 0 && p.Member != "" {
			held := s.memberRoleSet(guildID, p.Member)
			_, waiting := s.inviteRoles(guildID, ix)
			for _, id := range waiting {
				if ro, ok := roles[id]; ok && !held[id] {
					p.Waiting = append(p.Waiting, InviteRoleView{ID: id, Name: ro.Name, Color: ro.Color})
				}
			}
		}
		out[ix] = p
	}
	return out
}

// standingUnconfirmed: redeemed, standing, and nobody has confirmed it.
func (r *pinvRow) standingUnconfirmed() bool {
	return r.State == pinvRedeemed && !r.dead() && r.Unlinked == 0 && r.Confirm == pinvUnconfirmed
}

// InvitesMintFor mints a link for each named author, for the owner to send
// himself. A name that already has a link out, or cannot be invited, is
// refused; Invite all (InvitesMintAll) skips those instead.
func (s *Service) InvitesMintFor(guildID string, authors []int) ([]InviteHandLine, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	if len(authors) == 0 || len(authors) > 1 {
		return nil, errors.New("app: name one person; Invite all is for everyone")
	}
	s.purgeInvites(guildID)
	line, err := s.mintHand(guildID, authors[0], s.guildLinkView(guildID))
	if err != nil {
		return nil, err
	}
	return []InviteHandLine{line}, nil
}

// InvitesMintAll mints a link for every name that could have one and has
// none: a link already out is left alone, since it may have been sent.
func (s *Service) InvitesMintAll(guildID string) (InviteHandBatch, error) {
	out := InviteHandBatch{Lines: []InviteHandLine{}}
	if err := s.requireOwner(guildID); err != nil {
		return out, err
	}
	s.purgeInvites(guildID)
	amap, _ := s.loadAuthorMap(guildID)
	if amap == nil || amap.DiscordServer == "" {
		return out, errors.New("app: locate the export first; invites need the author map and the Discord server id")
	}
	v := s.guildLinkView(guildID)
	have := s.liveInviteUsers(guildID)
	for _, e := range amap.Authors {
		id, why := s.handInvitable(v, amap, e.Index)
		if why != "" {
			continue
		}
		if have[id] {
			out.Out++
			continue
		}
		line, err := s.mintHand(guildID, e.Index, v)
		if err != nil {
			out.Failed = append(out.Failed, fmt.Sprintf("%s: %v", e.Display, err))
			continue
		}
		out.Lines = append(out.Lines, line)
	}
	return out, nil
}

// liveInviteUsers is every Discord user with an invite out or redeemed and
// standing.
func (s *Service) liveInviteUsers(guildID string) map[string]bool {
	now := time.Now().Unix()
	out := map[string]bool{}
	for _, r := range s.pinvRows(guildID) {
		if (r.State == pinvIssued && !r.dead() && !r.expired(now)) || (r.State == pinvRedeemed && !r.dead()) {
			out[r.DiscordUser] = true
		}
	}
	return out
}

func (s *Service) mintHand(guildID string, author int, v linkView) (InviteHandLine, error) {
	amap, _ := s.loadAuthorMap(guildID)
	id, why := s.handInvitable(v, amap, author)
	if why != "" {
		return InviteHandLine{}, inviteRefused{why}
	}
	cosmetic, _ := s.inviteRoles(guildID, author)
	line, err := s.mintOne(guildID, InviteMintSpec{DiscordUser: id, Roles: s.displayRoles(guildID, cosmetic), Delivery: pinvDeliveryHand}, 0, "", "")
	if err != nil {
		return InviteHandLine{}, err
	}
	return InviteHandLine{Author: author, Name: line.Display, IID: line.IID, URL: line.URL, Expires: line.Expires, ExpiresAt: line.expiresAt}, nil
}

// InvitesNewLink is New link, and Unlink and send a new link (unlink): a
// re-issue of the name's newest invite, for the owner to send himself.
func (s *Service) InvitesNewLink(guildID string, author int, unlink bool) (InviteHandLine, error) {
	if err := s.requireOwner(guildID); err != nil {
		return InviteHandLine{}, err
	}
	amap, _ := s.loadAuthorMap(guildID)
	e, ok := amap.author(author)
	if amap == nil {
		return InviteHandLine{}, inviteRefused{inviteWhyNoExport}
	}
	if !ok {
		return InviteHandLine{}, inviteRefused{inviteWhyMirror}
	}
	if e.discordID() == "" {
		return InviteHandLine{}, inviteRefused{inviteWhyNoID}
	}
	line, err := s.reissue(guildID, e.discordID(), unlink, 0, "", pinvDeliveryHand)
	if err != nil && line.IID == "" {
		return InviteHandLine{}, err
	}
	return InviteHandLine{Author: author, Name: line.Display, IID: line.IID, URL: line.URL, Expires: line.Expires, ExpiresAt: line.expiresAt}, err
}

// InvitesConfirmCode is the owner's check of a link he handed out (13.2):
// the four digits the person read back from their screen. A match confirms
// the link, by hand; a mismatch confirms nothing and counts, and the third
// closes the code box for the invite.
//
// member is the fingerprint the sheet showed for the redemption: a sheet
// opened before an unlink and re-issue cannot confirm the redemption that
// came after it.
func (s *Service) InvitesConfirmCode(guildID, iid, member, code string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	if !hex32Re.MatchString(iid) {
		return errors.New("app: no such invite")
	}
	// What the person read out, as typed: spaces and dashes are not part of
	// it.
	digits := make([]byte, 0, 4)
	for _, c := range code {
		switch {
		case c >= '0' && c <= '9':
			digits = append(digits, byte(c))
		case c == ' ' || c == '-' || c == '\u00a0':
		default:
			return errors.New("app: the code is four digits")
		}
	}
	if len(digits) != 4 {
		return errors.New("app: the code is four digits")
	}
	code = string(digits)
	wrong := false
	if _, err := s.pinvUpdate(iid, func(r *pinvRow) error {
		wrong = false
		if r.Guild != guildID {
			return errors.New("app: no such invite")
		}
		if !r.standingUnconfirmed() || len(r.RedeemedBy) != 32 || r.Delivery != pinvDeliveryHand {
			return errors.New("app: only a standing, unconfirmed redemption of a link you handed out is confirmed by its code")
		}
		if identity.FingerprintOf(r.RedeemedBy) != member {
			return errors.New("app: this invite was redeemed by another account since the page was drawn; look again")
		}
		if r.CodeTries >= pinvCodeTries {
			return errPinvCodeClosed
		}
		if subtle.ConstantTimeCompare([]byte(pinvSAS(r.IPK, r.RedeemedBy)), []byte(code)) != 1 {
			r.CodeTries++
			wrong = true
			return nil
		}
		r.Confirm, r.ConfirmedBy, r.ConfirmedAt = pinvConfirmed, "owner", time.Now().Unix()
		return nil
	}); err != nil {
		return err
	}
	if wrong {
		return errPinvCodeWrong
	}
	return s.reconcileInvites(guildID)
}

// ---- roles ----

// archiveAuthorRoles is the roles on the author's newest archived message
// that carries any: the roles the person held in the old guild, as this
// guild's role ids. Read from the pages this device holds, in one pass for
// every author, kept until the archive or the pages held change.
func (s *Service) archiveAuthorRoles(guildID string, author int) []string {
	m, chronID, ok := s.guildChronicle(guildID)
	if !ok || author < 0 || author >= len(m.Authors) {
		return nil
	}
	ids := make([]string, 0, len(m.Chunks))
	for _, r := range m.Chunks {
		ids = append(ids, r.ID)
	}
	present, _, _, err := s.store.ChronicleChunkPresence(ids)
	if err != nil {
		return nil
	}
	held := 0
	for _, ok := range present {
		if ok {
			held++
		}
	}
	c := &s.pinv.rolesCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m != nil && c.chron == chronID && c.held == held {
		return c.m[author]
	}
	type best struct {
		roles []string
		nano  int64
	}
	newest := map[int]best{}
	for _, ref := range m.Chunks {
		if !present[ref.ID] {
			continue
		}
		ct, ok, err := s.store.ChronicleChunk(ref.ID)
		if err != nil || !ok {
			continue
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			continue
		}
		for _, msg := range msgs {
			if len(msg.Roles) == 0 || msg.Author < 0 {
				continue
			}
			if b, seen := newest[msg.Author]; !seen || msg.Nano > b.nano {
				newest[msg.Author] = best{roles: msg.Roles, nano: msg.Nano}
			}
		}
	}
	c.chron, c.held, c.m = chronID, held, make(map[int][]string, len(newest))
	for a, b := range newest {
		c.m[a] = b.roles
	}
	return c.m[author]
}

// rowAuthor is the archive author a redeemed, accepted row is linked to,
// checked against the name the consent signed: a row nobody accepted, or
// one whose author the archive no longer has by that name, has none.
func (s *Service) rowAuthor(guildID string, r pinvRow) (int, bool) {
	if len(r.Accepted) == 0 {
		return 0, false
	}
	amap, _ := s.loadAuthorMap(guildID)
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return 0, false
	}
	ix, _, found := amap.byKey(r.AuthorKey)
	if !found || ix >= len(m.Authors) || ix != r.Author || m.Authors[ix].Name != r.AuthorName {
		return 0, false
	}
	return ix, true
}

// inviteRoles splits the author's old roles into those given on
// confirmation (cosmetic) and those that wait for the owner's tap.
func (s *Service) inviteRoles(guildID string, author int) (cosmetic, waiting []string) {
	ids := s.archiveAuthorRoles(guildID, author)
	if len(ids) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	st, ok := s.govState[guildID]
	s.mu.RUnlock()
	if !ok {
		return nil, nil
	}
	for _, id := range ids {
		r, exists := st.Roles[id]
		if !exists {
			continue
		}
		if roleIsCosmetic(st, r) {
			cosmetic = append(cosmetic, id)
		} else {
			waiting = append(waiting, id)
		}
	}
	return cosmetic, waiting
}

// roleIsCosmetic: the role grants nothing (13.4). No permission bit; no
// channel's access rule names it, to let it in or to keep it out; and it
// ranks below every role that does any of that, since rank alone decides
// who may kick, ban, mute or re-role whom, and a powerless role placed
// above a moderator's would put its holder beyond the moderator.
func roleIsCosmetic(st GuildState, r Role) bool {
	if roleHasPower(st, r) {
		return false
	}
	for _, o := range st.Roles {
		if o.ID != r.ID && roleHasPower(st, o) && r.Position >= o.Position {
			return false
		}
	}
	return true
}

// roleHasPower: a permission bit, or a place in a channel's access rule.
func roleHasPower(st GuildState, r Role) bool {
	if r.Perms != 0 {
		return true
	}
	for _, recs := range []map[string]ChanACL{st.ChanAccess, st.Held} {
		for _, a := range recs {
			for _, ids := range [][]string{a.View.AllowRoles, a.View.DenyRoles, a.Send.AllowRoles, a.Send.DenyRoles} {
				if slices.Contains(ids, r.ID) {
					return true
				}
			}
		}
	}
	return false
}

// stillCosmetic is roleIsCosmetic for a role id, now.
func (s *Service) stillCosmetic(guildID, id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return false
	}
	r, exists := st.Roles[id]
	return exists && roleIsCosmetic(st, r)
}

// displayRoles is role ids as the text an invite shows (4.5).
func (s *Service) displayRoles(guildID string, ids []string) []linkRole {
	roles := s.guildRolesSnapshot(guildID)
	var out []linkRole
	for _, id := range ids {
		r, ok := roles[id]
		if !ok {
			continue
		}
		lr := linkRole{Name: clampBytes(r.Name, maxLinkRoleBytes)}
		if roleColorRe.MatchString(r.Color) {
			lr.Color = r.Color
		}
		out = append(out, lr)
		if len(out) == maxLinkRoles {
			break
		}
	}
	return out
}

func (s *Service) memberRoleSet(guildID, fpr string) map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]bool{}
	if st, ok := s.govState[guildID]; ok {
		for _, id := range st.MemberRoles[fpr] {
			out[id] = true
		}
	}
	return out
}

// pinvAssign grants or takes away a role over an invite.
func (s *Service) pinvAssign(guildID, fpr, roleID string, add bool) error {
	if s.pinv.assign != nil {
		return s.pinv.assign(guildID, fpr, roleID, add)
	}
	return s.AssignRole(guildID, fpr, roleID, add)
}

// reconcileInviteRoles gives a confirmed link's member their cosmetic
// roles, once, and takes back what it gave when the link goes (13.4).
func (s *Service) reconcileInviteRoles(guildID string) error {
	s.pinv.rolesMu.Lock()
	defer s.pinv.rolesMu.Unlock()
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// A link stands while its evidence is in the held table: the owner's
	// plain Unlink drops the entry and leaves the row as it was.
	inTable := map[string]bool{}
	for _, e := range s.guildLinkView(guildID).Table.Links {
		for _, ev := range e.Evidence {
			if ev.Kind == evInvite {
				inTable[ev.ID] = true
			}
		}
	}
	stands := func(r pinvRow) (int, bool) {
		if r.State != pinvRedeemed || r.dead() || r.Unlinked > 0 || r.Confirm != pinvConfirmed || !inTable[r.IID] {
			return 0, false
		}
		return s.rowAuthor(guildID, r)
	}
	takeBack := func(r pinvRow, fpr string) error {
		held := s.memberRoleSet(guildID, fpr)
		for _, id := range r.RolesGranted {
			if !held[id] || !s.stillCosmetic(guildID, id) {
				continue
			}
			if err := s.pinvAssign(guildID, fpr, id, false); err != nil {
				return err
			}
		}
		_, err := s.pinvUpdate(r.IID, func(row *pinvRow) error { row.RolesTaken = true; return nil })
		return err
	}
	for _, r := range s.pinvRows(guildID) {
		if r.State != pinvRedeemed || len(r.RedeemedBy) != 32 {
			continue
		}
		fpr := identity.FingerprintOf(r.RedeemedBy)
		author, standing := stands(r)
		switch {
		case standing && !r.RolesDone && !r.NoRoles:
			if !s.guildHasMember(guildID, fpr) {
				continue
			}
			cosmetic, _ := s.inviteRoles(guildID, author)
			held := s.memberRoleSet(guildID, fpr)
			var want []string
			for _, id := range cosmetic {
				if !held[id] {
					want = append(want, id)
				}
			}
			// The intent is written first, and the row checked again under
			// its lock: an unlink between the confirmation and this pass
			// grants nothing, and a crash mid-grant leaves a list that the
			// take-back works from.
			row, err := s.pinvUpdate(r.IID, func(row *pinvRow) error {
				if _, ok := stands(*row); !ok || row.RolesDone {
					return errPinvRolesMoot
				}
				for _, id := range want {
					if !slices.Contains(row.RolesGranted, id) {
						row.RolesGranted = append(row.RolesGranted, id)
					}
				}
				return nil
			})
			if errors.Is(err, errPinvRolesMoot) {
				continue
			}
			if err != nil {
				note(err)
				continue
			}
			for _, id := range want {
				// Looked at again right before it is given: a role that took a
				// power since the list was drawn is the owner's tap, never this.
				if !s.stillCosmetic(guildID, id) {
					continue
				}
				if err = s.pinvAssign(guildID, fpr, id, true); err != nil {
					break
				}
			}
			if err == nil {
				row, err = s.pinvUpdate(row.IID, func(row *pinvRow) error { row.RolesDone = true; return nil })
			}
			// The link may have gone while the ops were out: then what was
			// just given goes back at once.
			if fresh, _, ok := s.pinvLoad(row.IID); err == nil && ok {
				if _, still := stands(fresh); !still {
					err = takeBack(fresh, fpr)
				}
			}
			note(err)
		case !standing && len(r.RolesGranted) > 0 && !r.RolesTaken:
			// Taken back: what was given for the identity and is still what
			// it was then. A role that has since gained a power, or become a
			// channel's restriction, is the owner's now, and stays.
			note(takeBack(r, fpr))
		}
	}
	return firstErr
}
