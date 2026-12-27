package app

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
)

// The two ends of a blind offer (chronlink_offer.go).
//
// The member's device tries every seal of each new edition with its
// mailbox keys; the one that opens and whose commitment names this account
// is its own. Accept signs consent v2 citing the offer id. No thanks is
// kept on the account's device and gossiped as { guild, to, mac }, which
// only the owner can check; nothing is logged against the member.
//
// The owner's device folds a consent that satisfies an offer in force into
// its next edition by itself: his decision was the offer. The link exists
// once an edition carries it and never before. It confers no role and no
// permission: the owner gives roles afterwards, the ordinary way.

// offerState is what this device keeps about offers.
type offerState struct {
	mu sync.Mutex
	// opened caches the trial openings per guild, for one table.
	opened map[string]openedOffers
	// declines are the verified declines the owner's device has yet to
	// take out of the register, by guild and commitment.
	declines map[string]map[string]string
	// resent is the table id this member last sent its declines again for.
	resent map[string]string
}

type openedOffers struct {
	table string
	mine  []openedOffer
}

// openedOffer is an offer this account opened.
type openedOffer struct {
	Author int
	Pid    string
	S      []byte // the secret the seal held
	O      []byte // the offer id it gives
	Offer  custodyOffer
}

// myOffers is every offer in force in the held table that this account
// opens, worked out once per table.
func (s *Service) myOffers(guildID string) []openedOffer {
	if s.mbxKeys == nil || s.id == nil {
		return nil
	}
	v := s.guildLinkView(guildID)
	if !v.HasTable || len(v.Reg.Offers) == 0 || v.Reg.Bad {
		return nil
	}
	s.offers.mu.Lock()
	if c, ok := s.offers.opened[guildID]; ok && c.table == v.TableID {
		s.offers.mu.Unlock()
		return c.mine
	}
	s.offers.mu.Unlock()
	key := s.id.PublicKey()
	var mine []openedOffer
	now := time.Now().Unix()
	for pid, off := range v.Reg.Offers {
		// At most 64 in force: only those are tried.
		if off.Via != offerViaMember || !off.inForce(now) {
			continue
		}
		sec, ok := openOffer(s.mbxKeys, guildID, pid, key, off)
		if !ok {
			continue
		}
		mine = append(mine, openedOffer{Author: v.pidAuthor(pid), Pid: pid, S: sec, O: offerIDOf(sec), Offer: off})
	}
	s.offers.mu.Lock()
	if s.offers.opened == nil {
		s.offers.opened = map[string]openedOffers{}
	}
	s.offers.opened[guildID] = openedOffers{table: v.TableID, mine: mine}
	s.offers.mu.Unlock()
	return mine
}

// MyOffer is an offer made to the viewer, as the member's sheet shows it.
type MyOffer struct {
	Author  int    `json:"author"`
	Pid     string `json:"pid"`
	Name    string `json:"name"`
	Avatar  string `json:"avatar,omitempty"`
	Since   int64  `json:"since"`
	Expires int64  `json:"expires"`
	// Accepted: this account has accepted; the link shows once the owner's
	// device has been online and published it.
	Accepted bool `json:"accepted,omitempty"`
}

// ChronicleMyOffers is every offer in force made to the viewer that the
// viewer has not turned down and that has not yet become a link.
func (s *Service) ChronicleMyOffers(guildID string) ([]MyOffer, error) {
	out := []MyOffer{}
	if s.id == nil {
		return out, nil
	}
	v := s.guildLinkView(guildID)
	now := time.Now().Unix()
	declined := s.ownOfferDeclines(guildID)
	accepted := map[string]bool{}
	for _, c := range s.ownClaimLog(guildID) {
		if c.Offer != "" && claimFresh(c.At, now) && !s.store.HasLinkUnlink(guildID, s.id.Fingerprint(), evHand, c.ID) {
			accepted[c.Pid+"|"+c.Offer] = true
		}
	}
	self := s.id.Fingerprint()
	for _, o := range s.myOffers(guildID) {
		if !o.Offer.inForce(now) || declined[o.Offer.To] != "" {
			continue
		}
		if l, ok := v.Links[o.Author]; ok && l.KeyFpr == self {
			continue
		}
		m := MyOffer{Author: o.Author, Pid: o.Pid, Since: o.Offer.At, Expires: o.Offer.At + maxOfferAge,
			Accepted: accepted[o.Pid+"|"+hex.EncodeToString(o.O)]}
		if o.Author >= 0 && o.Author < len(v.Authors) {
			m.Name, m.Avatar = v.Authors[o.Author].Name, v.Authors[o.Author].Avatar
		}
		out = append(out, m)
	}
	return out, nil
}

