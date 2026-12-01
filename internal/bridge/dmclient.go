package bridge

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/imgx"
	"github.com/ZahakJ/concord/internal/mediatok"
	"github.com/ZahakJ/concord/internal/store"
)

// The DM slice (DM-SLICE-2026-12-01 §2, §6): direct messages served to one
// outside reader, Jayb, through Concord's own DmService. Everything that
// decides what leaves is here, in Go; Java only carries it.
//
// Three things are checked on every data call, in this order: the owner's
// opt-in ("off"), an open session ("signed_out") and the DM lease ("locked").
// The lease is separate from the App Lock gate. It is granted only by a
// device secret the keystore's slot accepts (Grant), and ends at EndLease, at
// opt-out and at every end of the session. The gate does not matter to these
// calls, and nothing here opens it: Grant with no session opens the session
// behind a shut gate whenever App Lock applies.
//
// Every error a data call returns is a DmRefusal whose text is one of the
// DmKeys v1 reasons, so Java can pass it through as it is.

// DmRefusal is a refusal reason of DmKeys v1.
type DmRefusal string

func (r DmRefusal) Error() string { return string(r) }

// The refusal reasons this side gives. ("client" is Java's.)
const (
	DmOff       DmRefusal = "off"
	DmSignedOut DmRefusal = "signed_out"
	DmLocked    DmRefusal = "locked"
	DmLimit     DmRefusal = "limit"
	DmTooLong   DmRefusal = "too_long"
	DmWarn      DmRefusal = "warn"
	DmNotFound  DmRefusal = "not_found"
	DmKind      DmRefusal = "kind"
	DmChip      DmRefusal = "chip"
	DmError     DmRefusal = "error"
)

// The slice's bounds (DM-SLICE §2, §8 item 9).
const (
	DmReach         = 500       // the latest messages of a conversation a reader may see
	DmPageRows      = 50        // rows in one page, at most
	DmPageBytes     = 256 << 10 // one page's JSON, at most
	DmConversations = 200       // conversations listed, at most
	// DmMaxText is the longest text a reader may send, in characters.
	// Concord itself sets no limit on a message's words (domain.NewMessage
	// takes any non-empty text), so this one is the slice's own: a long
	// letter fits, a pasted file does not.
	DmMaxText = 4000
	// dmLineMax bounds "last" and "replyLine", in characters.
	dmLineMax = 120
	// dmLabelMax bounds a title, a sender's name and an attachment's label.
	dmLabelMax = 120
)

// dmIDRe is the shape of every id on the wire.
var dmIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// DmHooks are the slice's events. Each is called on the client's own event
// goroutine, in order, never with a bridge lock held, so a hook may call
// back into the core.
type DmHooks struct {
	// Changed: a dm or group conversation gained, changed or lost a message,
	// or its ticks or read mark moved. rev rises with every call. fresh: a new
	// message from someone else, not blocked, written now (not history).
	Changed func(conv string, rev int64, fresh bool)
	// Typing: someone else started (on) or stopped typing in conv.
	Typing func(conv string, on bool)
	// SessionStarted: "login", "device" or "dm".
	SessionStarted func(via string)
	// SessionEnded: "logout", "close", "unlinked" or "wipe".
	SessionEnded func(why string)
}

// DmPicture is a re-encoded picture: a baseline JPEG with no metadata.
type DmPicture struct {
	JPEG []byte
	W, H int
}

// DmClient serves the slice for a Bridge. Get it with Bridge.Dm.
type DmClient struct {
	b *Bridge
	// now is the clock the limits read; tests replace it.
	now func() time.Time

	mu    sync.Mutex
	optIn bool
	// leaseSvc is the session the lease was granted on (nil: no lease). A
	// lease never outlives its session: sessionEnded drops it, and a data
	// call checks it is still the open one.
	leaseSvc *appsvc.Service
	hooks    *DmHooks
	rev      int64
	// freshSeen remembers the message ids already announced as fresh, so a
	// re-emit (a reaction, an edit) is never a second alert.
	freshSeen map[string]bool
	freshRing []string

	// The limits (one client).
	sends, reads, marks, thumbs, images *dmLimiter
	typingAt                            map[string]time.Time // conv -> last "on" let through
	typingOn                            map[string]bool
	typingAll                           *dmLimiter // every typing signal, all conversations

	// endPending: a session ended and Java has not finished handling it
	// (DmSessionEndHandled). Grant opens no session meanwhile, so a hello
	// racing the sign-out cannot reopen what the owner just closed.
	endPending int

	// The event queue, run by one goroutine.
	evMu   sync.Mutex
	evCond *sync.Cond
	evQ    []dmEvent
	evBusy bool
}

// Dm is the bridge's DM client, made on first use.
func (b *Bridge) Dm() *DmClient {
	if d := b.dmc.Load(); d != nil {
		return d
	}
	d := newDmClient(b, time.Now)
	if !b.dmc.CompareAndSwap(nil, d) {
		return b.dmc.Load()
	}
	go d.runEvents()
	return d
}

