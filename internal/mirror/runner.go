package mirror

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// Core is the Concord side, as the bridge's own Service offers it. The
// runner calls it in process (1.1).
type Core interface {
	MirrorPolicy(guildID, net string) *app.BridgePolicy
	SendMirrored(channelID, content, sendID string, in app.MirrorInput) (domain.Message, error)
	EditMessage(channelID, targetID, newContent, dir string, sendID ...string) error
	DeleteMessage(channelID, targetID string) error
	OnceMessageID(channelID, sendID string) (string, error)
	PublishPersona(guildID string, in app.PersonaInput) error
	PublishBridgeStatus(st app.BridgeStatus) error
	BridgeStatusFor(guildID string) (app.BridgeStatus, bool)
	SealMirroredFile(guildID, dir, name, display string, poolMax int64) (token string, unpinned int, err error)
	// MessageContent is the body of a message this device holds.
	MessageContent(id string) (string, bool)
	// SendMirrorTally sends a mirrored message's reaction counts and pin.
	SendMirrorTally(channelID, targetID string, t app.MirrorTally, sendID string) error
	// OpenMirroredThread opens the thread a remote thread is mirrored into.
	OpenMirroredThread(parent, threadID, title string, tags []string) error
	// ArchiveAuthorSamples is, for the guild's archive, up to per archived
	// messages of each author, newest first, bot rows left out
	// (DISCORD-BRIDGE 15.2).
	ArchiveAuthorSamples(guildID string, per int) (chronicle string, authors int, samples map[int][]app.ArchiveSample, err error)
	// PublishPersonaMap sends the bridge's correspondence proposal.
	PublishPersonaMap(guildID string, p app.PersonaMap) error
	// MirrorLinkCodes is the code watch on one message a person wrote
	// (15.5); RepublishLinkChecks sends the checks again while pending.
	MirrorLinkCodes(guildID string, in app.LinkCodeInput) int
	RepublishLinkChecks(guildID string)
	// ArchivedThread is the imported thread under parent that the archive
	// holds remote thread's history in, and when its last archived message
	// was written (15.7).
	ArchivedThread(guildID, parent, remote string) (thread string, last time.Time, ok bool)
	// SetMirrorProfile makes the bridge account's profile the network
	// account's (15.8).
	SetMirrorProfile(in app.MirrorProfileInput) error
}

// State is the bridge's sealed state (4.1), as Service.BridgeState gives it.
type State = app.MirrorState

// Secret names in State.
const (
	secretIDKey      = "mirror.k_id"
	secretPersonaKey = "mirror.k_persona"
	secretInstances  = "mirror.instances"
	// SecretToken is where the network's credential is kept.
	SecretToken = "mirror.token"
)

const (
	pageSize      = 100
	maxInbox      = 10000 // per room; past it the inbox is dropped and the room caught up
	recheckEvery  = 6 * time.Hour
	statusChanged = time.Minute
	statusEvery   = 5 * time.Minute
	sentKeep      = 30 * 24 * time.Hour
	// The re-check of 4.5: after a start, a resume or a reconnect that was
	// not a clean resume, each room's last week is read again and compared
	// with what was sent, up to this many messages a room.
	reconcileWindow = 7 * 24 * time.Hour
	reconcileMax    = 3000
	// At most this many deletes in one re-check, each asked of the network
	// one by one first; the rest wait for the next re-check (review 25, G1).
	reconcileDeletes = 40
	// How often the server's channel list is read for channels made on
	// Discord since (9.3, "Waiting for you"), and how many are reported.
	describeEvery = 15 * time.Minute
	// gatewayStale: a live gateway hears an ACK about every 41 seconds;
	// four missed is a gateway that is not there.
	gatewayStale = 3 * time.Minute
	// pollEvery: how often rooms are read over REST while it is not.
	pollEvery = time.Minute
	// streamGrace: how long a replaced stream has to end.
	streamGrace   = 5 * time.Second
	maxNewRooms   = 50
	keptInstances = 8
	// maxTries is how often one event is tried before it is passed over,
	// with "passed-over" in the status, so one event the core keeps
	// refusing cannot hold its room for ever (review 21, E1).
	maxTries = 8
	// problemPassedOver is the status code for that (9.5).
	problemPassedOver Problem = "passed-over"
	// tallyEvery is the least time between two tallies of one message
	// (3.4): a storm of reactions is one small update.
	tallyEvery = 5 * time.Second
	// "Re-check this channel" reads at most this many messages of the
	// range the owner chose, from its start.
	recheckMax = 20000
	// At most this many threads of one room are found in one catch-up,
	// and this many are followed at once by the whole runner.
	threadsPerFind = 200
	maxThreads     = 2000
	// At most this many pins of a room are compared at one pins change.
	maxPinsCompared = 100
	// secretRecheck prefixes the request time of the last "Re-check this
	// channel" done for a room.
	secretRecheck = "mirror.recheck/"
	// maxWait bounds the wait before a failed room is tried again.
	maxWait = 5 * time.Minute
	// stuckAfter: a room seen catching up this long with no message applied
	// by its catch-up is stuck. It is named in the status but no longer
	// holds the bridge's state, its step is stopped and tried again, and
	// it is logged with what it is doing; again after stuckEvery, doubling
	// up to stuckLogMax.
	stuckAfter  = 10 * time.Minute
	stuckLogMax = time.Hour
	// progressEvery: a catch-up or re-check that runs longer logs how far
	// it has got this often, and how long it took when it ends.
	progressEvery = time.Minute
)

var (
	// ErrSecondInstance: another copy of this bridge is running (1.3).
	ErrSecondInstance = errors.New("mirror: another copy of this bridge is running")
	// ErrNotBridge: this account is not the guild's bridge, or the policy
	// names no Discord server.
	ErrNotBridge = errors.New("mirror: this account is not the guild's bridge")
)

// Config is what a Runner is made of.
type Config struct {
	Guild   string
	Core    Core
	State   State
	Adapter Adapter
	Logf    func(format string, args ...any)
	// TempDir is the bridge's own directory for downloads in flight.
	TempDir string
	// Limits are the file limits; zero fields take DefaultLimits'.
	Limits Limits
}

// Runner mirrors one remote space into one guild.
type Runner struct {
	guild string
	core  Core
	st    State
	ad    Adapter
	net   string
	logf  func(string, ...any)

	tmp    string
	limits Limits

	kID, kPersona []byte
	instance      string
	issued        []string // instances this data directory started, newest last

	mu       sync.Mutex
	rooms    map[RoomID]*room
	space    string
	state    string // the policy's: on | paused | off
	need     map[Problem]bool
	newRooms []app.BridgeNewRoom // remote rooms the policy neither names nor declined
	// gatewayDown: the live connection has heard nothing for gatewayStale.
	gatewayDown bool
	personas    map[string]string // pid -> name and picture URL published this run
	// pictureFailed: pictures that could not be had, and when that was.
	pictureFailed map[string]time.Time
	// pictureHeld: pictures fetched whose record is not yet published.
	pictureHeld map[string]string
	// pictureDown: when a fetch last ran out its wait (pictureBackoff).
	pictureDown time.Time

	ctx context.Context // Run's, for the workers of threads found as they come

	// Test hooks.
	now       func() time.Time
	tallyWait time.Duration       // tallyEvery
	afterSend func(e Event) error // between the send and the commit (TestCrashBeforeCursorNoDuplicate)
	wait      time.Duration       // retry pause after a failed apply
	tick      time.Duration
}

type room struct {
	id      RoomID
	channel string
	cancel  context.CancelFunc
	done    chan struct{}

	mu        sync.Mutex
	inbox     []Event
	needCatch bool
	catching  bool
	failed    bool
	cursor    Cursor
	// reconciled: the re-check of 4.5 has run since the last start, resume
	// or unclean reconnect.
	reconciled bool
	caught     int   // messages applied by the catch-up in progress
	last       int64 // unix seconds of the last event applied
	wake       chan struct{}

	tries map[string]int // failed tries per event; the worker's own
	ctx   context.Context

	// A thread's room: parent is the room it is under, opened whether its
	// thread is open here this run. A room's own: start is where its
	// threads begin when the bridge has no cursor for them.
	parent *room
	opened bool
	start  Cursor
	// recheck: the owner's "Re-check this channel" not yet done, from
	// recheckFrom (unix seconds), asked at recheckAt. recheckSeen is the
	// newest request this run has taken, done or not.
	recheckFrom, recheckAt, recheckSeen int64
	// States wanted (KindReact), by remote message, when they are due; and
	// when each was last sent. The worker's own.
	stateDue  map[string]time.Time
	stateLast map[string]time.Time
	stateWake *time.Timer

	// What the watch (Runner.watch) knows of the room, under mu. armedBy
	// is what last asked for a catch-up; phase what the worker is doing;
	// lastErr its last failure, and fails how many in a row. shownSince is
	// when the room was first seen catching up in an unbroken run of
	// ticks, and catchRuns how many catch-ups finished in that run;
	// progressAt is when a catch-up last applied a message. A room past
	// stuckAfter without progress is logged at stuckNext, then after
	// stuckEvery, doubling. stepCancel stops the step in progress.
	armedBy, phase, lastErr string
	fails, catchRuns        int
	shownSince, progressAt  time.Time
	stuckNext               time.Time
	stuckEvery              time.Duration
	stepCancel              context.CancelFunc
	// stepCtx is the context of the step in progress: the worker's own.
	stepCtx context.Context
}

