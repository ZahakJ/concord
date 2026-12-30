package mirror

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

const (
	tGuild   = "0123456789abcdef0123456789abcdef"
	tChannel = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tRemote  = RoomID("1101234567890999999")
	tSpace   = "1101234567890123456"
)

// ---- a fake network ----

type fakeNet struct {
	mu       sync.Mutex
	msgs     map[RoomID][]Event // by id, ascending
	sink     func(Event)
	gap      func()
	ready    chan struct{}
	onPage   func(n int) // called before each History answer, with the call's number
	history  int
	files    map[string][]byte // URL -> bytes
	fetchErr error
	fetches  int
	rooms    []Room // what Describe lists
	asked    int    // Gone calls
	// What State, Pinned and Threads answer; reads counts State calls.
	state   map[string]MsgState
	pins    map[RoomID][]string
	threads []Thread
	reads   int
	// streamEnd, when set, is called as Stream returns, after its context ends.
	streamEnd func()
	// authors: who wrote each message MessageAuthor is asked about, by id;
	// absent is a message that does not exist. authorErr fails every ask.
	authors   map[string]Author
	authorErr error
	asks      int
	profile   Profile // the bot, as Profile answers
}

func (f *fakeNet) Profile(context.Context) (Profile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.profile, nil
}

func (f *fakeNet) MessageAuthor(_ context.Context, _ RoomID, id string) (Author, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks++
	if f.authorErr != nil {
		return Author{}, false, f.authorErr
	}
	a, ok := f.authors[id]
	return a, ok, nil
}

func (f *fakeNet) setState(id string, st MsgState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == nil {
		f.state = map[string]MsgState{}
	}
	f.state[id] = st
}

func (f *fakeNet) State(_ context.Context, room RoomID, id string) (MsgState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.state[id], nil
}

func (f *fakeNet) Pinned(_ context.Context, room RoomID) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pins[room]), nil
}

func (f *fakeNet) Thread(_ context.Context, id RoomID) (Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.threads {
		if t.ID == id {
			return t, nil
		}
	}
	return Thread{}, errors.New("no such thread")
}

func (f *fakeNet) Threads(_ context.Context, room RoomID, _ time.Time) ([]Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Thread
	for _, t := range f.threads {
		if t.Parent == room {
			out = append(out, t)
		}
	}
	return out, nil
}

func newFakeNet() *fakeNet {
	return &fakeNet{msgs: map[RoomID][]Event{}, ready: make(chan struct{}), files: map[string][]byte{}}
}

func mid(n int) string { return strconv.Itoa(1300000000000000000 + n) }

func msg(n int, text string) Event {
	return Event{Kind: KindMessage, Room: tRemote, ID: mid(n), Author: Author{ID: "1200000000000000007", Name: "Malik"},
		Text: text, Sent: time.UnixMilli(1797120400000 + int64(n)*1000)}
}

// post puts a message on the network, where History finds it.
func (f *fakeNet) post(e Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := append(f.msgs[e.Room], e)
	slices.SortFunc(l, func(a, b Event) int { return cmpID(a.ID, b.ID) })
	f.msgs[e.Room] = l
}

// remove takes a message off the network.
func (f *fakeNet) remove(room RoomID, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs[room] = slices.DeleteFunc(f.msgs[room], func(e Event) bool { return e.ID == id })
}

// live delivers an event as the gateway would.
func (f *fakeNet) live(e Event) {
	<-f.ready
	f.mu.Lock()
	sink := f.sink
	f.mu.Unlock()
	sink(e)
}

