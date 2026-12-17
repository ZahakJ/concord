package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
	"github.com/ZahakJ/concord/internal/version"
)

// The app half of /concord/hello (see net/hello.go for the wire and for why the
// protocol exists at all).
//
// Two rules decide everything here, and they are worth stating plainly because
// the naive version of each is wrong.
//
// WHO WE INTRODUCE OURSELVES TO. Only peers we can already place: our own
// account, a guild member, a contact. Not "everyone we connect to" — a linked
// device's account is not otherwise derivable from its PeerID, so volunteering
// the certificate to every DHT routing peer and every stranger answering the
// rendezvous key would publish "this anonymous-looking node belongs to account
// X" to exactly the audience the device key was protecting us from. Introducing
// ourselves only to peers we have identified leaks nothing they did not already
// know.
//
// That rule is also sufficient, which is the part that isn't obvious. The device
// that needs recognising is the one with the un-placeable PeerID — a linked
// phone — and the peer it needs recognising by is one it can place itself (the
// desktop's PeerID is the account key; a guild member is in the roster it holds).
// So the introduction always flows from the side that has the problem, and the
// far end answers with its own credential in the same round trip. Neither side
// ever has to ask a stranger who they are.
//
// WHAT WE DO WHEN ONE LANDS. Verify the certificate against the key the libp2p
// connection is already authenticated to (credentialBoundToPeer), then treat the
// peer as newly resolved: fire the presence event the gate had been swallowing,
// record and protect the connection, and run the catch-up the connect tail gave
// up on. Learning the mapping and leaving it at that is the bug this replaces —
// nothing re-ran the work that had been skipped, so the device stayed silent
// until something unrelated happened to shake the tree.

