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
	linkFlapping     = "link flapping (further changes this minute counted, not written)"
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

	// flaps counts each peer's link lines in the current minute (observe).
	flaps map[string]*linkFlap

	dir     string
	f       *os.File
	size    int64 // of linkLogName, as written
	oldSize int64 // of linkLogOld
	// diskOff: the file is not a regular file, and the journal keeps to its
	// ring. lastOpen: when opening the file was last tried.
	diskOff  bool
	lastOpen time.Time
	fileCap  int64
	now      func() time.Time
}

type linkFlap struct {
	start time.Time
	n     int
	noted bool
}

// openLinkJournal opens the journal kept in dir, reading back what the files
// hold from earlier runs. A journal whose file cannot be opened still keeps
// its ring; dir "" keeps only the ring.
func openLinkJournal(dir string) *linkJournal {
	j := &linkJournal{
		counts: map[string]int64{}, bursts: map[string]*linkBurst{}, links: map[string]LinkNow{},
		flaps: map[string]*linkFlap{},
		dir:   dir, fileCap: linkFileCap, now: time.Now,
	}
	j.started = j.now()
	if dir != "" {
		for _, name := range []string{linkLogOld, linkLogName} {
			j.readBack(filepath.Join(dir, name))
		}
		if fi, err := os.Lstat(filepath.Join(dir, linkLogOld)); err == nil && fi.Mode().IsRegular() {
			j.oldSize = fi.Size()
		}
		j.openFile()
	}
	j.add(LinkEntry{Event: linkStarted})
	return j
}

// linkReadBack is how much of the end of each file is read back at start:
// about as many lines as the ring holds, not the whole two files.
const linkReadBack = 768 << 10

func (j *linkJournal) readBack(path string) {
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	partial := false
	if fi, err := f.Stat(); err == nil && fi.Size() > linkReadBack {
		if _, err := f.Seek(fi.Size()-linkReadBack, io.SeekStart); err != nil {
			return
		}
		partial = true
	}
	sc := bufio.NewScanner(io.LimitReader(f, linkReadBack))
	sc.Buffer(make([]byte, 4096), 64<<10)
	for sc.Scan() {
		if partial { // the first line read from the middle of the file is a piece of one
			partial = false
			continue
		}
		var e LinkEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.At > 0 && e.Event != "" {
			j.push(e)
		}
	}
}

func (j *linkJournal) openFile() {
	j.openFileFlags(os.O_APPEND)
}

// openFileFlags opens linkLogName for writing with flag (O_APPEND, or
// O_TRUNC when a rotation could not move the full file aside). Anything at
// the path that is not a regular file (a link, a directory) turns the file
// off for the session: the journal keeps to its ring.
func (j *linkJournal) openFileFlags(flag int) {
	j.lastOpen = j.now()
	path := filepath.Join(j.dir, linkLogName)
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		j.diskOff = true
		log.Printf("concord/app: link journal: %s is not a regular file; not kept on disk", linkLogName)
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|flag, 0o600)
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
		// A file that could not be opened is tried again, once a minute.
		if j.dir == "" || j.diskOff || j.now().Sub(j.lastOpen) < time.Minute {
			return
		}
		j.openFile()
		if j.f == nil {
			return
		}
	}
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	line = append(line, '\n')
	if j.size+int64(len(line)) > j.fileCap {
		_ = j.f.Close()
		j.f = nil
		flag := os.O_APPEND
		if err := os.Rename(filepath.Join(j.dir, linkLogName), filepath.Join(j.dir, linkLogOld)); err != nil {
			// The full file could not be moved aside: start it again rather
			// than let it grow past the cap.
			flag = os.O_TRUNC
		} else {
			j.oldSize = j.size
		}
		j.size = 0
		j.openFileFlags(flag)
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
	flapping := j.flapLocked(p)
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
	if flapping {
		// Past linkFlapLimit lines a minute for one peer, the rest of the
		// minute is one line: a link bouncing on a bad network must not push
		// everything else out of the journal.
		j.counts[e.Event]++
		if f := j.flaps[p]; !f.noted {
			f.noted = true
			j.addLocked(LinkEntry{At: e.At, Event: linkFlapping, Peer: p, Account: account, Role: role, Kinds: kinds})
		}
		return
	}
	j.addLocked(e)
}

// linkFlapLimit is how many link lines one peer may write in a minute.
const linkFlapLimit = 6