var errNoOffer = errors.New("app: there is no offer of that name to you any more")

func (s *Service) findMyOffer(guildID, pid string) (openedOffer, error) {
	now := time.Now().Unix()
	for _, o := range s.myOffers(guildID) {
		if o.Pid == pid && o.Offer.inForce(now) {
			return o, nil
		}
	}
	return openedOffer{}, errNoOffer
}

// ChronicleOfferAccept is Accept: a consent v2 that cites the offer id.
// The owner's device makes the link from it with no further tap.
func (s *Service) ChronicleOfferAccept(guildID, pid string) (LinkClaimResult, error) {
	if err := s.mintBarred(guildID); err != nil {
		return LinkClaimResult{}, err
	}
	o, err := s.findMyOffer(guildID, pid)
	if err != nil {
		return LinkClaimResult{}, err
	}
	m, curID, ok := s.linkChronicle(guildID)
	v := s.guildLinkView(guildID)
	if !ok || !v.HasTable || v.Table.Chronicle != curID || o.Author < 0 || o.Author >= len(m.Authors) || v.pid(o.Author) != pid {
		return LinkClaimResult{}, errNoOffer
	}
	self := s.id.Fingerprint()
	if !s.linkSeated(guildID, self) {
		return LinkClaimResult{}, errClaimNotSeated
	}
	if err := s.linkRefusal(guildID, v, o.Author, self); err != nil {
		return LinkClaimResult{}, err
	}
	if l, ok := v.Links[o.Author]; ok && l.KeyFpr == self {
		return LinkClaimResult{}, fmt.Errorf("app: you are already linked to that name")
	}
	ohex := hex.EncodeToString(o.O)
	for _, c := range s.ownClaimLog(guildID) {
		if c.Offer == ohex && claimFresh(c.At, time.Now().Unix()) && !s.store.HasLinkUnlink(guildID, self, evHand, c.ID) {
			return LinkClaimResult{ClaimID: c.ID, Code: c.code()}, nil
		}
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return LinkClaimResult{}, err
	}
	a := m.Authors[o.Author]
	ph := portraitHash(a.Avatar)
	c := linkClaim{
		V: linkVersion, Guild: guildID, ID: hex.EncodeToString(id), Key: s.id.PublicKey(),
		Name: a.Name, Portrait: hex.EncodeToString(ph[:]), Discord: pidMarker(pid),
		Chronicle: curID, Author: o.Author, At: time.Now().Unix(), Pid: pid, Offer: ohex,
	}
	c.Sig2 = s.id.Sign(consentSigningBytes(guildID, pidBytes(pid), c.Name, ph, id, c.Key, c.At, o.O))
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

// ---- No thanks ----

// offerDecline is the record No thanks gossips: the commitment and the tag,
// sealed (mailbox seal, version 2) to the owner's account, so that no other
// member can tell which offer was turned down. Every device but the
// owner's drops it unread. The relaying member is visible to the guild as
// the sender of a sealed record, and nothing more.
type offerDecline struct {
	V     int    `json:"v"`
	Guild string `json:"guild"`
	Env   []byte `json:"env"`
}

// offerDeclineBody is what the seal holds.
type offerDeclineBody struct {
	To  string `json:"to"`
	MAC string `json:"mac"`
}

const (
	offerDeclineVersion  = 2
	maxOfferDeclineBytes = 2 << 10
)

func ownOfferDeclinesSetting(guildID string) string { return "chronlink.offer.declined." + guildID }

// ownOfferDeclines is this account's declines in the guild: the tag by
// commitment, kept to send again while the offer stands.
func (s *Service) ownOfferDeclines(guildID string) map[string]string {
	out := map[string]string{}
	if v, err := s.store.GetSetting(ownOfferDeclinesSetting(guildID)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

// sealDecline is the record for one decline, sealed to the owner's account,
// or nil when no advert of the owner's has reached this device yet.
func (s *Service) sealDecline(guildID, to, mac string) []byte {
	owner := s.effectiveOwner(guildID)
	ms := s.guildMemberSet(guildID)
	if owner == "" || ms == nil || len(ms.keys[owner]) != 32 {
		return nil
	}
	pub, ok := s.offerAdvert(ms.keys[owner])
	if !ok {
		return nil
	}
	body, _ := json.Marshal(offerDeclineBody{To: to, MAC: mac})
	env, err := mbxseal.Seal(pub, body)
	if err != nil {
		return nil
	}
	raw, _ := json.Marshal(offerDecline{V: offerDeclineVersion, Guild: guildID, Env: env})
	return raw
}

// ChronicleOfferDecline is No thanks: the offer leaves this device, and the
// owner's device, once it hears, takes it out of the register. Only the
// owner can read which offer was turned down.
func (s *Service) ChronicleOfferDecline(guildID, pid string) error {
	o, err := s.findMyOffer(guildID, pid)
	if err != nil {
		return err
	}
	mac := hex.EncodeToString(offerDeclineMAC(o.S, guildID, o.Offer.To))
	have := s.ownOfferDeclines(guildID)
	// Only those whose offer still stands are kept: the list stays as long
	// as the register's offers, at most.
	now := time.Now().Unix()
	keep := map[string]string{o.Offer.To: mac}
	v := s.guildLinkView(guildID)
	for _, off := range v.Reg.Offers {
		if m, ok := have[off.To]; ok && off.inForce(now) {
			keep[off.To] = m
		}
	}
	b, _ := json.Marshal(keep)
	if err := s.store.SetSetting(ownOfferDeclinesSetting(guildID), string(b)); err != nil {
		return err
	}
	if raw := s.sealDecline(guildID, o.Offer.To, mac); raw != nil {
		s.publishLinkRecord(guildID, "link_offer_decline", raw)
	}
	s.emitGuildUpdate()
	return nil
}

// resendOfferDeclines sends this account's declines again when an edition
// arrives that still carries their offers: the owner's device may have
// been away, or its advert not yet here, when they were first sent. Once
// per edition.
func (s *Service) resendOfferDeclines(guildID string) {
	have := s.ownOfferDeclines(guildID)
	if len(have) == 0 {
		return
	}
	v := s.guildLinkView(guildID)
	s.offers.mu.Lock()
	if s.offers.resent == nil {
		s.offers.resent = map[string]string{}
	}
	if s.offers.resent[guildID] == v.TableID {
		s.offers.mu.Unlock()
		return
	}
	s.offers.resent[guildID] = v.TableID
	s.offers.mu.Unlock()
	for _, off := range v.Reg.Offers {
		if mac, ok := have[off.To]; ok {
			if raw := s.sealDecline(guildID, off.To, mac); raw != nil {
				s.publishLinkRecord(guildID, "link_offer_decline", raw)
			}
		}
	}
}

// ingestOfferDecline is the owner's device checking a decline: it must open
// for his account, name an offer in force in his table that he made, and
// carry the tag only its addressee could make. Any other device, and any
// decline that does not check, drops it: nothing is stored or relayed.
func (s *Service) ingestOfferDecline(guildID string, raw []byte) bool {
	if s.id == nil || s.mbxKeys == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() || len(raw) == 0 || len(raw) > maxOfferDeclineBytes {
		return false
	}
	var d offerDecline
	if json.Unmarshal(raw, &d) != nil || d.V != offerDeclineVersion || d.Guild != guildID {
		return false
	}
	plain, err := s.mbxKeys.OpenV2(d.Env)
	if err != nil {
		return false
	}
	var b offerDeclineBody
	if json.Unmarshal(plain, &b) != nil || !hex64Re.MatchString(b.To) || !hex64Re.MatchString(b.MAC) {
		return false
	}
	_, member, ok := s.offerByTo(guildID, b.To, b.MAC)
	if !ok {
		return false
	}
	s.offers.mu.Lock()
	if s.offers.declines == nil {
		s.offers.declines = map[string]map[string]string{}
	}
	if s.offers.declines[guildID] == nil {
		s.offers.declines[guildID] = map[string]string{}
	}
	s.offers.declines[guildID][b.To] = member
	s.offers.mu.Unlock()
	s.kickCustodyJob(guildID, "offerdecline", s.takeDeclinedOffers)
	return true
}

// offerByTo finds the offer in force with commitment to that this account
// made, and checks mac under the secret made again for its addressee. It
// returns the pid and the addressee.
func (s *Service) offerByTo(guildID, to, mac string) (string, string, bool) {
	v := s.guildLinkView(guildID)
	k := s.personaKey(guildID)
	ms := s.guildMemberSet(guildID)
	if k == nil || ms == nil {
		return "", "", false
	}
	want, _ := hex.DecodeString(mac)
	now := time.Now().Unix()
	for pid, off := range v.Reg.Offers {
		if off.To != to || !off.inForce(now) {
			continue
		}
		for fpr, key := range ms.keys {
			sec := offerKeySecret(k, pid, key, off.At)
			if offerTo(guildID, pid, offerIDOf(sec), key) == to {
				return pid, fpr, hmac.Equal(offerDeclineMAC(sec, guildID, to), want)
			}
		}
	}
	return "", "", false
}

// takeDeclinedOffers takes the declined offers out of the register in one
// edition. The name goes back to its base; the owner may offer it again.
// An offer its addressee has also accepted is folded first and stays a
// link: the acceptance is the later word only if it is the one stored.
func (s *Service) takeDeclinedOffers(guildID string) {
	s.offers.mu.Lock()
	tos := s.offers.declines[guildID]
	delete(s.offers.declines, guildID)
	s.offers.mu.Unlock()
	if len(tos) == 0 || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	s.foldOffers(guildID)
	var gone []string
	who := map[string]string{}
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		doc := custodyDoc(t.Custody)
		gone = gone[:0]
		for i := range doc.Entries {
			e := &doc.Entries[i]
			if off, ok := parseOffer(e.Offer); ok {
				if member, declined := tos[off.To]; declined {
					e.Offer = nil
					gone = append(gone, e.Pid)
					who[e.Pid] = member
				}
			}
		}
		if len(gone) == 0 {
			return errNoEdition
		}
		t.Custody = doc.raw()
		return nil
	})
	if err != nil {
		if !errors.Is(err, errNoEdition) {
			log.Printf("link table: taking declined offers out: %v", err)
			// Kept for the next try: a decline is not sent twice.
			s.offers.mu.Lock()
			if s.offers.declines == nil {
				s.offers.declines = map[string]map[string]string{}
			}
			if s.offers.declines[guildID] == nil {
				s.offers.declines[guildID] = map[string]string{}
			}
			for to, member := range tos {
				s.offers.declines[guildID][to] = member
			}
			s.offers.mu.Unlock()
		}
		return
	}
	names := s.pidNames(guildID)
	for _, pid := range gone {
		s.noteOfferEnd(guildID, pid, offerEndDeclined, who[pid])
		s.logPersonaOp(guildID, opPersonaOffer, pid, names[pid])
	}
}

// ---- the owner's device folds an accepted offer ----

// foldOffers publishes, in one edition, a link for every stored consent
// that satisfies the offer in force on its name, and takes those offers out
// of the register in the same edition. The link carries hand evidence,
// basis word, which every build reads, with the v2 signature over the
// offer id beside it. No role is given.
func (s *Service) foldOffers(guildID string) {
	if s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	v := s.guildLinkView(guildID)
	type fold struct {
		c   linkClaim
		pid string
	}
	var folds []fold
	seen := map[string]bool{}
	for _, p := range s.pendingClaims(guildID) {
		c := p.Claim
		if c.Offer == "" || c.Chronicle != v.Chronicle {
			continue
		}
		author, pid := claimPersona(v, c)
		if author < 0 || seen[pid] || !v.offerAccepts(pid, c) || !s.madeOffer(guildID, v, pid, c) {
			continue
		}
		if s.linkRefusal(guildID, v, author, identity.FingerprintOf(c.Key)) != nil {
			continue
		}
		if l, ok := v.Links[author]; ok && !bytes.Equal(l.Key, c.Key) {
			continue // one offer, one holder: a name already linked is moved, not given
		}
		seen[pid] = true
		folds = append(folds, fold{c, pid})
	}
	if len(folds) == 0 {
		return
	}
	// Only an adopted map lends the entry its export facts (signingAuthorMap).
	amap := s.signingAuthorMap(guildID)
	var made []fold
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		made = made[:0]
		doc := custodyDoc(t.Custody)
		pids := t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
		now := time.Now().Unix()
		for _, f := range folds {
			i := doc.find(f.pid)
			if i < 0 {
				continue
			}
			off, ok := parseOffer(doc.Entries[i].Offer)
			if !ok || !off.inForce(now) || doc.Entries[i].Base == baseRetired || !offerSatisfied(guildID, f.pid, f.c.offerBytes(), f.c.Key, off) {
				continue
			}
			author := f.c.Author
			if pids[author] != f.pid {
				continue
			}
			taken := false
			for _, e := range t.Links {
				if e.Author == author && !bytes.Equal(e.Key, f.c.Key) {
					taken = true
				}
			}
			if taken {
				continue
			}
			ev := linkEvidence{
				Kind: evHand, ID: f.c.ID, Accept: f.c.Sig, DiscordTyped: f.c.Discord, At: f.c.At,
				Confirmed: now, ConfirmedBy: "owner", Basis: basisWord,
				Accept2: f.c.Sig2, Name: f.c.Name, Portrait: f.c.Portrait, Offer: f.c.Offer,
			}
			placed := false
			for j := range t.Links {
				e := &t.Links[j]
				if e.Author == author && bytes.Equal(e.Key, f.c.Key) {
					if len(e.Evidence) >= maxLinkEvidence {
						placed = true // nothing more to add; the offer is spent all the same
						break
					}
					e.Evidence = append(e.Evidence, ev)
					placed = true
				}
			}
			if !placed {
				e := linkEntry{Author: author, Key: f.c.Key, Evidence: []linkEvidence{ev}, Picture: s.ownerLinkPicture(guildID, amap, author)}
				if amap != nil {
					if ma, ok := amap.author(author); ok && ma.discordID() != "" {
						e.DiscordID = ma.discordID()
						if d, err := cleanDiscordName(ma.Name); err == nil {
							e.Discord = d
						}
					}
				}
				t.Links = append(t.Links, e)
			}
			doc.Entries[i].Offer = nil
			made = append(made, f)
		}
		if len(made) == 0 {
			return errNoEdition
		}
		t.Custody = doc.raw()
		return nil
	})
	if err != nil {
		if !errors.Is(err, errNoEdition) {
			log.Printf("link table: folding accepted offers: %v", err)
		}
		return
	}
	for _, f := range made {
		// A move's earlier holder is not put back over the name's new one.
		_ = s.setMoved(guildID, f.pid, nil)
		s.noteOfferEnd(guildID, f.pid, offerEndAccepted, identity.FingerprintOf(f.c.Key))
		s.logLinkOpPid(guildID, "link_add", identity.FingerprintOf(f.c.Key), f.c.Name, f.pid)
	}
}

