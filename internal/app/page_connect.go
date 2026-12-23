package app

// Slice 5: connecting (SOCIAL §3.7). One device mints a page code
// (PageCodeMake); the other redeems it (PageCodeRedeem) by dialling the
// minting device and running four messages on one stream:
//
//  1. scanner → issuer: the code's id, the mode the scanner decoded, its
//     challenge, an ephemeral ML-KEM-768 encapsulation key and X25519 key;
//  2. issuer → scanner: its challenge and proof, the ML-KEM ciphertext, its
//     X25519 key, and its grant sealed under the pair key P;
//  3. scanner → issuer: its proof and its grant sealed under P;
//  4. issuer → scanner: PairAck(P), once it has added the contact.
//
// P is pages.PairKey over every value of messages 1 and 2 and both peer
// ids. The code is spent when the scanner's proof is good, so a code
// redeems once. Each grant's credential must belong to the device at the
// other end of the stream (credentialBoundToPeer), and the contact is the
// SHA-256 of its account key. A contact already in the table that connects
// again is a re-pair (pageRepairWith): the new pair key and grant replace
// the old, and its bound door slots are let go (N3). "Met" holds only for a
// code shown in person and, on the scanner's side, read by camera.
//
// The messages are JSON with one encoding; anything else ends the
// exchange. Codes live in memory only: a restart forgets them.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/identity"
	cnet "github.com/ZahakJ/concord/internal/net"
	"github.com/ZahakJ/concord/internal/pages"
)

var (
	// ErrPairProof is a connection whose other side did not prove the code,
	// or whose acknowledgement was not made with the pair key.
	ErrPairProof = errors.New("the other device could not prove it holds that code")
	// ErrPairCred is a grant whose credential is not the device's at the
	// other end of the connection.
	ErrPairCred = errors.New("the other device's grant does not belong to it")
	// ErrPairSelf is a code of this account's own.
	ErrPairSelf = errors.New("that code is your own")
	// ErrPairNoIdentity is connecting on a device with no identity or host.
	ErrPairNoIdentity = errors.New("this device cannot connect yet: it has no identity on the network")
	// ErrPairBusy is a code another device is redeeming now.
	ErrPairBusy = errors.New("that code is being redeemed by someone else right now")
	// ErrPairNoCode is an issuer that holds no live code (fix round 5:
	// it listens only while one lives): the code was used, is past its
	// life, or the other device runs a Concord without Social.
	ErrPairNoCode = errors.New("the other device holds no open code: it was used or has expired, or that device cannot connect pages")
	// ErrPairOwnSlots is a grant that names this page's own slots as the
	// contact's (fix round 5).
	ErrPairOwnSlots = errors.New("the other device's page names your page's slots as its own")
	// ErrPairRefused is an issuer that said no, for a reason not its own.
	ErrPairRefused = errors.New("the other device refused the connection")
)

// maxPageCodes is how many codes a device holds at once; minting another
// drops the oldest.
const maxPageCodes = 8

// pagePairConn is one connecting exchange: cnet.PagePairStream, or a pipe
// in tests.
type pagePairConn interface {
	Send([]byte) error
	Recv() ([]byte, error)
	Close() error
}

// pagePairState is the connecting side's state, under its own lock (taken
// after pg.mu, never before it).
type pagePairState struct {
	mu    sync.Mutex
	codes map[string]*pageIssued // by hex KID
	// self (tests) is this device's peer id; empty uses the host's.
	self string
	// dial (tests) reaches a code's issuer instead of the host.
	dial func(ctx context.Context, c *pages.Code) (pagePairConn, error)
	// listen (tests) is the issuer's handler registered (true) or not;
	// nil registers it on the host. on is what it was last told, and
	// timer runs pagePairSync at the next code's end.
	listen func(on bool)
	on     bool
	timer  *time.Timer
}

type pageIssued struct {
	secret []byte
	mode   pages.Mode
	made   time.Time
	busy   bool
	used   bool
}

