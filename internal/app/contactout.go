package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/identity"
)

// The requester's side of a contact link: what opening one shows, sending the
// request, and taking the answer (docs/CONTACT-LINKS.md). Opening a link
// costs nothing on the network; only Send reaches a rendezvous.

// ContactPreview is what opening a contact link shows, before anything is
// sent.
type ContactPreview struct {
	Fingerprint string   `json:"fingerprint"`
	Hint        string   `json:"hint,omitempty"`  // their own name for themselves, unverified
	Alias       string   `json:"alias,omitempty"` // our name for them, if we gave one
	Known       string   `json:"known,omitempty"` // the name we already know them by
	Hosts       []string `json:"hosts"`
	// KnownHost: one of the link's rendezvous is one this device already
	// uses, so sending tells no new party our address.
	KnownHost bool `json:"knownHost"`
	Self      bool `json:"self,omitempty"`
	// Contact: we already have a conversation with them.
	Contact bool   `json:"contact,omitempty"`
	DM      string `json:"dm,omitempty"`
	// Sent: a request to them is already waiting.
	Sent bool `json:"sent,omitempty"`
}

// PreviewContactLink checks a contact link and says what it is. It makes no
// network call.
func (s *Service) PreviewContactLink(text string) (ContactPreview, error) {
	c, err := decodeContactCode(ContactCodeIn(text))
	if err != nil {
		return ContactPreview{}, err
	}
	fpr := identity.FingerprintOf(c.Account)
	p := ContactPreview{Fingerprint: fpr, Hint: c.Hint, Self: fpr == s.id.Fingerprint()}
	nodes, known := s.contactDialNodes(c.Nodes)
	p.KnownHost = known
	for _, n := range nodes {
		p.Hosts = append(p.Hosts, nodeHost(n))
	}
	p.Alias = s.ContactAliases()[fpr]
	p.Known = s.ProfileName(fpr)
	if g := s.findPeerDM(fpr); g != nil {
		p.Contact, p.DM = true, g.ID
	}
	s.contactMu.Lock()
	for _, o := range s.contacts.Out {
		if o.Owner == fpr && !o.Joined {
			p.Sent = true
		}
	}
	s.contactMu.Unlock()
	return p, nil
}

// contactDialNodes is where a link's rendezvous are dialled: a node whose
// peer id is one of ours is dialled at our own configured address, never the
// one the link gives, so a link cannot borrow a known node's id to look
// familiar while sending us elsewhere. known: at least one of them is ours.
func (s *Service) contactDialNodes(nodes []string) (out []string, known bool) {
	mine := map[string]string{}
	for _, pi := range s.bootstrapPeers() {
		// The first of our addresses for it that the throwaway host can use:
		// public, by name or by IP, and not /dnsaddr.
		for _, a := range pi.Addrs {
			full := a.String() + "/p2p/" + pi.ID.String()
			if contactAddrLooksUsable(a) {
				mine[pi.ID.String()] = full
				break
			}
		}
	}
	for _, n := range nodes {
		ai, err := peer.AddrInfoFromString(n)
		if err != nil {
			continue
		}
		if own, ok := mine[ai.ID.String()]; ok {
			out, known = append(out, own), true
			continue
		}
		out = append(out, n)
	}
	return out, known
}

// contactAddrLooksUsable: a public IP literal, or a DNS name (checked when
// dialled), never /dnsaddr. No lookup: the preview makes no network call.
func contactAddrLooksUsable(a ma.Multiaddr) bool {
	ok := false
	ma.ForEach(a, func(c ma.Component) bool {
		switch c.Protocol().Code {
		case ma.P_DNS, ma.P_DNS4, ma.P_DNS6:
			ok = true
		case ma.P_IP4, ma.P_IP6:
			ip, err := netip.ParseAddr(c.Value())
			ok = err == nil && (contactNodesAnyAddr.Load() || contactPublicIP(ip))
		default:
			return true
		}
		return false
	})
	return ok
}

// nodeHost is the host part of a multiaddr, for showing.
func nodeHost(addr string) string {
	parts := strings.Split(strings.TrimPrefix(addr, "/"), "/")
	if len(parts) >= 2 {
		return parts[1]
	}
	return addr
}

