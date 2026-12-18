package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Settings is what the user chose, persisted in the data directory. Every
// link starts off.
type Settings struct {
	Enabled map[string]bool `json:"enabled"`
}

// LinkView is one row of the settings page.
type LinkView struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Caps     Caps   `json:"caps"`
	Status   Status `json:"status"`
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	Queued   int    `json:"queued"` // bundles waiting in a Manual link's outbox
	Sent     int    `json:"sent"`
	Received int    `json:"received"`
	Error    string `json:"error,omitempty"`
}

// Stranded says that a bundle sealed under an older epoch of a guild arrived:
// some member is a commit or more behind and can open nothing newer.
type Stranded struct {
	Group  []byte    `json:"-"`
	Behind uint64    `json:"behind"` // how many commits behind, at least
	At     time.Time `json:"at"`
}

// Hooks are the app's half of the hand-off.
type Hooks struct {
	// Accept gives one MLS ciphertext that arrived on a link to the app for
	// topic, a topic this device carries for group, and reports whether MLS
	// accepted it: decrypted it as a channel message, or applied it as a
	// commit. Nothing is marked seen or republished unless it did.
	Accept func(topic string, kind Kind, group []byte, payload []byte) bool
	// Publish puts an accepted message on gossipsub, so the rest of the guild
	// gets it through this device once it is back on the internet.
	Publish func(topic string, payload []byte)
	// EpochOf reads the epoch an MLS message was framed in.
	EpochOf func(payload []byte) (uint64, error)
}

const (
	outboxCap = 4096 // bundles held per manual link before the oldest go
	// commitRepeats is how many times a commit goes out. One lost commit
	// strands a member for the whole partition, and a file can be lost or
	// left behind, so a commit rides along in the next exports too.
	commitRepeats = 3
	// liveRepeatEvery spaces a commit's repeats on a live link.
	liveRepeatEvery = 2 * time.Minute
	// heldCommits is how many sealed commits per guild are kept for repeats.
	heldCommits = 4
)

type carried struct {
	group []byte
	kind  Kind
}

// sealedBundle is one sealed bundle and what it was sealed for.
type sealedBundle struct {
	bundle []byte
	key    *EpochKey
	group  []byte
	day    uint16
}

// entry is a bundle waiting in a manual link's outbox.
type entry struct {
	sealedBundle
	commit bool
	left   int // exports this bundle still rides in
}

type link struct {
	t        Transport
	running  bool
	ctx      context.Context
	cancel   context.CancelFunc
	outbox   []*entry
	sent     int
	received int
	err      string
}

// Manager owns every registered link and decides what goes where.
type Manager struct {
	mu       sync.Mutex
	ctx      context.Context
	path     string
	settings Settings
	links    map[string]*link
	topics   map[string]carried                 // topic → its guild and kind
	refs     map[string]map[[refLen]byte]string // group → topic reference → topic
	commits  map[string][]sealedBundle          // group → its recent sealed commits
	stranded map[string]Stranded                // group → newest sign of a stranded member
	requeued map[string]time.Time               // group → when its commits last went out again
	hooks    Hooks
	now      func() time.Time

	ring  *Keyring
	seen  *seenSet
	reasm *Reassembler
	// refused remembers, in memory and for refusedFor, ids MLS refused when
	// they came off a link, so a replayed bundle costs one lookup instead of
	// another trip through MLS and the commit gate.
	refused *idRing

	tagMu      sync.Mutex
	tagDay     uint16
	tagVersion uint64
	tagMap     map[[tagLen]byte][]candidate

	// active is whether any link is running. Off, the Manager does nothing:
	// no exports from MLS, no sealing, no disk.
	active atomic.Bool
}

