package bridge

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/imgx"
	"github.com/ZahakJ/concord/internal/store"
)

// ---- The lease and the gate, on a real session ----

// dmRecorder records the hooks' calls.
type dmRecorder struct {
	mu      sync.Mutex
	started []string
	ended   []string
	changed []string
	typing  []string
}

func (r *dmRecorder) hooks() *DmHooks {
	return &DmHooks{
		Changed: func(conv string, rev int64, fresh bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.changed = append(r.changed, fmt.Sprintf("%s/%d/%v", conv, rev, fresh))
		},
		Typing: func(conv string, on bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.typing = append(r.typing, fmt.Sprintf("%s/%v", conv, on))
		},
		SessionStarted: func(via string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.started = append(r.started, via)
		},
		SessionEnded: func(why string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.ended = append(r.ended, why)
		},
	}
}

func (r *dmRecorder) snapshot() (started, ended, changed, typing []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.started...), append([]string(nil), r.ended...),
		append([]string(nil), r.changed...), append([]string(nil), r.typing...)
}

// enrolledDm is a bridge with fingerprint unlock on (App Lock applies), its
// DM client opted in and recording, and the secret.
func enrolledDm(t *testing.T) (*Bridge, *DmClient, *dmRecorder, []byte, []byte) {
	t.Helper()
	b := slotBridge(t)
	slotID, u := newSecret()
	if err := b.EnrolDeviceSecret(slotID, clone(u), ""); err != nil {
		t.Fatal(err)
	}
	d := b.Dm()
	rec := &dmRecorder{}
	d.SetHooks(rec.hooks())
	d.SetOptIn(true)
	return b, d, rec, slotID, u
}

// H1: a bind-started process has no activity, so shellBackground is false.
// DmGrant with no session must still leave the App Lock gate shut when App
// Lock applies, and the page's RPCs refused.
func TestDmGrantWithNoSessionLeavesTheGateShut(t *testing.T) {
	b, d, rec, slotID, u := enrolledDm(t)
	if err := b.Logout(); err != nil {
		t.Fatal(err)
	}
	d.SessionEndHandled()
	b.mu.Lock()
	bg := b.shellBackground
	b.mu.Unlock()
	if bg {
		t.Fatal("the test needs shellBackground false, as in a bind-started process")
	}
	given := clone(u)
	if err := d.Grant(slotID, given); err != nil {
		t.Fatalf("grant: %v", err)
	}
	for _, c := range given {
		if c != 0 {
			t.Fatal("Grant left U in the caller's buffer")
		}
	}
	if !b.Session() || !d.Lease() {
		t.Fatal("no session or no lease after the grant")
	}
	if !b.Gated() {
		t.Fatal("DmGrant opened a session with the App Lock gate open (H1)")
	}
	for _, m := range []string{"Guilds", "Identity", "Messages", "SendMessage"} {
		if _, err := b.Dispatch(m, nil); !errors.Is(err, ErrAppLocked) {
			t.Fatalf("%s through the gate after a DM grant: %v", m, err)
		}
	}
	// The DM calls do not care about the gate.
	if s, err := d.ConversationsJSON(); err != nil || s != "[]" {
		t.Fatalf("conversations behind the gate: %q %v", s, err)
	}
	if !b.Gated() {
		t.Fatal("a DM call opened the gate")
	}
	d.drainEvents()
	if started, _, _, _ := rec.snapshot(); !reflect.DeepEqual(started, []string{"dm"}) {
		t.Fatalf("SessionStarted: %v", started)
	}
}

// With App Lock turned off by the owner there is no gate to keep shut: the
// DM start leaves it as App Lock says, open.
func TestDmGrantFollowsAppLockOff(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	if err := b.SetAppLock(false); err != nil {
		t.Fatal(err)
	}
	_ = b.Logout()
	d.SessionEndHandled()
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	if b.Gated() {
		t.Fatal("gated with App Lock off")
	}
}

// DmGrant with a session checks U and never changes the gate, open or shut.
func TestDmGrantWithASessionNeverChangesTheGate(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	if b.Gated() {
		t.Fatal("setup: gated")
	}
	if err := d.Grant(slotID, clone(u)); err != nil || !d.Lease() {
		t.Fatalf("grant: %v", err)
	}
	if b.Gated() {
		t.Fatal("grant shut an open gate")
	}
	d.EndLease()
	if !b.EngageAppLock() || !b.Gated() {
		t.Fatal("setup: could not shut the gate")
	}
	_ = b.SetForeground(true) // the page's unlock would open it now; the DM grant must not
	if err := d.Grant(slotID, clone(u)); err != nil || !d.Lease() {
		t.Fatalf("grant behind the gate: %v", err)
	}
	if !b.Gated() {
		t.Fatal("DmGrant opened the App Lock gate")
	}
	// A wrong U grants nothing, and the gate stays.
	d.EndLease()
	bad := clone(u)
	bad[0] ^= 1
	if err := d.Grant(slotID, bad); !errors.Is(err, identity.ErrDeviceSlotMismatch) {
		t.Fatalf("wrong U: %v", err)
	}
	if d.Lease() || !b.Gated() {
		t.Fatal("a wrong U changed something")
	}
}

func TestDmGrantNeedsTheOptInAndASlot(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	_ = b.Logout()
	d.SessionEndHandled()
	d.SetOptIn(false)
	if err := d.Grant(slotID, clone(u)); !errors.Is(err, DmOff) {
		t.Fatalf("opted out: %v", err)
	}
	if b.Session() {
		t.Fatal("a grant opted out opened the session")
	}
	d.SetOptIn(true)
	if err := b.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	if err := b.DropDeviceSlot(nil); err != nil {
		t.Fatal(err)
	}
	_ = b.Logout()
	d.SessionEndHandled()
	if err := d.Grant(slotID, clone(u)); !errors.Is(err, identity.ErrNoDeviceSlot) {
		t.Fatalf("no slot: %v", err)
	}
	if b.Session() || d.Lease() {
		t.Fatal("granted without a slot")
	}
}