func newDmClient(b *Bridge, now func() time.Time) *DmClient {
	d := &DmClient{
		b:         b,
		now:       now,
		freshSeen: map[string]bool{},
		sends:     newDmLimiter(30, time.Minute),
		reads:     newDmLimiter(20, time.Second),
		marks:     newDmLimiter(30, time.Minute),
		thumbs:    newDmLimiter(120, time.Minute),
		images:    newDmLimiter(30, time.Minute),
		typingAt:  map[string]time.Time{},
		typingOn:  map[string]bool{},
		typingAll: newDmLimiter(2, time.Second),
	}
	d.evCond = sync.NewCond(&d.evMu)
	return d
}

// dmTap runs fn on the DM client if one exists. For the service's event
// callbacks: no client, no work.
func (b *Bridge) dmTap(fn func(*DmClient)) {
	if d := b.dmc.Load(); d != nil {
		fn(d)
	}
}

// ---- The lease ----

// SetOptIn records the owner's "Direct messages in Jayb". Off ends the
// lease and refuses every call.
func (d *DmClient) SetOptIn(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.optIn = on
	if !on {
		d.leaseSvc = nil
	}
}

// OptIn reports the opt-in.
func (d *DmClient) OptIn() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.optIn
}

// Grant takes the lease with the device secret U, which it zeroes. With a
// session it checks U against the keystore's slot and changes nothing else.
// With none it opens the session through the slot, as the fingerprint unlock
// does, and leaves the App Lock gate shut whenever App Lock applies. It never
// opens the gate, and never touches the foreground or the App Lock timer.
// The error is the keystore's (identity.ErrDeviceSlotMismatch for a dead
// enrolment), not a refusal word: Java reads it as a DeviceSecret code.
func (d *DmClient) Grant(slotID, u []byte) error {
	defer zero(u)
	if !d.OptIn() {
		return DmOff
	}
	b := d.b
	b.mu.Lock()
	defer b.mu.Unlock()
	// Not a passphrase unlock: no enrolment may take it as one.
	b.enrolUntil = time.Time{}
	if b.svc != nil {
		if err := b.svc.VerifyDeviceSecret(slotID, u); err != nil {
			return err
		}
		d.grantLocked(b.svc)
		return nil
	}
	if b.linking {
		return errLinkInProgress
	}
	if d.endHandlePending() {
		return DmSignedOut
	}
	dataDir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	if appsvc.DeviceSlotID(dataDir) == nil {
		return identity.ErrNoDeviceSlot
	}
	if err := b.startLocked(appsvc.Config{DataDir: dataDir, DeviceSlotID: slotID, DeviceSecret: u}, "dm"); err != nil {
		return err
	}
	d.grantLocked(b.svc)
	return nil
}

// grantLocked takes the lease on svc, for a caller holding b.mu.
func (d *DmClient) grantLocked(svc *appsvc.Service) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.optIn { // an opt-out that landed meanwhile wins
		d.leaseSvc = svc
	}
}

func (d *DmClient) endHandlePending() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.endPending > 0
}

// SessionEndHandled is Java's word that it has finished with the last
// SessionEnded (its marks are written); Grant may open a session again.
func (d *DmClient) SessionEndHandled() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.endPending > 0 {
		d.endPending--
	}
}

// EndLease ends the lease.
func (d *DmClient) EndLease() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.leaseSvc = nil
}

// leased: opted in and the lease held.
func (d *DmClient) leased() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.optIn && d.leaseSvc != nil
}

// Lease reports whether the lease is held.
func (d *DmClient) Lease() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.leaseSvc != nil
}

// MaxText is the longest text Send takes, in characters.
func (d *DmClient) MaxText() int { return DmMaxText }

// sessionStarted and sessionEnded are the bridge's, with b.mu held.
func (d *DmClient) sessionStarted(via string) {
	d.emitKept(func(h *DmHooks) {
		if h.SessionStarted != nil {
			h.SessionStarted(via)
		}
	})
}

func (d *DmClient) sessionEnded(why string) {
	d.mu.Lock()
	d.leaseSvc = nil
	d.typingAt = map[string]time.Time{}
	d.typingOn = map[string]bool{}
	d.endPending++
	d.mu.Unlock()
	d.emitKept(func(h *DmHooks) {
		if h.SessionEnded != nil {
			h.SessionEnded(why)
		}
	})
}

// enter is every data call's check: opt-in, session, lease. It answers the
// session to use.
func (d *DmClient) enter() (*appsvc.Service, error) {
	d.mu.Lock()
	opt, lease := d.optIn, d.leaseSvc
	d.mu.Unlock()
	if !opt {
		return nil, DmOff
	}
	d.b.mu.Lock()
	svc := d.b.svc
	d.b.mu.Unlock()
	if svc == nil {
		return nil, DmSignedOut
	}
	if lease == nil || lease != svc {
		return nil, DmLocked
	}
	return svc, nil
}

// dmConversation checks conv names a dm or group conversation and answers
// its guild.
func dmConversation(svc dmChats, conv string) (string, error) {
	if !dmIDRe.MatchString(conv) {
		return "", DmNotFound
	}
	gid, direct, known := svc.DirectChatGuild(conv)
	switch {
	case !known:
		return "", DmNotFound
	case !direct:
		return "", DmKind
	}
	return gid, nil
}

// ---- Limits ----

// dmLimiter admits at most n calls in any window.
type dmLimiter struct {
	n   int
	win time.Duration
	at  []time.Time
}

func newDmLimiter(n int, win time.Duration) *dmLimiter {
	return &dmLimiter{n: n, win: win}
}