// helloFrame is one side of the exchange.
type helloFrame struct {
	// Credential is our MLS leaf credential: a device certificate (linked) or the
	// bare account key (original device). Empty means "I can't place you, so I'm
	// not telling you who I am" — a valid, deliberate answer.
	Credential []byte `json:"cred,omitempty"`
	// Name is a device label, shown only in the owning account's own device
	// diagnostics. Cosmetic; never trusted for anything.
	Name string `json:"name,omitempty"`
	// AppVersion is what this device is RUNNING, for the same diagnostics panel.
	// It exists because a fix "shipped to the phone" three times while nothing
	// proved the phone was running any of them — sideloaded Android builds do
	// not self-update, and there was no way to see that from the other device.
	AppVersion string `json:"appVersion,omitempty"`
	// ChanSeal is the channel-access version this build reads (chanseal: 1;
	// 2 adds audience keys, BOT-ACCESS.md).
	// Absent from an older build, which is how a restricted channel's settings
	// count the members who cannot read it yet (D7). Sent with Credential.
	ChanSeal int `json:"chanSeal,omitempty"`
	// Door is the door version this build applies (door.go). Absent from an
	// older build, which is how the owner's client refuses to shut the door
	// while one of his devices would still let anyone in.
	Door int `json:"door,omitempty"`
	// Revoked, when present, tells the peer that the device it just introduced
	// has been unlinked from this account. Only ever sent to a device of OUR
	// account, and only carrying a revocation OUR account key signed — see
	// unlink.go for exactly how much that does and does not promise.
	Revoked *identity.DeviceRevocation `json:"revoked,omitempty"`
	// AccountRevoked is the devices this account has unlinked, as the
	// account signed them, for a peer we can place: a guild member's door
	// then refuses them too (peerrevoke.go). Kept by the receiver only when
	// the sender is placed as the signing account. Older builds ignore it.
	AccountRevoked []*identity.DeviceRevocation `json:"accountRevoked,omitempty"`
	// Session names this run of the sender's service: random, minted at start,
	// the same in every hello it sends until it stops. A device that restarts
	// and redials before we notice its old connection die never gets a fresh
	// connection event from the host, so the per-connection claims (greeted,
	// answered) stay held from the dead connection; a changed Session is how
	// we tell, and it releases them (resetPeerSession). Older builds leave it
	// out and are treated as before.
	Session string `json:"session,omitempty"`
	// GuildInvites lets a device of this account into servers it is not in yet.
	//
	// Invites used to be handed over exactly once, during linking, so a guild
	// created or joined afterwards never reached an already-linked device. That
	// device then had no MLS group for it and no topic subscription — which
	// presents not as "a server is missing" but as "my messages don't reach my
	// other device" and "joining voice on my phone doesn't show on my desktop",
	// because there is no channel for any of it to travel on.
	//
	// ONLY ever sent to a peer proven to be a device of OUR OWN account (see
	// ownDevice), because an invite code grants entry to the guild. That is the
	// same trust level the link flow already applies to the same codes.
	GuildInvites []string `json:"guildInvites,omitempty"`
	// Profile is this account's stored profile with its edit stamp, offered —
	// like GuildInvites — ONLY to a proven device of OUR OWN account. It is how
	// a name/status/avatar edit made on one device reaches the others: live
	// (the editing device re-greets its siblings) and on reconnect (every fresh
	// connection between two devices exchanges hellos). The receive side adopts
	// it only from a proven own device, and only when strictly newer than what
	// it has (see adoptOfferedProfile), so replays and stale copies are inert.
	Profile *Profile `json:"profile,omitempty"`
	// Left names the guilds this device's user left, with when (unix seconds),
	// and Arrived the guilds it offers in GuildInvites with when each arrived
	// here (unix nanoseconds). Both ONLY to a proven device of our own account.
	// Leaving is the account's decision, not one device's: a device that still
	// holds a guild the user left elsewhere, from before that leave, leaves it
	// too; and a device that left a guild the user has since joined again
	// elsewhere takes the offer instead of vetoing it. Older builds send and
	// read neither, and behave as before: leaving stays per device.
	Left    map[string]int64 `json:"left,omitempty"`
	Arrived map[string]int64 `json:"arrived,omitempty"`
	// AgentSeals is the account's sealed pairing DMs (guild -> the agent each
	// admits, "" for none), ONLY to and from a proven device of our own
	// account. A device that was off when a pairing was approved or
	// cancelled, or that takes the DM later, holds the seal all the same.
	AgentSeals map[string]string `json:"agentSeals,omitempty"`
	// ReadMarks is the account's read state (channel → read through,
	// UnixMilli), ONLY to and from a proven device of our own account; read
	// receipts never leave the account. Markers otherwise travel only as a live
	// publish on the Notes meta topic, which has no catch-up, so a mark set
	// before a device was linked, or before it was listening there, never
	// reached it. Merged like any remote marker (max, capped by readSkew).
	// Older builds neither send nor read it.
	ReadMarks map[string]int64 `json:"readMarks,omitempty"`
	// Receipts is the account's read-receipts setting with its change stamp,
	// ONLY to and from a proven device of our own account, so a device linked
	// later learns it without waiting for the next change. Newest stamp wins.
	Receipts *receiptsPref `json:"receipts,omitempty"`
	// Hides are "Delete for me" registers, only to and
	// from a proven device of our own account (hide.go). Older builds ignore them.
	Hides []store.HideRec `json:"hides,omitempty"`
	// HideReq asks an own device for the registers it changed after this
	// stamp; the answer carries a page in Hides, the stamp to resume from in
	// HideNext, and HideMore while pages remain.
	HideReq  *int64 `json:"hideReq,omitempty"`
	HideNext int64  `json:"hideNext,omitempty"`
	HideMore bool   `json:"hideMore,omitempty"`
	// Contacts is a page of the account's contact-link state, and
	// ContactReq the cursor asking for one (contactsync.go); only to and from
	// a proven device of our own account. Older builds ignore both.
	Contacts   *contactSync `json:"contacts,omitempty"`
	ContactReq *int64       `json:"contactReq,omitempty"`
	// ChatPrefs is the account's pins and archive state (chatprefs.go), under
	// the same rule as ReadMarks: only to and from a proven device of our own
	// account. Older builds neither send nor read it.
	ChatPrefs map[string]store.ChatPref `json:"chatPrefs,omitempty"`
	// TypingOn and TypingAt are the account's typing-indicator choice and its
	// stamp (typingsync.go), ONLY to and from a proven device of our own
	// account. The live publish on Notes has no catch-up, so a device that was
	// offline when the switch was turned off would otherwise keep sending.
	// Merged newest-wins, capped by readSkew, never re-broadcast. Older builds
	// neither send nor read it.
	TypingOn *bool `json:"typingOn,omitempty"`
	TypingAt int64 `json:"typingAt,omitempty"`
	// ProfileAt is the edit stamp of the profile record we could hand this
	// peer's account over the profile stream (profilerecord.go): our own stamp
	// to a device of our account, and to a member the stamp of the record they
	// announced to us. It is how a device restored from its phrase, which knows
	// nobody, learns that someone it never asked holds its profile. Sent only
	// to a peer the connection authenticates as that account; older builds
	// neither send nor read it.
	ProfileAt int64 `json:"profileAt,omitempty"`
}