func cmpID(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (f *fakeNet) Fetch(_ context.Context, ref MediaRef, w io.Writer, max int64) (MediaInfo, error) {
	f.mu.Lock()
	b, ok := f.files[ref.URL]
	err := f.fetchErr
	f.fetches++
	f.mu.Unlock()
	if err != nil {
		return MediaInfo{}, err
	}
	if !ok {
		return MediaInfo{}, ErrHostRefused
	}
	if int64(len(b)) > max {
		n, _ := w.Write(b[:max])
		return MediaInfo{Size: int64(n)}, ErrTooLarge
	}
	n, err := w.Write(b)
	return MediaInfo{Size: int64(n)}, err
}

func (f *fakeNet) Network() string { return "discord" }
func (f *fakeNet) Caps() Caps      { return Caps{History: true, Edits: true, Deletes: true, MaxText: 2000} }
func (f *fakeNet) Check(context.Context) ([]Problem, error) {
	return nil, nil
}
func (f *fakeNet) Describe(context.Context) (Space, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Space{ID: tSpace, Rooms: slices.Clone(f.rooms)}, nil
}
func (f *fakeNet) Compare(a, b Cursor) int { return cmpID(string(a), string(b)) }

// Gone: true when the message is not on the network.
func (f *fakeNet) Gone(_ context.Context, room RoomID, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	return !slices.ContainsFunc(f.msgs[room], func(e Event) bool { return e.ID == id }), nil
}

// CursorAt: message n is written at 1797120400 s plus n seconds (msg).
func (f *fakeNet) CursorAt(t time.Time) Cursor {
	n := (t.UnixMilli() - 1797120400000 + 999) / 1000
	if n < 1 {
		return "0"
	}
	return Cursor(mid(int(n) - 1))
}
func (f *fakeNet) Latest(_ context.Context, room RoomID) (Cursor, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.msgs[room]; len(l) > 0 {
		return Cursor(l[len(l)-1].ID), nil
	}
	return Cursor(room), nil
}

func (f *fakeNet) History(_ context.Context, room RoomID, after Cursor, max int) ([]Event, Cursor, bool, error) {
	f.mu.Lock()
	f.history++
	n, hook := f.history, f.onPage
	f.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Event
	for _, e := range f.msgs[room] {
		if cmpID(e.ID, string(after)) > 0 {
			// A listing shows each message's reactions and pin.
			st := f.state[e.ID]
			e.HasState, e.Counts, e.Pinned = true, st.Counts, st.Pinned
			out = append(out, e)
		}
	}
	done := len(out) <= max
	if !done {
		out = out[:max]
	}
	next := after
	if len(out) > 0 {
		next = Cursor(out[len(out)-1].ID)
	}
	return out, next, done, nil
}

func (f *fakeNet) Stream(ctx context.Context, sink func(Event), gap func()) error {
	f.mu.Lock()
	f.sink, f.gap = sink, gap
	select {
	case <-f.ready:
	default:
		close(f.ready)
	}
	end := f.streamEnd
	f.mu.Unlock()
	<-ctx.Done()
	if end != nil {
		end()
	}
	return ctx.Err()
}

// ---- a fake Concord ----

type sent struct {
	channel, content, sendID string
	in                       app.MirrorInput
	deleted                  bool
	edits                    []string
}

type fakeCore struct {
	mu       sync.Mutex
	key      []byte
	byID     map[string]*sent // Concord message id -> message
	edited   map[string]bool  // edit send ids applied
	order    []string         // Concord ids in the order first sent
	sends    int              // SendMirrored calls, repeats included
	status   *app.BridgeStatus
	other    *app.BridgeStatus
	policy   app.BridgePolicy
	sealed   [][]byte // file bytes sealed, in order
	sealErr  error
	tallies  []tallySent
	opened   map[string]threadOpened // thread id here -> how it was opened
	personas []app.PersonaInput      // persona records published, in order
	// The archive the core holds (ArchiveAuthorSamples), the maps the
	// runner proposed, and the messages it handed the code watch.
	chron    string
	nAuthors int
	samples  map[int][]app.ArchiveSample
	maps     []app.PersonaMap
	codes    []app.LinkCodeInput
	// archivedThreads: remote thread -> the imported thread holding it.
	archivedThreads map[string]archivedThread
	profiles        []app.MirrorProfileInput
}

func (c *fakeCore) ArchiveAuthorSamples(_ string, per int) (string, int, map[int][]app.ArchiveSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if per <= 0 {
		return c.chron, c.nAuthors, nil, nil
	}
	return c.chron, c.nAuthors, c.samples, nil
}

func (c *fakeCore) PublishPersonaMap(_ string, p app.PersonaMap) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maps = append(c.maps, p)
	return nil
}