// The messages.
type pairHello struct {
	KID   []byte     `json:"kid"`
	Mode  pages.Mode `json:"mode"`
	Nonce []byte     `json:"n"`
	EK    []byte     `json:"ek"`
	X     []byte     `json:"x"`
}

type pairAnswer struct {
	Err   string `json:"err,omitempty"`
	Nonce []byte `json:"n,omitempty"`
	Proof []byte `json:"proof,omitempty"`
	CT    []byte `json:"ct,omitempty"`
	X     []byte `json:"x,omitempty"`
	Grant []byte `json:"grant,omitempty"`
}

type pairFinish struct {
	Proof []byte `json:"proof"`
	Grant []byte `json:"grant"`
}

type pairAck struct {
	Err string `json:"err,omitempty"`
	Ack []byte `json:"ack,omitempty"`
}

// The refusals an issuer names in message 2 or 4.
const (
	pairErrUsed    = "used"
	pairErrExpired = "expired"
	pairErrUnknown = "unknown"
	pairErrBusy    = "busy"
	pairErrFailed  = "failed"
)

func pairErrOf(code string) error {
	switch code {
	case pairErrUsed:
		return pages.ErrCodeUsed
	case pairErrExpired:
		return pages.ErrCodeExpired
	case pairErrUnknown:
		return pages.ErrCodeBad
	case pairErrBusy:
		return ErrPairBusy
	}
	return ErrPairRefused
}

// pairDecode takes a message only in the one encoding pairEncode writes.
func pairDecode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.More() {
		return pages.ErrBad
	}
	again, err := json.Marshal(v)
	if err != nil || !bytes.Equal(again, b) {
		return pages.ErrBad
	}
	return nil
}

func pairSend(c pagePairConn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Send(b)
}

func pairRecv(c pagePairConn, v any) error {
	b, err := c.Recv()
	if err != nil {
		return err
	}
	return pairDecode(b, v)
}

// pagePeer is this device's peer id.
func (s *Service) pagePeer() string {
	if s.pg.pair.self != "" {
		return s.pg.pair.self
	}
	if s.host != nil {
		return s.host.PeerID().String()
	}
	return ""
}

// PageCodeMake mints a page code (§3.7): ModeMeet to show in person (two
// minutes), ModeLink to send another way (a day). The page is made first
// if there is none: the grant names its doors.
func (s *Service) PageCodeMake(mode pages.Mode) (string, error) {
	done, err := s.pageReady()
	if err != nil {
		return "", err
	}
	err = s.pageEnsure()
	done()
	if err != nil {
		return "", err
	}
	self := s.pagePeer()
	if self == "" || len(s.myCredential) == 0 {
		return "", ErrPairNoIdentity
	}
	var addrs, boot []string
	if s.host != nil {
		boot = LoadNetConfig(s.dataDir).Bootstrap
		addrs = codeAddrs(s.host.AddrInfo().Addrs, boot)
	}
	now := s.pageNow()
	c, err := pages.NewCode(mode, self, addrs, boot, now)
	if err != nil {
		return "", err
	}
	p := &s.pg.pair
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.codes == nil {
		p.codes = map[string]*pageIssued{}
	}
	for k, ic := range p.codes {
		if ic.used || now.After(ic.made.Add(ic.mode.TTL())) {
			delete(p.codes, k)
		}
	}
	for len(p.codes) >= maxPageCodes {
		var oldest string
		for k, ic := range p.codes {
			if oldest == "" || ic.made.Before(p.codes[oldest].made) {
				oldest = k
			}
		}
		delete(p.codes, oldest)
	}
	p.codes[hex.EncodeToString(pages.KID(c.Secret))] = &pageIssued{secret: c.Secret, mode: mode, made: now}
	s.pagePairSyncLocked()
	return c.Encode(), nil
}