// helloTimeout bounds one exchange. A hello is an optimization, not a step in
// any user-visible flow, so it fails fast and silently.
const helloTimeout = 15 * time.Second

// greeted records the peers we have already introduced ourselves to on their
// current connection, so a reconnect greets again and a chatty notifier doesn't.
type greetSet struct {
	mu sync.Mutex
	m  map[peer.ID]bool
}

func (g *greetSet) claim(p peer.ID) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[peer.ID]bool{}
	}
	if g.m[p] {
		return false
	}
	g.m[p] = true
	return true
}

func (g *greetSet) release(p peer.ID) {
	g.mu.Lock()
	delete(g.m, p)
	g.mu.Unlock()
}

// canPlace reports whether we can already say which account a peer belongs to.
// It is the gate on introducing ourselves, and the gate on answering.
func (s *Service) canPlace(p peer.ID) bool {
	pp := s.presence(p)
	if pp.Fingerprint == "" {
		return false
	}
	// Our own account counts even though knownContact is about other people:
	// this is precisely the case of your own phone and your own desktop.
	return pp.Fingerprint == s.id.Fingerprint() || s.knownContact(pp.Fingerprint)
}

// greet introduces us to a peer we can place, and folds in whatever it says
// back. Safe to call for anyone: it costs one map lookup for a peer we can't
// place, and one small stream for a peer we can.
func (s *Service) greet(p peer.ID) {
	if p == s.host.PeerID() || s.isMailboxNode(p) {
		return // ourselves, and infrastructure that has no account to trade
	}
	// Claim BEFORE asking whether we can place them: canPlace runs knownContact,
	// which decodes every guild's roster, and this is called for every connection
	// the host makes — the rendezvous, DHT routing peers, relay candidates. One
	// evaluation per peer per connection is the budget; the claim is what holds
	// it to that. Released again on a "no" so a later membership change gets a
	// fresh look (rememberMembers re-greets for exactly that reason).
	if !s.greeted.claim(p) {
		return
	}
	if !s.canPlace(p) {
		s.greeted.release(p)
		return
	}
	offer, hint := s.profileOffer(p)
	var typingAt int64
	// The typing offer sets typingAt; take both before the literal, which
	// does not fix the order of a call and a plain read inside it.
	typingOn := s.typingOfferFor(p, &typingAt)
	req, err := marshalHello(helloFrame{
		Credential:   s.myCredential,
		Session:      s.helloSession,
		Name:         s.deviceLabel(),
		AppVersion:   version.Version,
		ChanSeal:     chanSealVersion,
		Door:         doorVersion,
		GuildInvites: s.guildInvitesFor(p),
		Profile:      offer,
		Left:         s.leftGuildsFor(p),
		Arrived:      s.arrivalsFor(p),
		AgentSeals:   s.agentSealsFor(p),
		ReadMarks:    s.readMarksFor(p),
		Receipts:     s.receiptsPrefFor(p),
		HideReq:      s.hideReqFor(p),
		ContactReq:   s.contactReqFor(p),
		ChatPrefs:    s.chatPrefsFor(p),
		TypingOn:     typingOn,
		TypingAt:     typingAt,
		ProfileAt:    hint,

		AccountRevoked: s.revocationsToShare(p),
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, helloTimeout)
	defer cancel()
	var resp []byte
	if s.dropOwnHellos.Load() > 0 && s.ownDevice(p) && s.dropOwnHellos.Add(-1) >= 0 {
		err = errHelloDropped
	} else {
		resp, err = s.host.SayHello(ctx, p, req)
	}
	s.noteGreetResult(p, err)
	if err == nil && s.ownDevice(p) {
		s.ownProfile.holds(p, hint)
	}
	if err != nil {
		// Let a later connect try again — an old peer with no handler, or a
		// connection that died mid-stream, are both worth one more attempt.
		s.greeted.release(p)
		return
	}
	s.ingestHello(p, resp)
}

// solicitHello asks a peer we CANNOT place to please introduce itself, while
// introducing nothing of ours: the frame is empty, which the protocol already
// defines as "I'm not telling you who I am". The responder's own canPlace gate
// decides whether to answer with a credential, so the exchange leaks nothing
// in either direction that the other side wasn't already entitled to.
//
// greet cannot serve this case by design — its gate is that WE can place THEM.
// The caller here is the opposite situation: a signal arrived from a peer we
// cannot name (an unlearned linked device typing before we applied its
// add-commit), and the fix is their certificate, not ours. One attempt per
// peer per connection: an outsider gossiping into a topic would otherwise
// cost us a stream per keystroke.
func (s *Service) solicitHello(p peer.ID) {
	if p == s.host.PeerID() || s.isMailboxNode(p) {
		return
	}
	if !s.solicited.claim(p) {
		return
	}
	req, err := json.Marshal(helloFrame{})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, helloTimeout)
	defer cancel()
	resp, err := s.host.SayHello(ctx, p, req)
	if err != nil {
		s.solicited.release(p) // dead stream; a later signal may retry
		return
	}
	s.ingestHello(p, resp)
}

