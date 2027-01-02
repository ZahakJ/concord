package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/mailbox"
	cnet "github.com/ZahakJ/concord/internal/net"
)

// linkjournal.go: a record of this device's links, so that "my messages
// arrived late" can be answered from evidence instead of guesswork.
//
// The desktop core logged nowhere, and on 31 Dec a late-message report could
// not be tied to anything: whether the link to the other device was direct or
// relayed, whether it dropped, whether the sender deposited in the mailbox
// because it saw nobody, or whether the recipient's drain failed. Each of
// those is now a line here, kept in memory (the last linkRingSize lines) and
// in a small file in the app's own data directory, and readable in Settings
// › Connection › Stats & diagnostics through LinkDiagnostics.
//
// What a line holds: the time, what happened, the peer as the Stats view
// names it (its peer id and the account fingerprint behind it), and the kind
// of each connection (direct-v4 / direct-v6 / relay, and the door: tcp,
// quic, wss...). What it never holds: an address, a message, a message or
// envelope id, a mailbox tag, a name. Nothing is sent anywhere; Copy
// diagnostics is the only way a line leaves the device, and the person does
// that. Only links to the rendezvous, to this account's devices and to
// devices of people this device knows (knownContact, the Stats view's own
// test) are recorded: the DHT's hundreds of strangers are not.

const (
	// linkRingSize is how many lines are kept in memory.
	linkRingSize = 4096
	// linkFileCap is the size at which the file is rotated: the current file
	// becomes linkLogOld (replacing the one before) and a new one starts, so
	// the two together never pass 2 × linkFileCap.
	linkFileCap  = 1 << 20
	linkLogName  = "linklog.jsonl"
	linkLogOld   = "linklog.1.jsonl"
	linkCoalesce = time.Minute
	// linkQueue is how many connection changes wait for the journal's
	// goroutine; past it a change is counted as dropped, never blocking the
	// transport's notification path.
	linkQueue = 512
	// linkPendingMax bounds the peers waiting to be placed (linkWorker).
	linkPendingMax = 4096
)

// Link events.
const (
	linkStarted      = "core started"
	linkUp           = "link up"
	linkDown         = "link down"
	linkChanged      = "link changed"
	linkDeposited    = "deposited in mailbox (not connected)"
	linkDepositFail  = "mailbox deposit failed"
	linkDrainFailed  = "mailbox drain failed"
	linkDrainRefused = "mailbox drain refused"
	linkDrained      = "mailbox drained"
)

// LinkEntry is one line of the journal.
type LinkEntry struct {
	At    int64  `json:"at"` // unix milliseconds
	Event string `json:"event"`
	// Peer is the libp2p peer id, as the Stats view shows it; Account the
	// fingerprint of the account behind it. Empty for the device's own
	// events (a reservation, a drain).
	Peer    string `json:"peer,omitempty"`
	Account string `json:"account,omitempty"`
	// Role: "rendezvous", "own device" or "member".
	Role string `json:"role,omitempty"`
	// Kinds: the kinds of connection to the peer after the event, " + "
	// between them and "×n" after a kind n connections share
	// (cnet.LinkKinds); Was: before it. A change in a count alone is not an
	// event.
	Kinds  string `json:"kinds,omitempty"`
	Was    string `json:"was,omitempty"`
	Reason string `json:"reason,omitempty"`
	// N: for a count (envelopes drained), the count; for a repeated event
	// written at most once a minute, how many happened since the last line
	// written for it, this one included.
	N int64 `json:"n,omitempty"`
}

// LinkNow is one peer's links as the journal last saw them.
type LinkNow struct {
	Peer    string `json:"peer"`
	Account string `json:"account,omitempty"`
	Role    string `json:"role"`
	Kinds   string `json:"kinds"`
	Since   int64  `json:"since"` // unix milliseconds
}

// LinkDiagnostics is the LinkDiagnostics answer.
type LinkDiagnostics struct {
	Started int64            `json:"started"` // unix milliseconds
	Counts  map[string]int64 `json:"counts"`  // since Started
	Links   []LinkNow        `json:"links"`
	Recent  []LinkEntry      `json:"recent"` // oldest first
	Held    int              `json:"held"`   // lines in memory
	// FileBytes is what the two files take on disk together.
	FileBytes int64 `json:"fileBytes"`
	// Dropped counts connection changes that found the queue full.
	Dropped int64 `json:"dropped,omitempty"`
}

