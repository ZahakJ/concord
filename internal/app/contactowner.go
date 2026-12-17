package app

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/libp2p/go-libp2p/core/peer"
	"golang.org/x/crypto/nacl/box"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
)

// The owner's side of contact links: making and revoking them, draining their
// boxes, the tray of requests, and the answer to one
// (docs/CONTACT-LINKS.md).

// contactEnvelope is what a request or a reply envelope opens to: the signed
// bytes and the signature over them.
type contactEnvelope struct {
	K string `json:"k"` // "creq" or "crep"
	R []byte `json:"r"`
	S []byte `json:"s"`
}

// contactRequest is what a requester signs.
type contactRequest struct {
	Link       []byte   `json:"l"`
	Owner      []byte   `json:"o"`
	From       []byte   `json:"f"`
	Name       string   `json:"n,omitempty"`
	Note       string   `json:"m,omitempty"`
	Nonce      []byte   `json:"x"`
	At         int64    `json:"t"`
	ReplyTag   []byte   `json:"rt"`
	ReplyKey   []byte   `json:"rk"`
	ReplyNodes []string `json:"rn"`
}

// contactReply is what the owner signs when accepting.
type contactReply struct {
	Nonce []byte `json:"x"`
	Owner []byte `json:"o"`
	To    []byte `json:"to"`
	DM    string `json:"dm"`
	Code  string `json:"c"`
	At    int64  `json:"t"`
}

const (
	contactRequestLabel = "concord-contact-request-v1"
	contactAnswerLabel  = "concord-contact-answer-v1"
)

// sealContact seals payload to an X25519 key in the mailbox's classical
// format (mbxseal version 1).
func sealContact(to []byte, payload []byte) ([]byte, error) {
	var k [32]byte
	if len(to) != 32 {
		return nil, fmt.Errorf("app: bad sealing key")
	}
	copy(k[:], to)
	return mbxseal.SealV1(k, payload)
}

// openContact opens a classical envelope with a derived X25519 key.
func openContact(key *ecdh.PrivateKey, env []byte) ([]byte, bool) {
	const hdr = 32 + 24
	if len(env) < hdr+box.Overhead {
		return nil, false
	}
	var epk, priv [32]byte
	var nonce [24]byte
	copy(epk[:], env[:32])
	copy(nonce[:], env[32:hdr])
	copy(priv[:], key.Bytes())
	return box.Open(nil, env[hdr:], &nonce, &epk, &priv)
}