// SendContactRequest sends a request on a contact link. note is plain text
// for the owner to read before deciding. The request is deposited at the
// link's rendezvous from a throwaway key, and deposited again every few
// hours until it is answered or two weeks pass. It reports whether a
// rendezvous has it already; if none could be reached it keeps trying.
func (s *Service) SendContactRequest(text, note string) (delivered bool, err error) {
	c, err := decodeContactCode(ContactCodeIn(text))
	if err != nil {
		return false, err
	}
	owner := identity.FingerprintOf(c.Account)
	if owner == s.id.Fingerprint() {
		return false, fmt.Errorf("app: that is your own contact link")
	}
	if s.IsBlocked(owner) {
		return false, fmt.Errorf("app: you have blocked them — unblock them first")
	}
	note = clip(cleanContactText(strings.TrimSpace(note)), contactMaxNote)
	dialNodes, _ := s.contactDialNodes(c.Nodes)
	if len(dialNodes) == 0 {
		return false, errBadContactCode
	}
	now := time.Now()
	s.contactMu.Lock()
	open := 0
	for _, o := range s.contacts.Out {
		if o.Joined {
			continue
		}
		open++
		if o.Owner == owner && now.UnixMilli()-o.Sent < contactOutEvery.Milliseconds() {
			s.contactMu.Unlock()
			return false, fmt.Errorf("app: your request to them is already on its way")
		}
	}
	s.contactMu.Unlock()
	if open >= contactOutMax {
		return false, fmt.Errorf("app: you have %d requests waiting; wait for some answers first", contactOutMax)
	}
	replyNodes := s.contactNodesForLink()
	if len(replyNodes) == 0 {
		return false, fmt.Errorf("app: sending a request needs a rendezvous of your own for the answer; set one in Settings › Connection")
	}
	nonce := make([]byte, contactIDLen)
	if _, err := rand.Read(nonce); err != nil {
		return false, err
	}
	reply, err := deriveContactKeys(s.id.Seed(), contactReplyLabel, nonce)
	if err != nil {
		return false, err
	}
	// Open the box the answer will come to before anyone can answer.
	var replyAt []string
	for _, n := range replyNodes {
		if s.contactRegister(n, reply.Identity) == nil {
			replyAt = append(replyAt, n)
		}
	}
	if len(replyAt) == 0 {
		return false, fmt.Errorf("app: could not reach your rendezvous for the answer")
	}
	body, err := json.Marshal(contactRequest{
		Link: c.LinkID, Owner: c.Account, From: s.id.PublicKey(),
		Name: clip(s.DisplayName(), contactMaxName), Note: note, Nonce: nonce, At: now.UnixMilli(),
		ReplyTag: reply.Tag(), ReplyKey: reply.Seal.PublicKey().Bytes(), ReplyNodes: replyAt,
	})
	if err != nil {
		return false, err
	}
	signed, err := json.Marshal(contactEnvelope{K: "creq", R: body,
		S: ed25519.Sign(s.id.PrivateKey(), contactSigned(contactRequestLabel, body))})
	if err != nil {
		return false, err
	}
	o := &contactOut{
		Nonce: hex.EncodeToString(nonce), Owner: owner, OwnerKey: c.Account, Hint: c.Hint,
		Tag: c.Tag, Seal: c.Seal, Nodes: dialNodes, ReplyNodes: replyAt, Signed: signed, Sent: now.UnixMilli(),
	}
	delivered = s.depositContactRequest(o)
	s.contactMu.Lock()
	s.contacts.Out[o.Nonce] = o
	s.persistContactsLocked()
	s.contactMu.Unlock()
	return delivered, nil
}

// depositContactRequest seals and deposits a sent request at each of the
// link's nodes; true if any took it.
func (s *Service) depositContactRequest(o *contactOut) bool {
	tag := hex.EncodeToString(o.Tag)
	ok := false
	for _, n := range o.Nodes {
		env, err := sealContact(o.Seal, o.Signed)
		if err != nil {
			return false
		}
		if s.contactDeposit(n, tag, env) == nil {
			ok = true
		}
	}
	if ok {
		s.contactMu.Lock()
		o.Deposited = time.Now().UnixMilli()
		s.contactMu.Unlock()
	}
	return ok
}

// weSentContactRequestTo reports whether this device has a request out to
// fingerprint: having asked, we take their invite to a one-to-one as the
// answer, not as a stranger's request.
func (s *Service) weSentContactRequestTo(fingerprint string) bool {
	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	if s.contacts == nil {
		return false
	}
	for _, o := range s.contacts.Out {
		if o.Owner == fingerprint && !o.Joined {
			return true
		}
	}
	return false
}

// sweepContactRequests re-deposits requests not yet answered, drains the
// boxes their answers come to, and redeems an answer's conversation, which
// is retried on each sweep until it works or two weeks pass.
func (s *Service) sweepContactRequests(force bool) {
	now := time.Now()
	type job struct {
		o       contactOut
		deposit bool
		drain   bool
	}
	var jobs []job
	s.contactMu.Lock()
	if s.contacts == nil {
		s.contactMu.Unlock()
		return
	}
	for _, o := range s.contacts.Out {
		if o.Joined {
			continue
		}
		last := s.contactDrained["out:"+o.Nonce]
		j := job{o: *o}
		j.deposit = o.DM == "" && (o.Deposited == 0 || now.UnixMilli()-o.Deposited >= contactRedeposit.Milliseconds())
		j.drain = force || now.Sub(last) >= contactSweepEvery
		if j.drain {
			s.contactDrained["out:"+o.Nonce] = now
		}
		if j.deposit || j.drain || o.Code != "" {
			jobs = append(jobs, j)
		}
	}
	s.contactMu.Unlock()
	for _, j := range jobs {
		if j.deposit {
			s.contactMu.Lock()
			live := s.contacts.Out[j.o.Nonce]
			s.contactMu.Unlock()
			if live != nil {
				s.depositContactRequest(live)
			}
		}
		if j.drain {
			s.drainContactReply(j.o)
		}
		s.redeemContactReply(j.o.Nonce)
	}
}

