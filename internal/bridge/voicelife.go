package bridge

import (
	"errors"
	"slices"
	"sync"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// How long a call outlives the UI that started it.
//
// A dropped /events stream is not proof of anything on its own: an EventSource
// redials by itself, and a laptop that sleeps for a moment or a Wi-Fi handover
// both look exactly like a closed tab for a second or two. The grace is what
// separates those from the real thing. Ten seconds is three heartbeats — long
// enough that a reconnect lands inside it, short enough that nobody sits
// talking to a tile whose owner left.
// A var, not a const, only so the tests can run in milliseconds instead of
// waiting out three heartbeats each.
var voiceOwnerGrace = 10 * time.Second

// How long a page holding a call may go without a VoiceBeat before the node
// leaves the call it holds (with the last grace below, fifteen seconds: five
// beats of a page that beats every three). The page beats from a dedicated
// worker's timer (lib/voiceseat.js), which a browser does not throttle the
// way it does a hidden page's own timers — Chrome slows those to once a
// minute after five minutes hidden unless the page has a live peer
// connection, and somebody alone in a voice room has none. So only a page
// that is frozen (a mobile browser in the background, a discarded tab) or
// dead goes this quiet. A var for the tests, like the grace.
var voiceBeatTimeout = 11 * time.Second

// voiceBeatConfirm is the last beat's grace once the deadline has passed. If
// it was this process that stopped (a hung or suspended core), the page's
// beats were waiting on it and land as it wakes; only a page still silent
// after that loses its call. Deadline and grace together are fifteen seconds.
var voiceBeatConfirm = 4 * time.Second

// Why any of this exists.
//
// JoinVoice starts a goroutine that announces "I am in this call" on a gossip
// topic every three seconds, and the only thing that ever stopped it was
// LeaveVoice. So a browser tab closed mid-call left the node announcing a
// participant who no longer existed, for the life of the process: the survivors
// held a media connection to nobody, the roster never emptied, and the ghost
// was still on the stage minutes later. The tab's own goodbye is worth sending
// (lib/api.js does), but it is the one signal that cannot be relied on — it
// never fires when a process is killed, when a laptop lid closes on a dying
// battery, or when the browser is force-quit.
//
// The node already knows something better. Each attached UI names itself in the
// /events query string, and that stream's lifetime IS that UI's lifetime — it
// is exactly the fact the background-pacing vote is built on (visibility.go).
// So a call gets an owner: the client that asked for it. When that client's
// stream ends and does not come back inside the grace, the call it started ends
// with it.
//
// The stream is not enough on its own. A frozen page — a mobile browser in the
// background, a page whose connection something in between keeps up — can
// hold its /events stream open with nothing live behind it, and the node sat
// in the call for it indefinitely: the caller saw "Live · Join" for a call
// nobody was in, and every other page of the account took the room for one of
// its own and stayed quiet instead of ringing. So a page holding a call also
// beats (VoiceBeat), and one that stops beating loses the call as if it had
// closed. A page being closed says so at once (lib/api.js leaveVoiceOnUnload).
//
// Deliberately keyed on a client that NAMED itself. A caller with no client id
// — the gomobile shell calling JoinVoice through the Go API, a test — owns
// nothing and is never hung up on, which keeps every path that worked before
// working exactly as it did.

type voiceOwners struct {
	mu sync.Mutex
	// channelID -> the one client holding the room's seat: the page whose
	// mesh carries the call's media.
	//
	// One holder, not a set. One node is one participant, and the far side
	// keeps one media connection for it, so two pages of the same node in the
	// same room took that connection from each other every few seconds: the
	// call's audio went to whichever page had answered last, often one nobody
	// was looking at. A second page that wants the call takes the seat
	// (JoinVoiceFor with take), and the page it was taken from is told so on
	// the "voice-seat" event and stands down without leaving the room.
	rooms map[string]string
	// clientID -> the timer that will end its rooms, armed when its stream
	// dropped and disarmed if it comes back.
	pending map[string]*time.Timer
	// clientID -> the timer that ends its rooms when its page stops beating.
	// See VoiceBeat.
	silent map[string]*time.Timer
	// clientID -> when it last beat (or joined): what an eviction that had to
	// wait for the core checks, so a beat that landed meanwhile still counts.
	beat map[string]time.Time
	// claim serialises every change of seat against the room itself — a join's
	// check-then-take, a leave, an eviction, the beat's tidying — so two pages
	// answering the same ring at once cannot both be let in, and a call taken
	// here is not left from under the page that just took it.
	claim sync.Mutex
	// channelID -> node -> what was last heard of it there (voiceseen.go).
	seen map[string]map[string]*seenPeer
	// channelID -> one of this account's devices has been in that call.
	ours map[string]bool
	// channelID -> the client peeking at that room (PeekVoice): where the
	// peek's signals from the room go. "" for a shell with one page.
	peeks map[string]string
}

// VoiceSeats is the "voice-seat" event: which client holds each room this
// node is in, and which rooms were just taken from a page that stopped
// answering (Lost), as opposed to left on purpose.
type VoiceSeats struct {
	Seats map[string]string `json:"seats"`
	Lost  []string          `json:"lost,omitempty"`
}

// errClientIDTooLong refuses a page id longer than any real one. Such an id
// used to be treated as no id at all, which is the phone shell's way of
// joining: the call was then held by nobody and could not be timed out.
var errClientIDTooLong = errors.New("client id too long")

// CodeHeldElsewhere: another live page of this node holds the room's seat.
// Nothing was joined; JoinVoice again with take to move the call here.
const CodeHeldElsewhere = "held-elsewhere"

// CodeCallGone: asked to take a call that is no longer up on this node (the
// card offering it was stale). Nothing was joined — taking it would have
// placed a new call instead.
const CodeCallGone = "call-gone"

// noteVoiceOwner records which client asked for a call. An empty id clears any
// previous owner rather than leaving a stale one: the room is now held by
// somebody who cannot be tracked, and hanging up on a client that has gone
// while a different, live one is in the room would be far worse than leaving a
// ghost.
func (b *Bridge) noteVoiceOwner(channelID, clientID string) {
	if channelID == "" {
		return
	}
	v := b.voice()
	v.mu.Lock()
	if clientID == "" || len(clientID) > maxClientIDLen {
		delete(v.rooms, channelID)
		v.mu.Unlock()
		b.emitVoiceSeats(nil)
		return
	}
	v.rooms[channelID] = clientID
	v.beat[clientID] = time.Now()
	// This client is demonstrably alive — it just made a call. Anything armed
	// against it is stale.
	if t, ok := v.pending[clientID]; ok {
		t.Stop()
		delete(v.pending, clientID)
	}
	v.mu.Unlock()
	b.armSilence(clientID)
	b.emitVoiceSeats(nil)
}

// forgetVoiceOwner drops the ownership record for a room we have left.
func (b *Bridge) forgetVoiceOwner(channelID string) {
	v := b.voice()
	v.mu.Lock()
	_, had := v.rooms[channelID]
	delete(v.rooms, channelID)
	v.mu.Unlock()
	if had {
		b.emitVoiceSeats(nil)
	}
}

// seatHolder is the client holding a room's seat, or "".
func (b *Bridge) seatHolder(channelID string) string {
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.rooms[channelID]
}

// clientLive reports whether a client's /events stream is attached. A holder
// that has stopped beating is not asked about: armSilence has already taken
// its seat away.
func (b *Bridge) clientLive(clientID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.clientStreams[clientID] > 0
}

// voiceClientGone arms the grace timer for a client whose /events stream ended.
func (b *Bridge) voiceClientGone(clientID string) {
	if clientID == "" {
		return
	}
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.ownsAnyLocked(clientID) {
		return // not in a call: nothing to wind down
	}
	if t, ok := v.pending[clientID]; ok {
		t.Stop()
	}
	v.pending[clientID] = time.AfterFunc(voiceOwnerGrace, func() {
		b.endVoiceFor(clientID, 0)
	})
}

// voiceClientBack disarms the grace timer: the stream came back.
func (b *Bridge) voiceClientBack(clientID string) {
	if clientID == "" {
		return
	}
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	if t, ok := v.pending[clientID]; ok {
		t.Stop()
		delete(v.pending, clientID)
	}
}

// endVoiceFor leaves every call the departed client was holding: its stream
// ended and stayed gone (quiet 0), or it has not beaten for quiet.
//
// The core may be what kept it waiting: the service sits behind b.mu, which
// a slow operation can hold for longer than the whole deadline. So the
// client is judged after the service is in hand, not before — a stream that
// came back or a beat that landed meanwhile keeps the call.
func (b *Bridge) endVoiceFor(clientID string, quiet time.Duration) {
	v := b.voice()
	v.claim.Lock()
	defer v.claim.Unlock()
	svc, svcErr := b.service()
	live := b.clientLive(clientID)
	v.mu.Lock()
	if (quiet > 0 && time.Since(v.beat[clientID]) < quiet) || (quiet == 0 && live) {
		v.mu.Unlock()
		return
	}
	if t, ok := v.pending[clientID]; ok {
		t.Stop()
		delete(v.pending, clientID)
	}
	if t, ok := v.silent[clientID]; ok {
		t.Stop()
		delete(v.silent, clientID)
	}
	delete(v.beat, clientID)
	var rooms []string
	for ch, holder := range v.rooms {
		if holder == clientID {
			delete(v.rooms, ch)
			rooms = append(rooms, ch)
		}
	}
	v.mu.Unlock()
	if len(rooms) == 0 {
		return
	}
	if svcErr == nil {
		for _, ch := range rooms {
			// LeaveVoice cancels the heartbeat goroutine AND announces the
			// departure, so the room hears about it on the same beat it would
			// have heard another "join". The page that held the call went
			// away, which is what "unload" says — the same as its own goodbye
			// would have.
			_ = svc.LeaveVoiceBecause(ch, appsvc.LeaveReasonUnload)
		}
	}
	b.emitVoiceSeats(rooms)
}

// clearVoiceSeats forgets every seat and stops every timer: the session they
// belong to has ended (sessionEnded, b.mu held — this takes only v.mu). A
// later session's calls start from nothing, and no timer from this one is left
// to leave a room in the next.
func (b *Bridge) clearVoiceSeats() {
	v := b.voice()
	v.mu.Lock()
	had := len(v.rooms) > 0
	for _, t := range v.pending {
		t.Stop()
	}
	for _, t := range v.silent {
		t.Stop()
	}
	clear(v.rooms)
	clear(v.pending)
	clear(v.silent)
	clear(v.beat)
	v.mu.Unlock()
	if had {
		b.emitVoiceSeats(nil)
	}
}

// pruneSeats drops the seats of rooms the node is no longer in, however it
// left them, so a stale seat cannot be kept alive by its page's beats or
// offered to another page to "take". The caller holds v.claim. Without a
// session nothing is pruned here: clearVoiceSeats saw to that when it ended.
func (b *Bridge) pruneSeats() {
	svc, err := b.service()
	if err != nil {
		return
	}
	joined := svc.VoiceRoomIDs()
	v := b.voice()
	v.mu.Lock()
	pruned := false
	for ch := range v.rooms {
		if !slices.Contains(joined, ch) {
			delete(v.rooms, ch)
			pruned = true
		}
	}
	v.mu.Unlock()
	if pruned {
		b.emitVoiceSeats(nil)
	}
}

func (v *voiceOwners) ownsAnyLocked(clientID string) bool {
	for _, holder := range v.rooms {
		if holder == clientID {
			return true
		}
	}
	return false
}

// voice lazily builds the ownership table. Bridges are constructed in several
// places (each shell has its own) and none of them would remember a new map.
//
// Its own Once, not b.mu: the App Lock gate asks it whether a call is up from
// inside an event broadcast, which may run under b.mu (a Logout closing the
// service mid-call).
func (b *Bridge) voice() *voiceOwners {
	b.voiceOnce.Do(func() {
		b.voiceOwn = &voiceOwners{
			rooms:   map[string]string{},
			pending: map[string]*time.Timer{},
			silent:  map[string]*time.Timer{},
			beat:    map[string]time.Time{},
			seen:    map[string]map[string]*seenPeer{},
			ours:    map[string]bool{},
			peeks:   map[string]string{},
		}
	})
	return b.voiceOwn
}

// VoiceHeldElsewhere names the call this node is in on behalf of ANOTHER open
// window, or "" when there is none.
//
// One node is one participant: the far side keeps one media connection per
// peer, and a second window of the same node joining the same room took that
// connection from the first, and the first took it back, every few seconds —
// both windows said "2 in call" while each heard the room for half the time,
// and closing either one pulled the node out of the call under the other. So
// a second window is told the call is already up somewhere else instead of
// joining it twice. Only a holder whose /events stream is still attached
// counts: a window that has closed (inside its hang-up grace, or one that
// crashed) holds nothing anyone can use.
func (b *Bridge) VoiceHeldElsewhere(clientID string) string {
	v := b.voice()
	type hold struct{ ch, id string }
	var holds []hold
	v.mu.Lock()
	for ch, id := range v.rooms {
		if id != clientID {
			holds = append(holds, hold{ch, id})
		}
	}
	v.mu.Unlock()
	for _, h := range holds {
		if b.clientLive(h.id) {
			return h.ch
		}
	}
	return ""
}

// claimSeat takes a room's seat for clientID before the node joins it. A live
// holder that is somebody else keeps it unless take says the user asked to
// move the call here; a holder whose page has gone (its stream ended, inside
// the hang-up grace) holds nothing anyone can use and is replaced. take is
// only for a call that is up — held, and the node in the room (joined) —
// or a stale "Take it here" would place a brand-new call. The caller holds
// v.claim until the seat is written.
func (b *Bridge) claimSeat(channelID, clientID string, take, joined bool) error {
	prev := b.seatHolder(channelID)
	if take && (prev == "" || !joined) {
		return &CodedError{Code: CodeCallGone, Msg: "that call has ended"}
	}
	if prev != "" && prev != clientID && !take && b.clientLive(prev) {
		return &CodedError{Code: CodeHeldElsewhere, Msg: "this call is open in another window"}
	}
	return nil
}

// LeaveVoiceFrom is LeaveVoiceBecause for a named page. A page that does not
// hold the room's seat — the call was moved to another window, or taken from
// it while it was frozen — has nothing to leave, and its goodbye must not pull
// the node out from under the page that does.
func (b *Bridge) LeaveVoiceFrom(channelID, reason, clientID string) error {
	if len(clientID) > maxClientIDLen {
		return errClientIDTooLong
	}
	v := b.voice()
	v.claim.Lock()
	defer v.claim.Unlock()
	if clientID != "" {
		if holder := b.seatHolder(channelID); holder != "" && holder != clientID {
			return nil
		}
	}
	return b.LeaveVoiceBecause(channelID, reason)
}

// VoiceBeat is a page saying it is still there, every few seconds while it is
// in a call. It answers with the rooms the page still holds: a page that
// finds its call missing from the answer lost the seat (another window took
// it, the page was frozen past voiceBeatTimeout, or the node left the room
// some other way) and stands down.
func (b *Bridge) VoiceBeat(clientID string, links int) []string {
	held := []string{}
	if clientID == "" {
		// The phone's shell: it holds no seat and is never timed out, but it
		// says how many connections it has, for the rooms no page holds.
		if svc, err := b.service(); err == nil && links >= 0 {
			for _, ch := range svc.VoiceRoomIDs() {
				if b.seatHolder(ch) == "" {
					svc.SetVoiceLinks(ch, links)
				}
			}
		}
		return held
	}
	if len(clientID) > maxClientIDLen {
		return held
	}
	v := b.voice()
	// Noted first, before anything that can wait on the core: an eviction
	// that was itself waiting on it checks this (endVoiceFor).
	// Only for a page that holds a call: any page can call this with any id,
	// and each id recorded is an entry that stays.
	v.mu.Lock()
	if v.ownsAnyLocked(clientID) {
		v.beat[clientID] = time.Now()
	}
	v.mu.Unlock()
	v.claim.Lock()
	defer v.claim.Unlock()
	b.pruneSeats()
	v.mu.Lock()
	for ch, holder := range v.rooms {
		if holder == clientID {
			held = append(held, ch)
		}
	}
	v.mu.Unlock()
	if len(held) > 0 {
		b.armSilence(clientID)
		// What the page says of its media connections goes into the node's
		// presence for the rooms that page holds (app.SetVoiceLinks), so the
		// other side can tell a node with a page behind it from one without.
		// links < 0: a caller that does not say.
		if svc, err := b.service(); err == nil && links >= 0 {
			for _, ch := range held {
				svc.SetVoiceLinks(ch, links)
			}
		}
	}
	return held
}

// armSilence (re)starts the deadline on a holding page's next beat. Only a
// page with an /events stream is held to it: the desktop window takes its
// events over the native runtime, has no stream, is never frozen by a
// browser, and is the one window its node has.
func (b *Bridge) armSilence(clientID string) {
	if !b.clientLive(clientID) {
		return
	}
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.ownsAnyLocked(clientID) {
		return
	}
	if t, ok := v.silent[clientID]; ok {
		t.Stop()
	}
	b.silenceAfter(clientID, voiceBeatTimeout, voiceBeatConfirm, voiceBeatTimeout)
}

// silenceAfter arms a client's silence timer, the caller holding v.mu. The
// deadline passing arms the last beat's grace (then); that passing too, with
// no grace left, ends the call of a page quiet for longer than quiet. A timer
// a beat has since replaced does nothing when it fires.
func (b *Bridge) silenceAfter(clientID string, d, then, quiet time.Duration) {
	v := b.voice()
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		v.mu.Lock()
		if v.silent[clientID] != t {
			v.mu.Unlock()
			return
		}
		if then > 0 {
			b.silenceAfter(clientID, then, 0, quiet)
			v.mu.Unlock()
			return
		}
		v.mu.Unlock()
		b.endVoiceFor(clientID, quiet)
	})
	v.silent[clientID] = t
}