// want marks the room for a catch-up, saying why. The caller holds rm.mu.
func (rm *room) want(by string) {
	rm.needCatch = true
	rm.armedBy = by
}

// callCtx is the context of the room's calls out: the step's while one
// runs, so the watch can stop a step that hangs. The worker's own.
func (rm *room) callCtx() context.Context {
	if rm.stepCtx != nil {
		return rm.stepCtx
	}
	if rm.ctx != nil {
		return rm.ctx
	}
	return context.Background()
}

// New loads or makes the runner's keys and picks this start's instance id.
func New(cfg Config) (*Runner, error) {
	if cfg.Guild == "" || cfg.Core == nil || cfg.State == nil || cfg.Adapter == nil || cfg.TempDir == "" {
		return nil, errors.New("mirror: incomplete config")
	}
	lim := cfg.Limits
	if lim.PerFile <= 0 {
		lim.PerFile = DefaultLimits.PerFile
	}
	lim.PerFile = min(lim.PerFile, app.MaxMirroredFile)
	if lim.Daily <= 0 {
		lim.Daily = DefaultLimits.Daily
	}
	if lim.Pool <= 0 {
		lim.Pool = DefaultLimits.Pool
	}
	if lim.Share <= 0 {
		lim.Share = max(lim.Daily/4, lim.PerFile)
	}
	r := &Runner{
		guild: cfg.Guild, core: cfg.Core, st: cfg.State, ad: cfg.Adapter, net: cfg.Adapter.Network(),
		logf: cfg.Logf, rooms: map[RoomID]*room{}, need: map[Problem]bool{}, personas: map[string]string{}, pictureFailed: map[string]time.Time{}, pictureHeld: map[string]string{},
		now: time.Now, wait: 5 * time.Second, tick: 15 * time.Second, tallyWait: tallyEvery,
		tmp: cfg.TempDir, limits: lim,
	}
	if r.logf == nil {
		r.logf = func(string, ...any) {}
	}
	var err error
	if r.kID, err = r.key(secretIDKey); err != nil {
		return nil, err
	}
	if r.kPersona, err = r.key(secretPersonaKey); err != nil {
		return nil, err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	r.instance = hex.EncodeToString(b[:])
	if v, ok, err := r.st.MirrorSecret(secretInstances); err != nil {
		return nil, err
	} else if ok && len(v) > 0 {
		r.issued = strings.Split(string(v), ",")
	}
	return r, nil
}

// key is a 32-byte secret of the runner's, made on first use.
func (r *Runner) key(name string) ([]byte, error) {
	v, ok, err := r.st.MirrorSecret(name)
	if err != nil {
		return nil, err
	}
	if ok && len(v) == 32 {
		return v, nil
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := r.st.SetMirrorSecret(name, k); err != nil {
		return nil, err
	}
	return k, nil
}

// Instance is this start's instance id.
func (r *Runner) Instance() string { return r.instance }

// SendID is the send id of part of remote message mid in a room (4.2): the
// same on every start and every machine that holds this state, and not
// predictable without k_id.
func (r *Runner) SendID(room RoomID, mid string, part int) string {
	return keyed(r.kID, "concord-bridge-msg/v1", r.guild, r.net, string(room), mid, fmt.Sprint(part))
}

// threadChannel is the id of the thread here a remote thread under a room
// mirrored into channel becomes: derived, so every start opens the same.
func (r *Runner) threadChannel(channel string, thread RoomID) string {
	return domain.ThreadIDWith(channel, keyed(r.kID, "concord-bridge-thread/v1", r.guild, r.net, string(thread))[:16])
}

// editSendID makes an edit safe to repeat: one edit time, one edit.
func (r *Runner) editSendID(room RoomID, mid string, edited int64) string {
	return keyed(r.kID, "concord-bridge-edit/v1", r.guild, r.net, string(room), mid, fmt.Sprint(edited))
}

func keyed(key []byte, fields ...string) string {
	h := hmac.New(sha256.New, key)
	var n [4]byte
	for _, f := range fields {
		binary.BigEndian.PutUint32(n[:], uint32(len(f)))
		h.Write(n[:])
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// guard refuses to run beside another copy: a status younger than twelve
// minutes from an instance this data directory did not start (1.3).
func (r *Runner) guard() error {
	st, ok := r.core.BridgeStatusFor(r.guild)
	if !ok || st.Instance == r.instance || slices.Contains(r.issued, st.Instance) {
		return nil
	}
	// A status dated ahead of this clock is a fast clock's, not a live
	// copy's evidence (review 21, E3).
	if time.Unix(st.At, 0).After(r.now().Add(5 * time.Minute)) {
		return nil
	}
	if r.now().Sub(time.Unix(st.At, 0)) < app.BridgeStatusFresh {
		return fmt.Errorf("%w (instance %s, last seen %s)", ErrSecondInstance, st.Instance, time.Unix(st.At, 0).UTC().Format(time.RFC3339))
	}
	return nil
}

// Run mirrors until ctx ends or something stops it for good: another
// instance, the policy naming another bridge, or the network refusing the
// credential.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.guard(); err != nil {
		return err
	}
	// Record this instance before anything is published under it, so a
	// restart of this same directory does not take its own status for
	// another copy's.
	r.issued = append(r.issued, r.instance)
	if len(r.issued) > keptInstances {
		r.issued = r.issued[len(r.issued)-keptInstances:]
	}
	if err := r.st.SetMirrorSecret(secretInstances, []byte(strings.Join(r.issued, ","))); err != nil {
		return err
	}
	// r.ctx is set before the first policy starts the rooms: a room's
	// worker that finds a thread before then would get no room for it
	// (thread needs r.ctx), and the thread would wait for the periodic
	// re-read.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer r.stopRooms()
	r.mu.Lock()
	r.ctx = ctx
	r.mu.Unlock()
	if err := r.syncPolicy(ctx); err != nil {
		return err
	}

	// Run returns only once the stream has, so a stopped runner's stream
	// delivers nothing after Run. A stream gone silent (the gateway heard
	// nothing for gatewayStale) is replaced: its context ends, and a new
	// one starts while the rooms catch up over REST. One that does not
	// end within streamGrace of being told is left behind and logged,
	// rather than holding the mirror with it.
	streamErr := make(chan error, 1)
	var streamDone chan struct{}
	var stopStream context.CancelFunc
	var streamFrom time.Time
	startStream := func(again bool) {
		sctx, scancel := context.WithCancel(ctx)
		done := make(chan struct{})
		streamDone, stopStream, streamFrom = done, scancel, r.now()
		sink := r.sink
		if again {
			// A stream started again is a new session that nobody
			// listened before: what was said meanwhile is not in it, and
			// the adapter calls no gap for a first session. Every room is
			// marked for a catch-up and a re-check before the first event
			// of this stream reaches an inbox. A live message is applied
			// when it is newer than the cursor, so one that got there
			// first would carry the cursor past the messages missed, and
			// they would never be read.
			var first sync.Once
			sink = func(e Event) {
				first.Do(r.gap)
				r.sink(e)
			}
		}
		go func() {
			defer close(done)
			err := r.ad.Stream(sctx, sink, r.gap)
			if sctx.Err() == nil {
				streamErr <- err
			}
		}()
	}
	endStream := func() {
		stopStream()
		select {
		case <-streamDone:
		case <-time.After(streamGrace):
			r.logf("mirror: the stream did not end within %v; left behind", streamGrace)
		}
	}
	startStream(false)
	defer func() {
		cancel()
		endStream()
	}()
	heard, canHear := r.ad.(Heard)
	var lastPoll time.Time

	r.describe(ctx)
	go r.syncProfile(ctx)
	lastDescribe := r.now()
	// The archive's authors as personas, and the checks sent while away
	// (DISCORD-BRIDGE 15.2, 15.5): now, then every republishEvery.
	go r.matchArchive(ctx)
	lastRepublish := r.now()
	tick := time.NewTicker(r.tick)
	defer tick.Stop()
	recheck := time.NewTicker(recheckEvery)
	defer recheck.Stop()
	var lastPub time.Time
	var lastSent string
	pub := func(force bool) {
		st := r.status()
		sig := statusSig(st)
		now := r.now()
		if force || (sig != lastSent && now.Sub(lastPub) >= statusChanged) || now.Sub(lastPub) >= statusEvery {
			st.At = now.Unix()
			if err := r.core.PublishBridgeStatus(st); err != nil {
				r.logf("mirror: status: %v", err)
				return
			}
			lastPub, lastSent = now, sig
		}
	}
	pub(true)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-streamErr:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.mu.Lock()
			r.need[problemOf(err)] = true
			r.mu.Unlock()
			pub(true)
			return err
		case <-recheck.C:
			r.catchAll(false, "the periodic re-read")
		case <-tick.C:
			if err := r.guard(); err != nil {
				return err
			}
			if err := r.syncPolicy(ctx); err != nil {
				return err
			}
			_ = r.st.PruneMirrorSent(r.now().Add(-sentKeep).Unix())
			_ = r.st.PruneMirrorState(r.now().Add(-sentKeep).Unix())
			// Live means Discord is talking: the gateway heard something
			// within gatewayStale. Silent, the stream is started again and
			// the rooms are read over REST every pollEvery meanwhile, so
			// nothing waits on a gateway that is not there.
			if canHear {
				now := r.now()
				last := heard.LastHeard()
				hearing := last.After(streamFrom) && now.Sub(last) < gatewayStale
				r.mu.Lock()
				was := r.gatewayDown
				r.mu.Unlock()
				switch {
				case hearing && was:
					r.mu.Lock()
					r.gatewayDown = false
					r.mu.Unlock()
					r.logf("mirror: the gateway hears Discord again")
					// With the re-check: edits and deletes made while
					// nothing listened came by no other road.
					r.catchAll(true, "the gateway hearing again")
					pub(true)
				case !hearing && now.Sub(streamFrom) >= gatewayStale:
					// Nothing on this stream for gatewayStale, or nothing
					// since it started: started again, and not live.
					r.mu.Lock()
					r.gatewayDown = true
					r.mu.Unlock()
					r.logf("mirror: the gateway has heard nothing from Discord since %s; starting it again", heardText(last))
					endStream()
					startStream(true)
					pub(true)
				}
				if !hearing && was && now.Sub(lastPoll) >= pollEvery {
					r.catchAll(false, "a poll while the gateway is silent")
					lastPoll = now
				}
			}
			if r.now().Sub(lastDescribe) >= describeEvery {
				r.describe(ctx)
				go r.syncProfile(ctx)
				lastDescribe = r.now()
			}
			if r.now().Sub(lastRepublish) >= republishEvery {
				go r.matchArchive(ctx)
				go r.core.RepublishLinkChecks(r.guild)
				lastRepublish = r.now()
			}
			r.watch()
			pub(false)
		}
	}
}

