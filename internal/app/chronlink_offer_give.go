package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
)

// The owner's acts on offers (docs/MIGRATION-DISCORD.md 2.19, step 4).
//
//   - Give to… a member: an offer sealed to the member's mailbox advert.
//     With no advert yet, the offer waits on this device and is placed when
//     one arrives; the owner's sheet says so.
//   - Give to… someone not here: the name is held, so nobody else can ask
//     for it, and a personal invite is minted for it that confers no role.
//     The link waits for the four digits the person reads back to him.
//   - Take back: the offer leaves the register (and a waiting one this
//     device), and an invite out for the name is cancelled.
//   - Move to another account: one edition takes the link off its holder and
//     offers the name to the new account. The old entry is kept on this
//     device, so Take back then Restore returns the earlier link as it was.
//
// None of these gives or takes a role. Roles at confirmation are a later
// step of the slice; until then the owner gives them the ordinary way.

var (
	errOfferLinked   = errors.New("app: that name is already linked; use Move to another account")
	errOfferRetired  = errors.New("app: that name is closed for good")
	errOfferFull     = fmt.Errorf("app: %d offers are already out, the most there can be at once; take one back first", maxCustodyOffers)
	errOfferNoID     = errors.New("app: that name has no id yet, so it cannot be given. Locate the export this archive was made from first")
	errOfferSelf     = errors.New("app: you cannot give a name to yourself; This is me links your own")
	errOfferNoMember = errors.New("app: that account is not in this guild")
	errOfferOut      = errors.New("app: that name already has an offer or a personal link out; take back the offer, or cancel the link on its sheet, first")
	errOfferNoAdvert = errors.New("app: that account's devices have not said yet how to seal to them; give it once their profile has reached this device")
)

// offerAdvert is the mailbox keys of an advert signed by key, from the
// adverts this device has pinned. Every device of an account derives the
// same keys, so any one of its adverts will do.
func (s *Service) offerAdvert(key []byte) (mbxseal.Public, bool) {
	s.mbxPinMu.RLock()
	defer s.mbxPinMu.RUnlock()
	for _, a := range s.mbxPins {
		if bytes.Equal(a.Account, key) && len(a.Pub.KEM) > 0 {
			return mbxseal.Public{X25519: a.Pub.X25519, KEM: append([]byte(nil), a.Pub.KEM...)}, true
		}
	}
	return mbxseal.Public{}, false
}

// OfferGiveResult says what Give to… did: offered, or waiting for the
// member's advert.
type OfferGiveResult struct {
	State string `json:"state"`
}

const (
	offerStateOffered = "offered"
	offerStateWaiting = "waiting"
)

// giveTarget checks a Give to… or a Move and returns the member's key.
func (s *Service) giveTarget(guildID string, v linkView, author int, member string) ([]byte, error) {
	if member == s.id.Fingerprint() {
		return nil, errOfferSelf
	}
	ms := s.guildMemberSet(guildID)
	if ms == nil || !ms.fprs[member] || len(ms.keys[member]) != 32 {
		return nil, errOfferNoMember
	}
	if err := s.linkRefusal(guildID, v, author, member); err != nil {
		return nil, err
	}
	return append([]byte(nil), ms.keys[member]...), nil
}