// flapLocked counts a link line for p and reports whether p is past
// linkFlapLimit this minute.
func (j *linkJournal) flapLocked(p string) bool {
	now := j.now()
	f := j.flaps[p]
	if f == nil || now.Sub(f.start) >= time.Minute {
		if len(j.flaps) > linkPendingMax {
			j.flaps = map[string]*linkFlap{}
		}
		f = &linkFlap{start: now}
		j.flaps[p] = f
	}
	f.n++
	return f.n > linkFlapLimit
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
	n := len(j.ring)
	if limit <= 0 || limit > n {
		limit = n
	}
	// The ring in order is ring[head:] then ring[:head]; the last limit lines.
	out.Recent = make([]LinkEntry, 0, limit)
	for i := n - limit; i < n; i++ {
		out.Recent = append(out.Recent, j.ring[(j.head+i)%n])
	}
	if j.dir != "" && !j.diskOff {
		out.FileBytes = j.size + j.oldSize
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
	// Reservation events arrive under AutoRelay's own lock, so they are
	// handed to the worker rather than written there; and none is kept once
	// the session is closing, when AutoRelay reports every reservation lost.
	s.linkResQ = make(chan [2]string, 64)
	s.host.OnRelayReservation(func(event, reason string) {
		if s.ctx.Err() != nil {
			return
		}
		select {
		case s.linkResQ <- [2]string{event, reason}:
		default:
			s.links.drop()
		}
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

// noteReservation writes one reservation event (from the worker).
func (s *Service) noteReservation(event, reason string) {
	if event == cnet.ReservationGained || event == cnet.ReservationLost {
		s.links.add(LinkEntry{Event: event})
		return
	}
	// AutoRelay retries a refusal on its own beat, and tries every
	// candidate: one line a minute per reason says enough.
	s.links.addBurst(event+"\x00"+reason, LinkEntry{Event: event, Reason: reason})
}

// linkReconcile is how often the worker looks again at every peer it
// tracks, and at every connected peer when a change was dropped: a lost
// notification must not leave a link shown up for good.
const linkReconcile = time.Minute

func (s *Service) linkWorker() {
	pending := map[peer.ID]*linkPending{}
	retry := make(chan peer.ID, linkQueue)
	tick := time.NewTicker(linkReconcile)
	defer tick.Stop()
	var seenDropped int64
	for {
		var p peer.ID
		select {
		case <-s.ctx.Done():
			return
		case r := <-s.linkResQ:
			if s.ctx.Err() == nil {
				s.noteReservation(r[0], r[1])
			}
			continue
		case <-tick.C:
			s.linkRecheck(&seenDropped)
			continue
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

// linkRecheck queues every tracked peer, and every connected one when
// changes were dropped since the last look.
func (s *Service) linkRecheck(seenDropped *int64) {
	queue := func(p peer.ID) {
		select {
		case s.linkQ <- p:
		default:
		}
	}
	s.links.mu.Lock()
	tracked := make([]string, 0, len(s.links.links))
	for id := range s.links.links {
		tracked = append(tracked, id)
	}
	dropped := s.links.dropped
	s.links.mu.Unlock()
	for _, id := range tracked {
		if p, err := peer.Decode(id); err == nil {
			queue(p)
		}
	}
	if dropped != *seenDropped {
		*seenDropped = dropped
		for _, p := range s.host.Peers() {
			queue(p)
		}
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
//
// A deposit for one of this account's devices, or for a device the journal
// shows linked (a link that only a limited circuit carries, or one that
// dropped a moment ago), is the one worth naming: a line a minute for that
// device. Every other deposit is counted into one line a minute for all of
// them, so a send to a large guild with many members offline neither floods
// the journal nor writes down who was offline when.
func (s *Service) noteDepositFor(cred []byte) {
	if s.links == nil {
		return
	}
	if id, ok := devicePeerID(mailboxKeyOf(cred)); ok {
		account := accountFingerprintOf(cred)
		l, linked := s.links.tracked(id.String())
		if linked || account == s.id.Fingerprint() {
			e := LinkEntry{Event: linkDeposited, Peer: id.String(), Account: account, Kinds: l.Kinds, Role: l.Role}
			if !linked {
				e.Role = "own device"
			}
			s.links.addBurst(linkDeposited+"\x00"+e.Peer, e)
			return
		}
	}
	s.links.addBurst(linkDeposited, LinkEntry{Event: linkDeposited, Reason: "other devices, counted together"})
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
