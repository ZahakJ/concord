package app

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/identity"
)

// People: the owner's page of every name in the history (docs/
// MIGRATION-DISCORD.md 2.18; the design's 8.2 and 8.3), the batch link, the
// owner's screen for forks and refused editions, and the member's
// re-consent that binds an older link to its persona id.

// PersonRow is one name of the history as the owner's People page lists it.
// Portraits are fetched apart, for the rows on screen (ChroniclePortraits):
// four thousand data URIs in one answer would be most of a second.
type PersonRow struct {
	Author   int    `json:"author"`
	Name     string `json:"name"`
	Messages int64  `json:"messages,omitempty"`
	First    int64  `json:"first,omitempty"`
	// HasID: the name has a pid, so the register can name it.
	HasID bool `json:"hasId,omitempty"`
	// Base is open, held or retired; Kind is bot (held), closed or memorial
	// (retired). Explicit: the register names it, rather than the mode.
	Base     string `json:"base"`
	Kind     string `json:"kind,omitempty"`
	Explicit bool   `json:"explicit,omitempty"`
	Offered  bool   `json:"offered,omitempty"`
	// Bot: the export or the mirror says this name was a bot.
	Bot bool `json:"bot,omitempty"`
	// Mirror: a name that writes in the old guild and was not in the export.
	Mirror bool `json:"mirror,omitempty"`
	// Deleted: Discord's "Deleted User", held because no account is left
	// behind it to link. People shows it as gone rather than as "held".
	Deleted bool `json:"deleted,omitempty"`
	// Discord: the account the mirror matched to this name, by its current
	// Discord name, once the owner applied the match. Shown in Linked to
	// while no member holds the name (walkthrough 029). Not an id.
	Discord string `json:"discord,omitempty"`
	// Twin: another name has its name and portrait.
	Twin bool `json:"twin,omitempty"`
	// The link, when the name has one.
	Member     string `json:"member,omitempty"`
	MemberName string `json:"memberName,omitempty"`
	Seated     bool   `json:"seated,omitempty"`
	You        bool   `json:"you,omitempty"`
	Basis      string `json:"basis,omitempty"`
	Linked     int64  `json:"linked,omitempty"`
	Post       string `json:"post,omitempty"`
	// Asks is every request waiting on the name.
	Asks []AskView `json:"asks,omitempty"`
	// Invitable: the owner can mint this name a personal link (13.1).
	// Invite is its newest personal invite, when it has one.
	Invitable bool          `json:"invitable,omitempty"`
	Invite    *PersonInvite `json:"invite,omitempty"`
	// InviteWhyNot is why the name cannot be invited, when it cannot: one
	// of the inviteWhy codes (pinvite_people.go).
	InviteWhyNot string `json:"inviteWhyNot,omitempty"`
}

// AskView is one request waiting on a name.
type AskView struct {
	ClaimID    string `json:"claimId"`
	Member     string `json:"member"`
	MemberName string `json:"memberName"`
	Mine       bool   `json:"mine,omitempty"`
	Code       string `json:"code"`
	Asked      int64  `json:"asked"`
	// Checked: the mirror saw the code posted from the old account.
	Checked *LinkCheckView `json:"checked,omitempty"`
	// Warnings that stop a link, other than another asker, which linking
	// this one declines.
	Warnings []string `json:"warnings,omitempty"`
	// MapDiscordID is the account the export recorded, for the owner to
	// compare by hand.
	MapDiscordID string `json:"mapDiscordId,omitempty"`
}