type linkBurst struct {
	last time.Time
	n    int64
}

type linkJournal struct {
	mu      sync.Mutex
	ring    []LinkEntry
	head    int // next slot once the ring is full
	counts  map[string]int64
	bursts  map[string]*linkBurst
	links   map[string]LinkNow
	started time.Time
	dropped int64

	dir     string
	f       *os.File
	size    int64
	fileCap int64
	now     func() time.Time
}

// openLinkJournal opens the journal kept in dir, reading back what the files
// hold from earlier runs. A journal whose file cannot be opened still keeps
// its ring; dir "" keeps only the ring.
func openLinkJournal(dir string) *linkJournal {
	j := &linkJournal{
		counts: map[string]int64{}, bursts: map[string]*linkBurst{}, links: map[string]LinkNow{},
		dir: dir, fileCap: linkFileCap, now: time.Now,
	}
	j.started = j.now()
	if dir != "" {
		for _, name := range []string{linkLogOld, linkLogName} {
			j.readBack(filepath.Join(dir, name))
		}
		j.openFile()
	}
	j.add(LinkEntry{Event: linkStarted})
	return j
}

func (j *linkJournal) readBack(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, linkFileCap+4096))
	sc.Buffer(make([]byte, 4096), 64<<10)
	for sc.Scan() {
		var e LinkEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.At > 0 && e.Event != "" {
			j.push(e)
		}
	}
}

func (j *linkJournal) openFile() {
	path := filepath.Join(j.dir, linkLogName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Printf("concord/app: link journal: not kept on disk: %v", err)
		return
	}
	// A file made before the mode was set, or copied in, is put back to 0600.
	_ = f.Chmod(0o600)
	if fi, err := f.Stat(); err == nil {
		j.size = fi.Size()
	}
	j.f = f
}

func (j *linkJournal) push(e LinkEntry) {
	if len(j.ring) < linkRingSize {
		j.ring = append(j.ring, e)
		return
	}
	j.ring[j.head] = e
	j.head = (j.head + 1) % linkRingSize
}

// add records e now. Callers outside hold no lock.
func (j *linkJournal) add(e LinkEntry) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.addLocked(e)
}

func (j *linkJournal) addLocked(e LinkEntry) {
	if e.At == 0 {
		e.At = j.now().UnixMilli()
	}
	j.counts[e.Event]++
	j.push(e)
	j.writeLocked(e)
}

// addBurst records e at most once a linkCoalesce per key, with N set to how
// many came since the last line written for the key.
func (j *linkJournal) addBurst(key string, e LinkEntry) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	b := j.bursts[key]
	if b == nil {
		if len(j.bursts) > 4*linkRingSize { // a bound, never reached in use
			j.bursts = map[string]*linkBurst{}
		}
		b = &linkBurst{}
		j.bursts[key] = b
	}
	b.n++
	if !b.last.IsZero() && now.Sub(b.last) < linkCoalesce {
		j.counts[e.Event]++
		return
	}
	e.N, b.n, b.last = b.n, 0, now
	j.addLocked(e)
}

func (j *linkJournal) writeLocked(e LinkEntry) {
	if j.f == nil {
		return
	}
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	line = append(line, '\n')
	if j.size+int64(len(line)) > j.fileCap {
		_ = j.f.Close()
		j.f = nil
		_ = os.Rename(filepath.Join(j.dir, linkLogName), filepath.Join(j.dir, linkLogOld))
		j.size = 0
		j.openFile()
		if j.f == nil {
			return
		}
	}
	if n, err := j.f.Write(line); err == nil {
		j.size += int64(n)
	}
}

// observe records p's links as they are now, if they changed.
func (j *linkJournal) observe(p, account, role, kinds string, at time.Time) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	prev, had := j.links[p]
	if prev.Kinds == kinds {
		return
	}
	// A second connection of a kind already there (mDNS dials every address
	// a LAN peer has) changes how many, not how the peer is reached: the
	// count is kept for the view, and no line is written.
	if had && kinds != "" && cnet.LinkShape(prev.Kinds) == cnet.LinkShape(kinds) {
		prev.Kinds = kinds
		j.links[p] = prev
		return
	}
	e := LinkEntry{At: at.UnixMilli(), Peer: p, Account: account, Role: role, Kinds: kinds, Was: prev.Kinds}
	switch {
	case !had:
		e.Event = linkUp
	case kinds == "":
		e.Event = linkDown
	default:
		e.Event = linkChanged
	}
	if kinds == "" {
		delete(j.links, p)
	} else {
		j.links[p] = LinkNow{Peer: p, Account: account, Role: role, Kinds: kinds, Since: e.At}
	}
	j.addLocked(e)
}