// pagePairSync registers the issuer's side of connecting while this
// device holds a live code, and unregisters it once none is (fix round 5,
// the page-pair leak): a live code is one not used and within its life;
// codes past their life are dropped, and a timer comes back at the next
// live one's end. With no live code the node
// names no Social protocol to anyone (identify), and a stream for it gets
// libp2p's stock "protocol not supported".
func (s *Service) pagePairSync() {
	p := &s.pg.pair
	p.mu.Lock()
	defer p.mu.Unlock()
	s.pagePairSyncLocked()
}

func (s *Service) pagePairSyncLocked() {
	p := &s.pg.pair
	now := s.pageNow()
	var next time.Duration
	live := 0
	for k, ic := range p.codes {
		left := ic.made.Add(ic.mode.TTL()).Sub(now)
		switch {
		case left < 0:
			delete(p.codes, k)
		case !ic.used:
			// A used code is kept to its end, so an exchange that reaches
			// it (while another code keeps the handler) is told "used".
			live++
			if next == 0 || left < next {
				next = left + time.Second
			}
		}
	}
	on := live > 0 && s.socialOn()
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if on {
		p.timer = time.AfterFunc(next, s.pagePairSync)
	}
	if on == p.on {
		return
	}
	p.on = on
	switch {
	case p.listen != nil:
		p.listen(on)
	case s.host == nil:
	case on:
		s.host.HandlePagePair(func(ctx context.Context, st *cnet.PagePairStream) {
			_ = s.pagePairServe(ctx, st, st.Remote().String())
		})
	default:
		s.host.UnhandlePagePair()
	}
}

// pageCodeTake finds the code a scanner names and holds it for this
// exchange.
func (s *Service) pageCodeTake(kid []byte) (*pageIssued, string) {
	p := &s.pg.pair
	p.mu.Lock()
	defer p.mu.Unlock()
	ic := p.codes[hex.EncodeToString(kid)]
	switch {
	case ic == nil:
		return nil, pairErrUnknown
	case ic.used:
		return nil, pairErrUsed
	case s.pageNow().After(ic.made.Add(ic.mode.TTL())):
		return nil, pairErrExpired
	case ic.busy:
		return nil, pairErrBusy
	}
	ic.busy = true
	return ic, ""
}

func (s *Service) pageCodeLet(ic *pageIssued, spent bool) {
	p := &s.pg.pair
	p.mu.Lock()
	ic.busy = false
	ic.used = ic.used || spent
	s.pagePairSyncLocked() // a code redeemed: the handler goes with the last
	p.mu.Unlock()
}

// pageGrantOwn is this page's grant (§3.7): this device's credential, the
// two door slots and the pictures' slot, the record's stores, the token
// keys this device holds for them, and the reach. Callers hold pg.mu.
func (s *Service) pageGrantOwn() (pages.Grant, error) {
	st := s.pg.st
	if st.self == nil {
		return pages.Grant{}, ErrPageNoPage
	}
	if len(s.myCredential) == 0 {
		return pages.Grant{}, ErrPairNoIdentity
	}
	O := st.self.Rec.owner()
	g := pages.Grant{Cred: bytes.Clone(s.myCredential)}
	for _, r := range pageRings {
		sl := pages.SlotOf(pages.DoorSigner(O, r).Public().(ed25519.PublicKey))
		g.Doors = append(g.Doors, sl[:])
	}
	bl := pages.SlotOf(pages.BlobSigner(O).Public().(ed25519.PublicKey))
	g.Blob = bl[:]
	for _, p := range st.self.Rec.Stores {
		if _, err := pageStoreID(p); err == nil && len(g.Stores) < pages.MaxGrantStores {
			g.Stores = append(g.Stores, p)
		}
	}
	slices.Sort(g.Stores)
	g.Stores = slices.Compact(g.Stores)
	for id, ps := range st.stores {
		if len(ps.KeyPub) > 0 && len(ps.KeyPub) <= pages.MaxGrantKey && len(g.Keys) < pages.MaxGrantStores {
			g.Keys = append(g.Keys, pages.GrantKey{Node: id, Key: bytes.Clone(ps.KeyPub)})
		}
	}
	slices.SortFunc(g.Keys, func(a, b pages.GrantKey) int { return strings.Compare(a.Node, b.Node) })
	if s.dataDir != "" {
		for _, b := range LoadNetConfig(s.dataDir).Bootstrap {
			if b = strings.TrimSpace(b); b != "" && len(b) <= 512 && !strings.ContainsAny(b, "\x00\r\n") && len(g.Reach.Rendezvous) < pages.MaxGrantReach {
				g.Reach.Rendezvous = append(g.Reach.Rendezvous, b)
			}
		}
	}
	if s.id != nil {
		g.Reach.Devices = [][]byte{bytes.Clone(s.id.DevicePublicKey())}
	}
	return g, nil
}