// PeopleView is the whole page.
type PeopleView struct {
	Mode  string      `json:"mode"`
	Names []PersonRow `json:"names"`
	// Checked is how many requests the batch link would link.
	Checked int `json:"checked"`
	// NoIDs: names the table gives no id, which cannot be held back.
	NoIDs int `json:"noIds,omitempty"`
	// Fork and Refused are what this device holds against the table.
	Fork     *LinkForkView         `json:"fork,omitempty"`
	Disagree []CustodyDisagreement `json:"disagree,omitempty"`
	// Restored: an edition of the owner's own account (a device on a
	// build before the register) came without it at this seq, and this
	// device put it back.
	Restored uint64 `json:"restored,omitempty"`
	// InviteWhyNot: nobody can be invited, for a reason of the whole
	// archive (inviteWhyNoExport, inviteWhyNoServer, inviteWhySearching).
	InviteWhyNot string `json:"inviteWhyNot,omitempty"`
	// ExportSearch, with no author map: where the core's own search for the
	// export stands (exportSearching, exportGone, exportUnknown), and
	// ExportDir the folder it reads or looked in. "found" with a map the
	// core found and the owner has not adopted (ChronicleExportAdopt):
	// invites and bot flags use it, the register does not yet.
	ExportSearch string `json:"exportSearch,omitempty"`
	ExportDir    string `json:"exportDir,omitempty"`
	// Bots is how many bot names People leaves out of Names; BotNames are
	// they, for the owner who opens one on purpose (a webhook that was a
	// person, a name the export flagged wrongly) to release or give it.
	Bots     int         `json:"bots,omitempty"`
	BotNames []PersonRow `json:"botNames,omitempty"`
}