// NewManager loads settings from dir (a missing file means every link off)
// and asks src for link keys.
func NewManager(dir string, src Source) *Manager {
	m := &Manager{
		ctx:      context.Background(),
		links:    map[string]*link{},
		topics:   map[string]carried{},
		refs:     map[string]map[[refLen]byte]string{},
		commits:  map[string][]sealedBundle{},
		stranded: map[string]Stranded{},
		requeued: map[string]time.Time{},
		refused:  newIDRing(refusedCap),
		now:      time.Now,
		ring:     NewKeyring(src),
		reasm:    NewReassembler(64, 30*time.Minute),
		settings: Settings{Enabled: map[string]bool{}},
	}
	seenPath := ""
	if dir != "" {
		m.path = filepath.Join(dir, "offgrid.json")
		seenPath = filepath.Join(dir, "offgrid-seen")
		if raw, err := os.ReadFile(m.path); err == nil {
			var s Settings
			if json.Unmarshal(raw, &s) == nil && s.Enabled != nil {
				m.settings = s
			}
		}
	}
	m.seen = newSeenSet(seenPath, Today(m.now()))
	return m
}

// SetHooks sets the app's half. Set it before Start.
func (m *Manager) SetHooks(h Hooks) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hooks = h
}

// Register adds a link. It is not started until Start, and then only if the
// user enabled it.
func (m *Manager) Register(t Transport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.links[t.Name()] = &link{t: t}
}

// Start brings up every enabled link and keeps ctx as their lifetime.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	names := m.sortedNames()
	m.mu.Unlock()
	for _, n := range names {
		m.reconcile(n)
	}
}

// Close stops every running link.
func (m *Manager) Close() {
	m.mu.Lock()
	names := m.sortedNames()
	m.mu.Unlock()
	for _, n := range names {
		m.stop(n)
	}
}

// Active reports whether any link is running.
func (m *Manager) Active() bool { return m.active.Load() }

// SetEnabled turns one link on or off and persists the choice.
func (m *Manager) SetEnabled(name string, on bool) error {
	m.mu.Lock()
	if m.links[name] == nil {
		m.mu.Unlock()
		return fmt.Errorf("transport: no link %q", name)
	}
	m.settings.Enabled[name] = on
	err := m.saveLocked()
	m.mu.Unlock()
	m.reconcile(name)
	return err
}

// Carry marks topic as one whose messages travel over the links, for group,
// carrying kind. Only guild channel topics (KindMessage) and a guild's
// control topic (KindCommit) are carried.
func (m *Manager) Carry(topic string, group []byte, kind Kind) {
	if !kind.valid() {
		return
	}
	g := string(group)
	m.mu.Lock()
	m.topics[topic] = carried{group: append([]byte(nil), group...), kind: kind}
	if m.refs[g] == nil {
		m.refs[g] = map[[refLen]byte]string{}
	}
	m.refs[g][TopicRef(topic)] = topic
	m.mu.Unlock()
	if m.active.Load() {
		m.capture(group)
	}
}

// Forget stops carrying everything of a group: the guild was left.
func (m *Manager) Forget(group []byte) {
	g := string(group)
	m.mu.Lock()
	for t, c := range m.topics {
		if string(c.group) == g {
			delete(m.topics, t)
		}
	}
	delete(m.refs, g)
	delete(m.commits, g)
	delete(m.stranded, g)
	for _, l := range m.links {
		keep := l.outbox[:0]
		for _, e := range l.outbox {
			if !bytes.Equal(e.group, group) {
				keep = append(keep, e)
			}
		}
		clear(l.outbox[len(keep):])
		l.outbox = keep
	}
	m.mu.Unlock()
	m.ring.Forget(group)
}

// Capture files group's current epoch key if the group is carried and a link
// is running. The app calls it on both sides of every commit, so the key of
// the epoch a commit was made in is still held when the commit is sealed.
func (m *Manager) Capture(group []byte) {
	if !m.active.Load() {
		return
	}
	m.mu.Lock()
	_, ok := m.refs[string(group)]
	m.mu.Unlock()
	if ok {
		m.capture(group)
	}
}

func (m *Manager) capture(group []byte) *EpochKey {
	k, err := m.ring.Capture(group)
	if err != nil {
		log.Printf("transport: export link key: %v", err)
		return nil
	}
	return k
}

func (m *Manager) captureAll() {
	m.mu.Lock()
	groups := make([][]byte, 0, len(m.refs))
	for g := range m.refs {
		groups = append(groups, []byte(g))
	}
	m.mu.Unlock()
	for _, g := range groups {
		m.capture(g)
	}
}