// Every data call checks opt-in, session, lease, in that order.
func TestDmCallsAreRefusedWithoutOptInSessionOrLease(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	calls := map[string]func() error{
		"conversations": func() error { _, err := d.ConversationsJSON(); return err },
		"page":          func() error { _, err := d.PageJSON("abc", "", 10); return err },
		"send":          func() error { _, err := d.SendJSON("abc", "hi", "", "", "s1"); return err },
		"markRead":      func() error { return d.MarkRead("abc", 1) },
		"typing":        func() error { return d.Typing("abc", true) },
		"thumb":         func() error { _, err := d.Thumb("abc", "m", 0); return err },
		"image":         func() error { _, err := d.Image("abc", "m", 0); return err },
	}
	expect := func(want DmRefusal) {
		t.Helper()
		for name, call := range calls {
			if err := call(); !errors.Is(err, want) || err.Error() != string(want) {
				t.Fatalf("%s: got %v, want %q", name, err, want)
			}
		}
	}
	expect(DmLocked) // a session, no lease
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ConversationsJSON(); err != nil {
		t.Fatalf("with the lease: %v", err)
	}
	if _, err := d.PageJSON("abc", "", 10); !errors.Is(err, DmNotFound) {
		t.Fatalf("an unknown conversation: %v", err)
	}
	d.SetOptIn(false)
	expect(DmOff)
	if d.Lease() {
		t.Fatal("opting out kept the lease")
	}
	d.SetOptIn(true)
	_ = b.Logout()
	expect(DmSignedOut)
}