// problemOf names a stream's fatal error in the codes of 9.5.
func problemOf(err error) Problem {
	var p interface{ Problem() Problem }
	if errors.As(err, &p) {
		return p.Problem()
	}
	return "discord-down"
}

// syncPolicy reads the policy in force and starts or stops room workers to
// match it.
func (r *Runner) syncPolicy(ctx context.Context) error {
	p := r.core.MirrorPolicy(r.guild, r.net)
	if p == nil || p.Space == "" {
		return ErrNotBridge
	}
	want := map[RoomID]string{}
	from := map[RoomID]Cursor{}
	recheck := map[RoomID][2]int64{}
	for _, rm := range p.Rooms {
		if rm.Mode == "mirror" || rm.Mode == "twoway" {
			want[RoomID(rm.Remote)] = rm.Channel
			if rm.RecheckAt > 0 {
				recheck[RoomID(rm.Remote)] = [2]int64{rm.Recheck, rm.RecheckAt}
			}
			switch {
			case rm.From != "":
				from[RoomID(rm.Remote)] = Cursor(rm.From)
			case rm.Since > 0:
				// No archive: the mirror owns what was written from the
				// moment the owner named the room, whenever the bridge
				// first runs; and a later import stops at the same point.
				from[RoomID(rm.Remote)] = r.ad.CursorAt(time.Unix(rm.Since, 0))
			}
		}
	}
	r.mu.Lock()
	resumed := r.state != "" && r.state != "on" && p.State == "on"
	r.space, r.state = p.Space, p.State
	var stop []*room
	for id, rm := range r.rooms {
		if rm.parent != nil {
			continue
		}
		if ch, ok := want[id]; !ok || ch != rm.channel {
			stop = append(stop, rm)
			delete(r.rooms, id)
		}
	}
	// A thread goes with its room.
	for id, rm := range r.rooms {
		if rm.parent != nil && r.rooms[rm.parent.id] != rm.parent {
			stop = append(stop, rm)
			delete(r.rooms, id)
		}
	}
	var start []*room
	for id, ch := range want {
		if _, ok := r.rooms[id]; ok {
			continue
		}
		rm := &room{id: id, channel: ch, wake: make(chan struct{}, 1), needCatch: true, armedBy: "the start", done: make(chan struct{})}
		r.rooms[id] = rm
		start = append(start, rm)
	}
	// A re-check stays in the policy after it is done, so a request is
	// taken by the time it was asked at, once: only one newer than the last
	// this run took is looked at (recheckSeen). Comparing with recheckAt,
	// which is cleared once done, took the same request again at every
	// tick, and marked its room for a catch-up every tick for ever.
	type ask struct {
		rm *room
		rc [2]int64
	}
	var asked []ask
	for id, rc := range recheck {
		if rm := r.rooms[id]; rm != nil {
			rm.mu.Lock()
			if rc[1] > rm.recheckSeen {
				asked = append(asked, ask{rm, rc})
			}
			rm.mu.Unlock()
		}
	}
	r.mu.Unlock()
	for _, rm := range stop {
		rm.cancel()
		<-rm.done
	}
	for _, rm := range start {
		cur, err := r.st.MirrorCursor(r.guild, r.net, string(rm.id))
		if err != nil {
			return err
		}
		if r.channelMoved(rm.id, rm.channel) {
			// The owner moved this room to another channel here: the one
			// an import made for it (15.7). The bridge's cursor is for the
			// old channel; the new one continues from its own start.
			cur = ""
			if from[rm.id] != "" {
				if err := r.st.SetMirrorCursor(r.guild, r.net, string(rm.id), string(from[rm.id])); err != nil {
					return err
				}
				cur = string(from[rm.id])
			}
		}
		rm.cursor = Cursor(cur)
		if from[rm.id] != "" && r.ad.Compare(from[rm.id], rm.cursor) > 0 {
			// The archive's last message (4.4), or the moment the room was
			// named: the mirror continues after it. A cursor of the
			// bridge's own that is further on rules. One that is behind
			// it belongs to an earlier naming of the room: what was said
			// between is not the mirror's, and an import stops at the same
			// point (app.mirrorCuts), so the two still never overlap.
			if err := r.st.SetMirrorCursor(r.guild, r.net, string(rm.id), string(from[rm.id])); err != nil {
				return err
			}
			rm.cursor = from[rm.id]
		}
		rm.start = from[rm.id]
		if rm.start == "" {
			rm.start = rm.cursor
		}
		if rm.start == "" {
			rm.start = r.ad.CursorAt(r.now())
		}
		wctx, cancel := context.WithCancel(ctx)
		rm.cancel, rm.ctx = cancel, wctx
		go r.work(wctx, rm)
	}
	// A re-check the owner asked for, done once: the request time of the
	// last one done is kept, across starts.
	for _, a := range asked {
		v, _, err := r.st.MirrorSecret(secretRecheck + string(a.rm.id))
		if err != nil {
			return err
		}
		done, _ := strconv.ParseInt(string(v), 10, 64)
		rm, rc := a.rm, a.rc
		rm.mu.Lock()
		todo := rc[1] > rm.recheckSeen && rc[1] > done
		rm.recheckSeen = max(rm.recheckSeen, rc[1])
		if todo {
			rm.recheckFrom, rm.recheckAt = rc[0], rc[1]
			// The owner pressed Re-check because something did not
			// arrive: what is new is read too, not only what changed.
			rm.want("the owner's re-check")
		}
		rm.mu.Unlock()
		if todo {
			rm.poke()
		}
	}
	if resumed {
		r.gap()
	}
	return nil
}

// thread is the room of a thread under parent, made and started when it is
// new: its cursor the bridge's own, or its room's start, so a thread is
// carried from where its room is.
func (r *Runner) thread(parentID, id RoomID) *room {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rm := r.rooms[id]; rm != nil {
		return rm
	}
	parent := r.rooms[parentID]
	if parent == nil || parent.parent != nil || parent.ctx == nil || r.ctx == nil {
		return nil
	}
	n := 0
	for _, rm := range r.rooms {
		if rm.parent != nil {
			n++
		}
	}
	if n >= maxThreads {
		return nil
	}
	ch := r.threadChannel(parent.channel, id)
	// A thread the archive holds continues the imported thread from after
	// its last archived message, rather than opening a second one and
	// mirroring its history again (DISCORD-BRIDGE 15.7). The manifest
	// alone answers, so this does not block the sink.
	archived, last, isArchived := r.core.ArchivedThread(r.guild, parent.channel, string(id))
	if isArchived {
		ch = archived
	}
	if ch == "" {
		return nil
	}
	cur, err := r.st.MirrorCursor(r.guild, r.net, string(id))
	if err != nil {
		r.logf("mirror: thread %s: %v", id, err)
		return nil
	}
	if r.channelMoved(id, ch) {
		cur = "" // mirrored elsewhere before its room moved: begin again here
	}
	if cur == "" && isArchived {
		cur = string(r.ad.CursorAt(last.Add(time.Millisecond)))
	}
	if cur == "" {
		cur = string(parent.start)
	}
	rm := &room{id: id, channel: ch, parent: parent, cursor: Cursor(cur), wake: make(chan struct{}, 1), needCatch: true, armedBy: "a new thread", done: make(chan struct{})}
	// Its worker ends with its room's.
	wctx, cancel := context.WithCancel(parent.ctx)
	rm.cancel, rm.ctx = cancel, wctx
	r.rooms[id] = rm
	go r.work(wctx, rm)
	return rm
}

func (r *Runner) stopRooms() {
	r.mu.Lock()
	rooms := make([]*room, 0, len(r.rooms))
	for _, rm := range r.rooms {
		rooms = append(rooms, rm)
	}
	r.mu.Unlock()
	for _, rm := range rooms {
		rm.cancel()
		<-rm.done
	}
}

func (r *Runner) paused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state != "on"
}