// allow records a call at now if fewer than n were admitted in the window
// before it.
func (l *dmLimiter) allow(now time.Time) bool {
	cut := now.Add(-l.win)
	k := 0
	for k < len(l.at) && !l.at[k].After(cut) {
		k++
	}
	l.at = l.at[k:]
	if len(l.at) >= l.n {
		return false
	}
	l.at = append(l.at, now)
	return true
}

func (d *DmClient) admit(l *dmLimiter) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !l.allow(d.now()) {
		return DmLimit
	}
	return nil
}

// ---- What the rows are made from ----

// dmChats tells a direct conversation's channel from any other.
type dmChats interface {
	DirectChatGuild(channelID string) (guildID string, direct, known bool)
}

// dmService is what the rows read from a session; *appsvc.Service has it,
// and tests give a fake.
type dmService interface {
	dmChats
	Fingerprint() string
	AccountFingerprintOf(cred []byte) string
	Messages(channelID string, limit int) ([]domain.Message, error)
	SenderBlocked(sender []byte) bool
	IsBlocked(fingerprint string) bool
	ProfileName(fingerprint string) string
	Receipts(channelID string) (map[string]appsvc.ReceiptView, error)
	GuildMemberAccounts(guildID string) ([]string, bool)
	PendingDMInvitees(guildID string) []string
}

// dmReach is the latest DmReach stored messages of a conversation, oldest
// first, blocked senders gone.
func dmReach(svc dmService, conv string) ([]domain.Message, error) {
	msgs, err := svc.Messages(conv, DmReach)
	if err != nil {
		return nil, DmError
	}
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		if !svc.SenderBlocked(m.Sender) {
			out = append(out, m)
		}
	}
	return out, nil
}

// DmRow is one message row (DmKeys v1).
type DmRow struct {
	ID          string         `json:"id"`
	Mine        bool           `json:"mine"`
	Sender      string         `json:"sender"`
	Text        string         `json:"text"`
	At          int64          `json:"at"`
	Expires     int64          `json:"expires"`
	State       string         `json:"state"`
	Edited      bool           `json:"edited"`
	Deleted     bool           `json:"deleted"`
	Expired     bool           `json:"expired"`
	Unverified  bool           `json:"unverified"`
	Dir         string         `json:"dir"`
	ReplyID     string         `json:"replyId"`
	ReplyLine   string         `json:"replyLine"`
	Reactions   []DmReaction   `json:"reactions"`
	Attachments []DmAttachment `json:"attachments"`
}

// DmReaction is one emoji and how many reacted with it.
type DmReaction struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
}