func (j *linkJournal) tracked(p string) (LinkNow, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	l, ok := j.links[p]
	return l, ok
}

func (j *linkJournal) drop() {
	j.mu.Lock()
	j.dropped++
	j.mu.Unlock()
}

// snapshot is the LinkDiagnostics answer with at most limit recent lines.
func (j *linkJournal) snapshot(limit int) LinkDiagnostics {
	if j == nil {
		return LinkDiagnostics{Counts: map[string]int64{}}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	out := LinkDiagnostics{Started: j.started.UnixMilli(), Counts: map[string]int64{}, Held: len(j.ring), Dropped: j.dropped}
	for k, v := range j.counts {
		out.Counts[k] = v
	}
	for _, l := range j.links {
		out.Links = append(out.Links, l)
	}
	sort.Slice(out.Links, func(a, b int) bool { return out.Links[a].Peer < out.Links[b].Peer })
	ordered := make([]LinkEntry, 0, len(j.ring))
	ordered = append(ordered, j.ring[j.head:]...)
	ordered = append(ordered, j.ring[:j.head]...)
	if limit <= 0 || limit > len(ordered) {
		limit = len(ordered)
	}
	out.Recent = ordered[len(ordered)-limit:]
	if j.dir != "" {
		for _, name := range []string{linkLogName, linkLogOld} {
			if fi, err := os.Stat(filepath.Join(j.dir, name)); err == nil {
				out.FileBytes += fi.Size()
			}
		}
	}
	return out
}

func (j *linkJournal) close() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f != nil {
		_ = j.f.Close()
		j.f = nil
	}
}