// ChroniclePeople is the owner's People page.
func (s *Service) ChroniclePeople(guildID string) (PeopleView, error) {
	out := PeopleView{Mode: custodyAsk, Names: []PersonRow{}}
	if err := s.requireOwner(guildID); err != nil {
		return out, err
	}
	s.ensureLinkIDs(guildID)
	s.ensureCustody(guildID)
	s.foldReconsentsFrom(guildID, s.pendingClaims(guildID))
	m, chronID, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	arch, _, _ := s.guildChronicle(guildID)
	n := len(arch.Authors)
	v := s.guildLinkView(guildID)
	if v.HasTable {
		out.Mode = v.Reg.Mode
	}
	amap, _ := s.loadAuthorMap(guildID)
	// Without the map, the counts come from the archive's own pages, as the
	// cards read them (walkthrough of 0.69.33: People's columns were empty).
	var stats map[int]*AuthorStat
	switch {
	case amap == nil:
		s.kickAutoLocate(guildID)
		out.ExportSearch, out.ExportDir = s.exportSearchState(guildID)
		out.InviteWhyNot = inviteWhyNoExport
		if out.ExportSearch == exportSearching {
			out.InviteWhyNot = inviteWhySearching
		}
		if st, err := s.ChronicleAuthorStats(guildID); err == nil && st.Archive == chronID {
			stats = st.Authors
		}
	case amap.DiscordServer == "":
		out.InviteWhyNot = inviteWhyNoServer
	}
	if amap != nil && amap.Auto {
		out.ExportSearch, out.ExportDir = exportFound, amap.Dir
	}
	self := s.id.Fingerprint()
	names := map[string]string{}
	nameOf := func(fpr string) string {
		if nm, ok := names[fpr]; ok {
			return nm
		}
		nm := s.ProfileOf(fpr).Name
		if nick := s.NickOf(guildID, fpr); nick != "" {
			nm = nick
		}
		if fpr == self {
			nm = s.selfStoredProfile().Name
		}
		names[fpr] = nm
		return nm
	}
	// Requests, by name; a holder's re-consent is not a request.
	pend := s.pendingClaims(guildID)
	asks := map[int][]AskView{}
	for _, p := range pend {
		if p.Claim.Chronicle != chronID || p.Claim.Author >= len(m.Authors) || s.isReconsent(v, p.Claim) {
			continue
		}
		fpr := identity.FingerprintOf(p.Claim.Key)
		a := AskView{ClaimID: p.Claim.ID, Member: fpr, MemberName: nameOf(fpr), Mine: fpr == self, Code: p.Claim.code(), Asked: p.Created,
			Checked: s.checkFor(guildID, p.Claim.ID)}
		for _, w := range s.confirmConflicts(guildID, p.Claim, pend, amap) {
			if w != errOtherAsker {
				a.Warnings = append(a.Warnings, w)
			}
		}
		if ma, ok := amap.author(p.Claim.Author); ok {
			a.MapDiscordID = ma.discordID()
		}
		asks[p.Claim.Author] = append(asks[p.Claim.Author], a)
	}
	invites := s.personInvites(guildID, amap)
	_, byPid := v.Table.mirrorIndex(n)
	aliases := pidsByAuthor(byPid)
	// Twins: one name and one portrait.
	byName := map[string][]int{}
	for i, a := range m.Authors {
		byName[a.Name] = append(byName[a.Name], i)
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
	// What the mirror brought over, by persona: a name that writes only in
	// the old guild (Sara, walkthrough 038) has no count in the export, and
	// an exported name keeps writing there. Both count here.
	var mirrored map[string]int
	if rec, err := s.MoveRecord(guildID); err == nil {
		mirrored = rec.perPid
	}
	for i, a := range m.Authors {
		pid := v.pid(i)
		r := PersonRow{Author: i, Name: a.Name, HasID: pid != "", Mirror: i >= n, Twin: twin[i]}
		r.Base, r.Kind, r.Explicit, r.Offered = v.stateOf(i, pid)
		r.Deleted = r.Base == baseHeld && r.Kind != custodyKindBot && deletedUserRe.MatchString(strings.TrimSpace(a.Name))
		if !v.HasTable {
			r.Base, r.Kind, r.Explicit, r.Offered = baseOpen, "", false, false
		}
		if e, ok := amap.author(i); ok && i < n {
			r.Messages, r.First, r.Bot = e.Messages, e.First, e.Bot
		} else if st := stats[i]; st != nil && i < n {
			r.Messages, r.First = int64(st.Messages), st.First/1e9
		}
		for _, p := range aliases[i] {
			r.Messages += int64(mirrored[p])
		}
		if !r.Bot && len(aliases[i]) > 0 && s.botPersonaAuthor(guildID, aliases, i) {
			r.Bot = true
		}
		if l, ok := v.Links[i]; ok {
			r.Member, r.MemberName, r.You = l.KeyFpr, nameOf(l.KeyFpr), l.KeyFpr == self
			r.Seated = s.linkSeated(guildID, l.KeyFpr)
			r.Basis, r.Linked, r.Post = l.Evidence.Basis, l.Evidence.Confirmed, l.Evidence.Post
			if l.Evidence.Kind == evInvite {
				r.Basis = evInvite
			}
		}
		if r.Member == "" && i < n {
			r.Discord = s.matchedDiscordName(guildID, aliases[i])
		}
		r.Asks = asks[i]
		// A bot is not a person: People lists it apart (BotNames), unless a
		// member is linked to it or asks for it, which the owner still has to
		// see among the names.
		bot := (r.Bot || r.Kind == custodyKindBot) && r.Member == "" && len(r.Asks) == 0
		if pid == "" && !bot {
			out.NoIDs++
		}
		if i < n {
			r.InviteWhyNot = s.inviteWhyNot(v, amap, i)
			if r.InviteWhyNot == inviteWhyNoExport && out.InviteWhyNot == inviteWhySearching {
				r.InviteWhyNot = inviteWhySearching
			}
		} else {
			r.InviteWhyNot = inviteWhyMirror
		}
		r.Invitable = r.InviteWhyNot == ""
		r.Invite = invites[i]
		if bot {
			out.Bots++
			out.BotNames = append(out.BotNames, r)
			continue
		}
		out.Names = append(out.Names, r)
	}
	out.Checked = len(s.checkedBatch(guildID, v, pend, amap))
	if f, err := s.ChronicleLinkFork(guildID); err == nil && (f.Forked || f.Refused != nil) {
		out.Fork = &f
	}
	out.Disagree = s.custodyDisagreements(guildID, v, m, s.appliedLinkOps(guildID))
	if raw, err := s.store.GetSetting(custodyDroppedSetting(guildID)); err == nil && raw != "" {
		_, _ = fmt.Sscan(raw, &out.Restored)
	}
	return out, nil
}

// ChroniclePortraits is the portraits of the named authors, for the rows a
// list has on screen.
func (s *Service) ChroniclePortraits(guildID string, authors []int) (map[int]string, error) {
	out := map[int]string{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	if len(authors) > 256 {
		authors = authors[:256]
	}
	for _, a := range authors {
		if a >= 0 && a < len(m.Authors) && m.Authors[a].Avatar != "" {
			out[a] = m.Authors[a].Avatar
		}
	}
	return out, nil
}

// ChronicleClosedNames is the names the register closes to the viewer's
// request, by index: their cards have nothing to press.
func (s *Service) ChronicleClosedNames(guildID string) ([]int, error) {
	out, err := s.registerClosedNames(guildID)
	if err != nil {
		return out, err
	}
	// Discord's deleted account, held, is closed to everyone, the owner too.
	if m, _, ok := s.linkChronicle(guildID); ok {
		v := s.guildLinkView(guildID)
		have := map[int]bool{}
		for _, i := range out {
			have[i] = true
		}
		for i := range m.Authors {
			if !have[i] && deletedHeld(v, m, i) {
				out = append(out, i)
			}
		}
		slices.Sort(out)
	}
	return out, nil
}

// registerClosedNames is the names the register closes to this account.
func (s *Service) registerClosedNames(guildID string) ([]int, error) {
	out := []int{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return out, nil
	}
	v := s.guildLinkView(guildID)
	self := s.id.Fingerprint()
	if !v.HasTable {
		// A former owner's table and none yet from the present one: every
		// name is closed until he publishes (review 13d).
		if v.StaleOwner && self != s.effectiveOwner(guildID) {
			for i := range m.Authors {
				out = append(out, i)
			}
		}
		return out, nil
	}
	if v.Table.Chronicle != v.Chronicle {
		return out, nil
	}
	for i := range m.Authors {
		if s.custodyClosed(guildID, v, i, v.pid(i), self) {
			out = append(out, i)
		}
	}
	return out, nil
}

// ---- the batch link ----

// checkedBatch is every request the batch link takes: the mirror checked it,
// nobody else asks for the name, nothing stands against it, the name is
// open, and it is not the owner's own (his own is This is me).
func (s *Service) checkedBatch(guildID string, v linkView, pend []pendingClaim, amap *authorMap) []pendingClaim {
	per := map[int]int{}
	for _, p := range pend {
		if !s.isReconsent(v, p.Claim) {
			per[p.Claim.Author]++
		}
	}
	self := s.id.Fingerprint()
	var out []pendingClaim
	for _, p := range pend {
		fpr := identity.FingerprintOf(p.Claim.Key)
		if fpr == self || per[p.Claim.Author] != 1 || s.isReconsent(v, p.Claim) || p.Claim.Chronicle != v.Chronicle {
			continue
		}
		if _, err := s.botEvidencePost(guildID, p.Claim); err != nil {
			continue
		}
		if len(s.confirmConflicts(guildID, p.Claim, pend, amap)) > 0 {
			continue
		}
		if s.linkRefusal(guildID, v, p.Claim.Author, fpr) != nil || s.custodyClosed(guildID, v, p.Claim.Author, v.pid(p.Claim.Author), fpr) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ChronicleLinkCheckedBatch links, in one edition, every request the mirror
// checked that the owner could link with one tap: "Link the 12 the mirror
// checked". It is his act, made once for the lot; nothing links by itself.
func (s *Service) ChronicleLinkCheckedBatch(guildID string) (int, error) {
	if err := s.requireOwner(guildID); err != nil {
		return 0, err
	}
	v := s.guildLinkView(guildID)
	amap, _ := s.loadAuthorMap(guildID)
	batch := s.checkedBatch(guildID, v, s.pendingClaims(guildID), amap)
	if len(batch) == 0 {
		return 0, nil
	}
	type made struct {
		ev     linkEvidence
		claim  linkClaim
		pic    string
		dID    string
		dName  string
		pid    string
		member string
	}
	var list []made
	now := time.Now().Unix()
	// The entries' export facts come from an adopted map only.
	smap := s.signingAuthorMap(guildID)
	for _, p := range batch {
		post, err := s.botEvidencePost(guildID, p.Claim)
		if err != nil {
			continue
		}
		ev := linkEvidence{Kind: evHand, ID: p.Claim.ID, Accept: p.Claim.Sig, DiscordTyped: p.Claim.Discord,
			At: p.Claim.At, Confirmed: now, ConfirmedBy: "owner", Basis: basisBot, Post: post}
		if p.Claim.Pid != "" {
			ev.Accept2, ev.Name, ev.Portrait = p.Claim.Sig2, p.Claim.Name, p.Claim.Portrait
		}
		mk := made{ev: ev, claim: p.Claim, pic: s.ownerLinkPicture(guildID, smap, p.Claim.Author), pid: v.pid(p.Claim.Author), member: identity.FingerprintOf(p.Claim.Key)}
		if ma, ok := smap.author(p.Claim.Author); ok && ma.discordID() != "" {
			mk.dID = ma.discordID()
			if d, err := cleanDiscordName(ma.Name); err == nil {
				mk.dName = d
			}
		}
		list = append(list, mk)
	}
	err := s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
		for _, mk := range list {
			for _, e := range t.Links {
				if e.Author == mk.claim.Author {
					return fmt.Errorf("app: %s was linked in the meantime; open People again", mk.claim.Name)
				}
			}
			t.Links = append(t.Links, linkEntry{Author: mk.claim.Author, Key: mk.claim.Key, Evidence: []linkEvidence{mk.ev},
				Picture: mk.pic, DiscordID: mk.dID, Discord: mk.dName})
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, mk := range list {
		s.logLinkOpPid(guildID, "link_add", mk.member, mk.claim.Name, mk.pid)
	}
	return len(list), nil
}

// ChronicleLinkSettle publishes the next edition, with nothing changed:
// what ends a fork's hold on drawing.
func (s *Service) ChronicleLinkSettle(guildID string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	return s.publishNextTable(guildID, func(*linkTable, chronicleManifest) error { return nil })
}

// ---- re-consent: Let everyone check this link ----

// isReconsent: the claim is by the key the view links to its persona, and
// names the persona's pid. It asks for nothing new; the owner's device
// folds it into the link by itself.
func (s *Service) isReconsent(v linkView, c linkClaim) bool {
	if c.Pid == "" {
		return false
	}
	author, pid := claimPersona(v, c)
	if author < 0 || pid != c.Pid {
		return false
	}
	l, ok := v.Links[author]
	// A link resting only on an invite nobody has confirmed is no link the
	// owner decided: a re-consent on it is an ordinary request (review 1).
	return ok && !l.Unconfirmed && bytes.Equal(l.Key, c.Key)
}

// pidBound: a living piece of the link binds its pid.
func pidBound(l resolvedLink) bool {
	for _, ev := range l.Living {
		if ev.Kind == evConsent || (ev.Kind == evHand && markerPid(ev.DiscordTyped) != "") {
			return true
		}
	}
	return false
}

// ChronicleLinkReconsent signs consent v2 for a link of the viewer's that
// rests on a consent with no persona id (a link made before 0.69.22, such
// as one on a "Deleted User" twin). The owner's device adds it to the link
// in its next edition without asking him; once it is there, the viewer's
// device withdraws the older consent, so the owner can no longer move it to
// another name that looks the same.
func (s *Service) ChronicleLinkReconsent(guildID string, author int) error {
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	m, curID, ok := s.linkChronicle(guildID)
	if !ok || author < 0 || author >= len(m.Authors) {
		return fmt.Errorf("app: no such name")
	}
	self := s.id.Fingerprint()
	v := s.guildLinkView(guildID)
	l, ok := v.Links[author]
	if !ok || l.KeyFpr != self {
		return fmt.Errorf("app: you are not linked to that name")
	}
	if l.Unconfirmed {
		return fmt.Errorf("app: this link is not confirmed yet; it can be checked once the owner has confirmed it")
	}
	pid := ""
	if v.HasTable && v.Table.Chronicle == curID {
		pid = v.pid(author)
	}
	if pid == "" {
		return fmt.Errorf("app: the owner has not given this name an id yet, so there is nothing to bind it to")
	}
	if pidBound(l) {
		return fmt.Errorf("app: everyone can check this link already")
	}
	for _, p := range s.pendingClaims(guildID) {
		if bytes.Equal(p.Claim.Key, s.id.PublicKey()) && s.isReconsent(v, p.Claim) {
			return nil // sent, waiting for the owner's device
		}
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return err
	}
	a := m.Authors[author]
	ph := portraitHash(a.Avatar)
	c := linkClaim{
		V: linkVersion, Guild: guildID, ID: hex.EncodeToString(id), Key: s.id.PublicKey(),
		Name: a.Name, Portrait: hex.EncodeToString(ph[:]), Chronicle: curID, Author: author, At: time.Now().Unix(),
		Pid: pid, Discord: pidMarker(pid),
	}
	c.Sig2 = s.id.Sign(consentSigningBytes(guildID, pidBytes(pid), c.Name, ph, id, c.Key, c.At, nil))
	c.Sig = s.id.Sign(c.signingBytes())
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := s.storeCheckedClaim(guildID, c, raw); err != nil {
		return err
	}
	_ = s.store.KeepOwnLinkClaim(guildID, c.ID, raw, time.Now().Unix())
	s.publishLinkRecord(guildID, "link_claim", raw)
	s.emitGuildUpdate()
	return nil
}

// foldReconsents adds, on the owner's device, every holder's re-consent to
// the link it is for, on the basis the link was made on: the owner's
// decision was the link, and the member's new signature only binds it to
// its pid. A link already holding four pieces gives up an unbound one.
func (s *Service) foldReconsents(guildID string) {
	s.foldReconsentsFrom(guildID, nil)
}

// foldReconsentsFrom is foldReconsents over pend, the pending set its
// caller already read, or, when nil, the pending set read here.
func (s *Service) foldReconsentsFrom(guildID string, pend []pendingClaim) {
	if s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	v := s.guildLinkView(guildID)
	if !v.HasTable || v.Table.Chronicle != v.Chronicle {
		return
	}
	type fold struct {
		author int
		key    []byte
		ev     linkEvidence
	}
	var todo []fold
	now := time.Now().Unix()
	if pend == nil {
		pend = s.pendingClaims(guildID)
	}
	for _, p := range pend {
		if !s.isReconsent(v, p.Claim) || p.Claim.Chronicle != v.Chronicle {
			continue
		}
		l := v.Links[p.Claim.Author]
		basis, post := l.Evidence.Basis, l.Evidence.Post
		switch {
		case bytes.Equal(l.Key, v.Table.SignerKey):
			basis, post = basisSelf, ""
		case l.Evidence.Kind == evInvite, basis == basisSelf, basis == "":
			basis, post = basisWord, ""
		case basis == basisBot && post == "":
			basis = basisWord
		case basis == basisWord:
			post = ""
		}
		// The owner's confirmation is the one he made: its date, and the
		// claim it was made on (Of), whose code the recorded post carries.
		confirmed := l.Evidence.Confirmed
		if confirmed <= 0 {
			confirmed = now
		}
		of := ""
		if isClaimEvidence(l.Evidence.Kind) && hex32Re.MatchString(l.Evidence.ID) {
			of = l.Evidence.ID
		}
		if of == "" && post != "" {
			basis, post = basisWord, ""
		}
		ev := linkEvidence{Kind: evHand, ID: p.Claim.ID, Accept: p.Claim.Sig, DiscordTyped: p.Claim.Discord, At: p.Claim.At,
			Confirmed: confirmed, ConfirmedBy: "owner", Basis: basis, Post: post, Of: of,
			Accept2: p.Claim.Sig2, Name: p.Claim.Name, Portrait: p.Claim.Portrait}
		todo = append(todo, fold{p.Claim.Author, p.Claim.Key, ev})
	}
	if len(todo) == 0 {
		return
	}
	err := s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
		added := 0
		for _, f := range todo {
			for i := range t.Links {
				e := &t.Links[i]
				if e.Author != f.author || !bytes.Equal(e.Key, f.key) {
					continue
				}
				// Never by dropping a piece: an unbound consent leaves only by
				// its member's own withdrawal (review 3). A full entry waits
				// until one of its pieces is withdrawn.
				if len(e.Evidence) < maxLinkEvidence {
					e.Evidence = append(e.Evidence, f.ev)
					added++
				}
			}
		}
		if added == 0 {
			return errNoEdition
		}
		return nil
	})
	if err != nil && !errors.Is(err, errNoEdition) {
		log.Printf("link table: adding re-consents: %v", err)
	}
}

// retireUnbound withdraws, on the member's device, every consent of the
// member's that binds no pid and fits a name the member now holds by a bound
// one: the unbound pieces the table carries, and every pid-less claim of
// that name and portrait in the member's own claim log, whether or not any
// table carries it (an owner could keep one back and publish it later, on
// a twin). The member's own act, by the member's own signature, which every
// build honours.
func (s *Service) retireUnbound(guildID string) {
	ids := s.unboundToRetire(guildID)
	self := s.id.Fingerprint()
	for _, id := range ids {
		if s.store.HasLinkUnlink(guildID, self, evHand, id) {
			continue
		}
		if !s.unlinkNamesHeld(guildID, self, evHand, id) && s.store.CountLinkUnlinks(guildID, self) >= maxLinkUnlinksPerAccount {
			log.Printf("link table: an unbound consent cannot be withdrawn: the unlink cap is reached")
			continue
		}
		if err := s.signLinkUnlink(guildID, evHand, id, ""); err != nil {
			log.Printf("link table: withdrawing an unbound consent: %v", err)
		}
	}
}

// hasUnboundToRetire: retireUnbound would sign something.
func (s *Service) hasUnboundToRetire(guildID string) bool {
	return len(s.unboundToRetire(guildID)) > 0
}

// unboundToRetire is the ids retireUnbound withdraws, not yet withdrawn.
func (s *Service) unboundToRetire(guildID string) []string {
	if s.id == nil {
		return nil
	}
	self := s.id.Fingerprint()
	v := s.guildLinkView(guildID)
	type look struct {
		name     string
		portrait [32]byte
	}
	bound := map[look]bool{}
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if !seen[id] && !s.store.HasLinkUnlink(guildID, self, evHand, id) {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, l := range v.Links {
		if l.KeyFpr != self || v.Conflicts[l.Author] || l.Unconfirmed || !pidBound(l) || l.Author >= len(v.Authors) {
			continue
		}
		a := v.Authors[l.Author]
		bound[look{a.Name, portraitHash(a.Avatar)}] = true
		for _, ev := range l.Living {
			if ev.Kind == evHand && markerPid(ev.DiscordTyped) == "" {
				add(ev.ID)
			}
		}
	}
	if len(bound) == 0 {
		return nil
	}
	for _, c := range s.ownClaimLog(guildID) {
		if c.Pid == "" && markerPid(c.Discord) == "" && bound[look{c.Name, c.portraitBytes()}] {
			add(c.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// matchedDiscordName is the current name of the first persona among pids
// that the bridge in force signed, or "".
func (s *Service) matchedDiscordName(guildID string, pids []string) string {
	if len(pids) == 0 {
		return ""
	}
	sorted := append([]string(nil), pids...)
	sort.Strings(sorted)
	for net := range bridgeNets {
		p := s.bridgePolicy(guildID, net)
		if p == nil {
			continue
		}
		for _, pid := range sorted {
			per := s.personaFor(guildID, net, pid, p.Bridge)
			if per == nil || per.Gone {
				continue
			}
			// The name as a persona is drawn anywhere: cleaned, and only a
			// name the mirror's own rule accepts.
			if nm := chronimport.SanitizeName(per.Name); validMirrorName(nm) {
				return nm
			}
		}
	}
	return ""
}