// pageGrantAccount is the account key a grant speaks for, if its
// credential belongs to the device at the other end (peerID) and is not
// revoked by anything this device has seen (§3.8; fix round 5, M3: an
// unlinked device of a contact neither connects nor re-pairs as the
// account). Both sides call it on the other's grant.
func (s *Service) pageGrantAccount(g *pages.Grant, peerID string) ([]byte, error) {
	p, err := peer.Decode(peerID)
	if err != nil || !credentialBoundToPeer(g.Cred, p) || s.leafRevoked(g.Cred) {
		return nil, ErrPairCred
	}
	acct := identity.AccountKeyOf(g.Cred)
	if len(acct) != ed25519.PublicKeySize {
		return nil, ErrPairCred
	}
	return acct, nil
}

// pageConnected adds (or re-pairs) the contact whose account is acct with
// the pair key P and its grant g. It returns the contact's id.
func (s *Service) pageConnected(ctx context.Context, acct []byte, P [pages.KeySize]byte, g *pages.Grant, met bool) (string, error) {
	done, err := s.pageReady()
	if err != nil {
		return "", err
	}
	defer done()
	if err := s.pageEnsure(); err != nil {
		return "", err
	}
	if bytes.Equal(acct, identity.AccountKeyOf(s.myCredential)) {
		return "", ErrPairSelf
	}
	if s.pageGrantNamesOwn(g) {
		return "", ErrPairOwnSlots
	}
	id := pages.ContactID(sha256.Sum256(acct))
	key := contactKey(id)
	st := s.pg.st
	if c, ok := st.contacts[key]; ok && !c.Gone {
		// A contact connecting again: a re-pair (N3). Its publish is the
		// one that gives the new pair key a row.
		if err := s.pageRepairWith(ctx, id, P, g); err != nil && st.contacts[key].Pair == c.Pair {
			return "", err
		}
		return key, nil
	}
	if err := s.pageAddContact(id, P, met); err != nil {
		return "", err
	}
	cl := &pageClaim{Grant: g}
	if err := s.pageSave(pageOp(pkClaim, key, cl)); err != nil {
		return "", err
	}
	st.claims[key] = cl
	s.pageReadForget(key)
	s.pageTellNotes()
	// The new contact's row goes into the current doors (no epoch, §3.7);
	// a store not reachable now has it at the next publish.
	_ = s.pagePublish(ctx, false)
	return key, nil
}

// pageGrantNamesOwn says whether a contact's grant names one of this
// page's own door slots, or its pictures' slot (fix round 5): its doors
// would be this page's, opened with the pair key, and shown as the
// contact's. Callers hold pg.mu, with the page made.
func (s *Service) pageGrantNamesOwn(g *pages.Grant) bool {
	O := s.pg.st.self.Rec.owner()
	for _, r := range pageRings {
		if s.pageOwnDoor(g.Door(r)) {
			return true
		}
	}
	return g.BlobSlot() == pages.SlotOf(pages.BlobSigner(O).Public().(ed25519.PublicKey))
}