// ChronicleOfferGive is Give to… a member of the guild.
func (s *Service) ChronicleOfferGive(guildID string, author int, member string) (OfferGiveResult, error) {
	if err := s.requireOwner(guildID); err != nil {
		return OfferGiveResult{}, err
	}
	s.ensureLinkIDs(guildID)
	v := s.guildLinkView(guildID)
	pid := v.pid(author)
	if author < 0 || author >= len(v.Authors) {
		return OfferGiveResult{}, fmt.Errorf("app: no such name")
	}
	if m, _, ok := s.linkChronicle(guildID); ok && deletedHeld(v, m, author) {
		return OfferGiveResult{}, errClaimDeleted
	}
	if pid == "" {
		return OfferGiveResult{}, errOfferNoID
	}
	if _, linked := v.Links[author]; linked {
		return OfferGiveResult{}, errOfferLinked
	}
	// One offer, one holder: an offer out, waiting, or an invite out for
	// the name is taken back first, never replaced unseen.
	if _, _, _, offer := v.Reg.state(pid); offer {
		return OfferGiveResult{}, errOfferOut
	}
	if _, waiting := s.waitingGives(guildID)[pid]; waiting {
		return OfferGiveResult{}, errOfferOut
	}
	if s.nameInviteOut(guildID, author) {
		return OfferGiveResult{}, errOfferOut
	}
	key, err := s.giveTarget(guildID, v, author, member)
	if err != nil {
		return OfferGiveResult{}, err
	}
	pub, ok := s.offerAdvert(key)
	if !ok {
		if err := s.noteWaitingGive(guildID, pid, member); err != nil {
			return OfferGiveResult{}, err
		}
		return OfferGiveResult{State: offerStateWaiting}, nil
	}
	if err := s.placeOffer(guildID, pid, key, pub, nil); err != nil {
		return OfferGiveResult{}, err
	}
	s.dropWaitingGive(guildID, pid)
	return OfferGiveResult{State: offerStateOffered}, nil
}

// placeOffer publishes an edition with an offer of pid to key, replacing
// any offer on it. drop, when set, is the author whose link entry leaves in
// the same edition (a Move), and is returned as it was.
func (s *Service) placeOffer(guildID, pid string, key []byte, pub mbxseal.Public, move *moveSpec) error {
	k := s.personaKey(guildID)
	if k == nil {
		return errors.New("app: no persona key")
	}
	at := time.Now().Unix()
	sec := offerKeySecret(k, pid, key, at)
	o := offerIDOf(sec)
	seal, err := sealOffer(pub, sec)
	if err != nil {
		return err
	}
	off := custodyOffer{To: offerTo(guildID, pid, o, key), Seal: seal, At: at, Via: offerViaMember}
	name := ""
	err = s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		pids := t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
		author := -1
		for a, p := range pids {
			if p == pid {
				author = a
			}
		}
		if author < 0 {
			return errOfferNoID
		}
		name = m.Authors[author].Name
		if move != nil {
			kept := t.Links[:0:0]
			found := false
			for _, e := range t.Links {
				if e.Author == author {
					if bytes.Equal(e.Key, key) {
						return errors.New("app: that account already holds this name")
					}
					move.entry, found = e, true
					// Kept before the edition goes out, so a crash after it
					// cannot lose the earlier link.
					if err := s.setMoved(guildID, pid, &e); err != nil {
						return err
					}
					continue
				}
				kept = append(kept, e)
			}
			if !found {
				return errors.New("app: that name is not linked any more")
			}
			t.Links = kept
		} else {
			for _, e := range t.Links {
				if e.Author == author {
					return errOfferLinked
				}
			}
		}
		doc := custodyDoc(t.Custody)
		pruneOffers(&doc, at)
		i := doc.find(pid)
		if i >= 0 && doc.Entries[i].Base == baseRetired {
			return errOfferRetired
		}
		had := i >= 0 && doc.Entries[i].hasOffer()
		if !had && countOffers(doc) >= maxCustodyOffers {
			return errOfferFull
		}
		if i < 0 {
			base, _ := doc.baseOf(pid)
			if err := doc.set(pid, base, "", at); err != nil {
				return err
			}
			i = doc.find(pid)
		}
		doc.Entries[i].Offer = off.raw()
		t.Custody = doc.raw()
		return nil
	})
	if err != nil {
		return err
	}
	if move != nil {
		s.logLinkOpPid(guildID, "link_remove", identity.FingerprintOf(move.entry.Key), name, pid)
	}
	s.logPersonaOp(guildID, opPersonaOffer, pid, name)
	return nil
}

type moveSpec struct{ entry linkEntry }

// pruneOffers takes offers no longer in force out of the document.
func pruneOffers(doc *linkCustody, now int64) {
	for i := range doc.Entries {
		if off, ok := parseOffer(doc.Entries[i].Offer); ok && !off.inForce(now) {
			doc.Entries[i].Offer = nil
		}
	}
}