func (c *fakeCore) MirrorLinkCodes(_ string, in app.LinkCodeInput) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.codes = append(c.codes, in)
	return 0
}

func (c *fakeCore) RepublishLinkChecks(string) {}

func (c *fakeCore) SetMirrorProfile(in app.MirrorProfileInput) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.profiles = append(c.profiles, in)
	return nil
}

func (c *fakeCore) ArchivedThread(_, parent, remote string) (string, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.archivedThreads[remote]
	if !ok || a.parent != parent {
		return "", time.Time{}, false
	}
	return a.thread, a.last, true
}

type archivedThread struct {
	parent, thread string
	last           time.Time
}

type tallySent struct {
	channel, target string
	t               app.MirrorTally
}

type threadOpened struct {
	parent, title string
	tags          []string
	n             int
}

func (c *fakeCore) SendMirrorTally(channelID, targetID string, t app.MirrorTally, sendID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tallies = append(c.tallies, tallySent{channelID, targetID, t})
	return nil
}

func (c *fakeCore) OpenMirroredThread(parent, threadID, title string, tags []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.opened == nil {
		c.opened = map[string]threadOpened{}
	}
	o := c.opened[threadID]
	if o.n == 0 {
		o = threadOpened{parent: parent, title: title, tags: tags}
	}
	o.n++
	c.opened[threadID] = o
	return nil
}

// lastTally is the newest tally sent for a message here, and how many.
func (c *fakeCore) lastTally(target string) (app.MirrorTally, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var t app.MirrorTally
	n := 0
	for _, s := range c.tallies {
		if s.target == target {
			t, n = s.t, n+1
		}
	}
	return t, n
}

func (c *fakeCore) SealMirroredFile(guildID, dir, name, display string, poolMax int64) (string, int, error) {
	c.mu.Lock()
	err := c.sealErr
	c.mu.Unlock()
	if err != nil {
		return "", 0, err
	}
	f, ok := chronimport.OpenLocalAsset(dir, name)
	if !ok {
		return "", 0, app.ErrMirrorFileRefused
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return "", 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sealed = append(c.sealed, b)
	return fmt.Sprintf("[file](concord://file/v1/blob%d/%s)", len(c.sealed), display), 0, nil
}

func (c *fakeCore) MessageContent(id string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.byID[id]
	if !ok {
		return "", false
	}
	if m.deleted {
		return "", true // as the service has it
	}
	return m.content, true
}

func newFakeCore() *fakeCore {
	return &fakeCore{
		key:  bytes.Repeat([]byte{9}, 32),
		byID: map[string]*sent{}, edited: map[string]bool{},
		policy: app.BridgePolicy{V: 1, Guild: tGuild, Net: "discord", Space: tSpace, State: "on",
			Rooms: []app.BridgeRoom{{Channel: tChannel, Remote: string(tRemote), Mode: "mirror", Since: 1797120400}}},
	}
}

func (c *fakeCore) MirrorPolicy(string, string) *app.BridgePolicy {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.policy
	// A copy of the rooms too, as the core's own is decoded fresh: a test
	// that edits a room under c.mu must not race a runner reading its copy.
	p.Rooms = append(p.Rooms[:0:0], p.Rooms...)
	return &p
}

// OnceMessageID stands in for SendMessageOnce's: the same channel and send
// id, the same message.
func (c *fakeCore) OnceMessageID(channelID, sendID string) (string, error) {
	h := sha256.Sum256(append(append([]byte(channelID), 0), append(c.key, sendID...)...))
	return hex.EncodeToString(h[:16]), nil
}

func (c *fakeCore) SendMirrored(channelID, content, sendID string, in app.MirrorInput) (domain.Message, error) {
	id, _ := c.OnceMessageID(channelID, sendID)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sends++
	if _, ok := c.byID[id]; !ok {
		c.byID[id] = &sent{channel: channelID, content: content, sendID: sendID, in: in}
		c.order = append(c.order, id)
	}
	return domain.Message{ID: id, ChannelID: channelID, Content: content}, nil
}

func (c *fakeCore) EditMessage(channelID, targetID, newContent, dir string, sendID ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Once per send id, as the core applies one.
	if len(sendID) > 0 && sendID[0] != "" {
		if c.edited[sendID[0]] {
			return nil
		}
		c.edited[sendID[0]] = true
	}
	if m, ok := c.byID[targetID]; ok {
		m.edits = append(m.edits, newContent)
		m.content = newContent
	}
	return nil
}

func (c *fakeCore) DeleteMessage(channelID, targetID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.byID[targetID]; ok {
		m.deleted = true
	}
	return nil
}

func (c *fakeCore) PublishPersona(_ string, in app.PersonaInput) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.personas = append(c.personas, in)
	return nil
}