// removeLinkJournal deletes the journal's files from dataDir (resetDataIn).
func removeLinkJournal(dataDir string) error {
	var errs []error
	for _, name := range []string{linkLogName, linkLogOld} {
		if err := os.Remove(filepath.Join(dataDir, name)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ---- the Service's side ----------------------------------------------------

// startLinkJournal opens the journal and starts listening to the transport.
func (s *Service) startLinkJournal() {
	s.links = openLinkJournal(s.dataDir)
	s.linkQ = make(chan peer.ID, linkQueue)
	s.host.OnConnChange(func(p peer.ID) {
		select {
		case s.linkQ <- p:
		default:
			s.links.drop()
		}
	})
	s.host.OnRelayReservation(func(event, reason string) {
		if event == cnet.ReservationGained || event == cnet.ReservationLost {
			s.links.add(LinkEntry{Event: event})
			return
		}
		// AutoRelay retries a refusal on its own beat, and tries every
		// candidate: one line a minute per reason says enough.
		s.links.addBurst(event+"\x00"+reason, LinkEntry{Event: event, Reason: reason})
	})
	// Whatever connected before the journal was listening.
	for _, p := range s.host.Peers() {
		select {
		case s.linkQ <- p:
		default:
		}
	}
	go s.linkWorker()
}

// linkRetries is when a peer the journal could not place yet (its hello, which
// ties a device to its account, had not arrived) is looked at again.
var linkRetries = []time.Duration{5 * time.Second, 20 * time.Second, time.Minute}

type linkPending struct {
	first time.Time
	tries int
}

func (s *Service) linkWorker() {
	pending := map[peer.ID]*linkPending{}
	retry := make(chan peer.ID, linkQueue)
	for {
		var p peer.ID
		select {
		case <-s.ctx.Done():
			return
		case p = <-s.linkQ:
		case p = <-retry:
			if pending[p] == nil {
				continue
			}
		}
		kinds := s.host.LinkKinds(p)
		id := p.String()
		if prev, ok := s.links.tracked(id); ok {
			s.links.observe(id, prev.Account, prev.Role, kinds, time.Now())
			continue
		}
		if kinds == "" {
			delete(pending, p)
			continue
		}
		role, account := s.linkRole(p)
		if role != "" {
			at := time.Now()
			if pd := pending[p]; pd != nil {
				at = pd.first
			}
			delete(pending, p)
			s.links.observe(id, account, role, kinds, at)
			continue
		}
		pd := pending[p]
		if pd == nil {
			if len(pending) >= linkPendingMax {
				continue
			}
			pd = &linkPending{first: time.Now()}
			pending[p] = pd
		} else if pd.tries >= len(linkRetries) {
			continue // a stranger: the DHT's, not ours to record
		}
		wait := linkRetries[pd.tries]
		pd.tries++
		time.AfterFunc(wait, func() {
			select {
			case retry <- p:
			default:
			}
		})
	}
}

// linkRole says whether the journal records links to p, and as what.
func (s *Service) linkRole(p peer.ID) (role, account string) {
	for _, b := range s.bootstrapPeers() {
		if b.ID == p {
			return "rendezvous", ""
		}
	}
	fpr := s.presence(p).Fingerprint
	switch {
	case fpr == "":
		return "", ""
	case fpr == s.id.Fingerprint():
		return "own device", fpr
	case s.knownContact(fpr):
		return "member", fpr
	}
	return "", ""
}

// noteMailboxDrain records a drain that failed, was refused, or brought mail.
// A hook in drainMailbox; it changes nothing there.
func (s *Service) noteMailboxDrain(resp mailbox.Response, err error) {
	switch {
	case err != nil:
		reason := mailboxFailureReason(err)
		s.links.addBurst(linkDrainFailed+"\x00"+reason, LinkEntry{Event: linkDrainFailed, Reason: reason})
	case resp.Error != "":
		reason := mailboxRefusalReason(resp.Error)
		s.links.addBurst(linkDrainRefused+"\x00"+reason, LinkEntry{Event: linkDrainRefused, Reason: reason})
	case len(resp.Envelopes) > 0:
		s.links.add(LinkEntry{Event: linkDrained, N: int64(len(resp.Envelopes))})
	}
}

// noteDepositFor records that a message was deposited for the device behind
// cred because this device held no usable connection to it. A hook in
// depositForOfflineIn; it changes nothing there.
func (s *Service) noteDepositFor(cred []byte) {
	if s.links == nil {
		return
	}
	e := LinkEntry{Event: linkDeposited}
	if id, ok := devicePeerID(mailboxKeyOf(cred)); ok {
		e.Peer = id.String()
		e.Account = accountFingerprintOf(cred)
		e.Kinds = s.host.LinkKinds(id) // "" or, for a limited-only peer, why
	}
	s.links.addBurst(linkDeposited+"\x00"+e.Peer, e)
}

// noteMailboxDeposit records a deposit the rendezvous did not take. A hook in
// mbxDeposit; it changes nothing there.
func (s *Service) noteMailboxDeposit(resp mailbox.Response, err error) {
	var reason string
	switch {
	case err != nil:
		reason = mailboxFailureReason(err)
	case resp.Error != "":
		reason = mailboxRefusalReason(resp.Error)
	default:
		return
	}
	s.links.addBurst(linkDepositFail+"\x00"+reason, LinkEntry{Event: linkDepositFail, Reason: reason})
}

// mailboxFailureReason maps a mailbox request's error to a closed list: a raw
// libp2p error names the node and its addresses.
func mailboxFailureReason(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, io.ErrShortBuffer):
		return "the answer was larger than the 1 MiB frame"
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "deadline") || strings.Contains(msg, "timeout"):
		return "timed out"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(msg, "reset") || strings.Contains(msg, "closed"):
		return "cut off"
	case strings.Contains(msg, "protocol"):
		return "the node has no mailbox"
	case strings.Contains(msg, "no addresses") || strings.Contains(msg, "dial"):
		return "could not reach the rendezvous"
	default:
		return "another error"
	}
}

// mailboxRefusalReason keeps a node's refusal only when it is one the node
// is known to send: the text comes from the node, which is not trusted.
func mailboxRefusalReason(msg string) string {
	switch msg {
	case "rate limited", "rejected":
		return msg
	}
	return "another refusal"
}

// LinkDiagnostics reports the link journal: the last limit lines (all held
// when limit is 0 or more than that), the links as they are, and the counts
// since the core started. Read-only.
func (s *Service) LinkDiagnostics(limit int) LinkDiagnostics {
	return s.links.snapshot(limit)
}