func countOffers(doc linkCustody) int {
	n := 0
	for _, e := range doc.Entries {
		if e.hasOffer() {
			n++
		}
	}
	return n
}

// ChronicleOfferTakeBack takes back the offer on a name: the one in the
// register, one waiting on this device, and an invite out for it.
func (s *Service) ChronicleOfferTakeBack(guildID string, author int) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	v := s.guildLinkView(guildID)
	pid := v.pid(author)
	if pid == "" {
		return errOfferNoID
	}
	waiting := s.dropWaitingGive(guildID, pid)
	invite := s.cancelGiveInvites(guildID, author)
	name := ""
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		doc := custodyDoc(t.Custody)
		i := doc.find(pid)
		if i < 0 || !doc.Entries[i].hasOffer() {
			return errNoEdition
		}
		doc.Entries[i].Offer = nil
		t.Custody = doc.raw()
		if a := v.pidAuthor(pid); a >= 0 && a < len(m.Authors) {
			name = m.Authors[a].Name
		}
		return nil
	})
	if errors.Is(err, errNoEdition) {
		if waiting || invite {
			return nil
		}
		return errors.New("app: there is no offer on that name")
	}
	if err != nil {
		return err
	}
	s.logPersonaOp(guildID, opPersonaOffer, pid, name)
	return nil
}

// ChronicleOfferMove is Move to another account: in one edition the link
// leaves its holder and the name is offered to member. The holder's entry
// is kept on this device for Restore. Roles are not touched.
func (s *Service) ChronicleOfferMove(guildID string, author int, member string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	v := s.guildLinkView(guildID)
	pid := v.pid(author)
	if pid == "" {
		return errOfferNoID
	}
	if _, linked := v.Links[author]; !linked {
		return errors.New("app: that name is not linked; use Give to…")
	}
	key, err := s.giveTarget(guildID, v, author, member)
	if err != nil {
		return err
	}
	pub, ok := s.offerAdvert(key)
	if !ok {
		return errOfferNoAdvert
	}
	if _, waiting := s.waitingGives(guildID)[pid]; waiting {
		return errOfferOut
	}
	return s.placeOffer(guildID, pid, key, pub, &moveSpec{})
}

func movedSetting(guildID string) string { return "chronlink.offer.moved." + guildID }

// movedEntry is an entry a Move took off, and when.
type movedEntry struct {
	Entry linkEntry `json:"entry"`
	At    int64     `json:"at"`
}

// moved is every entry a Move took off in the last 90 days, by pid, kept
// for Restore. Older ones are no longer offered.
func (s *Service) moved(guildID string) map[string]movedEntry {
	out := map[string]movedEntry{}
	if v, err := s.store.GetSetting(movedSetting(guildID)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	now := time.Now().Unix()
	for p, e := range out {
		if now-e.At > maxOfferAge {
			delete(out, p)
		}
	}
	return out
}

// setMoved keeps e for pid, or forgets it when e is nil.
func (s *Service) setMoved(guildID, pid string, e *linkEntry) error {
	s.offers.mu.Lock()
	defer s.offers.mu.Unlock()
	m := s.moved(guildID)
	if e == nil {
		delete(m, pid)
	} else {
		if _, ok := m[pid]; !ok && len(m) >= maxCustodyEntries {
			return errors.New("app: too many moved links kept")
		}
		m[pid] = movedEntry{Entry: *e, At: time.Now().Unix()}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.store.SetSetting(movedSetting(guildID), string(b))
}

// ChronicleOfferRestore puts back the link a Move took off, once the offer
// it made is taken back (or ended) and nobody holds the name. The entry is
// the one the edition before the move carried, with the earlier holder's
// own signatures; every client checks it again as it would any entry.
func (s *Service) ChronicleOfferRestore(guildID string, author int) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	v := s.guildLinkView(guildID)
	pid := v.pid(author)
	me, ok := s.moved(guildID)[pid]
	if pid == "" || !ok {
		return errors.New("app: there is no earlier link of that name to restore")
	}
	e := me.Entry
	if b, _, _, offer := v.Reg.state(pid); offer || b == baseRetired {
		return errors.New("app: take back the offer on that name first")
	}
	// The earlier holder must still be someone the name may be drawn as.
	holder := identity.FingerprintOf(e.Key)
	if !s.linkSeated(guildID, holder) {
		return errors.New("app: the earlier holder is not in the guild any more")
	}
	if err := s.linkRefusal(guildID, v, author, holder); err != nil {
		return err
	}
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		doc := custodyDoc(t.Custody)
		if i := doc.find(pid); i >= 0 {
			if doc.Entries[i].Base == baseRetired {
				return errOfferRetired
			}
			if off, ok := parseOffer(doc.Entries[i].Offer); ok && off.inForce(time.Now().Unix()) {
				return errors.New("app: take back the offer on that name first")
			}
		}
		pids := t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
		if pids[e.Author] != pid {
			return errors.New("app: the archive has changed since the move; the earlier link cannot be put back as it was")
		}
		for _, x := range t.Links {
			if x.Author == e.Author {
				return errors.New("app: that name is linked again; unlink it first")
			}
		}
		t.Links = append(t.Links, e)
		return nil
	})
	if err != nil {
		return err
	}
	_ = s.setMoved(guildID, pid, nil)
	if a := s.guildLinkView(guildID).Authors; author < len(a) {
		s.logLinkOpPid(guildID, "link_add", identity.FingerprintOf(e.Key), a[author].Name, pid)
	}
	return nil
}