// pagePairServe is the issuer's side of one exchange, on conn from the
// device remote (its peer id as the secure channel authenticated it).
func (s *Service) pagePairServe(ctx context.Context, conn pagePairConn, remote string) error {
	defer conn.Close()
	if !s.socialOn() {
		// The switch turned off with a code live: the handler goes now,
		// not at the code's end (fix round 5 r2, L-d).
		s.pagePairSync()
		return ErrSocialOff
	}
	self := s.pagePeer()
	var h pairHello
	if err := pairRecv(conn, &h); err != nil {
		return err
	}
	if len(h.KID) != 8 || len(h.Nonce) != pages.ChallengeSize || len(h.EK) != mlkem.EncapsulationKeySize768 || len(h.X) != 32 || self == "" || remote == self {
		return pages.ErrBad
	}
	ic, why := s.pageCodeTake(h.KID)
	if ic == nil {
		_ = pairSend(conn, pairAnswer{Err: why})
		return pairErrOf(why)
	}
	spent := false
	defer func() { s.pageCodeLet(ic, spent) }()
	in, err := pages.Challenge()
	if err != nil {
		return err
	}
	secret := [pages.SecretSize]byte(ic.secret)
	f := pages.PairFrames{Mode: ic.mode, KID: h.KID, ScannerNonce: h.Nonce, IssuerNonce: in,
		IssuerPeer: self, ScannerPeer: remote, EncapKey: h.EK, ScannerX: h.X}
	P, err := pages.PairIssue(&f, secret)
	if err != nil {
		return err
	}
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	err = s.pageEnsure()
	var own pages.Grant
	if err == nil {
		own, err = s.pageGrantOwn()
	}
	done()
	if err != nil {
		_ = pairSend(conn, pairAnswer{Err: pairErrFailed})
		return err
	}
	sealed, err := pages.SealGrant(P, pages.RoleIssuer, own)
	if err != nil {
		return err
	}
	if err := pairSend(conn, pairAnswer{Nonce: in, Proof: pages.IssuerProof(ic.secret, ic.mode, h.Nonce, in, self, remote),
		CT: f.Ciphertext, X: f.IssuerX, Grant: sealed}); err != nil {
		return err
	}
	var fin pairFinish
	if err := pairRecv(conn, &fin); err != nil {
		return err
	}
	if !pages.ProofEqual(fin.Proof, pages.ScannerProof(ic.secret, ic.mode, h.Nonce, in, self, remote)) {
		return ErrPairProof
	}
	spent = true // proved: the code is used, whatever follows
	theirs, err := pages.OpenGrant(P, pages.RoleScanner, fin.Grant)
	if err != nil {
		_ = pairSend(conn, pairAck{Err: pairErrFailed})
		return err
	}
	acct, err := s.pageGrantAccount(theirs, remote)
	if err != nil {
		_ = pairSend(conn, pairAck{Err: pairErrFailed})
		return err
	}
	if _, err := s.pageConnected(ctx, acct, P, theirs, ic.mode == pages.ModeMeet); err != nil {
		_ = pairSend(conn, pairAck{Err: pairErrFailed})
		return err
	}
	return pairSend(conn, pairAck{Ack: pages.PairAck(P)})
}

// pagePairDial reaches a code's issuer.
func (s *Service) pagePairDial(ctx context.Context, c *pages.Code) (pagePairConn, error) {
	if s.pg.pair.dial != nil {
		return s.pg.pair.dial(ctx, c)
	}
	if s.host == nil {
		return nil, ErrPairNoIdentity
	}
	id, err := peer.Decode(c.PeerID)
	if err != nil {
		return nil, pages.ErrCodeBad
	}
	var addrs []multiaddr.Multiaddr
	for _, a := range c.Addrs {
		if m, err := multiaddr.NewMultiaddr(a); err == nil {
			addrs = append(addrs, m)
		}
	}
	conn, err := s.host.OpenPagePair(ctx, peer.AddrInfo{ID: id, Addrs: addrs})
	if errors.Is(err, cnet.ErrLinkPeerTooOld) {
		// The issuer names the protocol only while it holds a live code
		// (pagePairSync): none is used, past its life, or never made.
		return nil, ErrPairNoCode
	}
	return conn, err
}