// Send is shown every payload this device publishes (PubSub.SetPublishTee).
// It runs inside Publish: with a link on, a carried topic's send pays for
// one MLS export and one append to the seen file before it goes to gossip.
// With every link off it returns at once.
// A payload for a carried topic is sealed under the epoch it was framed in
// and offered to every running link. What this device already took from a
// link, and is now republishing, is not sent back out.
func (m *Manager) Send(topic string, payload []byte) {
	if !m.active.Load() {
		return
	}
	m.mu.Lock()
	c, ok := m.topics[topic]
	epochOf := m.hooks.EpochOf
	m.mu.Unlock()
	if !ok || len(payload) == 0 || len(payload) > maxBundleBytes-headerLen-innerHead-16 {
		return // too big for any receiver to reassemble: internet only
	}
	id := ID(payload)
	if m.seen.has(id) {
		return
	}
	key := m.capture(c.group)
	if key == nil {
		return
	}
	if epochOf != nil {
		e, err := epochOf(payload)
		if err != nil {
			return
		}
		// A commit is framed in the epoch it ends; the members it is for are
		// still there, so it is sealed under that epoch's key.
		if key = m.ring.Key(c.group, e); key == nil {
			log.Printf("transport: no link key for epoch %d; this one goes by the internet only", e)
			return
		}
	}
	today := Today(m.now())
	bundle, err := Seal(key, today, c.kind, TopicRef(topic), payload)
	if err != nil {
		return
	}
	m.seen.mark(id, today, today)
	sb := sealedBundle{bundle: bundle, key: key, group: c.group, day: today}
	if c.kind == KindCommit {
		m.hold(sb)
	}
	m.dispatch(sb, c.kind == KindCommit)
}

func (m *Manager) hold(sb sealedBundle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := string(sb.group)
	hs := append(m.commits[g], sb)
	if len(hs) > heldCommits {
		hs = hs[len(hs)-heldCommits:]
	}
	m.commits[g] = hs
}

// dispatch puts a sealed bundle on every running link: a manual link's
// outbox, or the air now for a live one, with a commit's repeats scheduled.
func (m *Manager) dispatch(sb sealedBundle, commit bool) {
	m.mu.Lock()
	type job struct {
		name   string
		frames [][]byte
	}
	var jobs []job
	for _, name := range m.sortedNames() {
		l := m.links[name]
		if !l.running {
			continue
		}
		caps := l.t.Caps()
		if caps.Mode == Manual {
			left := 1
			if commit {
				left = commitRepeats
			}
			l.outbox = append(l.outbox, &entry{sealedBundle: sb, commit: commit, left: left})
			if over := len(l.outbox) - outboxCap; over > 0 {
				clear(l.outbox[:over])
				l.outbox = l.outbox[over:]
			}
			continue
		}
		if !eligible(caps, len(sb.bundle)) {
			continue
		}
		if frames, err := Fragment(sb.key, sb.bundle, caps.MTU); err == nil {
			jobs = append(jobs, job{name, frames})
		}
	}
	m.mu.Unlock()
	for _, j := range jobs {
		go func() { _, _ = m.transmit(j.name, j.frames) }()
		if commit {
			m.repeatLive(j.name, j.frames, commitRepeats-1)
		}
	}
}

// repeatLive sends a commit's frames again on a live link, while it runs.
func (m *Manager) repeatLive(name string, frames [][]byte, n int) {
	if n <= 0 {
		return
	}
	time.AfterFunc(liveRepeatEvery, func() {
		m.mu.Lock()
		l := m.links[name]
		running := l != nil && l.running
		m.mu.Unlock()
		if !running {
			return
		}
		_, _ = m.transmit(name, frames)
		m.repeatLive(name, frames, n-1)
	})
}

// eligible says whether a live link can move a bundle in reasonable time.
func eligible(c Caps, n int) bool {
	frames := FrameCount(n, c.MTU)
	if frames == 0 {
		return false
	}
	if c.Bitrate > 0 {
		airtime := time.Duration(frames*c.MTU*8) * time.Second / time.Duration(c.Bitrate)
		if airtime > liveAirtime {
			return false
		}
	}
	return true
}