// handleHello is the responder: someone introduced themselves to us.
func (s *Service) handleHello(_ context.Context, from peer.ID, req []byte) ([]byte, error) {
	// One answer per connection. Composing an answer costs a knownContact, which
	// decodes the MLS roster of every guild — cheap once per peer, and not
	// something to let an anonymous peer trigger in a loop by reopening a stream.
	// The request itself is still ingested every time: it is signature-checked
	// and idempotent, and refusing to read it would be the wrong thing to
	// harden.
	s.ingestHelloFrom(from, req, true)
	// A catch-up page for an own device's cursor. It rides EVERY answer, the
	// short one too: the continuation pages of one sync all arrive on a
	// connection that has already been answered once.
	var page helloFrame
	var asked helloFrame
	if json.Unmarshal(req, &asked) == nil {
		s.hidePageFor(from, asked.HideReq, &page)
		s.contactPageFor(from, asked.ContactReq, &page)
	}
	if !s.answered.claim(from) {
		// Except the revocation, which costs nothing to look up and must not
		// wait on the claim. A device that restarts and redials faster than we
		// notice its old connection die finds the claim still held from that
		// connection; answering it with nothing left an unlinked device running
		// with the account's keys until it happened to reconnect again.
		page.Revoked = s.revocationFor(from)
		return json.Marshal(page)
	}
	// The claim is per connection, and the connection's end is what releases
	// it. A hello read just before its connection dropped is still being
	// handled when that release runs, and its claim then outlived the
	// connection it belonged to, for good: every later connection from that
	// peer got the short answer. Checked after claiming, so a drop either came
	// first and is seen here, or comes later and releases the claim itself.
	if !s.host.HasConnection(from) {
		s.answered.release(from)
	}

	// Answer only someone we can place — which, thanks to the request we just
	// ingested, now includes the linked device that could not be placed a
	// microsecond ago. A peer we still can't place gets an empty frame: a clear
	// "nothing for you" rather than a dropped stream they'd retry against.
	out := page
	// The revocation goes out regardless of whether we would otherwise talk to
	// this peer: telling a device we unlinked that it has been unlinked is the
	// one message it is still owed, and it is signed, so it proves itself.
	out.Revoked = s.revocationFor(from)
	out.Session = s.helloSession
	// The other half of the exchange: whichever side answers also offers. The
	// requester learned nothing about us until this frame, so its own offer may
	// have been empty; this is what makes the sync symmetric.
	out.GuildInvites = s.guildInvitesFor(from)
	out.Profile, out.ProfileAt = s.profileOffer(from)
	out.Left = s.leftGuildsFor(from)
	out.Arrived = s.arrivalsFor(from)
	out.AgentSeals = s.agentSealsFor(from)
	out.ReadMarks = s.readMarksFor(from)
	out.Receipts = s.receiptsPrefFor(from)
	out.ChatPrefs = s.chatPrefsFor(from)
	out.TypingOn = s.typingOfferFor(from, &out.TypingAt)
	out.AccountRevoked = s.revocationsToShare(from)
	if out.Revoked == nil && s.canPlace(from) {
		out.Credential, out.Name = s.myCredential, s.deviceLabel()
		out.AppVersion = version.Version
		out.ChanSeal = chanSealVersion
		out.Door = doorVersion
	}
	return marshalHello(out)
}