// VoiceSignalClients names the page a call's signalling is for: the seat
// holder of that call's room. nil means every page: the room is held by no
// named page (the phone's shell joins with no client id), and whichever page
// is in it must still hear its call.
//
// Signalling is what the media follows: whichever page answers the far side's
// offer is the page the audio goes to. Sent to every page, a second window
// with a mesh of its own (a frozen page waking up, one that had not yet heard
// its seat was taken) could answer it, and the call's audio went to a page
// nobody was looking at.
//
// The page is the holder of the room the signal is FOR: channelID is the
// channel the node checked the sender's membership against
// (VoiceSignal.ChannelID). It used to be the holders of every room the node
// is in, so a signal for one call also reached the page holding another.
func (b *Bridge) VoiceSignalClients(channelID string) []string {
	return b.VoiceSignalClientsFor(VoiceSignal{ChannelID: channelID})
}

// VoiceSignalClientsFor is VoiceSignalClients for one signal. A peek's signal
// for a room this node is in goes to the page holding the call (it serves the
// peek); one for a room it is only peeking at goes to the page peeking.
func (b *Bridge) VoiceSignalClientsFor(sig VoiceSignal) []string {
	channelID := sig.ChannelID
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	holder := v.rooms[channelID]
	if sig.Kind == "peek" && holder == "" {
		holder = v.peeks[channelID]
	}
	if holder == "" {
		return nil
	}
	return []string{holder}
}

// VoiceSeatsNow is the seat table as the "voice-seat" event carries it, for a
// page that has just (re)connected and missed the last one: only rooms the
// node is in.
func (b *Bridge) VoiceSeatsNow() VoiceSeats {
	v := b.voice()
	v.claim.Lock()
	b.pruneSeats()
	v.claim.Unlock()
	return b.seatTable()
}

// seatTable is the seat table as it stands, taking only v.mu: the event goes
// out from places that hold b.mu (a session ending).
func (b *Bridge) seatTable() VoiceSeats {
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	seats := make(map[string]string, len(v.rooms))
	for ch, id := range v.rooms {
		seats[ch] = id
	}
	return VoiceSeats{Seats: seats}
}

func (b *Bridge) emitVoiceSeats(lost []string) {
	if fn := b.OnVoiceSeat; fn != nil {
		ev := b.seatTable()
		ev.Lost = lost
		fn(ev)
	}
}