// drainContactReply takes the owner's answer to one request from its box.
func (s *Service) drainContactReply(o contactOut) {
	nonce, err := hex.DecodeString(o.Nonce)
	if err != nil {
		return
	}
	keys, err := deriveContactKeys(s.id.Seed(), contactReplyLabel, nonce)
	if err != nil {
		return
	}
	for _, n := range o.ReplyNodes {
		envs, err := s.contactDrain(n, keys.Identity)
		if err != nil {
			continue
		}
		var ack []string
		for _, e := range envs {
			ack = append(ack, e.ID)
			plain, ok := openContact(keys.Seal, e.Data)
			if !ok {
				continue
			}
			var ce contactEnvelope
			var rep contactReply
			if json.Unmarshal(plain, &ce) != nil || ce.K != "crep" || json.Unmarshal(ce.R, &rep) != nil {
				continue
			}
			if string(rep.Owner) != string(o.OwnerKey) || string(rep.To) != string(s.id.PublicKey()) ||
				hex.EncodeToString(rep.Nonce) != o.Nonce || rep.DM == "" || rep.Code == "" ||
				!ed25519.Verify(o.OwnerKey, contactSigned(contactAnswerLabel, ce.R), ce.S) {
				continue
			}
			ic, err := decodeInviteCode(strings.TrimSpace(rep.Code))
			if err != nil || ic.GuildID != rep.DM {
				continue
			}
			s.contactMu.Lock()
			if live := s.contacts.Out[o.Nonce]; live != nil && !live.Joined {
				// One conversation per request: the first DM named is the one;
				// a later reply for it refreshes the code (a fresh address, or
				// another of their devices).
				// Of two of their devices' answers, the lower DM id is the
				// one their devices keep (contactsync.go), so it wins here too.
				if live.DM == "" || live.DM == rep.DM || rep.DM < live.DM {
					live.DM, live.Code = rep.DM, rep.Code
				}
				s.persistContactsLocked()
			}
			s.contactMu.Unlock()
		}
		s.contactAck(n, keys.Identity, ack)
	}
}

// redeemContactReply joins the conversation an answer names, once it is
// known to be a one-to-one with the account we asked. Nothing from the
// answer becomes a bootstrap, a guild the user left stays left, and a guild
// this device held before the answer is never touched: an answer naming one
// just ends the request. Only a guild this call joined is undone, and a
// membership that cannot be read yet is tried again, not undone.
func (s *Service) redeemContactReply(nonce string) {
	s.contactMu.Lock()
	o := s.contacts.Out[nonce]
	if o == nil || o.Joined || o.Code == "" {
		s.contactMu.Unlock()
		return
	}
	code, dm, owner := o.Code, o.DM, o.Owner
	s.contactMu.Unlock()
	done := func() {
		s.contactMu.Lock()
		if live := s.contacts.Out[nonce]; live != nil {
			live.Joined = true
		}
		s.persistContactsLocked()
		s.contactMu.Unlock()
	}
	if s.IsBlocked(owner) || s.store.GuildIsLeft(dm) {
		done()
		return
	}
	// Ours to undo: a membership an earlier call of this request set out to
	// make (the marker), or the one this call makes (fresh, judged under the
	// join claim, so a join the user makes at the same moment is not ours).
	s.contactMu.Lock()
	wasMarked := o.Redeemed == dm
	marked := wasMarked
	if !marked && !s.holdsCodeGuild(code) {
		o.Redeemed, marked = dm, true
		s.persistContactsLocked()
	}
	s.contactMu.Unlock()
	ours := false
	if marked {
		_, fresh, err := s.joinFresh(stripCodeBootstrap(code))
		ours = fresh || wasMarked
		if err != nil {
			if strings.Contains(err.Error(), "unknown guild") {
				// That conversation is gone (another of their devices'
				// accept won); a later answer names the one to take.
				s.contactMu.Lock()
				if live := s.contacts.Out[nonce]; live != nil && live.DM == dm {
					live.DM, live.Code = "", ""
				}
				s.persistContactsLocked()
				s.contactMu.Unlock()
			}
			return // their device is away; the next sweep tries again
		}
	}
	oneToOne, isDM := s.dmSenderRole(dm, owner)
	if !isDM || !oneToOne {
		s.mu.RLock()
		g, ok := s.guilds[dm]
		var groupID []byte
		if ok {
			groupID = g.GroupID
		}
		s.mu.RUnlock()
		if _, resolved := s.dmOtherAccounts(groupID); ok && !resolved {
			return // not readable yet: try again
		}
		if ours {
			_ = s.deleteGuildLocal(dm)
			s.emitGuildUpdate()
		}
		done()
		return
	}
	s.recordDMPeer(dm, owner)
	s.unhideDM(dm)
	done()
	s.emitGuildUpdate()
}