// ingestHello verifies and applies one side of the exchange.
// ownDevice reports whether a peer is a device of this very account. presence()
// maps a device key to the account it was certified under, so this is true only
// after that device has proved itself with an account-signed certificate.
func (s *Service) ownDevice(p peer.ID) bool {
	if p == s.host.PeerID() {
		return false
	}
	return s.presence(p).Fingerprint == s.id.Fingerprint()
}

// guildInvitesFor returns invite codes to hand a device of ours, or nil for
// anyone else. The guard is the whole security of this: these codes admit the
// bearer to the guild.
func (s *Service) guildInvitesFor(p peer.ID) []string {
	if !s.ownDevice(p) {
		return nil
	}
	codes, missing := s.ownGuildOffers()
	ids := make([]string, 0, len(missing))
	for _, g := range missing {
		ids = append(ids, g.ID)
	}
	s.noteOfferGaps(p, ids)
	return codes
}

// profileOffer is what a greeting or its answer carries of our profile to a
// device of ours: the inline copy when it fits, and the stamp. A test can
// turn it off (testPushProfileOnly) to watch the push lane on its own.
func (s *Service) profileOffer(p peer.ID) (*Profile, int64) {
	if s.testPushProfileOnly.Load() {
		return nil, 0
	}
	return s.profileForDevice(p), s.profileHintFor(p)
}

// profileForDevice returns our stored profile to offer a peer, or nil for
// anyone who has not proven itself a device of THIS account. The guard is not
// secrecy (guild members see the profile anyway) — it is scope: strangers and
// friends have no business receiving the account's raw stored state, and the
// receive side would refuse it from us regardless.
func (s *Service) profileForDevice(p peer.ID) *Profile {
	if !s.ownDevice(p) {
		return nil
	}
	sp := s.selfStoredProfile()
	if sp.UpdatedAt == 0 {
		return nil // never edited: nothing to converge on
	}
	// A profile with pictures does not fit: the hello frame is capped at 64 KiB
	// by every build that reads it, and a banner alone may be 256 KiB. Sending
	// it anyway made the writer refuse the whole frame, and the guild invites
	// and read marks riding with it never arrived either. Past the budget the
	// profile is left out — a device on this build fetches it over the profile
	// stream on the ProfileAt hint; an older one gets what it got before, which
	// was nothing.
	if b, err := json.Marshal(sp); err != nil || len(b) > helloProfileBudget {
		return nil
	}
	return &sp
}

// helloProfileBudget is the most of the hello frame the inline profile may
// take, leaving room for invites, read marks and the certificate.
const helloProfileBudget = 32 << 10

// adoptOfferedProfile applies a profile that rode in on a hello. The receive-
// side gate is everything here: only a peer that PROVED itself a device of
// this very account — its account-signed certificate verified against the key
// the connection is authenticated to — may move this device's own profile. A
// friend's or stranger's hello, however well-formed, is ignored outright.
func (s *Service) adoptOfferedProfile(from peer.ID, p *Profile) {
	if p == nil || !s.ownDevice(from) {
		return
	}
	s.AdoptLinkedProfile(*p)
}