func (c *fakeCore) published() []app.PersonaInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.personas)
}

func (c *fakeCore) PublishBridgeStatus(st app.BridgeStatus) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = &st
	return nil
}

func (c *fakeCore) BridgeStatusFor(string) (app.BridgeStatus, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.other != nil {
		return *c.other, true
	}
	if c.status != nil {
		return *c.status, true
	}
	return app.BridgeStatus{}, false
}

// mids is the remote ids sent, in the order first sent, deleted ones too.
func (c *fakeCore) mids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, id := range c.order {
		out = append(out, c.byID[id].in.Mid)
	}
	return out
}

func (c *fakeCore) find(m string) *sent {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.byID {
		if s.in.Mid == m {
			cp := *s
			return &cp
		}
	}
	return nil
}

// ---- the world ----

type world struct {
	net  *fakeNet
	core *fakeCore
	st   *store.Store
	tmp  string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "bridge.db"), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &world{net: newFakeNet(), core: newFakeCore(), st: st, tmp: filepath.Join(t.TempDir(), "tmp")}
}

func (w *world) runner(t *testing.T) *Runner {
	t.Helper()
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: w.net, TempDir: w.tmp})
	if err != nil {
		t.Fatal(err)
	}
	r.wait = 10 * time.Millisecond
	return r
}

// start runs r until the test ends or stop is called; stop waits for Run.
func start(t *testing.T, r *Runner) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() { cancel(); err = <-done })
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func (w *world) cursor(t *testing.T) string {
	t.Helper()
	c, err := w.st.MirrorCursor(tGuild, "discord", string(tRemote))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// eventually waits for cond. The runner commits each message on its own,
// cursor and sent row together (4.3), and on a disk rather than a tmpfs
// each commit is an fsync: a catch-up of 500 messages took 11 s on a loaded
// SSD, past the 5 s this used to allow. The deadline is a minute, so a
// slow disk cannot fail a test whose waits are all for real progress.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func want(n ...int) []string {
	var out []string
	for _, i := range n {
		out = append(out, mid(i))
	}
	return out
}

func span(a, b int) []string {
	var n []int
	for i := a; i <= b; i++ {
		n = append(n, i)
	}
	return want(n...)
}

// ---- the tests of S3 ----

func TestDerivedIDStableAcrossRestart(t *testing.T) {
	w := newWorld(t)
	a := w.runner(t).SendID(tRemote, mid(1), 0)
	if b := w.runner(t).SendID(tRemote, mid(1), 0); a != b {
		t.Fatalf("a restart derived another id: %s, then %s", a, b)
	}
	if b := w.runner(t).SendID(tRemote, mid(1), 1); a == b {
		t.Fatal("two parts share an id")
	}
	if b := w.runner(t).SendID(tRemote, mid(2), 0); a == b {
		t.Fatal("two messages share an id")
	}
	// Another bridge's state has another k_id: the id cannot be predicted
	// from the Discord id.
	if b := newWorld(t).runner(t).SendID(tRemote, mid(1), 0); a == b {
		t.Fatal("the id does not depend on the bridge's secret")
	}
	if len(a) > 128 {
		t.Fatalf("send id %d bytes, SendMessageOnce takes 128", len(a))
	}
}