// sink takes a live event. It never blocks: the event goes on its room's
// inbox, and an inbox past its cap is dropped and the room caught up from
// History instead, which loses nothing since the cursor has not moved.
func (r *Runner) sink(e Event) {
	r.mu.Lock()
	rm := r.rooms[e.Room]
	r.mu.Unlock()
	if rm == nil && e.Parent != "" {
		rm = r.thread(e.Parent, e.Room)
	}
	if rm == nil || e.Kind == KindThread {
		return
	}
	rm.mu.Lock()
	if len(rm.inbox) >= maxInbox {
		rm.inbox = nil
		rm.want("a full inbox")
	} else {
		rm.inbox = append(rm.inbox, e)
	}
	rm.mu.Unlock()
	rm.poke()
}

// gap marks every room for a catch-up (4.4).
func (r *Runner) gap() { r.catchAll(true, "a gap in the stream") }

// catchAll has every room catch up; with recheck, also re-read its last
// days for edits and deletes it may have missed (4.5). by is why, for the
// log of a room that does not get there.
func (r *Runner) catchAll(recheck bool, by string) {
	r.mu.Lock()
	rooms := make([]*room, 0, len(r.rooms))
	for _, rm := range r.rooms {
		rooms = append(rooms, rm)
	}
	r.mu.Unlock()
	for _, rm := range rooms {
		rm.mu.Lock()
		rm.want(by)
		if recheck {
			rm.reconciled = false
		}
		rm.mu.Unlock()
		rm.poke()
	}
}

func (rm *room) poke() {
	select {
	case rm.wake <- struct{}{}:
	default:
	}
}

// work is one room's worker: events of a room are applied by it alone, in
// order; rooms run side by side (4.3). A step that fails is tried again
// after r.wait, doubling with each failure in a row up to maxWait.
func (r *Runner) work(ctx context.Context, rm *room) {
	defer close(rm.done)
	rm.poke()
	for {
		select {
		case <-ctx.Done():
			return
		case <-rm.wake:
		}
		if r.paused() {
			// Nothing moves while paused; what was missed is caught up on
			// resume, the cursor not having moved.
			rm.mu.Lock()
			rm.inbox = nil
			rm.want("the resume")
			rm.mu.Unlock()
			continue
		}
		sctx, scancel := context.WithCancel(ctx)
		rm.mu.Lock()
		rm.stepCtx, rm.stepCancel = sctx, scancel
		rm.mu.Unlock()
		// A step the watch stopped ends in its context's error, and is
		// tried again as after a failure.
		err := r.step(sctx, rm)
		scancel()
		rm.mu.Lock()
		rm.stepCtx, rm.stepCancel = nil, nil
		rm.mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			rm.mu.Lock()
			rm.failed = true
			rm.want("a failure")
			rm.fails++
			rm.lastErr = err.Error()
			d := backoff(r.wait, rm.fails)
			rm.phase = "waiting to try again"
			n := rm.fails
			rm.mu.Unlock()
			r.logf("mirror: room %s: %v (failure %d in a row; trying again in %v)", rm.id, err, n, d)
			t := time.NewTimer(d)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			rm.poke()
			continue
		}
		rm.mu.Lock()
		rm.failed, rm.fails, rm.phase = false, 0, "idle"
		more := len(rm.inbox) > 0 || rm.needCatch
		rm.mu.Unlock()
		if more {
			rm.poke()
		}
	}
}

// backoff is the wait before try n+1 after n failures in a row.
func backoff(base time.Duration, n int) time.Duration {
	d := base
	for i := 1; i < n && d < maxWait; i++ {
		d *= 2
	}
	return min(d, max(base, maxWait))
}

// setPhase says what the room's worker is doing, for the watch's log.
func (rm *room) setPhase(p string) {
	rm.mu.Lock()
	rm.phase = p
	rm.mu.Unlock()
}

// take takes the catch-up flag and the queued events together, under one
// lock, so an inbox dropped for a catch-up between the two cannot be
// missed (review 21, E4).
func (r *Runner) take(rm *room) (catch bool, batch []Event) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	catch, batch = rm.needCatch, rm.inbox
	rm.needCatch, rm.inbox = false, nil
	rm.catching = catch
	return catch, batch
}

// step catches the room up when it needs it, then applies what was queued.
// Queued events at or before the cursor the catch-up reached were applied
// by it, and are skipped (4.4, step 3).
func (r *Runner) step(ctx context.Context, rm *room) error {
	catch, batch := r.take(rm)
	if catch {
		rm.setPhase("catching up from " + string(rm.cursor))
		err := r.catchUp(ctx, rm)
		rm.mu.Lock()
		rm.catching, rm.caught = false, 0
		if err == nil {
			rm.catchRuns++
		}
		again := !rm.reconciled
		rm.mu.Unlock()
		if err != nil {
			return r.requeue(rm, batch, err)
		}
		if again {
			if rm.parent == nil {
				rm.setPhase("finding its threads")
				r.findThreads(ctx, rm)
			}
			rm.setPhase("re-checking its last days")
			if err := r.reconcile(ctx, rm); err != nil {
				return r.requeue(rm, batch, err)
			}
			rm.mu.Lock()
			rm.reconciled = true
			rm.mu.Unlock()
		}
	}
	if len(batch) > 0 {
		rm.setPhase(fmt.Sprintf("applying %d live events", len(batch)))
	}
	// A message created and deleted while it waited here is never sent:
	// its delete is applied first, as a tombstone (4.4).
	for _, e := range batch {
		if e.Kind == KindDelete {
			if err := r.try(rm, e, r.applyDelete); err != nil {
				return r.requeue(rm, batch, err)
			}
		}
	}
	for i, e := range batch {
		var err error
		switch e.Kind {
		case KindMessage:
			if r.ad.Compare(Cursor(e.ID), rm.cursor) > 0 {
				err = r.try(rm, e, r.applyMessage)
			}
		case KindEdit:
			err = r.try(rm, e, r.applyEdit)
		case KindReact:
			r.wantState(rm, e.ID)
		case KindPins:
			// What a failure here misses, the next re-check finds.
			if err := r.syncPins(ctx, rm, nil, nil); err != nil {
				r.logf("mirror: room %s: pins: %v", rm.id, err)
			}
		}
		if err != nil {
			return r.requeue(rm, batch[i:], err)
		}
	}
	if err := r.recheckAsked(ctx, rm); err != nil {
		return err
	}
	r.flushStates(ctx, rm)
	return ctx.Err()
}

// recheckAsked does the owner's "Re-check this channel" when one waits:
// the room read again from the time he chose, at most recheckMax messages.
func (r *Runner) recheckAsked(ctx context.Context, rm *room) error {
	rm.mu.Lock()
	from, at := rm.recheckFrom, rm.recheckAt
	rm.mu.Unlock()
	if at == 0 {
		return nil
	}
	rm.setPhase("the owner's re-check")
	if err := r.reconcileFrom(ctx, rm, r.ad.CursorAt(time.Unix(from, 0)), recheckMax); err != nil {
		return err
	}
	if err := r.st.SetMirrorSecret(secretRecheck+string(rm.id), []byte(strconv.FormatInt(at, 10))); err != nil {
		return err
	}
	rm.mu.Lock()
	if rm.recheckAt == at {
		rm.recheckAt = 0
	}
	rm.mu.Unlock()
	return nil
}

// findThreads follows the threads of a room that are open, or were closed
// in the re-check window: those made or written in while nobody listened.
func (r *Runner) findThreads(ctx context.Context, rm *room) {
	ths, err := r.ad.Threads(ctx, rm.id, r.now().Add(-reconcileWindow))
	if err != nil {
		r.logf("mirror: room %s: threads: %v", rm.id, err)
		return
	}
	for i, th := range ths {
		if i >= threadsPerFind {
			break
		}
		if th.Parent != rm.id {
			continue
		}
		if t := r.thread(rm.id, th.ID); t != nil {
			t.mu.Lock()
			t.want("its room finding it")
			t.mu.Unlock()
			t.poke()
		}
	}
}

// wantState asks for a message's state to be read and sent, no sooner than
// tallyEvery after the last (3.4).
func (r *Runner) wantState(rm *room, mid string) {
	if mid == "" {
		return
	}
	if rm.stateDue == nil {
		rm.stateDue, rm.stateLast = map[string]time.Time{}, map[string]time.Time{}
	}
	if _, ok := rm.stateDue[mid]; ok {
		return
	}
	due := r.now()
	if last, ok := rm.stateLast[mid]; ok && last.Add(r.tallyWait).After(due) {
		due = last.Add(r.tallyWait)
	}
	rm.stateDue[mid] = due
}

// flushStates sends the states that are due, and wakes the worker when
// the next one is.
func (r *Runner) flushStates(ctx context.Context, rm *room) {
	now := r.now()
	var next time.Time
	for mid, due := range rm.stateDue {
		if due.After(now) {
			if next.IsZero() || due.Before(next) {
				next = due
			}
			continue
		}
		if ctx.Err() != nil {
			// Stopped: what is due stays due for the step that follows.
			return
		}
		delete(rm.stateDue, mid)
		rm.stateLast[mid] = now
		if err := r.applyState(ctx, rm, mid, nil); err != nil {
			r.logf("mirror: room %s: state of %s: %v", rm.id, mid, err)
		}
	}
	for mid, at := range rm.stateLast {
		if now.Sub(at) > r.tallyWait {
			delete(rm.stateLast, mid)
		}
	}
	if !next.IsZero() {
		if rm.stateWake != nil {
			rm.stateWake.Stop()
		}
		rm.stateWake = time.AfterFunc(next.Sub(now), rm.poke)
	}
}