// PageCodeRedeem redeems a page code (§3.7): it dials the device that
// minted it, and on success the two are contacts. camera is true only for
// a code read by camera or NFC; "met" needs it and a code shown in person.
// It returns the new contact's id.
func (s *Service) PageCodeRedeem(ctx context.Context, code string, camera bool) (string, error) {
	if !s.socialOn() {
		return "", ErrSocialOff
	}
	c, err := pages.DecodeCode(code, s.pageNow())
	if err != nil {
		return "", err
	}
	self := s.pagePeer()
	if self == "" || len(s.myCredential) == 0 {
		return "", ErrPairNoIdentity
	}
	if c.PeerID == self {
		return "", ErrPairSelf
	}
	done, err := s.pageReady()
	if err != nil {
		return "", err
	}
	err = s.pageEnsure()
	var own pages.Grant
	if err == nil {
		own, err = s.pageGrantOwn()
	}
	done()
	if err != nil {
		return "", err
	}
	sc, err := pages.NewPairScanner()
	if err != nil {
		return "", err
	}
	sn, err := pages.Challenge()
	if err != nil {
		return "", err
	}
	conn, err := s.pagePairDial(ctx, c)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	kid := pages.KID(c.Secret)
	if err := pairSend(conn, pairHello{KID: kid, Mode: c.Mode, Nonce: sn, EK: sc.EncapKey(), X: sc.X()}); err != nil {
		return "", err
	}
	var ans pairAnswer
	if err := pairRecv(conn, &ans); err != nil {
		return "", err
	}
	if ans.Err != "" {
		return "", pairErrOf(ans.Err)
	}
	if len(ans.Nonce) != pages.ChallengeSize || len(ans.CT) != mlkem.CiphertextSize768 || len(ans.X) != 32 {
		return "", pages.ErrBad
	}
	if !pages.ProofEqual(ans.Proof, pages.IssuerProof(c.Secret, c.Mode, sn, ans.Nonce, c.PeerID, self)) {
		return "", ErrPairProof
	}
	f := pages.PairFrames{Mode: c.Mode, KID: kid, ScannerNonce: sn, IssuerNonce: ans.Nonce, IssuerPeer: c.PeerID,
		ScannerPeer: self, EncapKey: sc.EncapKey(), ScannerX: sc.X(), Ciphertext: ans.CT, IssuerX: ans.X}
	P, err := sc.Finish(f, [pages.SecretSize]byte(c.Secret))
	if err != nil {
		return "", err
	}
	theirs, err := pages.OpenGrant(P, pages.RoleIssuer, ans.Grant)
	if err != nil {
		return "", err
	}
	acct, err := s.pageGrantAccount(theirs, c.PeerID)
	if err != nil {
		return "", err
	}
	mine, err := pages.SealGrant(P, pages.RoleScanner, own)
	if err != nil {
		return "", err
	}
	if err := pairSend(conn, pairFinish{Proof: pages.ScannerProof(c.Secret, c.Mode, sn, ans.Nonce, c.PeerID, self), Grant: mine}); err != nil {
		return "", err
	}
	var ack pairAck
	if err := pairRecv(conn, &ack); err != nil {
		return "", err
	}
	if ack.Err != "" {
		return "", pairErrOf(ack.Err)
	}
	if !pages.ProofEqual(ack.Ack, pages.PairAck(P)) {
		return "", ErrPairProof
	}
	return s.pageConnected(ctx, acct, P, theirs, camera && c.Mode == pages.ModeMeet)
}