// The process is killed between the send and the commit of each message
// in turn, and started again on the same state: every message arrives once.
func TestCrashBeforeCursorNoDuplicate(t *testing.T) {
	const n = 6
	w := newWorld(t)
	for i := 1; i <= n; i++ {
		w.net.post(msg(i, fmt.Sprintf("message %d", i)))
	}
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	for k := 1; k <= n; k++ {
		r := w.runner(t)
		ctx, cancel := context.WithCancel(context.Background())
		crashed := make(chan struct{})
		r.afterSend = func(e Event) error {
			if e.ID == mid(k) {
				cancel() // the process dies here: sent, not committed
				close(crashed)
				return errors.New("killed")
			}
			return nil
		}
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		<-crashed
		<-done
		if c := w.cursor(t); c != mid(k-1) {
			t.Fatalf("crash %d: cursor %s, want %s", k, c, mid(k-1))
		}
	}
	stop := start(t, w.runner(t))
	eventually(t, "the last message", func() bool { return w.cursor(t) == mid(n) })
	_ = stop()
	if got := w.core.mids(); !slices.Equal(got, span(1, n)) {
		t.Fatalf("messages %v, want %v once each", got, span(1, n))
	}
	if w.core.sends < 2*n-1 {
		t.Fatalf("only %d sends: the crashes did not replay", w.core.sends)
	}
}

// Live events that arrive while the catch-up runs are buffered; the ones the
// catch-up already applied are skipped, and nothing between is lost.
func TestCatchUpThenLiveNoGapNoDup(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 250; i++ {
		w.net.post(msg(i, "old"))
	}
	w.net.onPage = func(n int) {
		if n != 2 {
			return
		}
		// Mid catch-up: one message in a page not yet read arrives live,
		// and two the catch-up will never see in a page.
		go func() {
			w.net.live(msg(240, "old"))
			w.net.post(msg(251, "new"))
			w.net.live(msg(251, "new"))
		}()
	}
	start(t, w.runner(t))
	eventually(t, "251", func() bool { return w.cursor(t) == mid(251) })
	w.net.post(msg(252, "after"))
	w.net.live(msg(252, "after"))
	eventually(t, "252", func() bool { return w.cursor(t) == mid(252) })
	if got := w.core.mids(); !slices.Equal(got, span(1, 252)) {
		t.Fatalf("got %d messages, want 1..252 in order once each: %v", len(got), got)
	}
}

func TestBufferedEventsSkipAtOrBeforeCursor(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(3)); err != nil {
		t.Fatal(err)
	}
	start(t, w.runner(t))
	for _, i := range []int{2, 3, 4} {
		w.net.post(msg(i, "x"))
		w.net.live(msg(i, "x"))
	}
	eventually(t, "4", func() bool { return w.cursor(t) == mid(4) })
	if got := w.core.mids(); !slices.Equal(got, want(4)) {
		t.Fatalf("sent %v, want only %v", got, want(4))
	}
}

func TestOrderWithinRoom(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	start(t, w.runner(t))
	for i := 1; i <= 300; i++ {
		w.net.post(msg(i, "x"))
		w.net.live(msg(i, "x"))
	}
	eventually(t, "300", func() bool { return w.cursor(t) == mid(300) })
	if got := w.core.mids(); !slices.Equal(got, span(1, 300)) {
		t.Fatalf("out of order or lost: %v", got)
	}
}