// syncPins sets the pins of a room's mirrored messages from the room's
// pinned list on the remote; nil reads it. A message pinned or unpinned
// since the state last sent has its state sent. seen are states already
// read (a re-check's listing).
func (r *Runner) syncPins(ctx context.Context, rm *room, pinned []string, seen map[string]Event) error {
	if pinned == nil {
		var err error
		if pinned, err = r.ad.Pinned(ctx, rm.id); err != nil {
			return err
		}
	}
	was, err := r.st.MirrorPinnedInRoom(r.guild, r.net, string(rm.id))
	if err != nil {
		return err
	}
	now := map[string]bool{}
	for _, id := range pinned {
		now[id] = true
	}
	var change []string
	for _, id := range pinned {
		if !slices.Contains(was, id) {
			change = append(change, id)
		}
	}
	for _, id := range was {
		if !now[id] {
			change = append(change, id)
		}
	}
	for i, mid := range change {
		if i >= maxPinsCompared {
			break
		}
		var st *MsgState
		if e, ok := seen[mid]; ok && e.HasState {
			st = &MsgState{Counts: e.Counts, Pinned: e.Pinned}
		}
		if err := r.applyState(ctx, rm, mid, st); err != nil {
			r.logf("mirror: room %s: pin of %s: %v", rm.id, mid, err)
		}
	}
	return nil
}

// applyState sends a mirrored message's state when it differs from the one
// last sent; st nil reads it. A message not mirrored has none to send.
func (r *Runner) applyState(ctx context.Context, rm *room, mid string, st *MsgState) error {
	row, held, err := r.st.MirrorSent(r.guild, r.net, mid)
	if err != nil || !held || row.Deleted {
		return err
	}
	if st == nil {
		got, err := r.ad.State(ctx, rm.id, mid)
		if err != nil {
			return err
		}
		st = &got
	}
	t := app.MirrorTally{Counts: app.TallyCounts(st.Counts), Pin: st.Pinned}
	canon, _ := json.Marshal(t)
	prev, had, err := r.st.MirrorState(r.guild, r.net, mid)
	if err != nil {
		return err
	}
	if (had && prev.State == string(canon)) || (!had && len(t.Counts) == 0 && !t.Pin) {
		return nil
	}
	target, err := r.core.OnceMessageID(rm.channel, r.SendID(rm.id, mid, 0))
	if err != nil {
		return err
	}
	at := r.now()
	sendID := keyed(r.kID, "concord-bridge-tally/v1", r.guild, r.net, string(rm.id), mid, string(canon), strconv.FormatInt(at.UnixNano(), 10))
	if err := r.core.SendMirrorTally(rm.channel, target, t, sendID); err != nil && !errors.Is(err, app.ErrTargetNotHeld) {
		return err
	}
	return r.st.SetMirrorState(store.MirrorStateRow{Guild: r.guild, Net: r.net, Mid: mid, Room: string(rm.id), State: string(canon), Pinned: t.Pin, At: at.Unix()})
}

// try applies one event, counting its failures; past maxTries the event
// is passed over: recorded as done, logged, and named in the status. A
// failure while the step is being stopped (by the watch, or at the end)
// is not the event's: it is not counted, so no number of stops passes a
// message over unsent.
func (r *Runner) try(rm *room, e Event, apply func(*room, Event) error) error {
	err := apply(rm, e)
	key := fmt.Sprintf("%d/%s", e.Kind, e.ID)
	if err == nil {
		delete(rm.tries, key)
		return nil
	}
	if rm.callCtx().Err() != nil {
		return err
	}
	if rm.tries == nil {
		rm.tries = map[string]int{}
	}
	rm.tries[key]++
	if rm.tries[key] < maxTries {
		return err
	}
	delete(rm.tries, key)
	r.logf("mirror: room %s: passed over %s after %d tries: %v", rm.id, e.ID, maxTries, err)
	r.mu.Lock()
	r.need[problemPassedOver] = true
	r.mu.Unlock()
	switch e.Kind {
	case KindDelete:
		return r.commit(rm, e, 0, true, false)
	case KindEdit:
		return r.commit(rm, e, editedMS(e), false, false)
	}
	return r.commit(rm, e, editedMS(e), false, true)
}

// requeue puts what was not applied back in front of the inbox.
func (r *Runner) requeue(rm *room, rest []Event, err error) error {
	rm.mu.Lock()
	rm.inbox = append(slices.Clone(rest), rm.inbox...)
	rm.mu.Unlock()
	return err
}

// catchUp applies every message after the cursor, a page at a time (4.4,
// step 2). A room with no cursor, and none from the archive (syncPolicy),
// starts from its newest message: the owner wanted only what is new.
func (r *Runner) catchUp(ctx context.Context, rm *room) error {
	if rm.cursor == "" {
		c, err := r.ad.Latest(ctx, rm.id)
		if err != nil {
			return err
		}
		if err := r.st.SetMirrorCursor(r.guild, r.net, string(rm.id), string(c)); err != nil {
			return err
		}
		rm.cursor = c
	}
	p := r.progress(rm, "catch-up")
	for {
		evs, next, done, err := r.ad.History(ctx, rm.id, rm.cursor, pageSize)
		if err != nil {
			p.end(err)
			return err
		}
		p.page(len(evs))
		for _, e := range evs {
			if e.Kind != KindMessage || r.ad.Compare(Cursor(e.ID), rm.cursor) <= 0 {
				continue
			}
			if err := r.try(rm, e, r.applyMessage); err != nil {
				p.end(err)
				return err
			}
			p.applied++
			rm.mu.Lock()
			rm.caught++
			rm.progressAt = r.now()
			rm.mu.Unlock()
		}
		if r.ad.Compare(next, rm.cursor) > 0 {
			if err := r.st.SetMirrorCursor(r.guild, r.net, string(rm.id), string(next)); err != nil {
				p.end(err)
				return err
			}
			rm.cursor = next
		}
		if done || len(evs) == 0 {
			p.end(nil)
			return nil
		}
	}
}

// progress logs a long catch-up or re-check of one room: how far it has
// got every progressEvery, and what it took when it ends, so a slow room
// is never silent. A short one logs nothing.
type progress struct {
	r                    *Runner
	rm                   *room
	what                 string
	began, logged        time.Time
	pages, read, applied int
}

func (r *Runner) progress(rm *room, what string) *progress {
	now := r.now()
	return &progress{r: r, rm: rm, what: what, began: now, logged: now}
}

func (p *progress) page(n int) {
	p.pages++
	p.read += n
	now := p.r.now()
	if now.Sub(p.logged) >= progressEvery {
		p.logged = now
		p.r.logf("mirror: room %s: %s running %v: %d pages, %d messages read, %d applied",
			p.rm.id, p.what, now.Sub(p.began).Round(time.Second), p.pages, p.read, p.applied)
	}
}

func (p *progress) end(err error) {
	took := p.r.now().Sub(p.began)
	if took < progressEvery {
		return
	}
	how := "done"
	if err != nil {
		how = "stopped: " + err.Error()
	}
	p.r.logf("mirror: room %s: %s %s after %v: %d pages, %d messages read, %d applied",
		p.rm.id, p.what, how, took.Round(time.Second), p.pages, p.read, p.applied)
}

// reconcile is the re-check of 4.5: it reads the room's messages of the
// last week, up to the cursor, and compares them with the sent rows of the
// same stretch. A row whose message Discord no longer has is deleted here;
// a message edited after the edit last applied is edited here. What it
// cannot see: a change to a message older than the window or than the
// sent rows kept (30 days), past the reconcileMax newest of the window
// (counted from its start), or to an imported (archived) message; and
// reactions and pins, not yet carried.
func (r *Runner) reconcile(ctx context.Context, rm *room) error {
	return r.reconcileFrom(ctx, rm, r.ad.CursorAt(r.now().Add(-reconcileWindow)), reconcileMax)
}