// ---- Give to… someone not here ----

// ChronicleOfferInvite is Give to… someone not here: the name is held, so
// nobody else may ask for it, and a personal invite is minted for it to
// send by hand. The link waits for the four digits the person reads back
// (InvitesConfirmCode): a forwarded invite carries no name without them.
// It confers no role.
func (s *Service) ChronicleOfferInvite(guildID string, author int) (InviteHandLine, error) {
	if err := s.requireOwner(guildID); err != nil {
		return InviteHandLine{}, err
	}
	s.purgeInvites(guildID)
	// Giving by invite is his act; it adopts a found map, so the name has
	// its id to hold (chronlink_autolocate.go).
	if err := s.adoptFoundMap(guildID, true); err != nil {
		return InviteHandLine{}, err
	}
	s.ensureLinkIDs(guildID)
	v := s.guildLinkView(guildID)
	amap, _ := s.loadAuthorMap(guildID)
	id, why := s.handInvitable(v, amap, author)
	if why != "" {
		return InviteHandLine{}, inviteRefused{why}
	}
	if s.liveInviteUsers(guildID)[id] {
		return InviteHandLine{}, errors.New("app: that name already has a personal link out; cancel the link on its sheet first")
	}
	if _, waiting := s.waitingGives(guildID)[v.pid(author)]; waiting {
		return InviteHandLine{}, errOfferOut
	}
	// What would make the mint fail is checked before the hold, which
	// declines the requests waiting on the name and cannot give them back.
	if ic, err := s.pinvGuildInvite(guildID); err != nil {
		return InviteHandLine{}, err
	} else if ic.OwnerID != s.pinvHost().String() {
		return InviteHandLine{}, errors.New("app: this device is not the one that would host the invite")
	}
	{
		e, _ := amap.author(author)
		if _, err := cleanDiscordName(e.Name); err != nil {
			return InviteHandLine{}, err
		}
	}
	// Held first, so nobody else can ask for it while the link is out.
	pid := v.pid(author)
	if pid == "" {
		return InviteHandLine{}, errOfferNoID
	}
	held := false
	if b, _, _, _ := v.stateOf(author, pid); b == baseOpen {
		if err := s.ChronicleCustodyHold(guildID, []int{author}); err != nil {
			return InviteHandLine{}, err
		}
		held = true
	}
	line, err := s.mintOne(guildID, InviteMintSpec{DiscordUser: id, Delivery: pinvDeliveryHand, NoRoles: true}, 0, "", "")
	if err != nil {
		// No link went out: the hold made for it is undone, so a failed
		// Give does not leave the name closed to members.
		if held {
			if rerr := s.custodySetBase(guildID, []int{author}, baseOpen); rerr != nil {
				log.Printf("give by invite: releasing %d after a failed mint: %v", author, rerr)
			}
		}
		return InviteHandLine{}, err
	}
	return InviteHandLine{Author: author, Name: line.Display, IID: line.IID, URL: line.URL, Expires: line.Expires}, nil
}