func TestEditOnlyIfNewer(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	start(t, w.runner(t))
	w.net.post(msg(1, "first"))
	w.net.live(msg(1, "first"))
	// The first catch-up done, everything after goes through the inbox in
	// order, and the marker comes after the edits.
	eventually(t, "the message", func() bool { return w.core.find(mid(1)) != nil })
	edit := func(text string, at int64) Event {
		e := msg(1, text)
		e.Kind, e.Edited = KindEdit, time.UnixMilli(at)
		return e
	}
	w.net.live(edit("second", 1797120500000))
	w.net.live(edit("stale", 1797120450000))  // older: ignored
	w.net.live(edit("replay", 1797120500000)) // the same edit again: ignored
	w.net.live(edit("third", 1797120600000))
	w.net.post(msg(2, "marker"))
	w.net.live(msg(2, "marker"))
	eventually(t, "the marker", func() bool { return w.core.find(mid(2)) != nil })
	m := w.core.find(mid(1))
	if !slices.Equal(m.edits, []string{"second", "third"}) || m.content != "third" {
		t.Fatalf("edits applied %q, content %q; want second then third", m.edits, m.content)
	}
	// And after a restart the edit time is remembered.
	row, ok, err := w.st.MirrorSent(tGuild, "discord", mid(1))
	if err != nil || !ok || row.Edited != 1797120600000 {
		t.Fatalf("sent row %+v %v %v", row, ok, err)
	}
}

// A message posted and deleted while the catch-up ran is never sent: the
// catch-up does not see it, and its buffered create is tombstoned by the
// buffered delete.
func TestDeleteDuringCatchUpNeverFetched(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		w.net.post(msg(i, "x"))
	}
	w.net.onPage = func(n int) {
		if n != 1 {
			return
		}
		// Both are buffered before this page is answered. (live waits for
		// the stream, which starts beside the catch-up.)
		queued := make(chan struct{})
		go func() {
			w.net.live(msg(10, "posted and deleted"))
			w.net.live(Event{Kind: KindDelete, Room: tRemote, ID: mid(10)})
			close(queued)
		}()
		<-queued
	}
	start(t, w.runner(t))
	eventually(t, "the buffered events", func() bool {
		row, ok, _ := w.st.MirrorSent(tGuild, "discord", mid(10))
		return ok && row.Deleted
	})
	w.net.post(msg(11, "marker"))
	w.net.live(msg(11, "marker"))
	eventually(t, "the marker", func() bool { return w.cursor(t) == mid(11) })
	if got := w.core.mids(); !slices.Equal(got, want(1, 2, 3, 11)) {
		t.Fatalf("sent %v; the deleted message must never be", got)
	}
}

// A delete of a message that was sent deletes it.
func TestDeleteOfSentMessage(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	start(t, w.runner(t))
	w.net.post(msg(1, "x"))
	w.net.live(msg(1, "x"))
	eventually(t, "the message", func() bool { return w.core.find(mid(1)) != nil })
	w.net.remove(tRemote, mid(1))
	w.net.live(Event{Kind: KindDelete, Room: tRemote, ID: mid(1)})
	eventually(t, "the delete", func() bool { m := w.core.find(mid(1)); return m != nil && m.deleted })
}

var (
	liveScheme    = regexp.MustCompile(`(?i)concord://`)
	liveBroadcast = regexp.MustCompile(`(?i)@(everyone|here)(?:[^A-Za-z0-9_]|$)`)
)

// The importer's defang corpus, through the runner: what a Discord user
// writes reaches Concord with no live token and no broadcast ping.
func TestSanitiserOnMirroredBody(t *testing.T) {
	corpus := []string{
		"[eph](concord://eph/v1/1)",
		"look concord://attach/abc",
		"CONCORD://EPH/v1/1",
		"@everyone look at this",
		"@here",
		"[eph](conc\u200bord://eph/v1/1)",
		"@every\u200bone look",
		"concord\u00ad://attach/x",
		"conc\u2060ord://eph/v1/1",
		"@ever\ufeffyone",
		"conc\x00ord://x",
		"@ever\u202eyone",
		"ｃｏｎｃｏｒｄ://eph/v1/1",
		"＠everyone",
	}
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	start(t, w.runner(t))
	for i, body := range corpus {
		w.net.post(msg(i+1, body))
		w.net.live(msg(i+1, body))
	}
	eventually(t, "the corpus", func() bool { return w.cursor(t) == mid(len(corpus)) })
	for i, body := range corpus {
		got := w.core.find(mid(i + 1)).content
		for _, v := range []string{got} {
			if liveScheme.MatchString(v) || liveBroadcast.MatchString(v) {
				t.Fatalf("%q arrived as %q, still live", body, got)
			}
		}
	}
	if got := Shape("plain words"); got != "plain words" {
		t.Fatalf("an ordinary body was changed: %q", got)
	}
}