// reconcileFrom is the re-check from a cursor, reading at most max
// messages from it: the last week's after a start, or the range the owner
// chose ("Re-check this channel"). The room's pins are compared too, and
// each message's reactions and pin as the listing shows them.
func (r *Runner) reconcileFrom(ctx context.Context, rm *room, from Cursor, max int) (err error) {
	if r.ad.Compare(from, rm.cursor) >= 0 {
		return nil
	}
	seen := map[string]Event{}
	cur, upto := from, rm.cursor
	p := r.progress(rm, "re-check")
	defer func() { p.end(err) }()
	for n := 0; ; {
		evs, next, done, err := r.ad.History(ctx, rm.id, cur, pageSize)
		if err != nil {
			return err
		}
		p.page(len(evs))
		past := false
		for _, e := range evs {
			if r.ad.Compare(Cursor(e.ID), rm.cursor) > 0 {
				past = true
				break
			}
			seen[e.ID] = e
			n++
		}
		if past || done || len(evs) == 0 || r.ad.Compare(next, cur) <= 0 {
			break
		}
		cur = next
		if n >= max {
			// Only as far as was read: past it, an absence proves nothing.
			upto = cur
			break
		}
	}
	rows, err := r.st.MirrorSentInRoom(r.guild, r.net, string(rm.id), string(from), string(upto))
	if err != nil {
		return err
	}
	// A listing is not proof of a delete. Discord answers a bot that may
	// not read a channel's history with success and no messages, so a
	// listing that holds nothing proves nothing, and an absence from one
	// only nominates a message: it is deleted here when Discord, asked for
	// it alone, answers that it does not exist (review 25, G1).
	deletes := 0
	for _, row := range rows {
		if row.Deleted {
			continue
		}
		e, ok := seen[row.Mid]
		if !ok {
			if len(seen) == 0 || deletes >= reconcileDeletes {
				continue
			}
			gone, err := r.ad.Gone(ctx, rm.id, row.Mid)
			if err != nil {
				r.logf("mirror: room %s: re-check of %s: %v", rm.id, row.Mid, err)
				continue
			}
			if !gone {
				continue
			}
			deletes++
			if err := r.try(rm, Event{Kind: KindDelete, Room: rm.id, ID: row.Mid}, r.applyDelete); err != nil {
				return err
			}
			continue
		}
		// The persona of each author read: one who has not written since a
		// start, or since the bridge carried pictures, is drawn as Discord
		// now shows them, on every row of theirs, past ones too.
		if e.Kind == KindMessage && !e.Skip {
			r.persona(ctx, e.Author)
		}
		if e.Kind == KindMessage && !e.Skip && editedMS(e) > row.Edited {
			e.Kind = KindEdit
			if err := r.try(rm, e, r.applyEdit); err != nil {
				return err
			}
		} else if e.Kind == KindMessage && !e.Skip && editedMS(e) == row.Edited {
			if err := r.restoreJoiners(rm, e, row); err != nil {
				r.logf("mirror: room %s: joiners of %s: %v", rm.id, row.Mid, err)
			}
		}
		if e.HasState {
			if err := r.applyState(ctx, rm, row.Mid, &MsgState{Counts: e.Counts, Pinned: e.Pinned}); err != nil {
				r.logf("mirror: room %s: state of %s: %v", rm.id, row.Mid, err)
			}
		}
	}
	// Pins of messages older than what was read: the room's pinned list.
	// None to read from a room that lists nothing (a forum).
	if len(seen) > 0 {
		if err := r.syncPins(ctx, rm, nil, seen); err != nil {
			r.logf("mirror: room %s: pins: %v", rm.id, err)
		}
	}
	return nil
}

// describe reads the server's channel list and keeps, for the status, the
// rooms of a kind that is carried that the policy neither names nor
// declined: channels made on Discord since (9.3). The owner's device adds
// them, by itself when the owner said so (Auto "public"), or asks him.
func (r *Runner) describe(ctx context.Context) {
	sp, err := r.ad.Describe(ctx)
	if err != nil {
		r.logf("mirror: describe: %v", err)
		return
	}
	p := r.core.MirrorPolicy(r.guild, r.net)
	if p == nil {
		return
	}
	known := map[string]bool{}
	for _, rm := range p.Rooms {
		known[rm.Remote] = true
	}
	for _, id := range p.Skip {
		known[id] = true
	}
	var out []app.BridgeNewRoom
	for _, rm := range sp.Rooms {
		if known[string(rm.ID)] || (rm.Kind != "text" && rm.Kind != "announcement" && rm.Kind != "forum") {
			continue
		}
		name := chronimport.SanitizeName(rm.Name)
		if name == "" {
			name = "channel"
		}
		if rs := []rune(name); len(rs) > app.MaxBridgeNewName {
			name = string(rs[:app.MaxBridgeNewName])
		}
		nr := app.BridgeNewRoom{Remote: string(rm.ID), Name: name, Kind: rm.Kind, Private: rm.Private}
		if rm.Kind == "forum" {
			seen := map[string]bool{}
			for _, t := range rm.Tags {
				if t = app.BridgeTagName(t); t != "" && !seen[t] && len(nr.Tags) < app.MaxBridgeForumTags {
					seen[t] = true
					nr.Tags = append(nr.Tags, t)
				}
			}
			// A few of its posts, by which the owner's device finds the
			// forum an import made for it (15.7).
			if ths, err := r.ad.Threads(ctx, rm.ID, time.Time{}); err == nil {
				for _, th := range ths {
					if len(nr.Threads) == app.MaxBridgeNewThreads {
						break
					}
					nr.Threads = append(nr.Threads, string(th.ID))
				}
			}
		}
		out = append(out, nr)
		if len(out) == maxNewRooms {
			break
		}
	}
	r.mu.Lock()
	r.newRooms = out
	r.mu.Unlock()
}

// commit is step 4 of 4.3: the sent row and the cursor, together.
func (r *Runner) commit(rm *room, e Event, edited int64, deleted, move bool) error {
	return r.commitWith(rm, e, edited, deleted, move, "")
}

// commitWith is commit, keeping the message's file lines with its row.
func (r *Runner) commitWith(rm *room, e Event, edited int64, deleted, move bool, files string) error {
	cur := ""
	if move && r.ad.Compare(Cursor(e.ID), rm.cursor) > 0 {
		cur = e.ID
	}
	if err := r.st.MirrorCommit(store.MirrorSentRow{
		Guild: r.guild, Net: r.net, Mid: e.ID, Room: string(rm.id), Edited: edited, Deleted: deleted, At: r.now().Unix(), Files: files,
	}, cur); err != nil {
		return err
	}
	if cur != "" {
		rm.cursor = Cursor(cur)
	}
	rm.mu.Lock()
	rm.last = r.now().Unix()
	rm.mu.Unlock()
	return nil
}

func (r *Runner) applyMessage(rm *room, e Event) error {
	row, held, err := r.st.MirrorSent(r.guild, r.net, e.ID)
	if err != nil {
		return err
	}
	if e.Sent.IsZero() {
		// No time, no origin a client would honour: a message the adapter
		// could not read whole is passed over, not retried for ever.
		r.logf("mirror: room %s: message %s has no time; passed over", rm.id, e.ID)
		e.Skip = true
	}
	if e.Skip || (held && row.Deleted) {
		return r.commit(rm, e, row.Edited, row.Deleted, true)
	}
	in := app.MirrorInput{
		Net: r.net, Mid: e.ID, Pid: r.persona(rm.callCtx(), e.Author), Name: authorName(e.Author),
		T: e.Sent.UnixMilli(), Bot: e.Author.Bot,
	}
	if e.ReplyTo != "" {
		if in.ReplyTo, err = r.core.OnceMessageID(rm.channel, r.SendID(rm.id, e.ReplyTo, 0)); err != nil {
			return err
		}
	}
	sendID := r.SendID(rm.id, e.ID, 0)
	if e.Person {
		r.linkCodes(rm, e, in.Pid)
	}
	text := eventText(e)
	fileLines := ""
	if len(e.Files) > 0 {
		// Files are fetched and sealed only for a message not yet sent: a
		// replay after a crash finds the message, takes its file lines from
		// it, and fetches nothing (4.2).
		id, err := r.core.OnceMessageID(rm.channel, sendID)
		if err != nil {
			return err
		}
		if held, ok := r.core.MessageContent(id); ok {
			fileLines = heldFiles(held, text, shapeText(e.Text))
		} else {
			ctx := rm.callCtx()
			lines := r.files(ctx, rm, e)
			// Stopped mid-download: nothing is sent and nothing committed;
			// the next start fetches the file (review 22, F2).
			if err := ctx.Err(); err != nil {
				return err
			}
			fileLines = strings.Join(lines, "\n")
		}
	}
	body := joinBody(text, fileLines, e.Stand)
	if err := r.openThread(rm); err != nil {
		return err
	}
	if _, err := r.core.SendMirrored(rm.channel, body, sendID, in); err != nil {
		return err
	}
	if r.afterSend != nil {
		if err := r.afterSend(e); err != nil {
			return err
		}
	}
	if err := r.commitWith(rm, e, editedMS(e), false, true, fileLines); err != nil {
		return err
	}
	// Reactions and a pin it had when it was listed (a catch-up).
	if e.HasState && (len(e.Counts) > 0 || e.Pinned) {
		ctx := rm.callCtx()
		if err := r.applyState(ctx, rm, e.ID, &MsgState{Counts: e.Counts, Pinned: e.Pinned}); err != nil {
			r.logf("mirror: room %s: state of %s: %v", rm.id, e.ID, err)
		}
	}
	return nil
}

// openThread opens a thread's room here before its first message: with the
// thread's name, and a forum post's tags.
func (r *Runner) openThread(rm *room) error {
	if rm.parent == nil || rm.opened {
		return nil
	}
	th, err := r.ad.Thread(rm.callCtx(), rm.id)
	if err != nil {
		return err
	}
	if th.Parent != rm.parent.id {
		return fmt.Errorf("mirror: thread %s is not under room %s", rm.id, rm.parent.id)
	}
	if err := r.core.OpenMirroredThread(rm.parent.channel, rm.channel, th.Name, th.Tags); err != nil {
		return err
	}
	rm.opened = true
	return nil
}

// joinBody is a message's text and its file lines, as sent and as edited;
// with neither, the word for what the message was (stand), in brackets.
func joinBody(text, files, stand string) string {
	body := text
	switch {
	case files == "":
	case body == "":
		body = files
	default:
		body += "\n" + files
	}
	if strings.TrimSpace(body) == "" {
		return standIn(stand)
	}
	return body
}

// standIn is the body shown for a message with nothing the mirror carries.
func standIn(stand string) string {
	if stand == "" {
		stand = "nothing to show"
	}
	return "*(" + stand + ")*"
}