// cancelGiveInvites cancels an invite still out that Give to… minted for
// the author, and reports whether there was one.
func (s *Service) cancelGiveInvites(guildID string, author int) bool {
	amap, _ := s.loadAuthorMap(guildID)
	e, ok := amap.author(author)
	if !ok || e.Key == "" {
		return false
	}
	did := false
	for _, r := range s.pinvRows(guildID) {
		if r.AuthorKey != e.Key || !r.NoRoles || r.State != pinvIssued {
			continue
		}
		if _, err := s.pinvUpdate(r.IID, func(r *pinvRow) error {
			if r.State == pinvIssued {
				r.State = pinvRevoked
			}
			return nil
		}); err == nil {
			did = true
		}
	}
	return did
}

// ---- offers waiting for an advert ----

type waitingGive struct {
	Member string `json:"member"`
	At     int64  `json:"at"`
}

func waitingGivesSetting(guildID string) string { return "chronlink.offer.waiting." + guildID }

func (s *Service) waitingGives(guildID string) map[string]waitingGive {
	out := map[string]waitingGive{}
	if v, err := s.store.GetSetting(waitingGivesSetting(guildID)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

func (s *Service) saveWaitingGives(guildID string, w map[string]waitingGive) error {
	b, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return s.store.SetSetting(waitingGivesSetting(guildID), string(b))
}

func (s *Service) noteWaitingGive(guildID, pid, member string) error {
	s.offers.mu.Lock()
	defer s.offers.mu.Unlock()
	w := s.waitingGives(guildID)
	if _, ok := w[pid]; !ok && len(w) >= maxCustodyOffers {
		return errOfferFull
	}
	w[pid] = waitingGive{Member: member, At: time.Now().Unix()}
	return s.saveWaitingGives(guildID, w)
}

func (s *Service) dropWaitingGive(guildID, pid string) bool {
	s.offers.mu.Lock()
	defer s.offers.mu.Unlock()
	w := s.waitingGives(guildID)
	if _, ok := w[pid]; !ok {
		return false
	}
	delete(w, pid)
	_ = s.saveWaitingGives(guildID, w)
	return true
}

// placeWaitingGives places every waiting offer whose member's advert this
// device now holds. Run when adverts are learned. A waiting offer whose
// name became linked, or whose member left, is dropped.
func (s *Service) placeWaitingGives(guildID string) {
	if s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	for pid, g := range s.waitingGives(guildID) {
		v := s.guildLinkView(guildID)
		author := v.pidAuthor(pid)
		// Gone stale, or another offer stands on the name: dropped.
		if _, _, _, offer := v.Reg.state(pid); offer || time.Now().Unix()-g.At > maxOfferAge || author < 0 {
			s.dropWaitingGive(guildID, pid)
			continue
		}
		if _, linked := v.Links[author]; linked {
			s.dropWaitingGive(guildID, pid)
			continue
		}
		key, err := s.giveTarget(guildID, v, author, g.Member)
		if err != nil {
			s.dropWaitingGive(guildID, pid)
			continue
		}
		pub, ok := s.offerAdvert(key)
		if !ok {
			continue
		}
		if err := s.placeOffer(guildID, pid, key, pub, nil); err != nil {
			log.Printf("link table: placing a waiting offer: %v", err)
			continue
		}
		s.dropWaitingGive(guildID, pid)
	}
}

// offersAwaitAdvert is called when an account's adverts are learned: each
// guild with an offer waiting for it is looked at.
func (s *Service) offersAwaitAdvert(account string) {
	s.mu.RLock()
	var guilds []string
	for id := range s.guilds {
		guilds = append(guilds, id)
	}
	s.mu.RUnlock()
	me := s.id.Fingerprint()
	for _, g := range guilds {
		if s.effectiveOwner(g) != me {
			continue
		}
		for _, w := range s.waitingGives(g) {
			if w.Member == account {
				s.kickCustodyJob(g, "offerwait", s.placeWaitingGives)
				break
			}
		}
	}
}

// ---- the owner's sheet ----

// OwnerOfferView is one name's offer as the owner's sheet shows it: to
// whom and since when, or waiting for the member's keys, or how the last
// one ended; and whether a moved link can be put back.
type OwnerOfferView struct {
	Author  int    `json:"author"`
	Pid     string `json:"pid"`
	Name    string `json:"name"`
	Member  string `json:"member,omitempty"`
	State   string `json:"state"`
	Since   int64  `json:"since,omitempty"`
	Expires int64  `json:"expires,omitempty"`
	// Restorable: a Move took a link off this name and it can be put back.
	Restorable bool `json:"restorable,omitempty"`
}

// ChronicleOwnerOffers lists, for the owner, every name with an offer in
// force or waiting, every name whose last offer ended, and every name a
// Move can be undone on. The addressee of an offer in force is found by
// making its commitment again for each member: the table never names him.
func (s *Service) ChronicleOwnerOffers(guildID string) ([]OwnerOfferView, error) {
	out := []OwnerOfferView{}
	if err := s.requireOwner(guildID); err != nil {
		return out, err
	}
	v := s.guildLinkView(guildID)
	k := s.personaKey(guildID)
	ms := s.guildMemberSet(guildID)
	now := time.Now().Unix()
	name := func(a int) string {
		if a >= 0 && a < len(v.Authors) {
			return v.Authors[a].Name
		}
		return ""
	}
	seen := map[string]bool{}
	for pid, off := range v.Reg.Offers {
		if !off.inForce(now) {
			continue
		}
		a := v.pidAuthor(pid)
		ov := OwnerOfferView{Author: a, Pid: pid, Name: name(a), State: offerStateOffered, Since: off.At, Expires: off.At + maxOfferAge}
		if k != nil && ms != nil {
			for fpr, key := range ms.keys {
				if offerTo(guildID, pid, offerIDOf(offerKeySecret(k, pid, key, off.At)), key) == off.To {
					ov.Member = fpr
					break
				}
			}
		}
		seen[pid] = true
		out = append(out, ov)
	}
	for pid, w := range s.waitingGives(guildID) {
		if seen[pid] || now-w.At > maxOfferAge {
			continue
		}
		a := v.pidAuthor(pid)
		seen[pid] = true
		out = append(out, OwnerOfferView{Author: a, Pid: pid, Name: name(a), Member: w.Member, State: offerStateWaiting, Since: w.At})
	}
	for pid, e := range s.offerEnds(guildID) {
		if seen[pid] || now-e.At > maxOfferAge {
			continue
		}
		a := v.pidAuthor(pid)
		seen[pid] = true
		out = append(out, OwnerOfferView{Author: a, Pid: pid, Name: name(a), Member: e.Member, State: e.How, Since: e.At})
	}
	moved := s.moved(guildID)
	for pid := range moved {
		a := v.pidAuthor(pid)
		if a < 0 {
			continue
		}
		if _, linked := v.Links[a]; linked {
			continue
		}
		restorable := !seen[pid] || func() bool { _, _, _, offer := v.Reg.state(pid); return !offer }()
		for i := range out {
			if out[i].Pid == pid {
				out[i].Restorable = restorable
				restorable = false
			}
		}
		if restorable {
			out = append(out, OwnerOfferView{Author: a, Pid: pid, Name: name(a), State: "moved", Restorable: true})
		}
	}
	return out, nil
}

// nameInviteOut: a personal invite for the author's export account is out
// or redeemed and standing.
func (s *Service) nameInviteOut(guildID string, author int) bool {
	amap, _ := s.loadAuthorMap(guildID)
	e, ok := amap.author(author)
	if !ok || e.discordID() == "" {
		return false
	}
	return s.liveInviteUsers(guildID)[e.discordID()]
}