// ---- what the owner's sheet says about an offer that ended ----

const (
	offerEndAccepted = "accepted"
	offerEndDeclined = "declined"
)

type offerEnd struct {
	How string `json:"how"`
	At  int64  `json:"at"`
	// Member is whom the offer was for: kept on the owner's device only.
	Member string `json:"member,omitempty"`
}

func offerEndsSetting(guildID string) string { return "chronlink.offer.ends." + guildID }

// noteOfferEnd records, on the owner's device, how the last offer on pid
// ended and whom it was for, for his sheet. Nothing of it leaves the
// device.
func (s *Service) noteOfferEnd(guildID, pid, how, member string) {
	ends := s.offerEnds(guildID)
	now := time.Now().Unix()
	for p, e := range ends {
		if now-e.At > maxOfferAge {
			delete(ends, p)
		}
	}
	ends[pid] = offerEnd{How: how, At: now, Member: member}
	if len(ends) > maxCustodyEntries {
		return
	}
	if b, err := json.Marshal(ends); err == nil {
		_ = s.store.SetSetting(offerEndsSetting(guildID), string(b))
	}
}

func (s *Service) offerEnds(guildID string) map[string]offerEnd {
	out := map[string]offerEnd{}
	if v, err := s.store.GetSetting(offerEndsSetting(guildID)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

// madeOffer: the offer c accepts on pid is one this account made, for c's
// key, at its time. An offer left in the register by a former owner is not
// this owner's decision, and his device folds nothing on it.
func (s *Service) madeOffer(guildID string, v linkView, pid string, c linkClaim) bool {
	off, ok := v.Reg.offer(pid)
	k := s.personaKey(guildID)
	if !ok || k == nil {
		return false
	}
	return hmac.Equal(offerIDOf(offerKeySecret(k, pid, c.Key, off.At)), c.offerBytes())
}