// transmit sends frames on a link under that link's lifetime.
func (m *Manager) transmit(name string, frames [][]byte) (int, error) {
	m.mu.Lock()
	l := m.links[name]
	var ctx context.Context
	if l != nil {
		ctx = l.ctx
	}
	m.mu.Unlock()
	if l == nil || ctx == nil {
		return 0, fmt.Errorf("transport: %s is not running", name)
	}
	for i, f := range frames {
		if err := l.t.Send(ctx, f); err != nil {
			m.mu.Lock()
			l.err = err.Error()
			m.mu.Unlock()
			return i, err
		}
		m.mu.Lock()
		l.sent++
		l.err = ""
		m.mu.Unlock()
	}
	return len(frames), nil
}

// Export takes a manual link's outbox as frames for a person to carry. A
// commit stays queued for its next exports too, until it has gone out
// commitRepeats times or aged out of the window.
func (m *Manager) Export(name string) ([][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.links[name]
	if l == nil {
		return nil, fmt.Errorf("transport: no link %q", name)
	}
	if !l.running {
		return nil, fmt.Errorf("transport: %s is off", name)
	}
	mtu := l.t.Caps().MTU
	today := Today(m.now())
	var out [][]byte
	keep := l.outbox[:0]
	for _, e := range l.outbox {
		if !fresh(e.day, today) {
			continue
		}
		frames, err := Fragment(e.key, e.bundle, mtu)
		if err != nil {
			continue
		}
		out = append(out, frames...)
		e.left--
		if e.commit && e.left > 0 {
			keep = append(keep, e)
		}
	}
	clear(l.outbox[len(keep):])
	l.outbox = keep
	l.sent += len(out)
	return out, nil
}

// Receive feeds one frame that arrived on a link, or was read from a file,
// into the stack: recognise, verify, reassemble, open, deduplicate, hand to
// MLS, and only then mark and republish.
func (m *Manager) Receive(name string, frame []byte) {
	if !m.active.Load() {
		return
	}
	day, tag, ok := header(frame)
	if !ok {
		return
	}
	today := Today(m.now())
	if !fresh(day, today) {
		return
	}
	// A whole bundle is never larger than reassembly would build; a bigger
	// frame is refused before any key is tried on it.
	if frame[0] == kindBundle && len(frame) > maxBundleBytes {
		return
	}
	cands := m.candidates(day, tag)
	if len(cands) == 0 {
		return // not a guild of ours, or an epoch this device does not hold
	}
	bundle := frame
	if frame[0] == kindFragment {
		// Only a fragment that verifies under one of our keys reaches
		// reassembly, and its set lives under that key.
		var key *EpochKey
		for _, c := range cands {
			if c.key.verifyFragment(frame) {
				key = c.key
				break
			}
		}
		if key == nil {
			return
		}
		whole, err := m.reasm.Add(key, frame)
		if err != nil || whole == nil {
			return
		}
		bundle = whole
	}
	var s Sealed
	var found *candidate
	for i := range cands {
		var err error
		if s, err = Open(cands[i].key, bundle); err == nil {
			found = &cands[i]
			break
		}
	}
	// The header the bundle was sealed with is the one it arrived under: a
	// fragment set that claims another day or tag is not this bundle's.
	if found == nil || s.Day != day || !bytes.Equal(bundle[3:11], tag[:]) {
		return
	}
	m.mu.Lock()
	if l := m.links[name]; l != nil {
		l.received++
	}
	topic, known := m.refs[found.group][s.Ref]
	c := m.topics[topic]
	hooks := m.hooks
	m.mu.Unlock()
	group := []byte(found.group)
	if !known || c.kind != s.Kind || !bytes.Equal(c.group, group) {
		return
	}
	id := ID(s.Payload)
	if m.seen.has(id) || m.refused.has(id, m.now()) || hooks.Accept == nil {
		return
	}
	// A channel message this device has not seen by any path, sealed under
	// an epoch it has moved past and framed in that same epoch, means its
	// sender had not taken the commit that moved it when it wrote. MLS cannot
	// say more (it does not read a past epoch's messages), so this is judged
	// before it, and what it can cost is bounded: the id is remembered once
	// refused, and a guild's commits go out again at most once per
	// liveRepeatEvery. Commits are left out: their repeats are sealed under
	// old epochs by design.
	if newest := m.ring.Newest(group); s.Kind == KindMessage && newest != nil && found.key.Epoch < newest.Epoch {
		if e, err := hooks.epochOf(s.Payload); err == nil && e == found.key.Epoch {
			m.noteStranded(group, found.key.Epoch, newest.Epoch)
		}
	}
	if !hooks.Accept(topic, s.Kind, group, s.Payload) {
		m.refused.add(id, m.now())
		return
	}
	// The app may have marked it already on the way through MLS
	// (Accepted); either way it is taken now.
	m.seen.mark(id, s.Day, today)
	if s.Kind == KindCommit {
		m.hold(sealedBundle{bundle: bundle, key: found.key, group: group, day: s.Day})
		m.capture(group) // the epoch this commit opened
	}
	if hooks.Publish != nil {
		hooks.Publish(topic, s.Payload)
	}
}

// candidates is every key whose tag on day is tag.
func (m *Manager) candidates(day uint16, tag [tagLen]byte) []candidate {
	m.tagMu.Lock()
	defer m.tagMu.Unlock()
	if m.tagMap == nil || m.tagDay != day || m.tagVersion != m.ring.currentVersion() {
		m.tagMap, m.tagVersion = m.ring.tagsFor(day)
		m.tagDay = day
	}
	return append([]candidate(nil), m.tagMap[tag]...)
}

// noteStranded records that a member of group is still at epoch from while
// this device is at now, and queues again the commits that member needs: the
// ones sealed at its epoch or later, which it can open in turn.
func (m *Manager) noteStranded(group []byte, from, now uint64) {
	g := string(group)
	m.mu.Lock()
	m.stranded[g] = Stranded{Group: append([]byte(nil), group...), Behind: now - from, At: m.now()}
	if last, ok := m.requeued[g]; ok && m.now().Sub(last) < liveRepeatEvery {
		m.mu.Unlock()
		return
	}
	m.requeued[g] = m.now()
	var again []sealedBundle
	for _, h := range m.commits[g] {
		if h.key.Epoch >= from {
			again = append(again, h)
		}
	}
	m.mu.Unlock()
	for _, h := range again {
		m.requeue(h)
	}
}

// requeue puts a held commit back on every running link once, unless a
// manual outbox already holds it.
func (m *Manager) requeue(h sealedBundle) {
	if !fresh(h.day, Today(m.now())) {
		return
	}
	m.mu.Lock()
	type job struct {
		name string
		mtu  int
	}
	var live []job
	for _, name := range m.sortedNames() {
		l := m.links[name]
		if !l.running {
			continue
		}
		caps := l.t.Caps()
		if caps.Mode == Manual {
			queued := false
			for _, e := range l.outbox {
				queued = queued || bytes.Equal(e.bundle, h.bundle)
			}
			if !queued {
				l.outbox = append(l.outbox, &entry{sealedBundle: h, commit: true, left: 1})
			}
			continue
		}
		live = append(live, job{name, caps.MTU})
	}
	m.mu.Unlock()
	for _, j := range live {
		if frames, err := Fragment(h.key, h.bundle, j.mtu); err == nil {
			go func() { _, _ = m.transmit(j.name, frames) }()
		}
	}
}

// Accepted records that MLS accepted payload from gossip, so a copy of it
// that later comes off a link is known before it costs anything. Nothing
// while every link is off.
func (m *Manager) Accepted(payload []byte) {
	if !m.active.Load() {
		return
	}
	today := Today(m.now())
	m.seen.mark(ID(payload), today, today)
}

// Seen reports whether payload was already taken, from a link or from
// gossip. Always false while every link is off.
func (m *Manager) Seen(payload []byte) bool {
	return m.active.Load() && m.seen.has(ID(payload))
}

// Running reports whether the named link is on.
func (m *Manager) Running(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.links[name]
	return l != nil && l.running
}

// Stranded lists the guilds in which a member was seen a commit or more
// behind within the last MaxAgeDays.
func (m *Manager) Stranded() []Stranded {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := m.now().Add(-MaxAgeDays * 24 * time.Hour)
	var out []Stranded
	for g, s := range m.stranded {
		if s.At.Before(cutoff) {
			delete(m.stranded, g)
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].Group, out[j].Group) < 0 })
	return out
}