// contactNodesForLink is the rendezvous list a new link names: this device's
// configured nodes, at most contactMaxNodes, each with its peer id.
func (s *Service) contactNodesForLink() []string {
	var out []string
	seen := map[string]bool{}
	add := func(a string) {
		if a != "" && !seen[a] && len(out) < contactMaxNodes && strings.Contains(a, "/p2p/") {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, a := range LoadNetConfig(s.dataDir).Bootstrap {
		add(a)
	}
	for _, pi := range s.bootstrapPeers() {
		for _, a := range pi.Addrs {
			add(a.String() + "/p2p/" + pi.ID.String())
			break
		}
	}
	return out
}

// MintContactLink makes a contact link. once: spent by the first request the
// owner accepts, and lapsing after a week unused; otherwise reusable until
// revoked. The link is registered at its nodes before it is returned, so the
// first request is not refused for a box nobody has opened.
func (s *Service) MintContactLink(once bool, label string) (ContactLinkView, error) {
	label = clip(strings.TrimSpace(label), contactMaxLabel)
	nodes := s.contactNodesForLink()
	if len(nodes) == 0 {
		return ContactLinkView{}, fmt.Errorf("app: a contact link needs a rendezvous; set one in Settings › Connection")
	}
	s.contactMu.Lock()
	live := 0
	now := time.Now()
	for _, l := range s.contacts.Links {
		if l.live(now) {
			live++
		}
	}
	s.contactMu.Unlock()
	if live >= contactMaxLinks {
		return ContactLinkView{}, fmt.Errorf("app: you have %d live contact links; revoke one first", contactMaxLinks)
	}
	id := make([]byte, contactIDLen)
	if _, err := rand.Read(id); err != nil {
		return ContactLinkView{}, err
	}
	keys, err := deriveContactKeys(s.id.Seed(), contactLinkLabel, id)
	if err != nil {
		return ContactLinkView{}, err
	}
	var reachable []string
	var lastErr error
	for _, n := range nodes {
		if err := s.contactRegister(n, keys.Identity); err != nil {
			lastErr = err
			continue
		}
		reachable = append(reachable, n)
	}
	if len(reachable) == 0 {
		return ContactLinkView{}, fmt.Errorf("app: could not reach your rendezvous to open the link: %w", lastErr)
	}
	c := contactCode{
		Account: s.id.PublicKey(),
		LinkID:  id,
		Tag:     keys.Tag(),
		Seal:    keys.Seal.PublicKey().Bytes(),
		Nodes:   reachable,
		Hint:    clip(s.DisplayName(), contactMaxHint),
	}
	c.Sig = ed25519.Sign(s.id.PrivateKey(), contactSigned(contactLinkLabel, c.body()))
	code := encodeContactCode(c)
	rec := &contactLinkRec{
		ID: hex.EncodeToString(id), Once: once, Label: label, Created: now.UnixMilli(),
		Nodes: reachable, Hint: c.Hint, Code: code,
	}
	if once {
		rec.Expires = now.Add(contactOnceLife).UnixMilli()
	}
	s.contactMu.Lock()
	rec.LabelAt = rec.Created
	rec.At = s.contacts.stamp()
	s.contacts.Links[rec.ID] = rec
	s.persistContactsLocked()
	s.contactMu.Unlock()
	s.pushContactChanges()
	for _, v := range s.ContactLinks() {
		if v.ID == rec.ID {
			return v, nil
		}
	}
	return ContactLinkView{}, fmt.Errorf("app: the new link went missing")
}

// clip cuts s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// RevokeContactLink stops a link: no device drains it again, and no request
// that comes on it is shown. Contacts made through it stay.
func (s *Service) RevokeContactLink(id string) error {
	s.contactMu.Lock()
	l := s.contacts.Links[id]
	if l == nil {
		s.contactMu.Unlock()
		return fmt.Errorf("app: no such contact link")
	}
	if !l.Revoked {
		l.Revoked = true
		l.At = s.contacts.stamp()
		for _, r := range s.contacts.Reqs {
			if r.Link == id && r.State == contactPending {
				r.State, r.At = contactDropped, s.contacts.stamp()
			}
		}
		s.persistContactsLocked()
	}
	s.contactMu.Unlock()
	s.pushContactChanges()
	s.emitGuildUpdate()
	return nil
}

// RenameContactLink sets the label the owner sees on a link.
func (s *Service) RenameContactLink(id, label string) error {
	label = clip(strings.TrimSpace(label), contactMaxLabel)
	s.contactMu.Lock()
	l := s.contacts.Links[id]
	if l == nil {
		s.contactMu.Unlock()
		return fmt.Errorf("app: no such contact link")
	}
	l.Label = label
	l.LabelAt = max(time.Now().UnixMilli(), l.LabelAt+1)
	l.At = s.contacts.stamp()
	s.persistContactsLocked()
	s.contactMu.Unlock()
	s.pushContactChanges()
	return nil
}

// SetContactAlias names a contact on this account's screens only. An empty
// alias clears it.
func (s *Service) SetContactAlias(fingerprint, alias string) error {
	if fingerprint == "" {
		return fmt.Errorf("app: no contact")
	}
	alias = clip(strings.TrimSpace(alias), contactMaxAlias)
	s.contactMu.Lock()
	if _, ok := s.contacts.Aliases[fingerprint]; !ok && len(s.contacts.Aliases) >= contactMaxAliases {
		s.contactMu.Unlock()
		return fmt.Errorf("app: too many aliases")
	}
	s.contacts.Aliases[fingerprint] = &contactAliasRec{Alias: alias, Set: time.Now().UnixMilli(), At: s.contacts.stamp()}
	s.persistContactsLocked()
	s.contactMu.Unlock()
	s.pushContactChanges()
	s.emitGuildUpdate()
	return nil
}

// sweepContactLinks drains the boxes of every live link this account has,
// on a desktop every contactSweepEvery (hourly for a link quiet a day), and
// once on start and foreground everywhere (force).
func (s *Service) sweepContactLinks(force bool) {
	now := time.Now()
	type job struct {
		rec  contactLinkRec
		keys contactKeys
	}
	var jobs []job
	s.contactMu.Lock()
	if s.contacts == nil {
		s.contactMu.Unlock()
		return
	}
	for _, l := range s.contacts.Links {
		if !l.live(now) {
			continue
		}
		last := s.contactDrained[l.ID]
		every := contactSweepEvery
		quietSince := max(l.LastReq, l.Created)
		if now.UnixMilli()-quietSince > contactQuietAfter.Milliseconds() {
			every = contactSweepQuiet
		}
		if !force && now.Sub(last) < every {
			continue
		}
		id, err := hex.DecodeString(l.ID)
		if err != nil {
			continue
		}
		keys, err := deriveContactKeys(s.id.Seed(), contactLinkLabel, id)
		if err != nil {
			continue
		}
		s.contactDrained[l.ID] = now
		jobs = append(jobs, job{rec: *l, keys: keys})
	}
	s.contactMu.Unlock()
	for _, j := range jobs {
		for _, n := range j.rec.Nodes {
			envs, err := s.contactDrain(n, j.keys.Identity)
			if err != nil {
				continue
			}
			var ack []string
			kept := map[string]bool{}
			for _, e := range envs {
				nonce, keep := s.takeContactEnvelope(j.rec.ID, j.keys, e.Data)
				if keep && !kept[nonce] {
					kept[nonce] = true
					continue
				}
				ack = append(ack, e.ID)
			}
			s.contactAck(n, j.keys.Identity, ack)
		}
		s.flushContactsAfterDrain()
	}
	s.answerAcceptedRequests(false)
}

// contactMaxSigned bounds a request's signed body: the fields above with
// two rendezvous addresses and a full note come to well under it.
const contactMaxSigned = 2048

// contactMaxSeen bounds the nonce memory.
const contactMaxSeen = 5000

// cleanContactText drops control and format characters (bidi overrides,
// zero-width marks among them) from a name or a note a stranger wrote.
func cleanContactText(t string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, t)
}

// validContactNode: a rendezvous address of bounded length that parses and
// ends in its peer id.
func validContactNode(a string) bool {
	if len(a) > contactMaxNodeAddr || !strings.Contains(a, "/p2p/") {
		return false
	}
	_, err := peer.AddrInfoFromString(a)
	return err == nil
}

// takeContactEnvelope judges one envelope from a link's box. keep is true
// while the request it carries is pending: it stays at the node, so the
// account's other devices see it there too. Everything else is acked.
// Nothing is written to disk here; the drain persists once (contactDirty).
func (s *Service) takeContactEnvelope(linkID string, keys contactKeys, env []byte) (nonce string, keep bool) {
	plain, ok := openContact(keys.Seal, env)
	if !ok {
		return "", false
	}
	var ce contactEnvelope
	if json.Unmarshal(plain, &ce) != nil || ce.K != "creq" || len(ce.R) > contactMaxSigned {
		return "", false
	}
	var req contactRequest
	if json.Unmarshal(ce.R, &req) != nil {
		return "", false
	}
	if hex.EncodeToString(req.Link) != linkID || string(req.Owner) != string(s.id.PublicKey()) ||
		len(req.From) != ed25519.PublicKeySize || !identity.UsableAccountKey(req.From) ||
		len(req.Nonce) != contactIDLen || len(req.ReplyTag) != contactTagLen || len(req.ReplyKey) != 32 ||
		len(req.ReplyNodes) == 0 || len(req.ReplyNodes) > contactMaxNodes ||
		len(req.Name) > contactMaxName || len(req.Note) > contactMaxNote ||
		!ed25519.Verify(req.From, contactSigned(contactRequestLabel, ce.R), ce.S) {
		return "", false
	}
	for _, n := range req.ReplyNodes {
		if !validContactNode(n) {
			return "", false
		}
	}
	nonce = hex.EncodeToString(req.Nonce)
	from := identity.FingerprintOf(req.From)
	now := time.Now()
	at := time.UnixMilli(req.At)
	if at.Before(now.Add(-contactRequestMaxAge-contactSkew)) || at.After(now.Add(contactSkew)) {
		return nonce, false
	}
	// Who is asking, outside the book's lock: blocked, or already in a
	// conversation with us.
	blocked := s.IsBlocked(from)
	inDM := false
	if g := s.findPeerDM(from); g != nil && s.guildHasMember(g.ID, from) {
		inDM = true
	}

	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	b := s.contacts
	if r := b.Reqs[nonce]; r != nil {
		return nonce, r.State == contactPending
	}
	if _, seen := b.Seen[nonce]; seen {
		return nonce, false
	}
	// A final answer: the nonce is remembered, so a replay is not judged
	// again. An answer that may change (a limit) is not remembered, so the
	// requester's later deposits of the same request are judged afresh.
	final := func() (string, bool) {
		s.rememberNonceLocked(nonce, now)
		s.contactDirty = true
		return nonce, false
	}
	link := b.Links[linkID]
	if link == nil || !link.live(now) || from == s.id.Fingerprint() || blocked || inDM {
		return final()
	}
	pendingHere, pendingAll := 0, 0
	var older *contactReqRec
	for _, r := range b.Reqs {
		if r.From == from {
			if r.State == contactDeclined && now.UnixMilli()-r.At < contactDeclineMemory.Milliseconds() {
				return final()
			}
			if r.State == contactPending {
				older = r
			}
		}
		if r.State == contactPending {
			pendingAll++
			if r.Link == linkID {
				pendingHere++
			}
		}
	}
	over := func() (string, bool) {
		link.Dropped++
		link.At = b.stamp()
		s.contactDirty = true
		return nonce, false
	}
	// One request per person a day: a newer one replaces the waiting one,
	// but not sooner, so one key cannot churn the tray.
	// Judged on our own clock: the request's time is the requester's word.
	// Not remembered, so a request that comes again later is judged afresh.
	if older != nil && now.UnixMilli()-max(older.Taken, older.Arrived) < contactOutEvery.Milliseconds() {
		return nonce, false
	}
	limit := contactLinkPending
	if link.Once {
		limit = contactOncePending
	}
	hour := b.hourly[linkID][:0]
	for _, t := range b.hourly[linkID] {
		if now.UnixMilli()-t < time.Hour.Milliseconds() {
			hour = append(hour, t)
		}
	}
	b.hourly[linkID] = hour
	if len(hour) >= contactLinkHourly || (older == nil && (pendingHere >= limit || pendingAll >= contactTrayMax)) {
		return over()
	}
	arrived := now.UnixMilli()
	if older != nil {
		arrived = older.Arrived
		older.State, older.At = contactSuperseded, b.stamp()
	}
	b.hourly[linkID] = append(b.hourly[linkID], now.UnixMilli())
	s.rememberNonceLocked(nonce, now)
	b.Reqs[nonce] = &contactReqRec{
		Nonce: nonce, Link: linkID, From: from, FromKey: append([]byte(nil), req.From...),
		Name: clip(cleanContactText(req.Name), contactMaxName), Note: clip(cleanContactText(req.Note), contactMaxNote),
		Sent: req.At, Arrived: arrived, Taken: now.UnixMilli(),
		ReplyTag: req.ReplyTag, ReplyKey: req.ReplyKey, ReplyNodes: req.ReplyNodes,
		State: contactPending, At: b.stamp(),
	}
	link.LastReq = now.UnixMilli()
	link.At = b.stamp()
	s.contactDirty = true
	return nonce, true
}

// rememberNonceLocked records a nonce as judged, dropping the oldest past
// contactMaxSeen. contactMu is held.
func (s *Service) rememberNonceLocked(nonce string, now time.Time) {
	b := s.contacts
	b.Seen[nonce] = now.UnixMilli()
	if len(b.Seen) <= contactMaxSeen {
		return
	}
	oldest, at := "", int64(0)
	for n, t := range b.Seen {
		if _, kept := b.Reqs[n]; kept {
			continue
		}
		if oldest == "" || t < at {
			oldest, at = n, t
		}
	}
	delete(b.Seen, oldest)
}

// flushContactsAfterDrain writes the book and tells the account's other
// devices, once per drain, if anything changed.
func (s *Service) flushContactsAfterDrain() {
	s.contactMu.Lock()
	dirty := s.contactDirty
	s.contactDirty = false
	if dirty {
		s.persistContactsLocked()
	}
	s.contactMu.Unlock()
	if dirty {
		s.pushContactChanges()
		s.emitGuildUpdate()
	}
}

// AcceptContactRequest opens the conversation a request asked for and tells
// the requester where it is. A one-time link is spent by it.
func (s *Service) AcceptContactRequest(nonce string) error {
	s.contactMu.Lock()
	r := s.contacts.Reqs[nonce]
	if r == nil || r.State != contactPending {
		s.contactMu.Unlock()
		return fmt.Errorf("app: that request is no longer waiting")
	}
	from := r.From
	s.contactMu.Unlock()
	if s.IsBlocked(from) {
		return fmt.Errorf("app: %s is blocked — unblock them first", shortFpr(from))
	}
	existed := s.findPeerDM(from) != nil
	g, err := s.StartDM(from)
	if err != nil {
		return err
	}
	s.contactMu.Lock()
	r = s.contacts.Reqs[nonce]
	if r == nil {
		s.contactMu.Unlock()
		return fmt.Errorf("app: that request is no longer waiting")
	}
	if r.State == contactAccepted && r.DM != "" && r.DM != g.ID {
		// Another of our devices accepted it while this one was opening the
		// conversation: the lower DM id wins, as in mergeContactReq.
		if r.DM < g.ID {
			s.contactMu.Unlock()
			if !existed {
				s.dropLosingContactDM(g.ID, from)
			}
			return nil
		}
	}
	r.State, r.DM, r.At = contactAccepted, g.ID, s.contacts.stamp()
	if l := s.contacts.Links[r.Link]; l != nil && l.Once && l.Spent == "" {
		l.Spent, l.At = from, s.contacts.stamp()
		for _, o := range s.contacts.Reqs {
			if o.Link == l.ID && o.State == contactPending {
				o.State, o.At = contactDropped, s.contacts.stamp()
			}
		}
	}
	s.persistContactsLocked()
	s.contactMu.Unlock()
	s.pushContactChanges()
	s.emitGuildUpdate()
	go s.answerContactRequest(nonce)
	return nil
}

// DeclineContactRequest drops a request without telling anyone; block also
// blocks the account.
func (s *Service) DeclineContactRequest(nonce string, block bool) error {
	s.contactMu.Lock()
	r := s.contacts.Reqs[nonce]
	if r == nil {
		s.contactMu.Unlock()
		return fmt.Errorf("app: no such request")
	}
	from := r.From
	if r.State < contactDeclined {
		r.State, r.At = contactDeclined, s.contacts.stamp()
	}
	s.persistContactsLocked()
	s.contactMu.Unlock()
	if block {
		if err := s.BlockUser(from); err != nil {
			return err
		}
	}
	s.pushContactChanges()
	s.emitGuildUpdate()
	return nil
}

// answerAcceptedRequests re-sends the reply of every accepted request whose
// requester is not yet seated, every contactRedeposit, from this device.
func (s *Service) answerAcceptedRequests(force bool) {
	now := time.Now()
	var due []string
	s.contactMu.Lock()
	for n, r := range s.contacts.Reqs {
		if r.State != contactAccepted || r.DM == "" || now.UnixMilli()-r.At > contactReplyRetryLife.Milliseconds() {
			continue
		}
		if !force && now.Sub(s.contactAnswered[n]) < contactRedeposit {
			continue
		}
		due = append(due, n)
	}
	s.contactMu.Unlock()
	for _, n := range due {
		s.answerContactRequest(n)
	}
}

// answerContactRequest deposits the signed reply to one accepted request at
// the requester's nodes: the DM's id and a code for it minted here, so the
// requester redeems it at this device, whose door admits them
// (contactDoorAdmits). Nothing is sent once they are seated.
func (s *Service) answerContactRequest(nonce string) {
	s.contactMu.Lock()
	r := s.contacts.Reqs[nonce]
	if r == nil || r.State != contactAccepted || r.DM == "" {
		s.contactMu.Unlock()
		return
	}
	rec := *r
	s.contactAnswered[nonce] = time.Now()
	s.contactMu.Unlock()
	if s.guildHasMember(rec.DM, rec.From) {
		return
	}
	s.mu.RLock()
	_, held := s.guilds[rec.DM]
	s.mu.RUnlock()
	if !held {
		return
	}
	code, err := s.InviteCode(rec.DM)
	if err != nil {
		return
	}
	nb, _ := hex.DecodeString(rec.Nonce)
	body, err := json.Marshal(contactReply{
		Nonce: nb, Owner: s.id.PublicKey(), To: rec.FromKey, DM: rec.DM, Code: code, At: time.Now().UnixMilli(),
	})
	if err != nil {
		return
	}
	plain, _ := json.Marshal(contactEnvelope{K: "crep", R: body,
		S: ed25519.Sign(s.id.PrivateKey(), contactSigned(contactAnswerLabel, body))})
	tag := hex.EncodeToString(rec.ReplyTag)
	for _, n := range rec.ReplyNodes {
		env, err := sealContact(rec.ReplyKey, plain)
		if err != nil {
			return
		}
		_ = s.contactDeposit(n, tag, env)
	}
}

// contactDoorAdmits reports whether an accepted contact request makes guildID
// the conversation for fingerprint: a reason for any of this account's devices
// that holds the DM to let them in (dm.go dmDoorRefusal).
func (s *Service) contactDoorAdmits(guildID, fingerprint string) bool {
	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	if s.contacts == nil {
		return false
	}
	for _, r := range s.contacts.Reqs {
		if r.State == contactAccepted && r.DM == guildID && r.From == fingerprint {
			return true
		}
	}
	return false
}