// redeemOfferedInvites joins guilds this device is not in yet. Codes are only
// acted on when they came from a device of our own account; anything else is
// ignored outright rather than merely deprioritised.
func (s *Service) redeemOfferedInvites(from peer.ID, codes []string, arrived map[string]int64) {
	if !s.ownDevice(from) {
		return
	}
	// Only once every code here has been looked at (and any Notes among them
	// joined): a sibling has told us what the account holds, so a linked
	// device that still has no Notes may mint one (notesGroup). A sibling
	// holding no groups at all says so too, with no codes.
	defer func() {
		s.joiningMu.Lock()
		s.siblingOffered = true
		s.joiningMu.Unlock()
	}()
	if len(codes) == 0 {
		return
	}
	// Note every Notes offer before any join, and join it first: one guild
	// whose owner is unreachable costs a dial timeout, and Notes is the group
	// this device would otherwise start a copy of.
	codes = NotesFirst(codes)
	for _, code := range codes {
		if ic, err := decodeInviteCode(strings.TrimSpace(code)); err == nil {
			s.noteNotesOffer(code, ic)
		}
	}
	have := map[string]bool{}
	for _, g := range s.Guilds() {
		have[g.ID] = true
	}
	for _, code := range codes {
		// Skip guilds this device already holds — and the check has to happen
		// HERE, because JoinViaInvite does not refuse a redundant join. It
		// round-trips to the owner, whose invite handler treats an
		// already-a-member joiner as a stale retry: it REMOVES our current leaf
		// and re-adds it, two epoch-advancing commits every member must apply
		// gaplessly. And since a successful join re-greets our own devices
		// (offerAfter), which hands the same codes back, the old version of this
		// loop — which redeemed every offered code unconditionally — fed itself:
		// two linked devices re-joined each other's guilds in a permanent
		// ping-pong, churning the group's epoch several times a second. Every
		// OTHER member had to keep up with that commit storm over gossip; each
		// dropped frame left them stranded at a dead epoch, unable to decrypt
		// anything newer. That was the reported "sometimes instant, sometimes
		// nothing arrives for minutes".
		ic, err := decodeInviteCode(strings.TrimSpace(code))
		if err != nil || have[ic.GuildID] {
			continue
		}
		// We left this guild, but the device offering it arrived in it after
		// that: the user came back to it there, on purpose (no automatic path
		// adopts a guild over a leave). The leave is superseded, here too.
		if at := s.store.LeftAt(ic.GuildID); at > 0 && arrived[ic.GuildID] > leftEnd(at) {
			_ = s.store.ClearGuildLeft(ic.GuildID)
		}
		have[ic.GuildID] = true
		// joinOfferedInvite re-checks "already a member" under the per-guild
		// join lock, which is what closes the race this map cannot see: a join
		// already in flight (the link flow's own redemption) when this hello
		// landed.
		s.joinOfferedInvite(code)
	}
}

// regreetOwnDevices re-greets every connected device of this account, so that
// whatever the hello now carries — a guild created or joined right now, a
// profile just edited — reaches them immediately instead of on the next
// reconnect. The greet claim is released first because it is per-connection
// and would otherwise swallow the second hello.
func (s *Service) regreetOwnDevices() {
	for _, p := range s.host.Peers() {
		if !s.ownDevice(p) {
			continue
		}
		s.greeted.release(p)
		go s.greet(p)
	}
}

// ingestHello takes in the answer to a hello of ours.
func (s *Service) ingestHello(from peer.ID, raw []byte) {
	s.ingestHelloFrom(from, raw, false)
}