// Links describes every registered link for the settings page.
func (m *Manager) Links() []LinkView {
	m.mu.Lock()
	names := m.sortedNames()
	type snap struct {
		l *link
		v LinkView
	}
	snaps := make([]snap, 0, len(names))
	for _, n := range names {
		l := m.links[n]
		snaps = append(snaps, snap{l, LinkView{
			Name: n, Label: l.t.Label(), Caps: l.t.Caps(),
			Enabled: m.settings.Enabled[n], Running: l.running,
			Queued: len(l.outbox), Sent: l.sent, Received: l.received, Error: l.err,
		}})
	}
	m.mu.Unlock()
	out := make([]LinkView, len(snaps))
	for i, s := range snaps {
		s.v.Status = s.l.t.Probe() // may touch a device; not under the lock
		out[i] = s.v
	}
	return out
}

// reconcile starts or stops one link to match the settings.
func (m *Manager) reconcile(name string) {
	m.mu.Lock()
	l := m.links[name]
	if l == nil {
		m.mu.Unlock()
		return
	}
	want := m.settings.Enabled[name]
	running := l.running
	ctx := m.ctx
	m.mu.Unlock()
	switch {
	case want && !running:
		lctx, cancel := context.WithCancel(ctx)
		err := l.t.Start(lctx, func(f []byte) { m.Receive(name, f) })
		m.mu.Lock()
		if err != nil {
			cancel()
			l.err = err.Error()
		} else {
			l.running, l.ctx, l.cancel, l.err = true, lctx, cancel, ""
		}
		m.mu.Unlock()
		if err == nil && !m.active.Swap(true) {
			m.captureAll()
		}
	case !want && running:
		m.stop(name)
	}
}

