package app

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Contact state between this account's own devices: a live push on every
// change and a paged catch-up on the hello stream, the way Hides travel
// (hide.go). Only a proven own device is sent anything or heard from. A page
// is bounded in bytes, and a hello that would be too large drops the page
// before anything else (marshalHello), so a tray full of requests from
// strangers can never crowd out the account's guild offers.

// contactSync is one page of contact records.
type contactSync struct {
	Links   []contactLinkRec           `json:"links,omitempty"`
	Reqs    []contactReqRec            `json:"reqs,omitempty"`
	Aliases map[string]contactAliasRec `json:"aliases,omitempty"`
	Next    int64                      `json:"next,omitempty"`
	More    bool                       `json:"more,omitempty"`
}

// contactPageBytes bounds a page's records.
const contactPageBytes = 24 << 10

// contactPageAfter collects the records changed after since, oldest change
// first, up to contactPageBytes. contactMu is held.
func (s *Service) contactPageAfter(since int64) *contactSync {
	b := s.contacts
	type item struct {
		at   int64
		link *contactLinkRec
		req  *contactReqRec
		fpr  string
		al   *contactAliasRec
	}
	var items []item
	for _, l := range b.Links {
		if l.At > since {
			items = append(items, item{at: l.At, link: l})
		}
	}
	for _, r := range b.Reqs {
		if r.At > since {
			items = append(items, item{at: r.At, req: r})
		}
	}
	for f, a := range b.Aliases {
		if a.At > since {
			items = append(items, item{at: a.At, fpr: f, al: a})
		}
	}
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at < items[j].at })
	page := &contactSync{}
	size := 0
	for i, it := range items {
		var n []byte
		switch {
		case it.link != nil:
			n, _ = json.Marshal(it.link)
		case it.req != nil:
			n, _ = json.Marshal(it.req)
		default:
			n, _ = json.Marshal(it.al)
		}
		if len(n) > contactPageBytes/2 {
			// Never sent: no record from intake comes near this, and one that
			// did must not hold the cursor back for everything after it.
			page.Next = it.at
			continue
		}
		if size+len(n) > contactPageBytes && i > 0 {
			page.More = true
			break
		}
		size += len(n)
		switch {
		case it.link != nil:
			page.Links = append(page.Links, *it.link)
		case it.req != nil:
			page.Reqs = append(page.Reqs, *it.req)
		default:
			if page.Aliases == nil {
				page.Aliases = map[string]contactAliasRec{}
			}
			page.Aliases[it.fpr] = *it.al
		}
		page.Next = it.at
	}
	return page
}

// contactReqFor is the catch-up cursor a hello to p carries, nil for anyone
// who is not a proven own device.
func (s *Service) contactReqFor(p peer.ID) *int64 {
	if !s.ownDevice(p) || s.revocationFor(p) != nil {
		return nil
	}
	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	if s.contacts == nil {
		return nil
	}
	c := s.contacts.cursor[p]
	return &c
}

// contactPageFor answers an own device's cursor with the next page.
func (s *Service) contactPageFor(from peer.ID, since *int64, out *helloFrame) {
	if since == nil || !s.ownDevice(from) || s.revocationFor(from) != nil {
		return
	}
	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	if s.contacts == nil {
		return
	}
	out.Contacts = s.contactPageAfter(*since)
}

// adoptOfferedContacts folds in a page from a proven own device and, when it
// answered our cursor, advances the cursor and asks for more.
func (s *Service) adoptOfferedContacts(from peer.ID, page *contactSync) {
	if page == nil || !s.ownDevice(from) || s.revocationFor(from) != nil {
		return
	}
	s.mergeContactPage(page)
	if page.Next > 0 {
		s.contactMu.Lock()
		advanced := page.Next > s.contacts.cursor[from]
		if advanced {
			s.contacts.cursor[from] = page.Next
		}
		s.contactMu.Unlock()
		if page.More && advanced {
			go s.sayOwn(from, helloFrame{Credential: s.myCredential, ContactReq: s.contactReqFor(from)})
		}
	}
}