// The lease ends with every end of the session, and the reason is told.
func TestDmLeaseEndsWithTheSession(t *testing.T) {
	b, d, rec, slotID, u := enrolledDm(t)
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	if err := b.Logout(); err != nil {
		t.Fatal(err)
	}
	if d.Lease() {
		t.Fatal("the lease outlived Logout")
	}
	// A session opened again by the page does not bring the lease back.
	if err := b.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	if d.Lease() {
		t.Fatal("a new session inherited the lease")
	}
	if _, err := d.ConversationsJSON(); !errors.Is(err, DmLocked) {
		t.Fatalf("new session, no lease: %v", err)
	}
	if err := b.UseDeviceSecret(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	b.Close()
	if d.Lease() {
		t.Fatal("the lease outlived Close")
	}
	d.drainEvents()
	started, ended, _, _ := rec.snapshot()
	if !reflect.DeepEqual(ended, []string{"logout", "close"}) {
		t.Fatalf("SessionEnded: %v", ended)
	}
	if !reflect.DeepEqual(started, []string{"login"}) {
		t.Fatalf("SessionStarted: %v", started)
	}
	// And a fingerprint unlock of the page says "device".
	if err := b.UseDeviceSecret(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	d.drainEvents()
	if started, _, _, _ := rec.snapshot(); started[len(started)-1] != "device" {
		t.Fatalf("SessionStarted after the page's fingerprint: %v", started)
	}
	d.EndLease()
}

// A lease granted on one session is not good on another, even if nothing
// ended it in between.
func TestDmLeaseIsBoundToItsSession(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	old := b.svc
	b.mu.Unlock()
	d.mu.Lock()
	d.leaseSvc = &appsvc.Service{} // stands for a session since gone
	d.mu.Unlock()
	if _, err := d.ConversationsJSON(); !errors.Is(err, DmLocked) {
		t.Fatalf("a stale lease served: %v", err)
	}
	d.mu.Lock()
	d.leaseSvc = old
	d.mu.Unlock()
}

// ---- Limits, with an injected clock ----

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newTestDm(c *fakeClock) *DmClient   { return newDmClient(New(nil), c.now) }
func countAdmitted(d *DmClient, l *dmLimiter, n int) int {
	ok := 0
	for i := 0; i < n; i++ {
		if d.admit(l) == nil {
			ok++
		}
	}
	return ok
}

func TestDmLimits(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	d := newTestDm(c)
	cases := []struct {
		name string
		l    *dmLimiter
		n    int
		win  time.Duration
	}{
		{"sends", d.sends, 30, time.Minute},
		{"reads", d.reads, 20, time.Second},
		{"marks", d.marks, 30, time.Minute},
		{"thumbs", d.thumbs, 120, time.Minute},
		{"images", d.images, 30, time.Minute},
	}
	for _, tc := range cases {
		if got := countAdmitted(d, tc.l, tc.n+5); got != tc.n {
			t.Fatalf("%s: %d admitted in one instant, want %d", tc.name, got, tc.n)
		}
		if err := d.admit(tc.l); !errors.Is(err, DmLimit) {
			t.Fatalf("%s: over the limit: %v", tc.name, err)
		}
		c.add(tc.win - time.Nanosecond)
		if d.admit(tc.l) == nil {
			t.Fatalf("%s: admitted before the window passed", tc.name)
		}
		c.add(time.Nanosecond)
		if got := countAdmitted(d, tc.l, tc.n+5); got != tc.n {
			t.Fatalf("%s: after the window, %d admitted", tc.name, got)
		}
		c.add(tc.win)
	}
	// A sliding window: calls spread over it count together.
	l := newDmLimiter(3, time.Minute)
	at := time.Unix(0, 0)
	for i, want := range []bool{true, true, true, false} {
		if got := l.allow(at.Add(time.Duration(i) * 10 * time.Second)); got != want {
			t.Fatalf("call %d: %v", i, got)
		}
	}
	if !l.allow(at.Add(61 * time.Second)) {
		t.Fatal("the first call's slot did not come back after the window")
	}
}

func TestDmTypingLimit(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	d := newTestDm(c)
	if err := d.admitTyping("a", false); !errors.Is(err, DmLimit) {
		t.Fatalf("off before any on: %v", err)
	}
	if err := d.admitTyping("a", true); err != nil {
		t.Fatal(err)
	}
	if err := d.admitTyping("a", true); !errors.Is(err, DmLimit) {
		t.Fatal("a second on within 3 s")
	}
	if err := d.admitTyping("b", true); err != nil {
		t.Fatalf("another conversation: %v", err)
	}
	c.add(time.Second) // past the 2-a-second cap of all conversations
	if err := d.admitTyping("a", false); err != nil {
		t.Fatalf("off after on: %v", err)
	}
	if err := d.admitTyping("a", false); !errors.Is(err, DmLimit) {
		t.Fatal("a second off")
	}
	c.add(1999 * time.Millisecond)
	if err := d.admitTyping("a", true); !errors.Is(err, DmLimit) {
		t.Fatal("an on before 3 s")
	}
	c.add(time.Millisecond)
	if err := d.admitTyping("a", true); err != nil {
		t.Fatalf("an on at 3 s: %v", err)
	}
	// At most 2 signals a second across every conversation.
	c.add(time.Hour)
	if d.admitTyping("x1", true) != nil || d.admitTyping("x2", true) != nil {
		t.Fatal("two first signals refused")
	}
	if err := d.admitTyping("x3", true); !errors.Is(err, DmLimit) {
		t.Fatalf("a third signal in the same second: %v", err)
	}
	if err := d.admitTyping("x1", false); !errors.Is(err, DmLimit) {
		t.Fatalf("an off is a signal too: %v", err)
	}
	c.add(time.Second)
	if err := d.admitTyping("x3", true); err != nil {
		t.Fatalf("a second later: %v", err)
	}
	// The table stays bounded.
	c.add(time.Hour)
	for i := 0; i < 1000; i++ {
		_ = d.admitTyping(fmt.Sprintf("c%d", i), true)
		c.add(10 * time.Millisecond)
	}
	if n := len(d.typingAt); n > 256 {
		t.Fatalf("typing table grew to %d", n)
	}
}

// ---- Rows, on a fake session ----

const (
	selfFpr = "SELF"
	bobFpr  = "BOB"
	eveFpr  = "EVE"
)

type fakeDmSvc struct {
	msgs      map[string][]domain.Message // oldest first
	chats     map[string]string           // channel -> guild, direct
	other     map[string]bool             // known channels that are not direct
	members   map[string][]string
	blocked   map[string]bool
	names     map[string]string
	receipts  map[string]appsvc.ReceiptView
	evicted   string
	oos       bool
	seat      bool
	stranger  bool
	muted     int64
	newDevice map[string]bool
}

func newFake() *fakeDmSvc {
	return &fakeDmSvc{
		msgs: map[string][]domain.Message{}, chats: map[string]string{}, other: map[string]bool{},
		members: map[string][]string{}, blocked: map[string]bool{}, names: map[string]string{},
		receipts: map[string]appsvc.ReceiptView{}, newDevice: map[string]bool{},
	}
}

func (f *fakeDmSvc) Fingerprint() string                     { return selfFpr }
func (f *fakeDmSvc) AccountFingerprintOf(cred []byte) string { return string(cred) }
func (f *fakeDmSvc) DirectChatGuild(ch string) (string, bool, bool) {
	if g, ok := f.chats[ch]; ok {
		return g, true, true
	}
	return "", false, f.other[ch]
}
func (f *fakeDmSvc) Messages(ch string, limit int) ([]domain.Message, error) {
	all := f.msgs[ch]
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return append([]domain.Message(nil), all...), nil
}
func (f *fakeDmSvc) SenderBlocked(s []byte) bool       { return f.blocked[string(s)] }
func (f *fakeDmSvc) IsBlocked(fpr string) bool         { return f.blocked[fpr] }
func (f *fakeDmSvc) ProfileName(fpr string) string     { return f.names[fpr] }
func (f *fakeDmSvc) PendingDMInvitees(string) []string { return nil }
func (f *fakeDmSvc) GuildMemberAccounts(g string) ([]string, bool) {
	m, ok := f.members[g]
	return m, ok
}
func (f *fakeDmSvc) Receipts(string) (map[string]appsvc.ReceiptView, error) {
	return f.receipts, nil
}
func (f *fakeDmSvc) EvictedFrom(string) string              { return f.evicted }
func (f *fakeDmSvc) OutOfSync(string) bool                  { return f.oos }
func (f *fakeDmSvc) CannotRepairHere(string) bool           { return false }
func (f *fakeDmSvc) StrangerInDM(string) bool               { return f.stranger }
func (f *fakeDmSvc) MutedUntil(string, string) int64        { return f.muted }
func (f *fakeDmSvc) NewDeviceSinceVerified(fpr string) bool { return f.newDevice[fpr] }
func (f *fakeDmSvc) SeatFlags(string) []appsvc.SeatFlag {
	if f.seat {
		return []appsvc.SeatFlag{{}}
	}
	return nil
}

var t0 = time.Unix(1_800_000_000, 0).UTC()

func msg(id, sender, content string, at int) domain.Message {
	return domain.Message{ID: id, ChannelID: "conv1", Sender: []byte(sender), Content: content, Sent: t0.Add(time.Duration(at) * time.Second)}
}

func b64u(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func imgTok(flags int, name, desc string) string {
	return fmt.Sprintf("![image](concord://attach/v2/%s/%s/jpeg/640x480/%d/%s/%s)",
		strings.Repeat("a", 64), strings.Repeat("K", 75), flags, b64u(name), b64u(desc))
}

func fileTok(mime, name string) string {
	return fmt.Sprintf("[file](concord://file/v1/%s/%s/1234/%s/%s)",
		strings.Repeat("b", 64), strings.Repeat("K", 75), b64u(mime), b64u(name))
}

func oneToOne() *fakeDmSvc {
	f := newFake()
	f.chats["conv1"] = "g1"
	f.members["g1"] = []string{selfFpr, bobFpr}
	return f
}

func pageOf(t *testing.T, f *fakeDmSvc, before string, limit int) DmPage {
	t.Helper()
	p, err := dmPageOf(f, "conv1", "g1", before, limit, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// Through JSON, as Java gets it.
	s, err := dmJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	var back DmPage
	if err := json.Unmarshal([]byte(s), &back); err != nil {
		t.Fatal(err)
	}
	return back
}

func TestDmRowContents(t *testing.T) {
	f := oneToOne()
	exp := t0.Add(2 * time.Hour).Unix()
	past := t0.Add(30 * time.Minute).Unix()
	reacted := msg("m2", bobFpr, "**bold** and [a link](https://example.com/x) ‮evil", 2)
	reacted.Reactions = map[string][]string{"👍": {selfFpr, bobFpr, eveFpr}, "😂": {eveFpr}}
	reacted.ReplyTo = "m1"
	reacted.Dir = "rtl"
	f.blocked[eveFpr] = true
	deleted := msg("m4", bobFpr, "", 4)
	deleted.Deleted = true
	edited := msg("m6", selfFpr, "fixed", 6)
	edited.Edited = true
	system := msg("m7", bobFpr, "joined", 7)
	system.Kind = "system"
	app := msg("m8", bobFpr, "{}", 8)
	app.Kind = "app"
	unverified := msg("m9", bobFpr, "from history", 9)
	unverified.Unverified = true
	unverified.ReplyTo = "gone-from-reach"
	f.msgs["conv1"] = []domain.Message{
		msg("m1", selfFpr, "first line\nsecond line", 1),
		reacted,
		msg("m3", selfFpr, fmt.Sprintf("[eph](concord://eph/v1/%d)later", exp), 3),
		deleted,
		msg("m5", bobFpr, fmt.Sprintf("[eph](concord://eph/v1/%d)gone already", past), 5),
		edited, system, app, unverified,
		msg("m10", bobFpr, imgTok(0, "cat.jpg", "a cat")+"\n"+imgTok(1, "", "")+"\n"+fileTok("audio/ogg", "voice.ogg")+fileTok("video/mp4", "clip.mp4")+fileTok("application/pdf", "doc.pdf")+"\ncaption", 10),
		msg("m11", eveFpr, "blocked words", 11),
	}
	f.receipts["m1"] = appsvc.ReceiptView{Delivered: true, Read: true}
	f.receipts["m3"] = appsvc.ReceiptView{Delivered: true}
	rows := pageOf(t, f, "", 50).Rows
	by := map[string]DmRow{}
	var ids []string
	for _, r := range rows {
		by[r.ID] = r
		ids = append(ids, r.ID)
	}
	if want := []string{"m1", "m2", "m3", "m4", "m5", "m6", "m9", "m10"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("rows %v, want %v (system, app and blocked left out, oldest first)", ids, want)
	}
	if r := by["m1"]; !r.Mine || r.State != "read" || r.Text != "first line\nsecond line" || r.Sender != "" || r.At != t0.Add(time.Second).UnixMilli() {
		t.Fatalf("m1: %+v", r)
	}
	r2 := by["m2"]
	if r2.Mine || r2.State != "" || r2.Dir != "rtl" || r2.ReplyID != "m1" || r2.ReplyLine != "first line" {
		t.Fatalf("m2: %+v", r2)
	}
	if r2.Text != "bold and a link (example.com) ‮evil" {
		t.Fatalf("m2 text: %q", r2.Text)
	}
	if !reflect.DeepEqual(r2.Reactions, []DmReaction{{"👍", 2}}) {
		t.Fatalf("m2 reactions (blocked reactor left out): %+v", r2.Reactions)
	}
	if r := by["m3"]; r.State != "delivered" || r.Expires != exp*1000 || r.Expired || r.Text != "later" {
		t.Fatalf("m3: %+v", r)
	}
	if r := by["m4"]; !r.Deleted || r.Text != "" {
		t.Fatalf("m4: %+v", r)
	}
	if r := by["m5"]; !r.Expired || r.Text != "" || len(r.Attachments) != 0 {
		t.Fatalf("m5 (its timer ran out): %+v", r)
	}
	if r := by["m6"]; !r.Edited || r.State != "sent" {
		t.Fatalf("m6: %+v", r)
	}
	if r := by["m9"]; !r.Unverified || r.ReplyID != "" && r.ReplyLine != "" {
		t.Fatalf("m9: %+v", r)
	}
	r10 := by["m10"]
	want := []DmAttachment{
		{Kind: "image", Label: "a cat", Index: 0, W: 640, H: 480},
		{Kind: "image", Label: "Spoiler", Index: -1, W: 640, H: 480},
		{Kind: "audio", Label: "voice.ogg", Index: -1},
		{Kind: "video", Label: "clip.mp4", Index: -1},
		{Kind: "file", Label: "doc.pdf", Index: -1},
	}
	if !reflect.DeepEqual(r10.Attachments, want) {
		t.Fatalf("m10 attachments:\n got %+v\nwant %+v", r10.Attachments, want)
	}
	if r10.Text != "caption" {
		t.Fatalf("m10 text: %q", r10.Text)
	}
	// Exactly DmKeys v1's keys.
	raw, _ := json.Marshal(r10)
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	sort.Strings(got)
	wantKeys := []string{"at", "attachments", "deleted", "dir", "edited", "expired", "expires", "id", "mine", "reactions", "replyId", "replyLine", "sender", "state", "text", "unverified"}
	if !reflect.DeepEqual(got, wantKeys) {
		t.Fatalf("row keys %v", got)
	}
}

func TestDmRowSenderNamesInGroupsOnly(t *testing.T) {
	f := oneToOne()
	f.msgs["conv1"] = []domain.Message{msg("m1", bobFpr, "hi", 1)}
	f.names[bobFpr] = "Bob‮"
	if r := pageOf(t, f, "", 10).Rows[0]; r.Sender != "" {
		t.Fatalf("a 1:1 names its sender: %q", r.Sender)
	}
	f.members["g1"] = []string{selfFpr, bobFpr, eveFpr}
	m := msg("m2", eveFpr, "hey", 2)
	m.Name = "Eve says"
	f.msgs["conv1"] = append(f.msgs["conv1"], m)
	rows := pageOf(t, f, "", 10).Rows
	if rows[0].Sender != "Bob" || rows[1].Sender != "Eve says" {
		t.Fatalf("group senders: %q %q", rows[0].Sender, rows[1].Sender)
	}
	// With no name at all: "Unknown", never the fingerprint.
	f.names[bobFpr] = "\u202e"
	f.msgs["conv1"][0].Name = ""
	if s := pageOf(t, f, "", 10).Rows[0].Sender; s != "Unknown" {
		t.Fatalf("nameless sender: %q", s)
	}
}

func TestDmPagesWalkTheReach(t *testing.T) {
	f := oneToOne()
	for i := 0; i < 620; i++ {
		f.msgs["conv1"] = append(f.msgs["conv1"], msg(fmt.Sprintf("m%03d", i), bobFpr, fmt.Sprintf("n%d", i), i))
	}
	var seen []string
	before := ""
	for pages := 0; ; pages++ {
		p := pageOf(t, f, before, 0) // 0: the default, 50
		if len(p.Rows) > DmPageRows {
			t.Fatalf("page of %d rows", len(p.Rows))
		}
		ids := make([]string, len(p.Rows))
		for i, r := range p.Rows {
			ids[i] = r.ID
		}
		seen = append(ids, seen...)
		if p.Next == "" {
			break
		}
		if p.Next != p.Rows[0].ID {
			t.Fatalf("next %q is not the oldest row %q", p.Next, p.Rows[0].ID)
		}
		before = p.Next
		if pages > 20 {
			t.Fatal("no end")
		}
	}
	if len(seen) != DmReach || seen[0] != "m120" || seen[len(seen)-1] != "m619" {
		t.Fatalf("walked %d rows, %s..%s; want the latest 500", len(seen), seen[0], seen[len(seen)-1])
	}
	if p := pageOf(t, f, "m200", 30); len(p.Rows) != 30 || p.Rows[29].ID != "m199" || p.Next != "m170" {
		t.Fatalf("a page of 30 before m200: %d rows, next %q", len(p.Rows), p.Next)
	}
	if p := pageOf(t, f, "", 500); len(p.Rows) != DmPageRows {
		t.Fatalf("limit 500 gave %d rows", len(p.Rows))
	}
	for _, before := range []string{"m050", "nope", "bad id!"} {
		if _, err := dmPageOf(f, "conv1", "g1", before, 10, t0); !errors.Is(err, DmNotFound) {
			t.Fatalf("before %q (outside the reach or unknown): %v", before, err)
		}
	}
	// Thumbs and images cannot reach past it either.
	f.msgs["conv1"][10].Content = imgTok(0, "", "")
	if _, err := dmPictureItem(f, "conv1", "m010", 0, t0); !errors.Is(err, DmNotFound) {
		t.Fatalf("a picture outside the reach: %v", err)
	}
	if err := dmInReach(f, "conv1", "m010"); !errors.Is(err, DmNotFound) {
		t.Fatalf("a reply outside the reach: %v", err)
	}
	if err := dmInReach(f, "conv1", "m500"); err != nil {
		t.Fatalf("a reply inside it: %v", err)
	}
}

func TestDmPageFitsIn256KiB(t *testing.T) {
	f := oneToOne()
	big := strings.Repeat("ج", 20_000) // 40 KB of UTF-8 each
	for i := 0; i < 20; i++ {
		f.msgs["conv1"] = append(f.msgs["conv1"], msg(fmt.Sprintf("m%02d", i), bobFpr, big, i))
	}
	p := pageOf(t, f, "", 50)
	raw, _ := json.Marshal(p)
	if len(raw) > DmPageBytes {
		t.Fatalf("page is %d bytes", len(raw))
	}
	if len(p.Rows) == 0 || len(p.Rows) == 20 || p.Rows[len(p.Rows)-1].ID != "m19" {
		t.Fatalf("rows kept: %d, newest %s", len(p.Rows), p.Rows[len(p.Rows)-1].ID)
	}
	if p.Next != p.Rows[0].ID {
		t.Fatalf("next %q after the cut, want %q", p.Next, p.Rows[0].ID)
	}
	// One row larger than a page by itself is cut, not dropped, and stays
	// valid UTF-8.
	f.msgs["conv1"] = []domain.Message{msg("huge", bobFpr, strings.Repeat("\"\\é", 200_000), 1)}
	p = pageOf(t, f, "", 50)
	raw, _ = json.Marshal(p)
	if len(raw) > DmPageBytes || len(p.Rows) != 1 || !strings.HasSuffix(p.Rows[0].Text, "…") {
		t.Fatalf("lone huge row: %d bytes, %d rows", len(raw), len(p.Rows))
	}
}

func TestDmConversationRows(t *testing.T) {
	ch := func(id string) []ChannelView { return []ChannelView{{ID: id}} }
	views := []GuildView{
		{Kind: "dm", Name: "Old", DMPeer: bobFpr, Channels: ch("c-old"), DMPreview: "old words", DMPreviewAt: 100},
		{Kind: "dm", Name: "New", DMPeer: bobFpr, Channels: ch("c-new"), DMPreview: "hi there", DMPreviewMine: true, DMPreviewAt: 300},
		{Kind: "dm", Name: "Ann, Bob", Channels: ch("c-group"), DMPreview: strings.Repeat("x", 200), DMPreviewAt: 200},
		{Kind: "dm", Name: "Pin2", DMPeer: eveFpr, Channels: ch("c-pin2"), DMPreviewAt: 1},
		{Kind: "dm", Name: "Pin1", DMPeer: eveFpr, Channels: ch("c-pin1"), DMPreviewAt: 2},
		{Kind: "dm", Name: "Archived", DMPeer: eveFpr, Channels: ch("c-arch"), DMPreviewAt: 999},
		{Kind: "dm", Name: "Notes", DMNotes: true, Channels: ch("c-notes")},
		{Kind: "dm", Name: "Notes copy", DMNotesCopy: true, Channels: ch("c-copy")},
		{Kind: "", Name: "A guild", Channels: ch("c-guild")},
		{Kind: "meeting", Name: "Meet", Channels: ch("c-meet")},
		{Kind: "dm", Name: "Bad id", DMPeer: eveFpr, Channels: ch("bad id")},
		{Kind: "dm", Name: "‮Title", DMPeer: eveFpr, Channels: ch("c-bidi"), LastActivity: int64(50 * time.Millisecond)},
	}
	prefs := map[string]store.ChatPref{
		"c-pin1": {Pinned: true, PinKey: 1},
		"c-pin2": {Pinned: true, PinKey: 2},
		"c-arch": {Archived: true},
		"c-new":  {Timer: 3600},
	}
	marks := map[string]int64{"c-new": 250}
	var asked map[string]int64
	unread := func(m map[string]int64) (map[string]int, error) {
		asked = m
		return map[string]int{"c-old": 3, "c-group": 7}, nil
	}
	rows := dmConversationRows(views, prefs, marks, unread, lastFromViews(views))
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if want := []string{"c-pin1", "c-pin2", "c-new", "c-group", "c-old", "c-bidi", "c-arch"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("order %v, want %v", ids, want)
	}
	by := map[string]DmConversation{}
	for _, r := range rows {
		by[r.ID] = r
	}
	if r := by["c-new"]; r.Kind != "dm" || r.Last != "You: hi there" || !r.Timer || r.LastAt != 300 || r.Quiet {
		t.Fatalf("c-new: %+v", r)
	}
	if r := by["c-group"]; r.Kind != "group" || r.Unread != 7 || len([]rune(r.Last)) != dmLineMax || !strings.HasSuffix(r.Last, "…") {
		t.Fatalf("c-group: %+v", r)
	}
	if r := by["c-bidi"]; r.Title != "Title" || r.LastAt != 50 {
		t.Fatalf("c-bidi: %+v", r)
	}
	if asked["c-new"] != 250*int64(time.Millisecond) {
		t.Fatalf("read mark passed as %d", asked["c-new"])
	}
	// At most 200.
	views = nil
	for i := 0; i < 250; i++ {
		views = append(views, GuildView{Kind: "dm", DMPeer: bobFpr, Channels: ch(fmt.Sprintf("c%d", i)), DMPreviewAt: int64(i)})
	}
	if rows := dmConversationRows(views, nil, nil, unread, lastFromViews(views)); len(rows) != DmConversations || rows[0].ID != "c249" {
		t.Fatalf("%d rows, first %s", len(rows), rows[0].ID)
	}
	raw, _ := json.Marshal(rows[0])
	var keys map[string]any
	_ = json.Unmarshal(raw, &keys)
	for _, k := range []string{"id", "kind", "title", "last", "lastAt", "unread", "pinned", "quiet", "timer"} {
		if _, ok := keys[k]; !ok {
			t.Fatalf("conversation row lacks %q", k)
		}
	}
	if len(keys) != 9 {
		t.Fatalf("conversation row keys: %v", keys)
	}
}

// lastFromViews stands for dmLastSaid with the views' own preview fields.
func lastFromViews(views []GuildView) func(string) dmLast {
	m := map[string]dmLast{}
	for _, v := range views {
		if len(v.Channels) == 0 {
			continue
		}
		text := v.DMPreview
		if text != "" && v.DMPreviewMine {
			text = "You: " + text
		}
		m[v.Channels[0].ID] = dmLast{text: text, at: v.DMPreviewAt}
	}
	return func(ch string) dmLast { return m[ch] }
}

// "last" is the newest message a page would show: never a blocked sender's,
// a deleted one or one whose timer ran out.
func TestDmLastSkipsWhatAPageHides(t *testing.T) {
	f := oneToOne()
	now := t0.Add(time.Hour)
	del := msg("m3", bobFpr, "deleted words", 3)
	del.Deleted = true
	sys := msg("m4", bobFpr, "joined", 4)
	sys.Kind = "system"
	f.blocked[eveFpr] = true
	f.msgs["conv1"] = []domain.Message{
		msg("m1", bobFpr, "the one to show", 1),
		msg("m2", selfFpr, fmt.Sprintf("[eph](concord://eph/v1/%d)timed out", t0.Unix()), 2),
		del, sys,
		msg("m5", eveFpr, "blocked words", 5),
	}
	if l := dmLastSaid(f, "conv1", now); l.text != "the one to show" || l.at != t0.Add(time.Second).UnixMilli() {
		t.Fatalf("last: %+v", l)
	}
	f.msgs["conv1"] = append(f.msgs["conv1"], msg("m6", selfFpr, "**mine**", 6))
	if l := dmLastSaid(f, "conv1", now); l.text != "You: mine" {
		t.Fatalf("mine: %+v", l)
	}
	call := msg("m7", selfFpr, "Declined", 7)
	call.Kind = "call-missed"
	f.msgs["conv1"] = append(f.msgs["conv1"], call)
	if l := dmLastSaid(f, "conv1", now); l.text != "Call declined" {
		t.Fatalf("a call: %+v", l)
	}
	// Only a blocked sender's: nothing, and no activity time that would
	// tell of them.
	f.msgs["conv1"] = []domain.Message{msg("m1", eveFpr, "blocked", 1)}
	l := dmLastSaid(f, "conv1", now)
	if l.text != "" || l.at != 0 || !l.blockedOnly {
		t.Fatalf("blocked only: %+v", l)
	}
	rows := dmConversationRows([]GuildView{{Kind: "dm", DMPeer: bobFpr, Channels: []ChannelView{{ID: "conv1"}},
		DMPreview: "blocked", DMPreviewAt: 1, LastActivity: int64(time.Second)}}, nil, nil,
		func(map[string]int64) (map[string]int, error) { return nil, nil },
		func(string) dmLast { return l })
	if rows[0].Last != "" || rows[0].LastAt != 0 {
		t.Fatalf("row: %+v", rows[0])
	}
}

func TestDmWarn(t *testing.T) {
	now := t0
	cases := map[string]func(f *fakeDmSvc){
		"evicted":      func(f *fakeDmSvc) { f.evicted = "removed" },
		"out of sync":  func(f *fakeDmSvc) { f.oos = true },
		"seat flag":    func(f *fakeDmSvc) { f.seat = true },
		"stranger key": func(f *fakeDmSvc) { f.stranger = true },
		"muted":        func(f *fakeDmSvc) { f.muted = now.Unix() + 60 },
		"blocked peer": func(f *fakeDmSvc) { f.blocked[bobFpr] = true },
		"new device":   func(f *fakeDmSvc) { f.newDevice[bobFpr] = true },
	}
	if dmWarn(oneToOne(), "g1", now) {
		t.Fatal("a plain conversation warns")
	}
	f := oneToOne()
	f.muted = now.Unix() - 1
	f.newDevice[selfFpr] = true // our own devices are not a contact's
	if dmWarn(f, "g1", now) {
		t.Fatal("a mute that ended, or our own new device, warns")
	}
	for name, set := range cases {
		f := oneToOne()
		set(f)
		if !dmWarn(f, "g1", now) {
			t.Fatalf("%s: no warning", name)
		}
	}
}

func TestDmSendable(t *testing.T) {
	ok := strings.Repeat("ج", DmMaxText)
	cases := []struct {
		text, id string
		want     error
	}{
		{"hi", "send-1", nil},
		{ok, "s", nil},
		{ok + "x", "s", DmTooLong},
		{"   \n", "s", DmError},
		{"", "s", DmError},
		{"a\x00b", "s", DmError},
		{"\xff", "s", DmError},
		{"hi", "", DmError},
		{"hi", "bad id", DmError},
		{"hi", strings.Repeat("a", 65), DmError},
	}
	for _, c := range cases {
		if err := dmSendable(c.text, c.id); !errors.Is(err, c.want) && !(err == nil && c.want == nil) {
			t.Fatalf("%.20q/%q: %v, want %v", c.text, c.id, err, c.want)
		}
	}
}

func TestDmConversationKinds(t *testing.T) {
	f := oneToOne()
	f.other["guildch"] = true
	if g, err := dmConversation(f, "conv1"); err != nil || g != "g1" {
		t.Fatalf("a dm: %q %v", g, err)
	}
	if _, err := dmConversation(f, "guildch"); !errors.Is(err, DmKind) {
		t.Fatalf("a guild channel: %v", err)
	}
	for _, c := range []string{"unknown", "", "a/b", strings.Repeat("x", 65)} {
		if _, err := dmConversation(f, c); !errors.Is(err, DmNotFound) {
			t.Fatalf("%q: %v", c, err)
		}
	}
}

func TestDmPictureItem(t *testing.T) {
	f := oneToOne()
	del := msg("m3", bobFpr, "", 3)
	del.Deleted = true
	f.msgs["conv1"] = []domain.Message{
		msg("m1", bobFpr, imgTok(0, "a", "")+imgTok(1, "b", "")+imgTok(0, "c", ""), 1),
		msg("m2", bobFpr, fmt.Sprintf("[eph](concord://eph/v1/%d)%s", t0.Unix()-1, imgTok(0, "", "")), 2),
		del,
	}
	if it, err := dmPictureItem(f, "conv1", "m1", 2, t0); err != nil || it.Name != "c" {
		t.Fatalf("third picture: %+v %v", it, err)
	}
	if _, err := dmPictureItem(f, "conv1", "m1", 1, t0); !errors.Is(err, DmChip) {
		t.Fatalf("a spoiler: %v", err)
	}
	for _, c := range []struct {
		id  string
		idx int
	}{{"m1", 3}, {"m1", -1}, {"m2", 0}, {"m3", 0}, {"nope", 0}} {
		if _, err := dmPictureItem(f, "conv1", c.id, c.idx, t0); !errors.Is(err, DmNotFound) {
			t.Fatalf("%v: %v", c, err)
		}
	}
}

func TestDmEncodeMapsTheTranscoder(t *testing.T) {
	src := []byte{1, 2, 3}
	if _, err := dmEncode(src, func([]byte) (imgx.Picture, error) { return imgx.Picture{}, imgx.ErrBusy }); !errors.Is(err, DmLimit) {
		t.Fatalf("busy: %v", err)
	}
	if src[0] != 0 {
		t.Fatal("the source bytes were kept")
	}
	if _, err := dmEncode([]byte{1}, func([]byte) (imgx.Picture, error) { return imgx.Picture{}, imgx.ErrChip }); !errors.Is(err, DmChip) {
		t.Fatalf("chip: %v", err)
	}
	if _, err := dmEncode([]byte("not a picture"), imgx.Thumb); !errors.Is(err, DmChip) {
		t.Fatalf("garbage: %v", err)
	}
}

// ---- Events ----

func TestDmEvents(t *testing.T) {
	c := &fakeClock{t: t0}
	d := newTestDm(c)
	go d.runEvents()
	rec := &dmRecorder{}
	d.SetHooks(rec.hooks())
	f := oneToOne()
	f.other["guildch"] = true

	in := msg("m1", bobFpr, "hello", 1)
	d.tapMessage(f, in) // opted out: nothing
	d.SetOptIn(true)
	d.tapMessage(f, in) // no lease: nothing
	d.tapChanged(f, "conv1")
	d.tapTyping(f, bobFpr, "conv1", false)
	d.mu.Lock()
	d.leaseSvc = &appsvc.Service{}
	d.mu.Unlock()
	d.tapMessage(f, in)                         // fresh
	d.tapMessage(f, in)                         // re-emit (a reaction): not fresh again
	d.tapMessage(f, msg("m2", selfFpr, "x", 2)) // ours
	back := msg("m3", bobFpr, "old", 3)
	back.Backfill = true
	d.tapMessage(f, back)
	ed := msg("m4", bobFpr, "x", 4)
	ed.Edited = true
	d.tapMessage(f, ed)
	call := msg("m5", bobFpr, "Declined", 5)
	call.Kind = "call-missed"
	d.tapMessage(f, call)
	other := msg("m6", bobFpr, "in a guild", 6)
	other.ChannelID = "guildch"
	d.tapMessage(f, other)
	d.tapChanged(f, "conv1")
	d.tapChanged(f, "guildch")
	d.tapTyping(f, bobFpr, "conv1", false)
	d.tapTyping(f, bobFpr, "conv1", true)
	d.tapTyping(f, selfFpr, "conv1", false) // our other device
	d.tapTyping(f, bobFpr, "guildch", false)
	d.drainEvents()
	_, _, changed, typing := rec.snapshot()
	want := []string{"conv1/1/true", "conv1/2/false", "conv1/3/false", "conv1/4/false", "conv1/5/false", "conv1/6/false", "conv1/7/false"}
	if !reflect.DeepEqual(changed, want) {
		t.Fatalf("changed:\n got %v\nwant %v", changed, want)
	}
	if !reflect.DeepEqual(typing, []string{"conv1/true", "conv1/false"}) {
		t.Fatalf("typing: %v", typing)
	}
	// The queue stays bounded when nobody reads.
	d2 := newTestDm(c)
	d2.SetOptIn(true)
	d2.leaseSvc = &appsvc.Service{}
	d2.sessionStarted("dm")
	for i := 0; i < 5000; i++ {
		d2.tapChanged(f, "conv1")
		if i == 2000 {
			d2.sessionEnded("logout")
		}
	}
	if n := len(d2.evQ); n > dmQueueMax+2 {
		t.Fatalf("queue grew to %d", n)
	}
	// The session events were kept, in order; only Changed was dropped.
	rec2 := &dmRecorder{}
	d2.SetHooks(rec2.hooks())
	go d2.runEvents()
	d2.drainEvents()
	started, ended, changed2, _ := rec2.snapshot()
	if !reflect.DeepEqual(started, []string{"dm"}) || !reflect.DeepEqual(ended, []string{"logout"}) {
		t.Fatalf("session events dropped: %v %v", started, ended)
	}
	if len(changed2) == 0 || len(changed2) > dmQueueMax {
		t.Fatalf("%d Changed kept", len(changed2))
	}
}

// A hook may call back into the core: it runs with no lock held.
func TestDmHooksMayCallBack(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	_ = b.Logout()
	d.SessionEndHandled()
	d.drainEvents() // the setup's events run before the hooks change
	done := make(chan bool, 4)
	d.SetHooks(&DmHooks{
		SessionStarted: func(string) { done <- b.Session() && d.OptIn() },
		SessionEnded:   func(string) { done <- !b.Session() && !d.Lease() },
	})
	wait := func() {
		t.Helper()
		select {
		case ok := <-done:
			if !ok {
				t.Fatal("a hook saw the wrong state")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a hook deadlocked")
		}
	}
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	wait()
	_ = b.Logout()
	wait()
}

// F5: a hello racing the sign-out cannot reopen the session before Java has
// handled its end.
func TestDmGrantWaitsForTheEndToBeHandled(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	_ = b.Logout()
	if err := d.Grant(slotID, clone(u)); !errors.Is(err, DmSignedOut) {
		t.Fatalf("a grant before the end was handled: %v", err)
	}
	if b.Session() || d.Lease() {
		t.Fatal("the session was reopened")
	}
	// A session the owner opens is still leased on.
	if err := b.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	if err := d.Grant(slotID, clone(u)); err != nil {
		t.Fatalf("with the owner's session: %v", err)
	}
	_ = b.Logout()
	// Two ends, so two handled calls (N2: a count, not a flag).
	d.SessionEndHandled()
	if err := d.Grant(slotID, clone(u)); !errors.Is(err, DmSignedOut) {
		t.Fatalf("with one of two ends handled: %v", err)
	}
	d.SessionEndHandled()
	if err := d.Grant(slotID, clone(u)); err != nil || !b.Session() {
		t.Fatalf("after the end was handled: %v", err)
	}
}

// F3: a page call racing a session started for the DM lease never gets an
// answer from that session: it waits for the start and finds the gate shut.
func TestAPageCallRacingADmStartGetsNothing(t *testing.T) {
	b, d, _, slotID, u := enrolledDm(t)
	for round := 0; round < 5; round++ {
		_ = b.Logout()
		d.SessionEndHandled()
		stop := make(chan struct{})
		leaked := make(chan string, 1)
		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					for _, m := range []string{"Guilds", "Identity"} {
						if v, err := b.Dispatch(m, nil); err == nil {
							select {
							case leaked <- fmt.Sprintf("%s answered %v", m, v):
							default:
							}
						}
					}
				}
			}()
		}
		if err := d.Grant(slotID, clone(u)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		close(stop)
		wg.Wait()
		select {
		case s := <-leaked:
			t.Fatalf("round %d: %s", round, s)
		default:
		}
		if !b.Gated() {
			t.Fatal("not gated")
		}
	}
}