// ingestHelloFrom takes in a hello frame from p: one p sent us unasked
// (handleHello, asked) or p's answer to ours.
func (s *Service) ingestHelloFrom(from peer.ID, raw []byte, asked bool) {
	var f helloFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	// Deliberately after the credential checks below would be too late: those
	// return early for a frame carrying no certificate, and a re-greet from a
	// device we already know is exactly that. ownDevice is what gates both the
	// invites and the profile.
	defer func() {
		// After the certificate below is learnt, so that a device this very
		// hello places as ours has its Session recorded too.
		s.notePeerSession(from, f.Session, asked)
		// After the certificate below is learnt: the sender must be placed as
		// the account that signed what it carries.
		s.adoptPeerRevocations(from, f.AccountRevoked)
		go func() {
			// Leaves first: an offer for a guild the user has left elsewhere
			// must not race the leave that should take it away. Seals before
			// offers: a pairing DM taken from them is closed from the start.
			s.adoptAgentSeals(from, f.AgentSeals)
			s.followSiblingLeaves(from, f.Left)
			s.redeemOfferedInvites(from, f.GuildInvites, f.Arrived)
		}()
		go func() {
			// A device of ours offering a stamp holds that stamp: nothing older
			// needs telling to it.
			if f.ProfileAt > 0 && s.ownDevice(from) {
				s.ownProfile.offered(from, f.ProfileAt)
			}
			// The inline copy first: when it is there it is the same profile,
			// and adopting it makes the stamp the hint is compared with current.
			s.adoptOfferedProfile(from, f.Profile)
			s.fetchOwnProfile(from, f.ProfileAt)
		}()
		go s.adoptOfferedReadMarks(from, f.ReadMarks)
		go s.adoptOfferedReceiptsPref(from, f.Receipts)
		go s.adoptOfferedHides(from, f)
		go s.adoptOfferedContacts(from, f.Contacts)
		go s.adoptOfferedChatPrefs(from, f.ChatPrefs)
		s.adoptOfferedTypingPref(from, f.TypingOn, f.TypingAt)
	}()
	// A revocation naming THIS device is the one thing we act on before anything
	// else, since acting on it means we stop existing.
	if f.Revoked != nil {
		s.applyRevocation(f.Revoked)
	}
	if len(f.Credential) == 0 {
		return
	}
	// The proof. The connection is Noise-authenticated to `from`'s key, so
	// requiring the certificate to name that key means a peer can only ever claim
	// its own account-signed cert. Without this check a hello would be a way to
	// impersonate any account by replaying its public certificate.
	if !credentialBoundToPeer(f.Credential, from) {
		return
	}
	cert, isDevice := identity.ParseDeviceCert(f.Credential)
	// A device we unlinked stays recognisable to US — we still hold its record,
	// which is how the revocation reaches it — but it must not be re-adopted as
	// this account by the very hello that brings it back. Without this, unlinking
	// undid itself the moment the device reconnected.
	if isDevice && (s.deviceIsRevoked(cert.DevicePub) || s.certRevoked(cert)) {
		return
	}
	before := s.presence(from).Fingerprint
	s.noteProvenPeer(from, accountFingerprintOf(f.Credential))
	s.learnDeviceCert(f.Credential)
	s.noteChanSealCap(accountFingerprintOf(f.Credential), from.String(), f.ChanSeal)
	// The original device dials with the bare account key, a linked one with
	// a certificate; both are ours when the account is.
	if accountFingerprintOf(f.Credential) == s.id.Fingerprint() {
		s.noteOwnDoorCap(from.String(), f.Door)
	}
	if isDevice {
		// If it's one of OURS, write it down — so this recognition survives
		// restarts even when the device's leaf is in no roster we can read.
		// noteOwnDevice ignores anything signed by another account.
		s.noteOwnDevice(cert, f.Name, f.AppVersion, true)
	}
	if after := s.presence(from).Fingerprint; after != before {
		s.peerResolved(from)
	}
}

// deviceLabel is the human name this install goes by in its own account's device
// list. It comes off our own certificate; an install that was never linked has
// none, and LinkedDevices names that row itself ("Original device").
func (s *Service) deviceLabel() string {
	if cert, ok := identity.ParseDeviceCert(s.myCredential); ok && cert.DeviceName != "" {
		return cert.DeviceName
	}
	return ""
}

// peerResolved runs everything that was skipped while a peer was unplaceable.
//
// This is the half that the certificate exchange alone would not fix. The
// connect path makes three judgements at connect time — is this presence worth
// showing, is this peer worth remembering, is this peer worth syncing from — and
// all three answer "no" for a device we cannot place. Nothing re-ran them, so a
// mapping learned thirty seconds later changed nothing until the next connect.
func (s *Service) peerResolved(p peer.ID) {
	pp := s.presence(p)
	if !s.knownContact(pp.Fingerprint) {
		return
	}
	go func() {
		s.emitPeerUp(pp)                // the presence event the gate swallowed
		s.recordPeer(p, pp.Fingerprint) // protect + remember: they're one of ours
		s.announceProfileAll()
		s.reannounceVoice()
		s.reofferOnCommitterConnect(p) // a committer we could not offer for
		s.syncFromPeer(p)              // the catch-up the connect tail declined to attempt
		s.healStrandedGuilds()
	}()
}