// mergeContactPage applies records from an own device. Each record that
// changed ours gets a fresh change stamp, so it travels on to devices that
// have not seen it; one that changed nothing does not, so nothing echoes.
func (s *Service) mergeContactPage(page *contactSync) {
	now := time.Now()
	var lost []string
	changedAny := false
	s.contactMu.Lock()
	b := s.contacts
	if b == nil {
		s.contactMu.Unlock()
		return
	}
	for _, in := range page.Links {
		if in.ID == "" || len(in.Nodes) == 0 || len(in.Nodes) > contactMaxNodes || in.Code == "" {
			continue
		}
		in.LabelAt = capReadMark(in.LabelAt, now)
		in.Label = clip(in.Label, contactMaxLabel)
		mine := b.Links[in.ID]
		if mine == nil {
			if c, err := decodeContactCode(in.Code); err != nil || string(c.Account) != string(s.id.PublicKey()) {
				continue
			}
			if len(b.Links) >= 4*contactMaxLinks {
				continue
			}
			cp := in
			cp.At = b.stamp()
			b.Links[in.ID] = &cp
			changedAny = true
			continue
		}
		if mergeContactLink(mine, in) {
			mine.At = b.stamp()
			changedAny = true
		}
	}
	for _, in := range page.Reqs {
		if in.Nonce == "" || in.From == "" || in.State < contactPending || in.State > contactAccepted ||
			len(in.ReplyNodes) > contactMaxNodes {
			continue
		}
		validNodes := true
		for _, n := range in.ReplyNodes {
			validNodes = validNodes && validContactNode(n)
		}
		if !validNodes {
			continue
		}
		mine := b.Reqs[in.Nonce]
		if mine == nil {
			if len(b.Reqs) >= 4*contactTrayMax {
				continue
			}
			cp := in
			cp.Name = clip(cleanContactText(cp.Name), contactMaxName)
			cp.Note = clip(cleanContactText(cp.Note), contactMaxNote)
			cp.At = b.stamp()
			b.Reqs[in.Nonce] = &cp
			if _, ok := b.Seen[in.Nonce]; !ok {
				b.Seen[in.Nonce] = now.UnixMilli()
			}
			changedAny = true
			continue
		}
		changed, lostDM := mergeContactReq(mine, in)
		if changed {
			mine.At = b.stamp()
			changedAny = true
		}
		if lostDM != "" {
			lost = append(lost, lostDM+"\x00"+mine.From)
		}
	}
	for f, in := range page.Aliases {
		in.Set = capReadMark(in.Set, now)
		in.Alias = clip(in.Alias, contactMaxAlias)
		mine := b.Aliases[f]
		if mine == nil && len(b.Aliases) >= contactMaxAliases {
			continue
		}
		if mine == nil || in.Set > mine.Set {
			b.Aliases[f] = &contactAliasRec{Alias: in.Alias, Set: in.Set, At: b.stamp()}
			changedAny = true
		}
	}
	if changedAny {
		s.persistContactsLocked()
	}
	s.contactMu.Unlock()
	// Two devices accepted one request at once: the losing DM, still empty
	// here, goes.
	for _, l := range lost {
		dm, from := splitNul(l)
		s.dropLosingContactDM(dm, from)
	}
	if changedAny {
		s.pushContactChanges()
		s.emitGuildUpdate()
	}
}

func splitNul(s string) (string, string) {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return s[:i], s[i+1:]
		}
	}
	return s, ""
}

// dropLosingContactDM deletes a conversation this device opened for an
// accepted request when another device's accept won, as long as nobody but
// us is in it.
func (s *Service) dropLosingContactDM(dm, from string) {
	s.mu.RLock()
	g, held := s.guilds[dm]
	var groupID []byte
	kind := ""
	if held {
		groupID, kind = g.GroupID, g.Kind
	}
	s.mu.RUnlock()
	if !held || kind != "dm" || s.IsNotesGroup(dm) {
		return
	}
	if others, ok := s.dmOtherAccounts(groupID); !ok || len(others) > 0 {
		return
	}
	_ = s.deleteGuildLocal(dm)
	s.dmInviteMu.Lock()
	delete(s.pendingDMInvites, dm)
	s.dmInviteMu.Unlock()
	s.mu.Lock()
	delete(s.dmPeers, dm)
	s.mu.Unlock()
	s.persistDMState()
}

// pushContactChanges sends each connected own device what changed since its
// cursor last moved, in pages, over the hello stream.
func (s *Service) pushContactChanges() {
	if s.host == nil {
		return
	}
	for _, p := range s.host.Peers() {
		if !s.ownDevice(p) || s.revocationFor(p) != nil {
			continue
		}
		s.contactMu.Lock()
		since := s.contacts.pushed[p]
		page := s.contactPageAfter(since)
		if page != nil {
			s.contacts.pushed[p] = page.Next
		}
		s.contactMu.Unlock()
		if page == nil {
			continue
		}
		// A push does not move the receiver's cursor: it may not start
		// where that cursor stands.
		page.More, page.Next = false, 0
		go s.sayOwn(p, helloFrame{Credential: s.myCredential, Contacts: page})
	}
}

// runContactLoop drains the account's contact links and the answers to its
// sent requests: once shortly after start, then on the links' own cadence
// while the app is on screen, and at once whenever it comes back on screen.
// A backgrounded phone does not drain at all (no push wakes for link boxes).
func (s *Service) runContactLoop() {
	select {
	case <-s.ctx.Done():
		return
	case <-time.After(5 * time.Second):
	}
	force := true
	for {
		if force || !s.backgrounded() {
			s.SweepContacts(force)
		}
		force = false
		select {
		case <-s.ctx.Done():
			return
		case <-s.bgWakeCh():
			force = true
		case <-time.After(contactSweepTick):
		}
	}
}

// SweepContacts runs one contact sweep now; force drains every live box
// whatever its cadence says.
func (s *Service) SweepContacts(force bool) {
	s.contactMu.Lock()
	if s.contacts != nil {
		s.gcContactsLocked(time.Now())
	}
	s.contactMu.Unlock()
	s.sweepContactLinks(force)
	s.sweepContactRequests(force)
}