func TestSecondInstanceRefuses(t *testing.T) {
	w := newWorld(t)
	other := app.BridgeStatus{V: 1, Guild: tGuild, Instance: "00112233aabbccdd", At: time.Now().Add(-time.Minute).Unix(), State: "live"}
	w.core.other = &other
	r := w.runner(t)
	if err := r.Run(context.Background()); !errors.Is(err, ErrSecondInstance) {
		t.Fatalf("ran beside a live copy: %v", err)
	}
	// A copy silent for more than twelve minutes is gone.
	other.At = time.Now().Add(-13 * time.Minute).Unix()
	w.core.other = &other
	stop := start(t, w.runner(t))
	eventually(t, "a status", func() bool {
		w.core.mu.Lock()
		defer w.core.mu.Unlock()
		return w.core.status != nil
	})
	_ = stop()
	// A restart of the same directory does not take its own last status
	// for another copy's.
	w.core.mu.Lock()
	own := *w.core.status
	own.At = time.Now().Unix()
	w.core.other = &own
	w.core.mu.Unlock()
	stop = start(t, w.runner(t))
	time.Sleep(50 * time.Millisecond)
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("a restart refused itself: %v", err)
	}
	// And one that is running notices a second copy that starts later.
	r = w.runner(t)
	r.tick = 10 * time.Millisecond
	w.core.mu.Lock()
	w.core.other = nil
	w.core.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- r.Run(context.Background()) }()
	time.Sleep(30 * time.Millisecond)
	late := app.BridgeStatus{V: 1, Guild: tGuild, Instance: "ffeeddccbbaa9988", At: time.Now().Unix(), State: "live"}
	w.core.mu.Lock()
	w.core.other = &late
	w.core.mu.Unlock()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSecondInstance) {
			t.Fatalf("stopped with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a running bridge did not notice a second copy")
	}
}

// Paused, nothing is sent; on resume the room catches up.
func TestPauseResumeCatchesUp(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	w.core.policy.State = "paused"
	r := w.runner(t)
	r.tick = 10 * time.Millisecond
	start(t, r)
	w.net.post(msg(1, "while paused"))
	w.net.live(msg(1, "while paused"))
	time.Sleep(50 * time.Millisecond)
	if len(w.core.mids()) != 0 {
		t.Fatal("sent while paused")
	}
	w.core.mu.Lock()
	w.core.policy.State = "on"
	w.core.mu.Unlock()
	eventually(t, "the catch-up", func() bool { return w.cursor(t) == mid(1) })
}

// Run returns only once the adapter's Stream has: a runner stopped and
// started again must not have two streams feeding it, nor a stopped one's
// stream still delivering.
func TestRunWaitsForItsStream(t *testing.T) {
	w := newWorld(t)
	var ended atomic.Bool
	w.net.streamEnd = func() {
		time.Sleep(200 * time.Millisecond)
		ended.Store(true)
	}
	stop := start(t, w.runner(t))
	<-w.net.ready
	_ = stop()
	if !ended.Load() {
		t.Fatal("Run returned while its stream was still running")
	}
}

// findIn is the message with remote id m sent into channel.
func (c *fakeCore) findIn(channel, m string) *sent {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.byID {
		if s.in.Mid == m && s.channel == channel {
			cp := *s
			return &cp
		}
	}
	return nil
}