// eventText is an event's words and card as they are sent, "" for neither.
// Each is sanitised alone first: the sanitiser folds a whole text that spells a
// protected form wide, and a page's preview must not have it rewrite the words
// above. Then both as one, so nothing forms at the seam between them. That can
// still fold the whole, as a second pass reads markup the first left nested, or
// cuts a long body where a protected form begins. The words count for more than
// a preview: when they did not come through as they were, the card is left out.
//
// A code block the words leave open is closed, or it would take the card in.
// That is counted on the sanitised words: an invisible character can hide a
// fence.
func eventText(e Event) string {
	text, card := shapeText(e.Text), shapeText(e.Card)
	if card == "" {
		return text
	}
	head := closeFence(text) + "\n"
	body := shapeText(head + card)
	if text != "" && !strings.HasPrefix(body, head) {
		return text
	}
	return body
}

// closeFence ends a code block that s leaves open.
func closeFence(s string) string {
	if strings.Count(s, "```")%2 == 1 {
		return s + "\n```"
	}
	return s
}

// heldFiles is the file lines of a body that was sent: the lines at its end that
// the bridge wrote for files. What comes before them may differ from the message
// as it reads now, for a link's preview can come, change or go after the send, and
// a card taken for a file line would stand under every later edit. The words are
// taken off first when they are still there, as they can end in a line that looks
// like one.
func heldFiles(held, text, words string) string {
	rest, ok := strings.CutPrefix(held, text)
	if !ok {
		rest = strings.TrimPrefix(held, words)
	}
	lines := strings.Split(rest, "\n")
	i := len(lines)
	for i > 0 && fileLine.MatchString(lines[i-1]) {
		i--
	}
	return strings.Join(lines[i:], "\n")
}

// editedMS is the event's edit time in unix milliseconds, 0 for none.
func editedMS(e Event) int64 {
	if e.Edited.IsZero() {
		return 0
	}
	return e.Edited.UnixMilli()
}

// applyEdit applies an edit only when it is newer than the one last
// applied, so replayed and reordered edits change nothing (3.3). One of the
// same time can still bring a link's preview (applyPreview).
func (r *Runner) applyEdit(rm *room, e Event) error {
	row, held, err := r.st.MirrorSent(r.guild, r.net, e.ID)
	if err != nil {
		return err
	}
	at := editedMS(e)
	switch {
	case held && (row.Deleted || at < row.Edited):
		return nil
	case held && at == row.Edited:
		return r.applyPreview(rm, e, row)
	case at == 0:
		return nil
	case !held && r.ad.Compare(Cursor(e.ID), rm.cursor) > 0:
		// Not sent yet: its message will arrive with this text.
		return nil
	}
	// An edit that leaves no text and no file (a bot editing an embed-only
	// message) does not know what the message was: the body it has, which
	// names it, stays.
	if eventText(e) == "" && row.Files == "" && e.Stand == "" {
		return nil
	}
	target, err := r.core.OnceMessageID(rm.channel, r.SendID(rm.id, e.ID, 0))
	if err != nil {
		return err
	}
	// The files stay: an edit on Discord changes the text (review 22, F3).
	if err := r.core.EditMessage(rm.channel, target, joinBody(eventText(e), row.Files, e.Stand), "", r.editSendID(rm.id, e.ID, at)); err != nil &&
		!errors.Is(err, app.ErrTargetNotHeld) {
		// Not held: the message was never mirrored (older than the mirror,
		// passed over, or removed on Concord's side). Nothing to edit; done.
		return err
	}
	return r.commit(rm, e, at, false, false)
}

// applyPreview gives a message the card Discord added to it after it was
// sent. The words are those already here, as no edit came between, so only a
// body that differs is sent: a pin or a replay repeats the card and changes
// nothing. The row stays as it is, for the message was not edited there.
func (r *Runner) applyPreview(rm *room, e Event, row store.MirrorSentRow) error {
	if e.Card == "" || eventText(e) == "" {
		return nil
	}
	target, err := r.core.OnceMessageID(rm.channel, r.SendID(rm.id, e.ID, 0))
	if err != nil {
		return err
	}
	// Not held: passed over. Empty: deleted here.
	held, ok := r.core.MessageContent(target)
	body := joinBody(eventText(e), row.Files, e.Stand)
	if !ok || held == "" || unsigned(held) == unsigned(body) {
		return nil
	}
	// There is no edit time to tell two previews apart by, and no pair of
	// bodies does either: a card that flips A, B, A, B makes the edit A to B
	// twice, and the core applies a send id once, so the second was lost. Each
	// preview edit gets an id of its own. A repeat is still caught above: the
	// body it would write is the one held, and it is not sent.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	sendID := keyed(r.kID, "concord-bridge-preview/v2", r.guild, r.net, string(rm.id), e.ID, unsigned(held), unsigned(body), string(nonce[:]))
	if err := r.core.EditMessage(rm.channel, target, body, "", sendID); err != nil && !errors.Is(err, app.ErrTargetNotHeld) {
		return err
	}
	return nil
}

// restoreJoiners puts back the zero-width joiners of emoji sequences in a
// message mirrored before the sanitizer kept them (0.69.42): 🤦‍♂️ was stored
// as 🤦 and ♂️. Only a body that is the one it would send now with its joiners
// taken out is edited, so nothing else about a message changes, and the send
// id is the message's own, so it is done once. It reaches what the re-check
// reads: the last week's after a start, or the range the owner re-checks.
func (r *Runner) restoreJoiners(rm *room, e Event, row store.MirrorSentRow) error {
	body := joinBody(eventText(e), row.Files, e.Stand)
	if !strings.Contains(body, "\u200d") {
		return nil
	}
	target, err := r.core.OnceMessageID(rm.channel, r.SendID(rm.id, e.ID, 0))
	if err != nil {
		return err
	}
	held, ok := r.core.MessageContent(target)
	if !ok || held == "" || unsigned(held) != strings.ReplaceAll(unsigned(body), "\u200d", "") {
		return nil
	}
	sendID := keyed(r.kID, "concord-bridge-joiners/v1", r.guild, r.net, string(rm.id), e.ID)
	if err := r.core.EditMessage(rm.channel, target, body, "", sendID); err != nil && !errors.Is(err, app.ErrTargetNotHeld) {
		return err
	}
	return nil
}

// linkSignature is what Discord's file hosts put after an address: when it was
// signed, when it ends, and the signature.
var linkSignature = regexp.MustCompile(`[?&](?:(?:ex|is)=[0-9a-f]{8,}|hm=[0-9a-f]{64})`)

// unsigned is a body to compare with another. Discord signs the address of a file
// anew each time it delivers it, and that alone is no change to the message. The
// body that is sent keeps the signature, as the link does not open without it.
func unsigned(body string) string { return linkSignature.ReplaceAllString(body, "") }

// applyDelete deletes a message that was sent, and tombstones one that was
// not yet, so it never is.
func (r *Runner) applyDelete(rm *room, e Event) error {
	row, held, err := r.st.MirrorSent(r.guild, r.net, e.ID)
	if err != nil {
		return err
	}
	if held && row.Deleted {
		return nil
	}
	// Sent when there is a row, or when it is at or before the cursor (its
	// row may have been pruned).
	if held || r.ad.Compare(Cursor(e.ID), rm.cursor) <= 0 {
		target, err := r.core.OnceMessageID(rm.channel, r.SendID(rm.id, e.ID, 0))
		if err != nil {
			return err
		}
		if err := r.core.DeleteMessage(rm.channel, target); err != nil && !errors.Is(err, app.ErrTargetNotHeld) {
			return err // not held is nothing to delete: done
		}
	}
	return r.commit(rm, e, row.Edited, true, false)
}

// persona is the author's persona id, publishing the persona record when
// this run has not yet, or the name or picture changed. The picture is
// fetched from the network's file hosts and redrawn small (3.2); one that
// cannot be had is left out, and tried again no sooner than pictureRetry.
func (r *Runner) persona(ctx context.Context, a Author) string {
	r.mu.Lock()
	space := r.space
	r.mu.Unlock()
	pid := app.PersonaID(r.kPersona, r.net, space, a.ID)
	name := authorName(a)
	r.mu.Lock()
	have := r.personas[pid]
	r.mu.Unlock()
	if have == name+"\x00"+a.Picture {
		return pid
	}
	avatar, ok := r.picture(ctx, a.Picture)
	got := name + "\x00"
	if ok {
		got += a.Picture
	}
	if have == got || (!ok && strings.HasPrefix(have, name+"\x00")) {
		// The same name, and the new picture is not to be had yet: what
		// the guild holds stays, a picture it had included.
		return pid
	}
	// !ok: the picture a record of an earlier run carries stays (KeepAvatar).
	if err := r.core.PublishPersona(r.guild, app.PersonaInput{Net: r.net, Pid: pid, Name: name, Avatar: avatar, KeepAvatar: !ok, Bot: a.Bot}); err != nil {
		r.logf("mirror: persona: %v", err)
	} else {
		r.mu.Lock()
		r.personas[pid] = got
		delete(r.pictureHeld, a.Picture)
		r.mu.Unlock()
	}
	return pid
}

const (
	// pictureCap bounds an author's picture as fetched; asked for at 64
	// pixels, one is a few kilobytes.
	pictureCap = 1 << 20
	// pictureWait bounds one fetch: a message waits on its author's.
	pictureWait = 20 * time.Second
	// pictureRetry is how long a picture that could not be had is left
	// before it is fetched again.
	pictureRetry = 10 * time.Minute
	// pictureBackoff: after a fetch ran out its whole wait, no picture is
	// fetched for this long, so file hosts that do not answer cost the
	// messages of a room one wait a minute and not one for each author.
	pictureBackoff = time.Minute
)