func (m *Manager) stop(name string) {
	m.mu.Lock()
	l := m.links[name]
	if l == nil || !l.running {
		m.mu.Unlock()
		return
	}
	l.running = false
	l.outbox = nil
	cancel := l.cancel
	l.cancel, l.ctx = nil, nil
	anyRunning := false
	for _, o := range m.links {
		anyRunning = anyRunning || o.running
	}
	m.active.Store(anyRunning)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	_ = l.t.Stop()
}

func (m *Manager) sortedNames() []string {
	names := make([]string, 0, len(m.links))
	for n := range m.links {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (m *Manager) saveLocked() error {
	if m.path == "" {
		return nil
	}
	raw, _ := json.MarshalIndent(m.settings, "", "  ")
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

// epochOf is EpochOf, or a refusal when the app gave none.
func (h Hooks) epochOf(p []byte) (uint64, error) {
	if h.EpochOf == nil {
		return 0, ErrMalformed
	}
	return h.EpochOf(p)
}

const (
	refusedCap = 4096
	// refusedFor is how long a refused id is not tried again. A refusal can
	// be transient (a commit whose author's rights have not synced yet), so
	// it is not forever; a replay still costs one trip through MLS per id
	// per refusedFor at most.
	refusedFor = 10 * time.Minute
)

// idRing is a bounded in-memory set of ids with the time each was added,
// oldest out first.
type idRing struct {
	mu   sync.Mutex
	set  map[[16]byte]time.Time
	ring [][16]byte
	next int
}

func newIDRing(n int) *idRing {
	return &idRing{set: make(map[[16]byte]time.Time, n), ring: make([][16]byte, n)}
}

// has reports whether id was added within the last refusedFor.
func (r *idRing) has(id [16]byte, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	at, ok := r.set[id]
	return ok && now.Sub(at) < refusedFor
}

func (r *idRing) add(id [16]byte, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.set[id]; ok {
		r.set[id] = now
		return
	}
	if old := r.ring[r.next]; old != ([16]byte{}) {
		delete(r.set, old)
	}
	r.ring[r.next] = id
	r.next = (r.next + 1) % len(r.ring)
	r.set[id] = now
}