// DmAttachment is one attachment of a row. Index is the picture's index for
// Thumb and Image, -1 when it is not a picture served to a reader.
type DmAttachment struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Index int    `json:"index"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

// dmRowContext is what building a page's rows shares.
type dmRowContext struct {
	svc      dmService
	self     string
	group    bool
	receipts map[string]appsvc.ReceiptView
	byID     map[string]*domain.Message
	nowMs    int64
}

// dmRow builds one message row: the only place a row is made. ok is false
// for a stored row that is nobody's words (a system notice, a machine
// payload, a local line), which is not listed.
func (c *dmRowContext) dmRow(m domain.Message) (DmRow, bool) {
	if !dmWordsKind(m.Kind) || !dmIDRe.MatchString(m.ID) {
		return DmRow{}, false
	}
	fpr := c.svc.AccountFingerprintOf(m.Sender)
	mine := fpr != "" && fpr == c.self
	r := DmRow{
		ID:          m.ID,
		Mine:        mine,
		At:          m.Sent.UnixMilli(),
		Edited:      m.Edited,
		Deleted:     m.Deleted,
		Expired:     m.Expired,
		Unverified:  m.Unverified,
		Dir:         domain.ValidDir(m.Dir),
		Reactions:   []DmReaction{},
		Attachments: []DmAttachment{},
	}
	if exp := store.EphemeralExpiry(m.Content); exp > 0 {
		r.Expires = exp * 1000
		if r.Expires <= c.nowMs {
			r.Expired = true
		}
	}
	if c.group && !mine {
		r.Sender = dmSenderName(c.svc, fpr, m.Name)
	}
	if mine {
		r.State = "sent"
		if rv, ok := c.receipts[m.ID]; ok {
			switch {
			case rv.Read:
				r.State = "read"
			case rv.Delivered:
				r.State = "delivered"
			}
		}
	}
	if r.Deleted || r.Expired {
		// What it said is gone; so is what it carried.
		return r, true
	}
	r.Text, _ = appsvc.PlainText(m.Kind, m.Content, mine)
	if m.ReplyTo != "" && dmIDRe.MatchString(m.ReplyTo) {
		r.ReplyID = m.ReplyTo
		// Only from inside the reach: a reply never quotes what a page
		// could not show.
		if t := c.byID[m.ReplyTo]; t != nil && !t.Deleted && !t.Expired && dmWordsKind(t.Kind) {
			tf := c.svc.AccountFingerprintOf(t.Sender)
			if exp := store.EphemeralExpiry(t.Content); exp == 0 || exp*1000 > c.nowMs {
				tt, _ := appsvc.PlainText(t.Kind, t.Content, tf != "" && tf == c.self)
				first, _, _ := strings.Cut(tt, "\n")
				r.ReplyLine = dmLine(first, dmLineMax)
			}
		}
	}
	r.Reactions = dmReactions(c.svc, m.Reactions)
	r.Attachments = dmAttachments(m.Content)
	return r, true
}

// dmWordsKind: the kinds whose rows are somebody's words.
func dmWordsKind(kind string) bool {
	switch kind {
	case "", "guest", "call", "call-missed":
		return true
	}
	return false
}

// dmSenderName names a group member as the page does: their profile name,
// else the name they put on the message, else "Unknown".
func dmSenderName(svc dmService, fpr, claimed string) string {
	if n := dmLine(cleanName(svc.ProfileName(fpr)), dmLabelMax); n != "" {
		return n
	}
	if n := dmLine(cleanName(claimed), dmLabelMax); n != "" {
		return n
	}
	// Never a fingerprint: it identifies the account to whoever reads it.
	return "Unknown"
}

// dmReactions counts each emoji's reactors, blocked accounts left out; most
// first, then by emoji, so a page is the same each time.
func dmReactions(svc dmService, rs map[string][]string) []DmReaction {
	out := []DmReaction{}
	for emoji, fprs := range rs {
		n := 0
		for _, f := range fprs {
			if !svc.IsBlocked(f) {
				n++
			}
		}
		if n > 0 && emoji != "" && utf8.RuneCountInString(emoji) <= 32 {
			out = append(out, DmReaction{Emoji: emoji, Count: n})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Emoji < out[j].Emoji
	})
	return out
}

// dmPictures is a body's pictures in order; a picture's index is its
// position here.
func dmPictures(body string) []mediatok.Item {
	var out []mediatok.Item
	for _, it := range mediatok.Parse(body) {
		if it.Kind == mediatok.Photo {
			out = append(out, it)
		}
	}
	return out
}

// dmAttachments lists a body's attachments. A picture marked as a spoiler is
// not served (index -1): Concord covers it until it is tapped, and a reader
// outside cannot be trusted to.
func dmAttachments(body string) []DmAttachment {
	out := []DmAttachment{}
	pic := 0
	for _, it := range mediatok.Parse(body) {
		a := DmAttachment{Index: -1}
		switch {
		case it.Kind == mediatok.Photo:
			a.Kind, a.W, a.H = "image", it.W, it.H
			a.Label = it.Desc
			if a.Label == "" {
				a.Label = it.Name
			}
			if it.Flags&mediatok.FlagSpoiler != 0 {
				a.Label = "Spoiler"
			} else {
				a.Index = pic
			}
			pic++
		case it.Kind == mediatok.Video:
			a.Kind, a.Label = "video", it.Name
		case strings.HasPrefix(it.Mime, "audio/"):
			a.Kind, a.Label = "audio", it.Name
		default:
			a.Kind, a.Label = "file", it.Name
		}
		a.Label = dmLine(a.Label, dmLabelMax)
		out = append(out, a)
	}
	return out
}

// dmLine is s on one line without bidi controls, at most n characters.
func dmLine(s string, n int) string {
	s = strings.Join(strings.Fields(stripBidi(s)), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// stripBidi drops the bidi embedding, override and isolate controls, which
// reach past their own words (NotificationText's BIDI).
func stripBidi(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
}

// ---- Conversations ----

// DmConversation is one conversation row (DmKeys v1).
type DmConversation struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Last   string `json:"last"`
	LastAt int64  `json:"lastAt"`
	Unread int    `json:"unread"`
	Pinned bool   `json:"pinned"`
	Quiet  bool   `json:"quiet"`
	Timer  bool   `json:"timer"`
}

// ConversationsJSON is the conversation rows as a JSON array.
func (d *DmClient) ConversationsJSON() (string, error) {
	svc, err := d.enter()
	if err != nil {
		return "", err
	}
	if err := d.admit(d.reads); err != nil {
		return "", err
	}
	var dms []domain.Guild
	for _, g := range svc.Guilds() {
		if g.Kind == "dm" {
			dms = append(dms, g)
		}
	}
	vc := newViewContext(svc, dms)
	views := make([]GuildView, 0, len(dms))
	for _, g := range dms {
		views = append(views, vc.guildView(g))
	}
	prefs, err := svc.ChatPrefs()
	if err != nil {
		return "", DmError
	}
	marks, err := svc.ReadState()
	if err != nil {
		return "", DmError
	}
	now := d.now()
	last := func(ch string) dmLast { return dmLastSaid(svc, ch, now) }
	return dmJSON(dmConversationRows(views, prefs, marks, svc.UnreadCounts, last))
}

// dmLast is what a conversation row says of its newest message.
type dmLast struct {
	text string
	at   int64 // unix ms; 0: nothing to show
	// blockedOnly: the newest messages looked at were all from blocked
	// senders, so the conversation's own activity time would tell of them.
	blockedOnly bool
}

// dmLastLook is how many of the newest messages a conversation row looks
// through for its line.
const dmLastLook = 50

// dmLastSaid is the newest message a page would show with words: by the same
// filters as dmRow (a blocked sender, a deleted or expired message, a
// notice that is nobody's words are passed over), worded as the DM list
// words it.
func dmLastSaid(svc dmService, ch string, now time.Time) dmLast {
	msgs, err := svc.Messages(ch, dmLastLook)
	if err != nil {
		return dmLast{}
	}
	self := svc.Fingerprint()
	sawBlocked := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if svc.SenderBlocked(m.Sender) {
			sawBlocked = true
			continue
		}
		if !dmWordsKind(m.Kind) || m.Deleted || m.Expired {
			continue
		}
		if exp := store.EphemeralExpiry(m.Content); exp > 0 && exp*1000 <= now.UnixMilli() {
			continue
		}
		fpr := svc.AccountFingerprintOf(m.Sender)
		text, you := appsvc.PreviewLine(m.Kind, m.Content, fpr != "" && fpr == self)
		if you && text != "" {
			text = "You: " + text
		}
		return dmLast{text: text, at: m.Sent.UnixMilli()}
	}
	return dmLast{blockedOnly: sawBlocked}
}

// dmConversationRows makes the conversation rows from the guild views, in
// the DM list's order: pinned first in their pinned order, then the rest,
// most recent first, archived ones after them.
func dmConversationRows(views []GuildView, prefs map[string]store.ChatPref, marks map[string]int64,
	unread func(map[string]int64) (map[string]int, error), lastOf func(ch string) dmLast) []DmConversation {
	type ranked struct {
		row      DmConversation
		pinKey   float64
		archived bool
	}
	var list []ranked
	since := map[string]int64{}
	for _, v := range views {
		if v.Kind != "dm" || v.DMNotes || v.DMNotesCopy || len(v.Channels) == 0 {
			continue
		}
		ch := v.Channels[0].ID
		if !dmIDRe.MatchString(ch) {
			continue
		}
		kind := "group"
		if v.DMPeer != "" {
			kind = "dm"
		}
		// Not the view's DMPreview: that is the newest stored message,
		// a blocked sender's included.
		l := lastOf(ch)
		last, at := l.text, l.at
		if at == 0 && !l.blockedOnly && v.LastActivity > 0 {
			at = v.LastActivity / int64(time.Millisecond)
		}
		p := prefs[ch]
		list = append(list, ranked{
			row: DmConversation{
				ID: ch, Kind: kind, Title: dmLine(v.Name, dmLabelMax), Last: dmLine(last, dmLineMax),
				LastAt: at, Pinned: p.Pinned, Timer: p.Timer > 0,
			},
			pinKey: p.PinKey, archived: p.Archived && !p.Pinned,
		})
		since[ch] = marks[ch] * int64(time.Millisecond)
	}
	if counts, err := unread(since); err == nil {
		for i := range list {
			list[i].row.Unread = counts[list[i].row.ID]
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.row.Pinned != b.row.Pinned {
			return a.row.Pinned
		}
		if a.row.Pinned && a.pinKey != b.pinKey {
			return a.pinKey < b.pinKey
		}
		if a.archived != b.archived {
			return !a.archived
		}
		if a.row.LastAt != b.row.LastAt {
			return a.row.LastAt > b.row.LastAt
		}
		return a.row.ID < b.row.ID
	})
	out := make([]DmConversation, 0, min(len(list), DmConversations))
	for _, r := range list {
		if len(out) == DmConversations {
			break
		}
		out = append(out, r.row)
	}
	return out
}

// ---- Pages ----

// DmPage is one page: rows oldest first, and the before to pass for the
// older page ("" at the reach or the start).
type DmPage struct {
	Rows []DmRow `json:"rows"`
	Next string  `json:"next"`
}

// PageJSON is the page of conv before the message before ("" the newest),
// limit rows at most (DmPageRows), as JSON.
func (d *DmClient) PageJSON(conv, before string, limit int) (string, error) {
	svc, err := d.enter()
	if err != nil {
		return "", err
	}
	if err := d.admit(d.reads); err != nil {
		return "", err
	}
	gid, err := dmConversation(svc, conv)
	if err != nil {
		return "", err
	}
	p, err := dmPageOf(svc, conv, gid, before, limit, d.now())
	if err != nil {
		return "", err
	}
	return dmJSON(p)
}

// dmPageOf builds a page from the reach.
func dmPageOf(svc dmService, conv, gid, before string, limit int, now time.Time) (DmPage, error) {
	if before != "" && !dmIDRe.MatchString(before) {
		return DmPage{}, DmNotFound
	}
	if limit <= 0 || limit > DmPageRows {
		limit = DmPageRows
	}
	reach, err := dmReach(svc, conv)
	if err != nil {
		return DmPage{}, err
	}
	c := &dmRowContext{
		svc:   svc,
		self:  svc.Fingerprint(),
		group: dmIsGroup(svc, gid),
		byID:  make(map[string]*domain.Message, len(reach)),
		nowMs: now.UnixMilli(),
	}
	for i := range reach {
		c.byID[reach[i].ID] = &reach[i]
	}
	if rc, err := svc.Receipts(conv); err == nil {
		c.receipts = rc
	}
	rows := make([]DmRow, 0, len(reach))
	for _, m := range reach {
		if r, ok := c.dmRow(m); ok {
			rows = append(rows, r)
		}
	}
	end := len(rows)
	if before != "" {
		end = -1
		for i, r := range rows {
			if r.ID == before {
				end = i
				break
			}
		}
		if end < 0 {
			return DmPage{}, DmNotFound
		}
	}
	start := max(0, end-limit)
	page, cut := dmFit(rows[start:end], DmPageBytes)
	start += cut
	p := DmPage{Rows: page}
	if start > 0 {
		p.Next = rows[start].ID
	}
	if p.Rows == nil {
		p.Rows = []DmRow{}
	}
	return p, nil
}

// dmIsGroup: a group DM rather than a 1:1, whose rows carry no sender name.
// Counted as guildView counts: the other members, joined or invited.
func dmIsGroup(svc dmService, gid string) bool {
	self := svc.Fingerprint()
	others := map[string]bool{}
	if accts, ok := svc.GuildMemberAccounts(gid); ok {
		for _, f := range accts {
			if f != self {
				others[f] = true
			}
		}
	}
	for _, f := range svc.PendingDMInvitees(gid) {
		others[f] = true
	}
	return len(others) != 1
}

// dmFit drops the oldest rows until the page's JSON is within limit bytes,
// and cuts the text of a lone row larger than that. cut is how many rows were
// dropped from the front.
func dmFit(rows []DmRow, limit int) ([]DmRow, int) {
	size := func(rs []DmRow) int {
		b, _ := json.Marshal(DmPage{Rows: rs, Next: strings.Repeat("x", 64)})
		return len(b)
	}
	cut := 0
	for len(rows) > 1 && size(rows) > limit {
		rows, cut = rows[1:], cut+1
	}
	if len(rows) == 1 && size(rows) > limit {
		r := rows[0]
		t := []byte(r.Text)
		for size([]DmRow{r}) > limit && len(t) > 0 {
			// JSON may write one byte as six; cut by the excess, at least
			// a quarter, on a rune boundary, and look again.
			n := len(t) - max(size([]DmRow{r})-limit, len(t)/4)
			n = max(n, 0)
			for n > 0 && !utf8.RuneStart(t[n]) {
				n--
			}
			t = t[:n]
			r.Text = string(t) + "…"
		}
		rows = []DmRow{r}
	}
	return rows, cut
}

// ---- Sending ----

// DmSent is what a send answers.
type DmSent struct {
	Queued bool   `json:"queued"`
	ID     string `json:"id"`
}

// SendJSON sends text into conv under the client's sendID (a retry with the
// same one sends nothing more and answers the same id). It returns once the
// message is handed to the network, never waiting on a peer.
func (d *DmClient) SendJSON(conv, text, replyTo, dir, sendID string) (string, error) {
	svc, err := d.enter()
	if err != nil {
		return "", err
	}
	if err := d.admit(d.sends); err != nil {
		return "", err
	}
	gid, err := dmConversation(svc, conv)
	if err != nil {
		return "", err
	}
	if err := dmSendable(text, sendID); err != nil {
		return "", err
	}
	if replyTo != "" {
		if err := dmInReach(svc, conv, replyTo); err != nil {
			return "", err
		}
	}
	if dmWarn(svc, gid, d.now()) {
		return "", DmWarn
	}
	m, err := svc.SendMessageOnce(conv, text, replyTo, domain.ValidDir(dir), sendID)
	if err != nil {
		return "", DmError
	}
	return dmJSON(DmSent{Queued: true, ID: m.ID})
}

// dmSendable checks a send's text and send id.
func dmSendable(text, sendID string) error {
	if !dmIDRe.MatchString(sendID) {
		return DmError
	}
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return DmError
	}
	if utf8.RuneCountInString(text) > DmMaxText {
		return DmTooLong
	}
	return nil
}

// dmInReach checks id is a message inside conv's reach.
func dmInReach(svc dmService, conv, id string) error {
	if !dmIDRe.MatchString(id) {
		return DmNotFound
	}
	reach, err := dmReach(svc, conv)
	if err != nil {
		return err
	}
	for _, m := range reach {
		if m.ID == id {
			return nil
		}
	}
	return DmNotFound
}

// dmWarnService is what deciding "warn" reads.
type dmWarnService interface {
	Fingerprint() string
	EvictedFrom(guildID string) string
	OutOfSync(guildID string) bool
	CannotRepairHere(guildID string) bool
	SeatFlags(guildID string) []appsvc.SeatFlag
	StrangerInDM(guildID string) bool
	MutedUntil(guildID, fpr string) int64
	GuildMemberAccounts(guildID string) ([]string, bool)
	PendingDMInvitees(guildID string) []string
	IsBlocked(fingerprint string) bool
	NewDeviceSinceVerified(fpr string) bool
}

// dmWarn reports whether Concord's page would put something in front of a
// send into this conversation that a reader outside cannot show. The page
// asks nothing at the moment of sending, so this is every state in which the
// conversation itself carries a warning or has no composer:
//
//   - a key in a 1:1 that belongs to neither person (the "keychange" line,
//     app/devicewatch.go);
//   - a member's leaf under a credential that is not theirs (the seat banner,
//     app/seatcheck.go);
//   - a verified contact with a device added since they were verified (the
//     mark on the verified badge, devicewatch.go NewDeviceSinceVerified);
//   - out of sync or beyond repair (the sync banner): a send would not reach;
//   - removed or banned, or muted (no composer, Composer.svelte lockedNote);
//   - a blocked member.
func dmWarn(svc dmWarnService, gid string, now time.Time) bool {
	if svc.EvictedFrom(gid) != "" || svc.OutOfSync(gid) || svc.CannotRepairHere(gid) {
		return true
	}
	if len(svc.SeatFlags(gid)) > 0 || svc.StrangerInDM(gid) {
		return true
	}
	self := svc.Fingerprint()
	if svc.MutedUntil(gid, self) > now.Unix() {
		return true
	}
	accts, _ := svc.GuildMemberAccounts(gid)
	for _, f := range append(accts, svc.PendingDMInvitees(gid)...) {
		if f == self || f == "" {
			continue
		}
		if svc.IsBlocked(f) || svc.NewDeviceSinceVerified(f) {
			return true
		}
	}
	return false
}

// ---- Read marks and typing ----

// MarkRead marks conv read through atMs, as the page's MarkRead does.
func (d *DmClient) MarkRead(conv string, atMs int64) error {
	svc, err := d.enter()
	if err != nil {
		return err
	}
	if err := d.admit(d.marks); err != nil {
		return err
	}
	if _, err := dmConversation(svc, conv); err != nil {
		return err
	}
	if atMs <= 0 {
		return DmError
	}
	if _, err := svc.MarkRead(conv, atMs); err != nil {
		return DmError
	}
	return nil
}

// Typing sends our typing signal in conv (on), or ends it (off, only after
// an on). One on per 3 s per conversation reaches the peer.
func (d *DmClient) Typing(conv string, on bool) error {
	svc, err := d.enter()
	if err != nil {
		return err
	}
	if _, err := dmConversation(svc, conv); err != nil {
		return err
	}
	if err := d.admitTyping(conv, on); err != nil {
		return err
	}
	if on {
		err = svc.SendTypingShown(conv)
	} else {
		err = svc.StopTypingShown(conv)
	}
	if err != nil {
		return DmError
	}
	return nil
}

const dmTypingEvery = 3 * time.Second

func (d *DmClient) admitTyping(conv string, on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if !on {
		if !d.typingOn[conv] || !d.typingAll.allow(now) {
			return DmLimit
		}
		delete(d.typingOn, conv)
		return nil
	}
	if last, ok := d.typingAt[conv]; ok && now.Sub(last) < dmTypingEvery {
		return DmLimit
	}
	if len(d.typingAt) >= 256 { // forget the stale ones
		for c, t := range d.typingAt {
			if now.Sub(t) >= dmTypingEvery {
				delete(d.typingAt, c)
			}
		}
		if len(d.typingAt) >= 256 {
			return DmLimit
		}
	}
	if !d.typingAll.allow(now) { // at most 2 a second, all conversations
		return DmLimit
	}
	d.typingAt[conv] = now
	d.typingOn[conv] = true
	return nil
}

// ---- Pictures ----

// Thumb is picture index of message msg in conv as a thumb.
func (d *DmClient) Thumb(conv, msg string, index int) (DmPicture, error) {
	return d.picture(conv, msg, index, d.thumbs, imgx.Thumb)
}

// Image is picture index of message msg in conv at full size.
func (d *DmClient) Image(conv, msg string, index int) (DmPicture, error) {
	return d.picture(conv, msg, index, d.images, imgx.Full)
}

func (d *DmClient) picture(conv, msg string, index int, lim *dmLimiter, enc func([]byte) (imgx.Picture, error)) (DmPicture, error) {
	svc, err := d.enter()
	if err != nil {
		return DmPicture{}, err
	}
	if err := d.admit(lim); err != nil {
		return DmPicture{}, err
	}
	if _, err := dmConversation(svc, conv); err != nil {
		return DmPicture{}, err
	}
	it, err := dmPictureItem(svc, conv, msg, index, d.now())
	if err != nil {
		return DmPicture{}, err
	}
	// The same fetch as the page's FetchAttachment: the store, else the
	// guild's connected members. No other way to the bytes.
	src, err := svc.AttachmentBytes(conv, it.BlobID, it.Keys, it.Subtype)
	if err != nil {
		return DmPicture{}, DmChip
	}
	return dmEncode(src, enc)
}

// dmEncode re-encodes src and drops it.
func dmEncode(src []byte, enc func([]byte) (imgx.Picture, error)) (DmPicture, error) {
	p, err := enc(src)
	zero(src)
	switch {
	case errors.Is(err, imgx.ErrBusy):
		return DmPicture{}, DmLimit
	case err != nil:
		return DmPicture{}, DmChip
	}
	return DmPicture{JPEG: p.JPEG, W: p.W, H: p.H}, nil
}

// dmPictureItem finds picture index of msg, inside the reach.
func dmPictureItem(svc dmService, conv, msg string, index int, now time.Time) (mediatok.Item, error) {
	if !dmIDRe.MatchString(msg) || index < 0 {
		return mediatok.Item{}, DmNotFound
	}
	reach, err := dmReach(svc, conv)
	if err != nil {
		return mediatok.Item{}, err
	}
	for _, m := range reach {
		if m.ID != msg {
			continue
		}
		if m.Deleted || m.Expired || !dmWordsKind(m.Kind) {
			return mediatok.Item{}, DmNotFound
		}
		if exp := store.EphemeralExpiry(m.Content); exp > 0 && exp*1000 <= now.UnixMilli() {
			return mediatok.Item{}, DmNotFound
		}
		pics := dmPictures(m.Content)
		if index >= len(pics) {
			return mediatok.Item{}, DmNotFound
		}
		if pics[index].Flags&mediatok.FlagSpoiler != 0 {
			return mediatok.Item{}, DmChip
		}
		return pics[index], nil
	}
	return mediatok.Item{}, DmNotFound
}

// ---- Events ----

// SetHooks registers the slice's events (nil: none).
func (d *DmClient) SetHooks(h *DmHooks) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hooks = h
}

// dmEvent is one queued event. kept: a session event, never dropped.
type dmEvent struct {
	fn   func()
	kept bool
}

// emit queues an event that may be dropped (Changed, Typing).
func (d *DmClient) emit(fn func(*DmHooks)) { d.queue(fn, false) }

// emitKept queues an event that is never dropped (SessionStarted,
// SessionEnded): Java must not miss a session's end.
func (d *DmClient) emitKept(fn func(*DmHooks)) { d.queue(fn, true) }

// dmQueueMax bounds the droppable events waiting.
const dmQueueMax = 1024

// queue adds an event for the hooks registered when it runs.
func (d *DmClient) queue(fn func(*DmHooks), kept bool) {
	d.evMu.Lock()
	defer d.evMu.Unlock()
	// A reader that stopped reading must not grow the core: past dmQueueMax
	// waiting events the oldest droppable one goes. Session events are kept;
	// there are at most a few per sign-in.
	if len(d.evQ) >= dmQueueMax {
		for i, e := range d.evQ {
			if !e.kept {
				d.evQ = append(d.evQ[:i], d.evQ[i+1:]...)
				break
			}
		}
	}
	d.evQ = append(d.evQ, dmEvent{kept: kept, fn: func() {
		d.mu.Lock()
		h := d.hooks
		d.mu.Unlock()
		if h != nil {
			fn(h)
		}
	}})
	d.evCond.Broadcast()
}

func (d *DmClient) runEvents() {
	d.evMu.Lock()
	for {
		for len(d.evQ) == 0 {
			d.evCond.Wait()
		}
		fn := d.evQ[0].fn
		d.evQ = d.evQ[1:]
		d.evBusy = true
		d.evMu.Unlock()
		fn()
		d.evMu.Lock()
		d.evBusy = false
		d.evCond.Broadcast()
	}
}

// drainEvents waits until every queued event has run (tests).
func (d *DmClient) drainEvents() {
	d.evMu.Lock()
	defer d.evMu.Unlock()
	for len(d.evQ) > 0 || d.evBusy {
		d.evCond.Wait()
	}
}

// changed queues a Changed for conv, while the opt-in is on.
func (d *DmClient) changed(conv string, fresh bool) {
	d.mu.Lock()
	// Only to a reader holding the lease: an event says which conversation
	// moved, and when.
	if !d.optIn || d.leaseSvc == nil {
		d.mu.Unlock()
		return
	}
	d.rev++
	rev := d.rev
	d.mu.Unlock()
	d.emit(func(h *DmHooks) {
		if h.Changed != nil {
			h.Changed(conv, rev, fresh)
		}
	})
}

// dmTapService is what the taps read.
type dmTapService interface {
	dmChats
	Fingerprint() string
	AccountFingerprintOf(cred []byte) string
}

// tapMessage is every message the service emits that passed the block
// check.
func (d *DmClient) tapMessage(svc dmTapService, m domain.Message) {
	// Opted out, nothing is announced, and nothing is remembered as told.
	if !dmIDRe.MatchString(m.ChannelID) || !d.leased() {
		return
	}
	if _, direct, _ := svc.DirectChatGuild(m.ChannelID); !direct {
		return
	}
	fresh := false
	if !m.Backfill && m.Kind == "" && !m.Edited && !m.Deleted && !m.Expired &&
		svc.AccountFingerprintOf(m.Sender) != svc.Fingerprint() {
		fresh = d.firstSight(m.ID)
	}
	d.changed(m.ChannelID, fresh)
}

// firstSight reports whether id is being announced as fresh for the first
// time.
func (d *DmClient) firstSight(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.freshSeen[id] {
		return false
	}
	d.freshSeen[id] = true
	d.freshRing = append(d.freshRing, id)
	if len(d.freshRing) > 1024 {
		delete(d.freshSeen, d.freshRing[0])
		d.freshRing = d.freshRing[1:]
	}
	return true
}

// tapChanged is a receipt, read mark or hide in a channel.
func (d *DmClient) tapChanged(svc dmTapService, channelID string) {
	if !dmIDRe.MatchString(channelID) {
		return
	}
	if _, direct, _ := svc.DirectChatGuild(channelID); direct {
		d.changed(channelID, false)
	}
}

// tapTyping is someone typing in a channel (blocked accounts already gone).
func (d *DmClient) tapTyping(svc dmTapService, from, channelID string, stop bool) {
	if from == svc.Fingerprint() || !dmIDRe.MatchString(channelID) || !d.leased() {
		return
	}
	if _, direct, _ := svc.DirectChatGuild(channelID); !direct {
		return
	}
	d.emit(func(h *DmHooks) {
		if h.Typing != nil {
			h.Typing(channelID, !stop)
		}
	})
}

func dmJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", DmError
	}
	return string(b), nil
}