// picture is the author's picture at url as a persona carries it. ok is
// true for no picture at all; false for one not to be had now.
func (r *Runner) picture(ctx context.Context, url string) (string, bool) {
	if url == "" {
		return "", true
	}
	r.mu.Lock()
	at, failed := r.pictureFailed[url]
	held, isHeld := r.pictureHeld[url]
	down := r.pictureDown
	r.mu.Unlock()
	if isHeld {
		return held, true // fetched, its record not yet taken (too soon after the last)
	}
	if failed && r.now().Sub(at) < pictureRetry {
		return "", false
	}
	if !down.IsZero() && r.now().Sub(down) < pictureBackoff {
		return "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fctx, cancel := context.WithTimeout(ctx, pictureWait)
	defer cancel()
	var buf bytes.Buffer
	_, err := r.ad.Fetch(fctx, MediaRef{URL: url}, &buf, pictureCap)
	uri, ok := "", false
	if err == nil {
		uri, ok = app.PersonaPortrait(buf.Bytes())
		if !ok {
			err = errors.New("not a picture that can be redrawn")
		}
	}
	if !ok {
		if ctx.Err() == nil { // stopping is no failure of the picture's
			r.mu.Lock()
			r.pictureFailed[url] = r.now()
			if errors.Is(fctx.Err(), context.DeadlineExceeded) {
				r.pictureDown = r.now()
			}
			r.mu.Unlock()
		}
		r.logf("mirror: persona picture: %v", err)
		return "", false
	}
	r.mu.Lock()
	delete(r.pictureFailed, url)
	r.pictureHeld[url] = uri
	r.mu.Unlock()
	return uri, true
}

func authorName(a Author) string {
	if n := chronimport.SanitizeName(a.Name); n != "" {
		return n
	}
	return "Discord user"
}

// Shape is a remote body as it is sent: through the importer's sanitiser
// (6.1), so no concord:// token a remote user wrote survives as a token and
// no @everyone or @here pings anyone.
func Shape(text string) string {
	if s := shapeText(text); s != "" {
		return s
	}
	return standIn("")
}

// shapeText is Shape without the stand-in for an empty body.
func shapeText(text string) string {
	s := chronimport.SanitizeContent(text)
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return inlinePicture.ReplaceAllString(s, "! [$1](data:")
}

// inlinePicture is a picture written out in a body. The reader's client draws
// one, and it would be the one picture here that did not come through the
// bridge's fetch, cleaning and seal (6.2). A space is enough to leave it text.
var inlinePicture = regexp.MustCompile(`(?i)!\[(image)\]\(data:`)

// watch looks at every room each tick. A room seen catching up for
// stuckAfter with nothing applied by its catch-up is logged with why it is
// there (what asked for the catch-up, what the worker is doing, how many
// catch-ups finished meanwhile, its last failure), and a catch-up that is
// still running is stopped, to be tried again after the failure wait.
// Then again after a wait that doubles, up to stuckLogMax.
func (r *Runner) watch() {
	now := r.now()
	paused := r.paused()
	r.mu.Lock()
	rooms := make([]*room, 0, len(r.rooms))
	for _, rm := range r.rooms {
		rooms = append(rooms, rm)
	}
	r.mu.Unlock()
	for _, rm := range rooms {
		rm.mu.Lock()
		// A failed room is still catching up (it is marked to): its
		// failures do not start its time again.
		if paused || !(rm.catching || rm.needCatch) {
			rm.shownSince, rm.catchRuns, rm.stuckNext, rm.stuckEvery, rm.lastErr = time.Time{}, 0, time.Time{}, 0, ""
			rm.mu.Unlock()
			continue
		}
		if rm.shownSince.IsZero() {
			rm.shownSince = now
		}
		from := stuckFrom(rm)
		if now.Sub(from) < stuckAfter || now.Before(rm.stuckNext) {
			rm.mu.Unlock()
			continue
		}
		rm.stuckEvery = min(max(2*rm.stuckEvery, stuckAfter), stuckLogMax)
		rm.stuckNext = now.Add(rm.stuckEvery)
		line := fmt.Sprintf("mirror: room %s: catching up for %v with nothing applied; asked by %s; %d catch-ups finished meanwhile; now %s",
			rm.id, now.Sub(from).Round(time.Second), orNone(rm.armedBy), rm.catchRuns, orNone(rm.phase))
		if rm.lastErr != "" {
			line += "; last failure: " + rm.lastErr
		}
		stop := rm.stepCancel
		if !rm.catching {
			stop = nil // waiting on a step that is not its catch-up
		}
		next := rm.stuckEvery
		rm.mu.Unlock()
		if stop != nil {
			line += "; its catch-up is stopped and tried again"
		}
		r.logf("%s; the bridge is live without it; next look in %v", line, next)
		if stop != nil {
			stop()
		}
	}
}

// stuckFrom is since when the room has been catching up with nothing
// applied by its catch-up. The caller holds rm.mu; shownSince is set.
func stuckFrom(rm *room) time.Time {
	if rm.progressAt.After(rm.shownSince) {
		return rm.progressAt
	}
	return rm.shownSince
}

func orNone(s string) string {
	if s == "" {
		return "nothing known"
	}
	return s
}

// status is the record of 1.3, without its time.
func (r *Runner) status() app.BridgeStatus {
	r.mu.Lock()
	st := app.BridgeStatus{Guild: r.guild, Instance: r.instance, State: "live", Rooms: map[string]app.BridgeRoomStatus{}}
	switch r.state {
	case "paused":
		st.State = "paused"
	case "off":
		st.State = "stopped"
	}
	for n := range r.need {
		st.Need = append(st.Need, string(n))
	}
	st.New = slices.Clone(r.newRooms)
	rooms := make([]*room, 0, len(r.rooms))
	for _, rm := range r.rooms {
		rooms = append(rooms, rm)
	}
	r.mu.Unlock()
	slices.Sort(st.Need)
	if len(st.Need) > 0 {
		st.State = "problem"
	}
	r.mu.Lock()
	down := r.gatewayDown
	r.mu.Unlock()
	if down && st.State == "live" {
		// The process runs, but Discord is not talking to it: not live.
		st.State = "waiting"
	}
	sub := map[string][]app.BridgeRoomStatus{}
	defer func() {
		for ch, list := range sub {
			rs, ok := st.Rooms[ch]
			if !ok {
				continue
			}
			for _, t := range list {
				rs.Last, rs.Behind, rs.Caught = max(rs.Last, t.Last), rs.Behind+t.Behind, rs.Caught+t.Caught
				if rs.State == "live" && t.State != "live" {
					rs.State, rs.Stuck = t.State, t.Stuck
				}
			}
			st.Rooms[ch] = rs
		}
	}()
	now := r.now()
	for _, rm := range rooms {
		rm.mu.Lock()
		rs := app.BridgeRoomStatus{State: "live", Last: rm.last, Behind: len(rm.inbox), Caught: rm.caught}
		switch {
		case st.State == "paused" || st.State == "stopped":
			rs.State = st.State
		case rm.failed:
			rs.State = "waiting"
		case rm.catching || rm.needCatch:
			rs.State = "catching-up"
			if !rm.shownSince.IsZero() {
				if from := stuckFrom(rm); now.Sub(from) >= stuckAfter {
					rs.Stuck = from.Unix()
				}
			}
		}
		rm.mu.Unlock()
		st.Queue += rs.Behind
		st.Last = max(st.Last, rs.Last)
		if rm.parent != nil {
			// A thread counts in its room's line.
			sub[rm.parent.channel] = append(sub[rm.parent.channel], rs)
			continue
		}
		st.Rooms[rm.channel] = rs
		// A stuck room is named on its own line, and holds nothing else:
		// one room cannot keep the whole bridge from live.
		if rs.State == "catching-up" && rs.Stuck == 0 && st.State == "live" {
			st.State = "catching-up"
		}
	}
	return st
}

// statusSig is what decides "something changed" for the publish rate.
func statusSig(st app.BridgeStatus) string {
	var b strings.Builder
	caught := 0
	for _, rs := range st.Rooms {
		caught += rs.Caught
	}
	// Catch-up progress counts as a change every 500 messages.
	fmt.Fprintf(&b, "%s|%v|%d|%d|", st.State, st.Need, len(st.New), caught/500)
	keys := make([]string, 0, len(st.Rooms))
	for k := range st.Rooms {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s/%v,", k, st.Rooms[k].State, st.Rooms[k].Stuck > 0)
	}
	return b.String()
}

// channelMoved reports whether the room (or thread) was mirrored into another
// channel here before, and records the one it is mirrored into now. A room
// with no record has not moved.
func (r *Runner) channelMoved(id RoomID, channel string) bool {
	key := secretRoomChannel + string(id)
	was, ok, err := r.st.MirrorSecret(key)
	if err != nil {
		return false
	}
	if ok && string(was) == channel {
		return false
	}
	_ = r.st.SetMirrorSecret(key, []byte(channel))
	return ok && len(was) > 0
}

const secretRoomChannel = "mirror.roomchan."

func heardText(t time.Time) string {
	if t.IsZero() {
		return "it started"
	}
	return t.UTC().Format(time.RFC3339)
}
