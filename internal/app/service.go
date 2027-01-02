package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/sync/singleflight"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
	cnet "github.com/ZahakJ/concord/internal/net"
	"github.com/ZahakJ/concord/internal/store"
	"github.com/ZahakJ/concord/internal/transport"
)

// Service is the orchestration layer (layer 6): it owns the identity, network
// host, gossipsub bus, MLS group-crypto engine, and encrypted store, and
// presents one UI-agnostic API. Both the headless CLI and the Wails GUI drive
// Concord exclusively through a Service.
// syncAskFunc and inviteAskFunc are the shapes of the two request transports
// tests can stand in for (Service.requestSync, Service.requestInvite).
type syncAskFunc func(ctx context.Context, to peer.ID, request []byte) ([]byte, error)
type inviteAskFunc func(ctx context.Context, to peer.AddrInfo, request []byte) ([]byte, error)

type Service struct {
	// settleMu serializes settleChannelLayout: each settle reads the log and
	// then writes channel by channel, and an older read must not land last.
	settleMu sync.Mutex
	// unlisted holds an unlisted node's proven peers and cached lookup sets
	// (unlisted.go); made on first use.
	unlistedOnce sync.Once
	unlisted     *unlistedState
	// hist: whether each guild's history has arrived yet (histsync.go).
	histOnce sync.Once
	hist     *histState
	// testMinReader, when set, is the MinReader this node's sync answers
	// claim: a test standing in for a newer build.
	testMinReader atomic.Int32
	// releaseProfile lets go of the shared profile lock (profilelock.go).
	releaseProfile func()
	// pinIx caches which archive pages hold pins (ChroniclePins).
	pinIx chroniclePinIndex
	// statIx counts each archived author's messages for the cards
	// (chronstats.go).
	statIx chronicleStatsIndex
	// moveMemo keeps the move record's passed origin checks (moverecord.go).
	moveMemo originMemo
	// chunkIx is which archive pages each guild's manifests name
	// (guildNamesChunk).
	chunkIx chronicleChunkIndex
	// forumIx is the opening messages of imported forum posts (forumarchive.go).
	forumIx archiveForumIndex
	// chronFetchTried is when each archive page no member served was asked
	// for, for "search the rest" (ChronicleFetchPages).
	chronFetchMu    sync.Mutex
	chronFetchTried map[string]time.Time
	// medIx is the archive's pictures and files for the Media tab
	// (chronmedia.go).
	medIx archiveMediaIndex
	// linkCache keeps each guild's resolved archive links (chronlink.go), and
	// linkPublishMu orders the owner's link-table editions on this device.
	linkCache     linkViewCache
	linkPublishMu sync.Mutex
	// custody is the owner's device's queue of requests on names closed to
	// them, declined in its next edition (chronlink_custody.go).
	custody custodyState
	// autoLocate is the search for the export of an archive imported
	// without an author map (chronlink_autolocate.go).
	autoLocate autoLocateState
	// nameGuard keeps each guild's folded history names and seat order
	// (nameguard.go).
	nameGuard nameGuardState
	// manifests keeps each guild's verified archive manifest (chronicle.go).
	manifests manifestCache
	// hosted: the bridge this app runs as its child, per guild, and the
	// owner's pending adoption of its correspondence (chronlink_mirror.go).
	hosted hostedBridges
	// pinv is the personal-invite host's in-process state: a lock per
	// invite and the failure budgets (pinvite.go).
	pinv pinviteState
	// album holds the attachments prepared for an album and not yet sent
	// (album.go).
	album albumState
	// ctx is the Service's own lifetime, derived from the caller's in Start and
	// cancelled first thing in Close. Every background loop, the gossipsub
	// router and each topic reader hang off it. The caller's context is NOT
	// enough: the bridge passes the application's, which outlives a logout,
	// a wipe and an unlink, so loops bound to it kept running against a
	// closed store and held the old Service alive for the rest of the process.
	ctx     context.Context
	cancel  context.CancelFunc
	dataDir string
	// closeOnce makes Close (and the self-erase's own close) close the session
	// once; erase ties the self-erase to Close (eraseGate).
	closeOnce sync.Once
	erase     *eraseGate
	// markerGone: selfRevoked found this device revoked with no device
	// marker (revokedWithoutMarker).
	markerGone bool

	id   *identity.Identity
	host *cnet.Host
	// links is the link journal (linkjournal.go); linkQ feeds it the peers
	// whose connections changed.
	links    *linkJournal
	linkQ    chan peer.ID
	linkResQ chan [2]string
	ps       *cnet.PubSub
	mls      mls.Engine
	store    *store.Store
	// peers remembers where we reached other peers, so the next launch can dial
	// them directly instead of depending on the rendezvous being alive.
	peers *PeerCache
	// offgrid carries guild messages and commits, sealed again, over links
	// that are not the internet (offgrid.go).
	offgrid *transport.Manager

	// relay is the call media relay (mediarelay.go): its server half on a
	// desktop, its client half everywhere.
	relay mediaRelay

	// What this device can say about who holds each leaf (seatcheck.go).
	seatOnce    sync.Once
	seats       *seatState
	seatKeyOnce sync.Once
	seatOwnKey  []byte

	mu             sync.RWMutex
	guilds         map[string]*domain.Guild // by guild ID
	channelToGuild map[string]string        // channel ID -> guild ID
	onMessage      []func(domain.Message)
	// Channel panels (panels.go): the receive limiter, cells waiting for
	// their anchor, counters, and the debounced change feed.
	panelRecv    panelRecvLimiter
	panelHeld    panelHeld
	panelStats   panelCounters
	onPanel      []func(channelID, panelID string)
	panelEvMu    sync.Mutex
	panelEvDue   map[string]bool
	panelResume  panelResume
	panelMissing panelNoAnchor
	panelOut     panelOut
	panelData    panelData // the volatile lane's floor and budget (panelpush.go)
	// depositsQueued counts the sends that went on to the offline members'
	// mailboxes; a frame of panel data cells does not (§11).
	depositsQueued atomic.Int64

	// inviteMu serializes the add-and-publish critical section of
	// handleInviteRequest. The owner is the sole committer, but libp2p runs one
	// handler goroutine per inbound stream, so two joiners dialing at once (e.g.
	// a group DM fanning invites to several people) would otherwise produce two
	// commits at the same epoch. Serializing keeps each add on its own epoch.
	inviteMu sync.Mutex

	// admitting holds the open admission batch per guild — the joiners that
	// will share the next commit — and admitCommitting counts, per guild, the
	// batches currently inside inviteMu, which is how a new batch's leader
	// knows a wave is already under way THERE (a commit in another guild is
	// not a reason to wait for stragglers in this one). Both guarded by
	// admitMu, which is taken INSIDE inviteMu and never the other way round.
	// See admission.go.
	admitMu         sync.Mutex
	admitting       map[string]*admissionBatch
	admitCommitting map[string]int

	// memberSets caches each guild's resolved roster (see guildMemberSet).
	// Its own mutex: the roster is read from paths that already hold mu, and
	// from the connect callback, which must not queue behind a sync.
	memberSetMu sync.Mutex
	memberSets  map[string]*memberSet

	// dmGate keeps a direct conversation's gossip between its devices
	// (dmgate.go).
	dmGate dmGate

	// syncFlight holds the catch-ups running right now (see coalesceSync),
	// under its own mutex for the same reason as memberSetMu.
	syncFlightMu sync.Mutex
	syncFlight   map[string]*syncRun
	// syncedAt is when a catch-up last completed per guild|peer, under
	// syncFlightMu: the order a guild-wide catch-up asks members in.
	syncedAt map[string]time.Time
	// requestSync is the transport a catch-up asks over; unset means the
	// host's sync protocol. Tests put a hand on it to hold a request open, or
	// to answer as some other peer would; atomic, because the service's own
	// catch-ups read it while a test swaps it.
	requestSync atomic.Pointer[syncAskFunc]
	// requestInvite is the transport a heal asks over; unset means the host's
	// invite protocol. Tests put a hand on it to see what a heal does with a
	// Welcome for the wrong group.
	requestInvite atomic.Pointer[inviteAskFunc]
	// dropLive, when set, discards a live message before it is stored: a test's
	// stand-in for gossip losing one. Never set outside tests.
	dropLive atomic.Pointer[func(domain.Message) bool]
	// held keeps live message actions that arrived before what they depend on:
	// their target row, or the readmit of their sender (heldactions.go).
	held heldActions

	// pendingDMInvites tracks DM invitees (1:1 and group) who haven't joined
	// yet (guild ID -> set of fingerprints). When such a peer later connects we
	// push them the invite, and the heal loop re-pushes periodically, so a DM
	// eventually reaches everyone even if they were offline (or the push was
	// lost) when it was made. Persisted in the settings table (see dmState).
	dmInviteMu       sync.Mutex
	pendingDMInvites map[string]map[string]bool
	// linkDMs holds the DMs this device made for "Invite by link" (guild ID
	// -> the account that redeemed the code, "" until someone has). The code
	// admits one account; see linkDMRefusal. Under dmInviteMu, persisted in
	// dmState.
	linkDMs map[string]string
	// openDMs are the group DMs this device shared on purpose with a code of
	// their own (ShareableInviteCode): their door admits whoever presents one.
	// Under dmInviteMu, persisted in dmState.
	openDMs map[string]bool
	// dmDoor is the DM door version dmState was last written under
	// (dmDoorVersion). Under dmInviteMu.
	dmDoor      int
	dmDoorLeft  []string
	dmDoorTries int

	// The contact book (contactbook.go): links, their requests, aliases, and
	// the requests this device sent. contactHostMu runs one throwaway host at
	// a time (contacthost.go).
	contactMu       sync.Mutex
	contacts        *contactBook
	contactDrained  map[string]time.Time
	contactAnswered map[string]time.Time
	contactHostMu   sync.Mutex
	contactDirty    bool // under contactMu: the book changed in a drain

	// requests holds message requests from strangers (fingerprint -> the invite
	// we are deliberately NOT redeeming yet; see request.go). Its own mutex: the
	// tray is written from the invite handler, which already calls helpers that
	// take mu. Persisted in the settings table.
	reqMu    sync.Mutex
	requests map[string]MessageRequest

	// hiddenDMs marks DM conversations the user has closed. The
	// conversation stays fully alive (MLS membership, subscriptions, history)
	// but the UI hides it until the user reopens it or a new message arrives.
	// Guarded by mu; persisted in the settings table (see dmState).
	hiddenDMs map[string]bool

	// dmPeers records which peer a 1:1 DM was created FOR (guild ID ->
	// fingerprint). It keeps the conversation identifiable even while the peer
	// hasn't joined yet (or has left), so StartDM re-opens it instead of
	// minting a duplicate. Guarded by mu; persisted (see dmState).
	dmPeers map[string]string

	// Rich presence: an auto-detected "now playing" line that overlays the manual
	// status while something is playing. activity is the current overlay (empty =
	// use the manual status); lastActivitySay is when we last put it on the wire,
	// which is what calms a scrubbed seek (see activitySeekCalm);
	// richPresenceStop cancels the poller when disabled.
	activityMu       sync.Mutex
	activity         string
	activityInfo     *Activity
	lastActivitySay  time.Time
	richPresenceStop context.CancelFunc

	// Background mode (see background.go): bg is whether the mobile shell says
	// the app is off screen; bgWake is closed on return to foreground so paced
	// loops fire immediately instead of waiting out a stretched interval.
	bgMu   sync.Mutex
	bg     bool
	bgWake chan struct{}
	// typingMu serialises the typing-topic join/leave sweep (see typing.go), so
	// two rapid screen transitions converge on the current flag instead of
	// racing to opposite answers. Never held across s.mu.
	typingMu sync.Mutex

	voiceMu    sync.Mutex
	voiceRooms map[string]context.CancelFunc // channel ID -> heartbeat stop (rooms we're IN)
	// voiceSayMu orders what this node says about its own presence: a "join"
	// (heartbeat, link-count change, reannounce) is checked against
	// voiceRooms and published under it, and so is the "leave". Without it a
	// join raced past the leave — the page's link count dropping to zero as
	// it hung up was announced a moment after the goodbye — and put the node
	// back in everybody's roster, ringing the other side for a call nobody
	// was in. Taken before voiceMu, never while holding it.
	voiceSayMu sync.Mutex
	// voiceSeq is the number on the last presence this node published
	// (nextVoiceSeqLocked); guarded by voiceSayMu.
	voiceSeq int64
	// voiceSeen: per room, per node, the number on the last presence taken
	// from it (staleVoicePresence); guarded by voiceMu.
	voiceSeen map[string]map[peer.ID]int64
	// voiceCtl: per room and control key, the number on the newest call
	// control this node said, so an older one's repeats stop
	// (repeatCallControl); guarded by voiceSayMu.
	voiceCtl map[string]int64
	// voiceLinks is, per room we are in, the media-connection count its page
	// last reported (SetVoiceLinks); guarded by voiceMu like voiceRooms.
	voiceLinks map[string]int
	// peer -> when a failed call signal to it was last logged (voiceMu).
	signalLost map[peer.ID]time.Time
	// callReach rations the lookups and dials presence may cause (voice.go).
	callReach callReach
	// signalLog replaces log.Printf for a lost call signal; tests only.
	signalLog func(string, ...any)
	// voicePeers: channel -> node -> when its last "join" was heard there;
	// voiceHolds: signals that came ahead of their sender's join (voiceroom.go).
	// Both guarded by voiceMu.
	voicePeers map[string]map[peer.ID]time.Time
	voiceHolds map[peer.ID][]voiceHeld
	// Peeks (voicepeek.go), all guarded by voiceMu:
	// voicePeekers: channel -> node -> when its last "peek" was heard there;
	// voicePeeks: the room this node is peeking at, while it is;
	// voicePeekState: per room this node is in, what its page shares for
	// peeks and whom it serves (SetVoicePeekState);
	// voiceLive: per room, what each node in it last said it shares;
	// peekRoomsHeard: per sender, the rooms it announced peeks at lately.
	voicePeekers   map[string]map[peer.ID]time.Time
	voicePeeks     map[string]*voicePeek
	voicePeekState map[string]voicePeekState
	voiceLive      map[string]map[peer.ID]voicePeekState
	peekRoomsHeard map[peer.ID]map[string]time.Time
	peekWatched    map[string]bool
	onPeekSignal   []func(from, channelID string, data []byte)
	// voiceWatched marks voice channels whose presence topic we passively listen
	// to (for every voice channel in every guild), so the sidebar can show who's
	// in a call without us having to join it — guild-wide voice presence.
	voiceWatched    map[string]bool
	onVoicePresence []func(from, fingerprint, channelID, action, target, dest string)
	onVoiceSignal   []func(from, channelID string, data []byte)

	onTyping      []func(from, channelID string, stop bool)
	onGuildUpdate []func()
	onGuildInvite []func(GuildInvite)
	onReadState   []func(channelID string, at int64)
	onHidden      []func(channelID, messageID string, hidden bool)
	onChatPrefs   []func()
	// onStory fires when a guild's stories change ("" = expiry sweep, several
	// guilds may have changed). See story.go.
	onStory []func(guildID string)
	// onChatImport fires on every beat of a running chat-export import. It is
	// the one callback here whose payload is a struct rather than scalars,
	// because a progress line is five fields that only mean anything together.
	// See chronimport.go.
	onChatImport []func(ChatImportProgress)

	// Read markers awaiting broadcast to our own devices. Coalesced (see
	// broadcastReadMarker) so a mark-all-read burst becomes ONE publish.
	readMarkMu      sync.Mutex
	pendingReadMark map[string]int64
	readMarkTimer   *time.Timer

	// "Delete for me" ops awaiting broadcast to our own devices (hide.go).
	hideMu      sync.Mutex
	pendingHide map[string]store.HideRec
	hideTimer   *time.Timer
	hideCursor  map[peer.ID]int64 // per own device: last stamp of its registers we hold

	// Browser-guest sessions (see guest.go): issued links by link id, the live
	// sessions per channel, the same sessions by id — a guest in a call is
	// addressed as the voice peer "guest:<id>" — and the visits still in the
	// handshake, by link id.
	guestMu       sync.Mutex
	guestTokens   map[string]guestToken
	guestSessions map[string][]*guestSession
	guestByID     map[string]*guestSession
	guestShakes   map[string]map[*guestHandshake]bool
	// guestDoor is the instant a channel's guest door stops being locked. A lock
	// is re-announced every few seconds while it is on (see the front end's
	// toggleCallLock), so treating it as a lease rather than a flag makes a
	// crashed or reloaded host unlock itself instead of leaving a door nobody
	// alive can open. Guarded by guestMu.
	guestDoor map[string]time.Time
	// guestSpoken is, by room, the names guest lines there were relayed
	// under (loadGuestNamesSpoken). Guarded by guestMu.
	guestSpoken map[string]map[string]bool

	// meetingLife holds the chosen expiry of each instant meeting (guild ID →
	// instant). Absent means the legacy fixed meetingTTL after creation.
	// Guarded by mu, persisted under meetingLifetimeKey.
	meetingLife map[string]time.Time

	// meetingGate orders a call joining a meeting against the sweep deciding
	// the meeting is empty (sweepExpiredMeetings): a join records itself
	// under it, and the sweep checks for a call and marks the room closing
	// under it, so a join is either seen by the check or refused after it.
	// Taken before voiceMu, guestMu and a guest's callMu, never under them.
	meetingGate    sync.Mutex
	meetingClosing map[string]bool // guild ID → being swept

	// Public booking page (see booking.go): the host's availability config,
	// the taken slots, and the receive-side rate budgets for the relayed
	// /concord/booking/1.0.0 requests. All guarded by bookingMu.
	bookingMu          sync.Mutex
	bookingCfg         bookingConfig
	bookingRecords     []bookingRecord
	bookingSlotsBucket tokenBucket
	bookingBookBucket  tokenBucket

	// Guest-opened calendar events (see eventguest.go): event ID → the
	// disposable meeting room this node hosts for it. Guarded by eventGuestMu,
	// persisted under eventGuestsKey. Local-only by design — the room, its
	// tokens and its door policy exist on the minting node alone.
	eventGuestMu sync.Mutex
	eventGuests  map[string]eventGuestRecord

	profiles map[string]Profile // fingerprint -> profile, learned from peers

	// nicks holds per-guild display-name overrides: guildID -> fingerprint ->
	// nickname. A nickname shadows the global profile name inside that guild only
	// (per-guild nicknames). Members set their own; propagated over
	// the guild-meta topic like profiles.
	nicks map[string]map[string]string

	// Governance (roles/permissions/bans). govOps is the per-guild signed op log;
	// govState is the folded result (rebuilt on every change) that the committer
	// gate and invite gate consult. Both are guarded by mu.
	govOps   map[string][]govOp
	govState map[string]GuildState
	// chanKeys caches channel keys and grants (chankeys.go); it has its own lock.
	chanKeys chanKeyState
	// audSelf caches, per guild, the audiences this account reads a channel
	// of (audience.go); audMu guards it.
	audMu   sync.Mutex
	audSelf map[string]audSelfEntry
	// govRound: the governance round a roster that gained an account starts
	// before the next send (audience.go).
	govRound govRoundState
	// botFrom: for this account, if it is a marked bot, the from-time of its
	// grant per channel as last seen (botaccess_svc.go). Guarded by exclMu.
	botFrom map[string]int64
	// botInv: bot invites this device issued, and bots waiting for the
	// owner (botinvite.go). Its own lock.
	botInv botInviteState
	// sealedWaiting holds sealed frames that arrived before their key (chanlane.go).
	sealedWaiting sealedStash
	// declaredBot is Config.Bot: this account says it is a bot.
	declaredBot bool
	// sealCaps records, per account and device (peer id), whether its last
	// hello said it reads sealed channels (chanaccess_svc.go, D7).
	sealCapMu sync.Mutex
	// pinvRetryKick wakes the waiting personal invites' retry loop
	// (pinvite_retry.go).
	pinvRetryKick chan struct{}
	pinvRetryOnce sync.Once
	// pinvJoinMu orders the person putting a waiting invite away against a
	// retry attempt writing it (pinvite_retry.go).
	pinvJoinMu sync.Mutex
	// doorCaps: what this account's own devices said of the door (door.go).
	doorCaps doorCapsState
	sealCaps map[string]map[string]int
	// headsPending: governance heads named by grants that this node has not
	// folded yet, with when to stop waiting for each (chankeys.go, P1).
	headsPending  map[string]map[string]pendingHead
	headsDistrust map[string]map[string]time.Time // minter -> distrusted until
	// botMarking dedups autoMarkBot's publishes (chanaccess_svc.go).
	botMarkMu  sync.Mutex
	botMarking map[string]bool
	resigning  map[string]bool // maybeResign in flight, per guild (botMarkMu)
	stripping  map[string]bool // stripKickedRoles in flight, per guild|member (botMarkMu)
	// ownerPins are the handovers this device has folded, per guild, and
	// ownerConflicts when it last refused a rewrite of them (ownerpin.go).
	// Loaded on first use; guarded by mu.
	ownerPins      map[string][]store.OwnerPin
	ownerConflicts map[string]int64
	// declaredBots are the accounts that have said they are bots, kept
	// across restarts (review L3). Loaded on first use; guarded by mu.
	declaredBots map[string]bool
	// agents: what this account paired and the pairing DMs it sealed
	// (agentlink.go). Loaded on first use; guarded by agentMu.
	agentMu sync.Mutex
	agents  agentState
	// govCaughtUp: a governance sync round has completed for the guild since
	// this device joined or started; only then are handovers pinned (review
	// F1). refusedOps: rewrites already refused, so each is reported once
	// (F2); ownerConflictN counts reports. preHandover: what this device held
	// when its fold made it owner (F3). All guarded by mu.
	govCaughtUp    map[string]bool
	refusedOps     map[string]map[string]bool
	ownerConflictN int
	preHandover    map[string]heldSnapshot
	// govResponders: accounts that served the guild's log since this device
	// joined or started (review G1). Guarded by mu.
	govResponders map[string]map[string]bool
	// chanExcluded marks restricted channels this account was excluded from and
	// has purged (chanlane.go, enforceExclusions).
	exclMu       sync.Mutex
	chanExcluded map[string]bool
	// govGen counts each guild's governance rebuilds, so derived answers can
	// be cached against it (allowedNow). allowedCache has its own lock.
	govGen       map[string]uint64
	allowedMu    sync.Mutex
	allowedCache map[string]allowedEntry
	// ownerUnverified marks founder-scheme guilds whose founder this device
	// could not confirm from the group (founderpin.go). While set, the log is
	// folded with no owner. Guarded by mu.
	ownerUnverified map[string]bool
	// govHashes indexes each guild's ingested op hashes for O(1) dedup, instead
	// of re-hashing the whole op log on every ingest (sync replays the full log).
	govHashes map[string]map[string]bool
	// govSigs remembers governance signatures already verified, so folding a
	// growing log does not re-verify every op on it (see govSigCache).
	govSigs govSigCache
	// govHighSeq is the highest Seq held from each signer (guild -> signer
	// fingerprint -> seq), and govTopSeq the highest from anyone. They are the
	// backdating guard's and the seq allocator's answers, maintained on ingest
	// rather than re-derived by scanning the log — see recordGovOpLocked.
	govHighSeq map[string]map[string]uint64
	govTopSeq  map[string]uint64
	// govBursts is each signer's high before its latest burst of live ops,
	// so a burst that arrives out of order is not taken for backdating.
	govBursts map[string]map[string]govBurst
	// slowSeen tracks the last ACCEPTED message time per channel|sender for
	// slow-mode enforcement, keyed on the AUTHOR's Sent stamp so every honest
	// client agrees on which message was the too-soon one. In-memory only: an
	// advisory limiter that forgets across restarts is still a limiter.
	slowSeen map[string]int64

	// outOfSync marks guilds whose MLS epoch gap could not be bridged by any
	// peer's commit log (see sync.go); the UI surfaces a re-invite hint.
	outOfSync map[string]bool
	// outOfSyncClaimed marks the guilds in outOfSync only on a peer's word
	// (setOutOfSyncClaim): they heal as usual, but their door stays open.
	outOfSyncClaimed map[string]bool
	// evicted names the guilds this device is no longer a member of, and why
	// ("removed" or "banned"). It is a TERMINAL state and deliberately hard to
	// enter: only a commit we could read that blanked our own leaf, or an
	// authorized committer answering our admission request with one of the two
	// refusals, puts a guild in here. Merely failing to decrypt never does —
	// that is being stranded, which is recoverable and must stay recoverable, or
	// the heal machinery would declare people evicted every time they missed an
	// epoch. Guarded by mu; mirrored into settings so it survives a restart.
	evicted map[string]string
	// evictedReason is the optional note from the remove_member or ban op
	// that put us out — the sentence the moderator typed. Separate from
	// evicted because the kind ("removed"/"banned") is the state machine
	// and the note is copy. Absent means they wrote nothing.
	evictedReason map[string]string
	// forkedPeers names, per guild, the members that stood strictly AHEAD of our
	// epoch and served a payload our group state could not read — the signature
	// of a fork (two divergent trees) rather than of us merely lagging. Guarded
	// by mu. The verdict is kept per PEER because as a single boolean it was
	// last-writer-wins: a member on our own branch always answers readably, so
	// it erased the verdict a member on the other branch had just set, and the
	// two halves sat apart with nobody flagged. See sync.go and heal.go.
	forkedPeers map[string]map[peer.ID]bool
	// behindSeen is, per guild, the highest epoch a member stood at while this
	// device, strictly behind it, could not be bridged there. Unlike forkedPeers
	// it does not lapse when that member goes offline, and it is persisted: it
	// is what CannotRepairHere reads. Guarded by mu. See heal.go.
	behindSeen map[string]uint64
	// takenOut marks the guilds this device owns in which it read a commit,
	// from another account's committer, that removes its own leaf. Persisted,
	// and it holds the out-of-sync flag up until a heal Join. Guarded by mu.
	// See noteTakenOut in evicted.go.
	takenOut map[string]bool
	// behindClaimed is, per guild, the highest epoch a member CLAIMED to stand
	// at ahead of this device without proof (an EpochGap, or an unreadable
	// payload with no verifiable commit). In memory only, it bars nothing.
	// Guarded by mu. See noteBehindClaim in heal.go.
	behindClaimed map[string]uint64
	// seenAhead names, per guild, the peers this device itself saw standing
	// strictly ahead of it there (an EpochGap from them, or a payload from
	// them it could not read at a higher epoch). A device of this account is
	// asked for a heal only if it is named here: after a restore this device
	// may no longer know that a sibling was unlinked, and a sibling that is
	// not ahead has nothing to give it anyway. Guarded by mu. See heal.go.
	seenAhead map[string]map[peer.ID]bool
	// lastReciprocal throttles the catch-up we start when a member tells us, in
	// its own sync request, that it stands ahead of us (see handleSyncRequest),
	// keyed guildID|peerID.
	lastReciprocal map[string]time.Time
	// ownerChainServed throttles the commit chain served to an owner's device
	// this tree does not seat (ownerchain.go), keyed guildID|peerID. Guarded
	// by mu.
	ownerChainServed map[string]ownerChainServe
	// behindPersistMu orders the writes of the persisted seen-behind latch.
	// See persistBehind.
	behindPersistMu sync.Mutex
	// lastHealed is when an automatic re-add last completed for a guild; a fresh
	// fork verdict inside forkEvidenceCooldown of it cannot route another one.
	// Guarded by mu. See heal.go.
	lastHealed map[string]time.Time
	// Last time an undecryptable message flagged a group, so a channel full of
	// unreadable traffic raises the alarm once per heal cycle rather than on
	// every packet. See flagUndecryptable.
	lastUndecryptable map[string]time.Time
	// pendingCT holds ciphertexts that arrived before the commit that would let
	// us read them (guarded by pendingCTMu, keyed by group ID). Gossip won't
	// redeliver a message, so without this a message that races its own
	// membership commit by a few milliseconds is lost until a full history
	// sync. Retried whenever the group's epoch advances; see receiveCiphertext.
	pendingCT   map[string][]pendingCipher
	pendingCTMu sync.Mutex
	// recovering dedupes concurrent recoverOutOfSync runs per guild (guarded by
	// pendingCTMu, which is convenient and uncontended).
	recovering map[string]bool
	// joining serializes JoinViaInvite per guild (guarded by joiningMu); see
	// claimJoin for why concurrent duplicate joins are actively harmful.
	joining   map[string]*sync.Mutex
	joiningMu sync.Mutex
	// offeredRetry holds, per guild, the code one of our own devices offered
	// us that we could not redeem yet (owner unreachable, owner catching up).
	// Retried on the heal tick; see retryOfferedInvites. Guarded by joiningMu;
	// in-memory, because a restart greets our devices again and they re-offer.
	offeredRetry    map[string]string
	offeredRetrying atomic.Bool
	// offerGaps holds, per device of ours, what the last offer to it had to
	// leave out, so the offer is made again (see offergap.go).
	offerGaps  map[peer.ID]*offerGap
	offerGapMu sync.Mutex
	// greetRetries holds, per device of ours, the retry of a hello that
	// failed (greetretry.go).
	greetRetries map[peer.ID]*greetRetry
	greetRetryMu sync.Mutex
	// dropOwnHellos makes this service's next n hellos to a device of ours
	// fail before they are sent, as a reset connection would, so a test can
	// lose one. Nothing in the product ever sets it.
	dropOwnHellos atomic.Int32

	// linkedDevice: this install runs on a device certificate, so the account
	// existed before it and already has a Notes somewhere (see notesGroup).
	linkedDevice bool
	// started is when Start ran; notesGrace counts from it.
	started time.Time
	// notesOffer is the latest code one of our own devices offered us for a
	// Notes group, and siblingOffered whether any of our devices has offered
	// us its groups since Start. Both guarded by joiningMu; in-memory, because
	// a restart greets our devices again and they re-offer.
	notesOffer     string
	siblingOffered bool

	// liveGaps is topic -> the peer that forwarded a message we had to drop,
	// waiting for the catch-up noteLiveGap schedules. Guarded by liveGapMu.
	liveGaps  map[string]peer.ID
	liveGapMu sync.Mutex

	// blocked is the in-memory mirror of the block list (see block.go), guarded
	// by mu. A blocked account's DM/guild invites are dropped on arrival.
	blocked map[string]bool

	// typingOn mirrors the typing-indicator preference (see typing.go), guarded
	// by mu — it is read on every keystroke's publish and on every inbound hint.
	typingOn bool
	// typingPrefMu serialises the stamped read-modify-write of the switch.
	typingPrefMu sync.Mutex

	// Receipts (see receipts.go). receiptsOn mirrors the read-receipts setting;
	// the rest is the coalescing queue for outbound acks and read receipts.
	receiptsOn     atomic.Bool
	receiptsPrefMu sync.Mutex
	receiptMu      sync.Mutex
	pendingAcks    map[string][]string
	pendingReads   map[string][2]int64
	receiptTimer   *time.Timer
	onReceipts     []func(string)

	// beatsStopped is set by Close (stopBeats). The coalescing timers for
	// receipts, hides and read markers are not armed after it, and a flush
	// that fires anyway publishes nothing. beatFlights counts the flushes
	// running now; Close waits for them after stopBeats (at most
	// closeBeatWait, see waitBeats), so none normally outlives the engine,
	// host or store. beatGate orders that count against stopBeats. The
	// re-offer and greet-retry timers (offergap.go, greetretry.go) run
	// through beat too.
	beatsStopped atomic.Bool
	beatGate     sync.Mutex
	beatFlights  sync.WaitGroup

	// gameSearchOn and gifSearchOn mirror the two off-device search switches
	// (see offdevice.go), guarded by mu. They are read at the top of the two
	// Service methods that would otherwise send what the user is typing to
	// somebody who is not a peer.
	gameSearchOn bool
	gifSearchOn  bool

	// devices records which device keys we have seen behind each contact's
	// account (fingerprint -> set of hex device keys; see devicewatch.go),
	// guarded by mu. A key appearing that isn't in the set is a device that was
	// linked into their account since we last looked.
	devices map[string]map[string]bool
	// deviceScanMu serializes noteDeviceLeaves end to end (read members, fold,
	// persist, announce): scans run from the heal tick and from every applied
	// commit, and must not interleave.
	deviceScanMu sync.Mutex
	// deviceLive is each contact's devices in the latest scan: in a group we
	// share now and not unlinked by their account (guarded by mu).
	deviceLive map[string]map[string]bool
	// deviceLiveGroups is the same per group (hex group id -> account ->
	// device keys), so a group that cannot be read in a scan keeps its last
	// set instead of dropping it. Persisted (deviceLiveKey), guarded by mu.
	deviceLiveGroups map[string]map[string]map[string]bool
	// deviceLogMu guards the read-modify-write of the contact device log, and
	// verifiedDevs: per verified contact, the devices known when verified.
	deviceLogMu  sync.Mutex
	verifiedDevs map[string]map[string]bool

	// pendingMembers[guildID][fingerprint] = people you've invited who have
	// not accepted yet. Bookkeeping for re-pushing the invite, not a roster
	// row — they do not show in the member list until they actually join.
	// Guarded by mu; persisted; cleared once they appear as a member.
	pendingMembers map[string]map[string]bool
	// pendingPushed is the last time we re-pushed an invite to each pending
	// member ("guildID|fingerprint"), so a peer who flaps in and out of reach
	// is not handed the same code on every heal tick. Guarded by mu; in-memory
	// on purpose — forgetting it across a restart costs one extra push.
	pendingPushed map[string]time.Time
	// inviteJoinNoted is "guildID|fingerprint" we already wrote a "they
	// joined" line for in the 1:1, so two roster refreshes cannot double it.
	inviteJoinNoted map[string]bool

	// announcedProfile records what we last published to each guild's meta
	// topic and which of that guild's connected members were there to hear it.
	// It exists because the announce fires on peer CONNECT and carries the
	// whole profile — an avatar and a profile banner, up to 320 KiB — so an
	// install in a dozen guilds re-broadcast the same images to every mesh on
	// every reconnect. Guarded by mu; in-memory, so a restart announces once
	// per guild, which is right.
	announcedProfile map[string]profileAnnounce

	// attachFlight collapses concurrent fetches of one attachment blob (e.g.
	// the same image rendered several times) into a single network request.
	attachFlight singleflight.Group
	// holders scores how members have answered blob requests (blobrace.go).
	holders holderScores
	// files is the large-file state: the chunk store, tickets for the local
	// endpoints, staged files and downloads (largefile.go, filexfer.go).
	files *largeFiles
	// chronicleFlight does the same for a page of a history archive, where the
	// duplication is easier to provoke: a scroll that crosses a chunk boundary
	// asks for the same megabyte from the render and from the prefetch, and both
	// arrive before either finishes. Its own group, not attachFlight's, only
	// because sharing one keyspace between two content-addressed namespaces is
	// a collision waiting for somebody to reuse an id.
	chronicleFlight singleflight.Group
	// bridgePolicies caches each guild's Discord-bridge policy (bridgepolicy.go).
	bridgePolicies bridgePolicyCache
	bridgeStatuses bridgeStatusCache
	// heldStatuses: a guild's newest bridge status that arrived before the
	// policy naming its bridge did (bridgestatus.go).
	heldStatuses heldStatusCache
	// chronNamed remembers which guild archive named each picture on the
	// archive pages read lately, so a picture fetched for one of them can be
	// pinned (chroniclepins.go). Guarded by chronNamedMu.
	chronNamedMu sync.Mutex
	chronNamed   map[string]chronicleName

	// Chat-export import (see chronimport.go). importMu guards both fields and
	// is the enforcement of one-import-at-a-time: two running at once would
	// race on creating the same channel and leave the guild with two of it.
	// scanCache holds the last export directory's dry run, keyed by directory,
	// so the wizard's live re-estimates are arithmetic rather than a re-read of
	// however many gigabytes the export is.
	importMu  sync.Mutex
	importJob *chatImportJob
	scanCache map[string]*chronimport.Stats

	// previews caches link-preview scrapes (see preview.go).
	previews *previewCache

	// Mailbox: the hybrid (ML-KEM-768 + X25519) mailbox keys, both derived
	// from the account seed, the X25519 public half older builds know us by,
	// and this device's signed advert (see mailbox.go, mailboxpq.go).
	mbxKeys   *mbxseal.Keys
	mbxPub    [32]byte
	mbxAdvert []byte
	// mbxPins mirrors the store's pinned hybrid devices, keyed by pinKey.
	// mbxPinMu guards it; writes go through the store's pin lock first.
	mbxPinMu sync.RWMutex
	mbxPins  map[string]*mbxseal.Advert
	// offers is what this device keeps about blind offers
	// (chronlink_offer_flow.go).
	offers offerState
	// mbxRequirePQ refuses classical envelopes from everyone (require_pq).
	mbxRequirePQ atomic.Bool
	// mbxNudged is when we last announced our profile to a group because a
	// member sealed us a classical envelope while carrying its own advert
	// (it has not learned our key yet). Keyed by group ID; rate limit.
	mbxNudgeMu sync.Mutex
	mbxNudged  map[string]time.Time
	// onMailboxHeld (guarded by mbxNudgeMu) hears of messages require_pq held.
	onMailboxHeld []func(account string)
	// mbxTick counts heal ticks so the mailbox sweep can run on a slower beat
	// than the loop it rides (see sweepMailbox). Only touched from that loop.
	mbxTick int
	// mbxDrains holds a *sync.Mutex per mailbox node: one reader of it at a
	// time (drainMailbox).
	mbxDrains sync.Map
	// mbxApplyMu: one node's messages are applied at a time (receiveMailboxBatch).
	mbxApplyMu sync.Mutex
	// mailTalkUntil (guarded by mailTalkMu) is how long the mailbox counts as
	// in use, and mailTalkKick wakes the loop that then reads it (mailtalk.go).
	mailTalkMu    sync.Mutex
	mailTalkUntil time.Time
	mailTalkKick  chan struct{}
	// For the tests, and guarded likewise: another pace, and a phone.
	mailTalkPace  time.Duration
	mailTalkPhone bool
	// bootstrap is read from several goroutines and can be REPLACED at runtime
	// by SetBootstrapLive, so it is only ever touched through bootstrapPeers()
	// and setBootstrapPeers() under this lock.
	bootstrapMu sync.RWMutex
	bootstrap   []peer.AddrInfo

	// Device linking (issuer side), all under linkMu. See link.go.
	//   linkOffer      the code on show; nil = none. Taken (set to nil) by the
	//                  one request that proves it.
	//   linkSpent      the secret of the code last taken, so a later request
	//                  for it hears "already used" rather than "no code".
	//   linkAsk        the device waiting for the owner's yes, or nil.
	//   linkOldDevice  a pre-0.61 device tried this code and was refused.
	//   linkWindow     the owner's time to answer; 0 = linkConfirmWindow.
	//                  Set only by tests.
	//   linkManual     opts out of testLinkAutoConfirm. Set only by tests.
	linkMu        sync.Mutex
	linkOffer     *issuedOffer
	linkSpent     []byte
	linkAsk       *linkAsk
	linkOldDevice bool
	linkWindow    time.Duration
	linkManual    bool

	// myCredential is this install's MLS leaf credential — the bare account key
	// (single-device) or this device's cert (linked). It's what we present when
	// joining a guild, so it matches our KeyPackage's leaf.
	myCredential []byte

	// deviceAccounts maps a linked device's public key (hex) to its account
	// fingerprint, learned from device certs seen in rosters/messages. It lets
	// presence() recover the ACCOUNT a device-keyed PeerID belongs to, so a
	// linked phone doesn't surface as a separate "cryptic" peer. Keyed by the
	// raw pubkey embedded in the PeerID.
	deviceMu       sync.RWMutex
	deviceAccounts map[string]string
	// revokedDevices are our own device keys we have unlinked (hex), guarded by
	// deviceMu. Kept in memory because learnDeviceCert consults it on every
	// inbound message; see unlink.go.
	revokedDevices map[string]bool
	// peerRevoked are other accounts' unlinked devices, keyed account:device
	// (hex), guarded by deviceMu; peerRevMu serialises their store writes.
	// See peerrevoke.go.
	peerRevoked map[string]bool
	peerRevMu   sync.Mutex
	// peerRevRecs is the kept set as stored (peerRevMu); peerRevLoaded is
	// false when the start could not read it, and then nothing is written.
	peerRevRecs    []*identity.DeviceRevocation
	peerRevLoaded  bool
	peerRevShareAt atomic.Uint64 // shareWindow's place among older records

	// sendOnce serialises repeated attempts at one message (SendMessageOnce).
	sendOnceMu sync.Mutex
	sendOnce   map[string]*sendOnceSlot
	// sendOnceKey is this install's secret for send-once ids (sendOnceID).
	sendOnceKey []byte
	// unsaved holds our own messages that went out but whose row could not be
	// written yet (saveOwn); a background retry stores them.
	unsavedMu sync.Mutex
	unsaved   map[string]domain.Message
	// unsavedRow is the send id of such a message whose words the page wrote
	// down: they go once it is stored (dropOutboxRow). Under unsavedMu.
	unsavedRow map[string]string
	// settledSends holds the send ids whose message is stored here and whose
	// written-down words dropOutboxRow has let go. A page that dies after the
	// send can still have a write of the row in flight; WritePageValues drops
	// it, so the words of a disappearing message do not come back. In memory
	// alone, like filesSent: a row is written only by a page of this session.
	// Two generations, so it stays bounded on a device that sends a great
	// deal (a bridge): the newer is started afresh once it holds
	// settledGeneration ids, and a late write arrives within seconds.
	settledMu    sync.Mutex
	settledSends map[string]struct{}
	settledOld   map[string]struct{}
	// filesSent holds the ids of messages that went out with files under a send
	// id, for when one is deleted and its body no longer says so (wordsAlone).
	// In memory alone: a disappeared message must not leave on disk that it had
	// a file, and a page that still holds the files ends with this session.
	filesSent sync.Map

	// regMu guards the persisted own-device registry (devices.go). Separate from
	// deviceMu on purpose: the registry writes to the store, and the in-memory
	// device→account map is read on the network thread.
	regMu sync.Mutex

	// greeted tracks who we have introduced ourselves to on their current
	// connection (hello.go), so a reconnect greets again and a burst of notifier
	// events doesn't.
	greeted greetSet
	// answered is the responder-side counterpart: one composed reply per peer
	// per connection, so reopening the stream can't be used to make us decode
	// every guild's roster over and over.
	answered greetSet
	// solicited tracks the unplaceable peers we have asked to introduce
	// themselves (solicitHello), one ask per connection: a member device pays
	// once and is placed; an outsider spamming a gossip topic pays us nothing
	// more than that one refused stream.
	solicited greetSet
	// helloSession is this run's Session in every hello (hello.go), and
	// peerSessions the last one each peer's hellos carried.
	helloSession   string
	peerSessionsMu sync.Mutex
	peerSessions   map[peer.ID]peerSession
	// ownProfile tracks which devices of the account hold which profile edit
	// (profilesync.go).
	ownProfile ownProfileSync
	// profileMu makes a profile write — a local edit, or adopting another
	// device's — one step with the stamp check that decides it.
	profileMu sync.Mutex
	// testSayProfile stands in for the profile push's hello in tests. nil in
	// the product.
	testSayProfile func(context.Context, peer.ID, []byte) ([]byte, error)
	// testNoSyncProfile makes this device ignore its own profile when a sync
	// answer carries it, so a test can watch the push lane alone. false in
	// the product.
	testNoSyncProfile atomic.Bool
	// testPushProfileOnly leaves our profile out of greetings and their
	// answers (profileOffer), so a test can watch the push lane alone.
	// false in the product.
	testPushProfileOnly atomic.Bool
	// profileSeal caches the sealed signature of the profile we announce.
	profileSeal profileSealCache

	// reaching holds the own-account devices we currently have a dial in flight
	// for (devices.go), so an unreachable phone costs one attempt at a time
	// rather than one per beat.
	reaching greetSet

	// devicesAway is "a device of this account is not here", recomputed by the
	// reach loop and read by the network layer's discovery backoff (see
	// cnet.Host.SetPeerDemand). An atomic rather than a call back into the
	// device registry: the reader is a network goroutine on a timer, and the
	// answer is already computed once a beat on the other side.
	devicesAway atomic.Bool

	// onPeerUp/onPeerDown are the UI's presence feed. They are held here, rather
	// than handed straight to the host, because a peer can be placed LATE — a
	// linked device whose certificate arrives a moment after its connection — and
	// the event has to be able to fire then. presenceShown keeps that honest: one
	// up per connection, and a down only if an up was sent. Guarded by mu.
	onPeerUp      []func(PeerPresence)
	onPeerDown    []func(PeerPresence)
	presenceShown map[peer.ID]bool

	// onUnlinked fires once this device has been told it is unlinked and has
	// tried to erase itself (with the erase's outcome), so the shell can drop
	// the session instead of leaving the UI talking to a closed store. Guarded
	// by mu.
	onUnlinked []func(error)
}

// Profile is a member's self-asserted presentation: display name, a short
// status line, an avatar (emoji and/or a small image), and an accent color.
// All decorative — the fingerprint remains the authenticated identity.
type Profile struct {
	Name   string `json:"name"`
	Status string `json:"status"` // short custom status line
	Emoji  string `json:"emoji"`
	Color  string `json:"color"`
	Avatar string `json:"avatar"` // small image as a data URI ("" = none)
	// Banner is a wide profile-header image (data URI, "" = none), like a guild
	// banner but for a person; shown on the profile card.
	Banner string `json:"banner,omitempty"`
	// Presence is the user-chosen availability: "" / "online" (default), "idle",
	// "dnd", or "invisible" (appear offline). It shades the avatar dot.
	Presence string `json:"presence,omitempty"`
	// Bio is a longer "about me" shown on the profile card.
	Bio string `json:"bio,omitempty"`
	// Birthday is the month and day ONLY, as "MM-DD". Concord never asks for,
	// accepts, or stores a birth year: a full date of birth is identifying
	// data a privacy app has no business holding. Anything that isn't a valid
	// MM-DD is dropped to "" on every path — our own edits and peers'
	// broadcasts alike (see sanitizeProfileExtras). "" = not shared.
	Birthday string `json:"birthday,omitempty"`
	// MailboxPub is this member's X25519 mailbox key, shared so others can seal
	// offline envelopes to them (see mailbox.go). Not user-facing.
	MailboxPub []byte `json:"mbx,omitempty"`
	// MailboxPQ is the signed adverts of this account's devices that open
	// hybrid envelopes (mbxseal.Advert). Pinned on arrival, never stored in
	// the profile row; older builds ignore it.
	MailboxPQ [][]byte `json:"mbxpq,omitempty"`
	// Activity is the structured rich-presence payload (now playing: art,
	// duration, position snapshot). Ephemeral — never persisted, never hashed
	// into the sync inventory, and on the wire it is the ONLY thing a change of
	// song moves. Clients render the line from it; the 🎵 status substitution
	// is local to the device doing the playing (see selfWireProfile).
	Activity *Activity `json:"activity,omitempty"`
	// Games is the member's curated game collection, shown on
	// the profile card. A name plus an optional cover URL (validated against
	// the Steam CDN allowlist) — art stays a URL, keeping broadcasts tiny.
	Games []Game `json:"games,omitempty"`
	// GamesSet says the sender is AUTHORITATIVE about Games — i.e. an empty
	// Games really means "I have none", not "I didn't send them". Because
	// Games is omitempty, those two cases are indistinguishable on the wire,
	// and treating absence as emptiness silently WIPED a real collection when
	// another device adopted the profile (see AdoptLinkedProfile). A build
	// that predates this field never sets it, so its silence is now read as
	// "don't touch my games" instead of "delete them".
	GamesSet bool `json:"gamesSet,omitempty"`
	// Color2 pairs with Color to form the profile's gradient theme
	// (Nitro-style). Empty = single-color/default rendering.
	Color2 string `json:"color2,omitempty"`
	// Frame is a decorative avatar ring, by enum id (see validFrame) — art is
	// pure client-side CSS (several are ANIMATED), so the broadcast stays a
	// few bytes no matter how fancy it looks.
	Frame string `json:"frame,omitempty"`
	// Effect is a card-wide flourish by enum id (see validEffect): animated
	// gradient banners, sparkles, sheen. Also pure CSS.
	Effect string `json:"effect,omitempty"`
	// Style holds the fine-grained knobs (ring speed/direction/glow, banner
	// gradient angle…). One small struct so the profile broadcast gains one
	// short JSON object, not a dozen fields.
	Style *Style `json:"style,omitempty"`
	// UpdatedAt is when the profile's OWNER last edited it (UnixMilli; 0 =
	// legacy/unknown). It is what lets the account's own devices converge on
	// the newest edit (last-writer-wins) and what stops a stale relay from
	// rolling a profile back. Advisory metadata — never rendered.
	UpdatedAt int64 `json:"updatedAt,omitempty"`
	// Bot is the account's own declaration that it is a bot (concord --bot).
	// It decides nothing by itself: a moderator's client turns it into a
	// governance bot mark (chanaccess.go, D6). Like Activity it is live-only:
	// never stored, never digested, never in the signed profile record.
	Bot bool `json:"bot,omitempty"`
}

// Style is the dial-set behind the banner, plus the legacy ring and
// decoration fields. Every value is an enum or a bounded number — never free
// text or a URL — so a hostile peer's profile can't inject anything into the
// CSS we render it with.
//
// Avatar rings, decorations and card effects were removed from the client.
// Only Angle and Fill are drawn. The other fields stay so that older peers
// still parse our profile and we still parse theirs: they are validated and
// relayed for older peers, never drawn here, and this build's profile editor
// writes them empty.
type Style struct {
	// Legacy ring animation dials.
	Speed string `json:"speed,omitempty"` // slow | normal | fast
	Dir   string `json:"dir,omitempty"`   // cw | ccw
	Glow  string `json:"glow,omitempty"`  // off | soft | strong
	Width int    `json:"width,omitempty"` // ring thickness, 1..5
	// Banner.
	Angle int    `json:"angle,omitempty"` // gradient angle, 0..360
	Fill  string `json:"fill,omitempty"`  // gradient | solid  (when no image)
	// Legacy: what orbited the avatar on an orbit ring, an emoji or a 64px
	// sprite (data URI).
	Sat string `json:"sat,omitempty"`
	// Legacy: the Gradient ring's colourway id.
	Pal string `json:"pal,omitempty"`
	// Legacy: the worn decoration's id.
	Dec string `json:"dec,omitempty"`
	// Legacy: a profile-card frame id.
	Cf string `json:"cf,omitempty"`
	// Legacy: the colourway a decoration was painted in, a preset id and
	// never a colour.
	Dc string `json:"dc,omitempty"`
}

// maxSatBytes caps the orbiting sprite. The frontend bakes it to 64×64 PNG
// (~2-8KB); this leaves headroom without letting a peer ship a megabyte in a
// field that renders on everyone's screen.
const maxSatBytes = 32 * 1024

// validSat: a short emoji, or a small image data URI. Rejecting everything else
// matters because this string comes from PEERS and ends up in an <img src>.
func validSat(s string) bool {
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "data:") {
		return validImageDataURI(s, maxSatBytes)
	}
	return len(s) <= 16 && utf8.ValidString(s) && !strings.ContainsAny(s, "\"'<>\\;()")
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// sanitizeStyle bounds every dial (and drops the struct when it's all
// defaults, so a plain profile stays byte-identical to before).
func sanitizeStyle(st *Style) *Style {
	if st == nil {
		return nil
	}
	out := Style{}
	if oneOf(st.Speed, "slow", "normal", "fast") {
		out.Speed = st.Speed
	}
	if oneOf(st.Dir, "cw", "ccw") {
		out.Dir = st.Dir
	}
	if oneOf(st.Glow, "off", "soft", "strong") {
		out.Glow = st.Glow
	}
	if st.Width >= 1 && st.Width <= 5 {
		out.Width = st.Width
	}
	if st.Angle >= 0 && st.Angle <= 360 {
		out.Angle = st.Angle
	}
	if oneOf(st.Fill, "gradient", "solid") {
		out.Fill = st.Fill
	}
	if validSat(st.Sat) {
		out.Sat = st.Sat
	}
	if validID(st.Pal) {
		out.Pal = st.Pal
	}
	if validID(st.Dec) {
		out.Dec = st.Dec
	}
	if validID(st.Cf) {
		out.Cf = st.Cf
	}
	if validID(st.Dc) {
		out.Dc = st.Dc
	}
	if out == (Style{}) {
		return nil
	}
	return &out
}

func stylesEqual(a, b *Style) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// validColor admits "" or a #hex color — profile colors render into inline
// CSS, so anything else from a peer is dropped.
var hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)

func validColor(c string) bool { return c == "" || hexColorRe.MatchString(c) }

// validFrame admits a legacy avatar-ring id. This build draws no rings, but
// older peers still send and read the field, and an older client looks the id
// up in its ring table and puts it inside CSS — so it is held to a strict
// charset before we relay it.
func validFrame(f string) bool {
	if f == "" {
		return true
	}
	if len(f) > 32 || reservedID(f) {
		return false
	}
	for _, r := range f {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
			return false
		}
	}
	return true
}

// validEffect admits a bounded profile-card effect id. The UI no longer draws
// effects, but older profiles still carry the field and SetProfile still
// accepts it so a round-trip cannot wipe a value a later build might read.
// Same charset as validFrame: keep the value out of CSS.
func validEffect(e string) bool {
	return validFrame(e)
}

// sanitizeProfileExtras bounds the newer decorative fields, for our own edits
// and peers' broadcasts alike.
func sanitizeProfileExtras(p *Profile) {
	// Both accent colors render into inline CSS (Avatar, ProfilePopover). An
	// unvalidated primary Color like "red;background-image:url(https://evil/px)"
	// is a stored-CSS injection that fires an external fetch — deanonymizing every
	// viewer's IP — the moment the member list opens. Hold Color to the same #hex
	// gate as Color2.
	if !validColor(p.Color) {
		p.Color = ""
	}
	if !validColor(p.Color2) {
		p.Color2 = ""
	}
	if !validFrame(p.Frame) {
		p.Frame = ""
	}
	if !validEffect(p.Effect) {
		p.Effect = ""
	}
	p.Style = sanitizeStyle(p.Style)
	// previous rune boundary so a multi-byte glyph is dropped whole, not torn
	// into invalid UTF-8.
	// Birthday: exactly "MM-DD" or nothing. A malformed value — including
	// anything long enough to be smuggling a year — is dropped outright, never
	// trimmed into shape: guessing which part of a bad string was the day is
	// how a year would sneak into storage.
	if !birthdayRe.MatchString(strings.TrimSpace(p.Birthday)) {
		p.Birthday = ""
	} else {
		p.Birthday = strings.TrimSpace(p.Birthday)
	}
}

// Game is one entry in a member's game collection.
type Game struct {
	Name  string `json:"name"`
	Cover string `json:"cover,omitempty"` // https box-art URL (Steam CDN only)
}

// maxGames caps the game collection — generous (a library, not a top-10), but
// still bounded: entries ride every profile broadcast, and a worst-case entry
// (64B name + 300B cover URL) × 100 stays ~36KB, well inside the gossip frame
// budget. maxGameNameBytes bounds each name; maxGameCoverBytes the cover URL.
const (
	maxGames          = 100
	maxGameNameBytes  = 64
	maxGameCoverBytes = 300
)

// validArtURL admits album-art URLs only from known music CDNs (https). The
// allowlist is what lets clients render art by DEFAULT: a peer
// broadcasting an Activity cannot point ArtURL at a host they control and
// harvest the IP of everyone who views their profile. Anything else is
// dropped — the card falls back to the 🎵 placeholder.
func validArtURL(u string) bool {
	if u == "" || len(u) > maxArtURLBytes || !strings.HasPrefix(u, "https://") {
		return false
	}
	rest := strings.TrimPrefix(u, "https://")
	host, _, _ := strings.Cut(rest, "/")
	host, _, _ = strings.Cut(strings.ToLower(host), ":") // strip any port
	for _, suffix := range []string{
		".scdn.co",                   // Spotify
		".spotifycdn.com",            // Spotify
		".ytimg.com",                 // YouTube
		".googleusercontent.com",     // YouTube Music / Google
		".mzstatic.com",              // Apple Music
		".bcbits.com",                // Bandcamp
		".sndcdn.com",                // SoundCloud
		".coverartarchive.org",       // MusicBrainz
		".archive.org",               // MusicBrainz art storage
		".steamstatic.com",           // Steam (game soundtracks)
		".fanart.tv",                 // Kodi/Plex scrapers
		".plex.direct",               // Plex
		".last.fm",                   // Last.fm
		".lastfm.freetls.fastly.net", // Last.fm CDN
	} {
		if strings.HasSuffix(host, suffix) || host == strings.TrimPrefix(suffix, ".") {
			return true
		}
	}
	return false
}

// validBanner admits an image data URI or a preset id ("preset:galaxy"). The
// preset id is rendered into CSS on every viewer's machine, so it is held to
// a strict charset — a peer must never be able to smuggle CSS through it.
// validID admits the short lowercase ids we mint ourselves (ring palettes,
// banner presets). Peers send these and we interpolate them into CSS class
// names / lookups, so anything outside [a-z0-9-] is rejected outright.
func validID(id string) bool {
	if id == "" {
		return true
	}
	if len(id) > 32 || reservedID(id) {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
			return false
		}
	}
	return true
}

// reservedID reports an id that is a member name of every JavaScript object.
// The clients look cosmetic ids up in tables keyed by id, so an id is only
// ever meaningful when it names an entry, and none of these ever will.
// Compared case-insensitively: some lookups lowercase first.
func reservedID(id string) bool {
	switch strings.ToLower(id) {
	case "constructor", "__proto__", "tostring", "valueof", "hasownproperty",
		"isprototypeof", "propertyisenumerable", "tolocalestring",
		"__definegetter__", "__definesetter__", "__lookupgetter__", "__lookupsetter__":
		return true
	}
	return false
}

// validImageDataURI enforces a STRICT data-URI shape: a known raster image type
// followed by base64. This matters because a banner is interpolated into a CSS
// url("…") — a value like `data:image/svg+xml,x");background:url(//attacker)` is
// still "data:image/…" but breaks out of the quotes and injects CSS that fetches
// an attacker URL (deanonymizing every viewer). Restricting to base64 raster
// images admits exactly what the app itself produces (canvas.toDataURL) while
// making the quote/paren/semicolon breakout characters impossible.
func validImageDataURI(u string, maxLen int) bool {
	if len(u) > maxLen {
		return false
	}
	rest, ok := strings.CutPrefix(u, "data:image/")
	if !ok {
		return false
	}
	meta, b64, ok := strings.Cut(rest, ",")
	if !ok {
		return false
	}
	typ, enc, ok := strings.Cut(meta, ";")
	if !ok || enc != "base64" {
		return false
	}
	if !oneOf(typ, "png", "jpeg", "jpg", "gif", "webp") {
		return false
	}
	for _, r := range b64 {
		if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') &&
			!(r >= '0' && r <= '9') && r != '+' && r != '/' && r != '=' {
			return false
		}
	}
	return b64 != ""
}

func validBanner(b string) bool {
	if b == "" {
		return true
	}
	if strings.HasPrefix(b, "data:") {
		return validImageDataURI(b, maxProfileBannerBytes)
	}
	id, ok := strings.CutPrefix(b, "preset:")
	if !ok || id == "" || len(id) > 32 || reservedID(id) {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
			return false
		}
	}
	return true
}

// validGameCover admits only the Steam images Concord itself puts on a game:
// the portrait library art of a store app (the cover, games.go) and the
// capsule the store search returns (the thumbnail), on Steam's image CDNs.
// This is a security gate, not pedantry: covers arrive in PEERS' profile
// broadcasts and render as <img> for everyone, so without an allowlist a peer
// could plant a tracking URL that leaks every viewer's IP to a host they
// control. The path is held as tightly as the host (review 37, B3): any path
// on a Steam host was also any page of the storefront, whose own logs see the
// viewer and whatever the path carries. The page's img-src names the same
// hosts (frontend/index.html; csp.test.mjs holds the two lists together).
func validGameCover(u string) bool {
	if u == "" || len(u) > maxGameCoverBytes {
		return false
	}
	for _, prefix := range []string{
		"https://cdn.cloudflare.steamstatic.com/",
		"https://cdn.akamai.steamstatic.com/",
		"https://shared.cloudflare.steamstatic.com/",
		"https://shared.akamai.steamstatic.com/",
	} {
		if rest, ok := strings.CutPrefix(u, prefix); ok {
			return gameCoverPath.MatchString(rest)
		}
	}
	return false
}

// gameCoverPath is the path of a cover or a thumbnail after the host:
// steam/apps/<id>/library_600x900.jpg, or the store's
// store_item_assets/steam/apps/<id>/[<hash>/]capsule_231x87.jpg?t=<stamp>.
var gameCoverPath = regexp.MustCompile(`^(store_item_assets/)?steam/apps/[0-9]{1,10}/([0-9a-f]{40}/)?(library_600x900|capsule_231x87)\.jpg(\?t=[0-9]{1,12})?$`)

// sanitizeGames normalizes a game collection: trimmed, non-empty, deduped
// (case-insensitively), names bounded, covers allowlisted, at most maxGames
// entries. Applied to our own edits and to peers' broadcasts alike.
func sanitizeGames(games []Game) []Game {
	seen := map[string]bool{}
	var out []Game
	for _, g := range games {
		g.Name = strings.TrimSpace(g.Name)
		if g.Name == "" {
			continue
		}
		g.Name = clampBytes(g.Name, maxGameNameBytes)
		if !validGameCover(g.Cover) {
			g.Cover = ""
		}
		key := strings.ToLower(g.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, g)
		if len(out) == maxGames {
			break
		}
	}
	return out
}

// encodeStyle/decodeStyle persist the style dials as one small JSON blob.
func encodeStyle(st *Style) string {
	st = sanitizeStyle(st)
	if st == nil {
		return ""
	}
	b, err := json.Marshal(st)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeStyle(raw string) *Style {
	if raw == "" {
		return nil
	}
	var st Style
	if json.Unmarshal([]byte(raw), &st) != nil {
		return nil
	}
	return sanitizeStyle(&st)
}

// decodeGames parses a persisted game list. It tolerates the pre-cover format
// (a bare JSON array of name strings) so nothing is lost across the upgrade.
func decodeGames(raw string) []Game {
	if raw == "" {
		return nil
	}
	var games []Game
	if json.Unmarshal([]byte(raw), &games) == nil && len(games) > 0 && games[0].Name != "" {
		return games
	}
	var names []string
	if json.Unmarshal([]byte(raw), &names) == nil {
		for _, n := range names {
			games = append(games, Game{Name: n})
		}
		return games
	}
	return nil
}

// maxAvatarBytes caps the avatar data URI so profile broadcasts stay far below
// the gossipsub frame limit (the UI downscales to ~96px JPEG, typically <10 KB).
const maxAvatarBytes = 64 * 1024

// maxProfileBannerBytes caps a user's profile banner. Larger than the avatar
// (it's a wide header) but still bounded so profile broadcasts stay reasonable;
// the UI downscales before sending.
const maxProfileBannerBytes = 256 * 1024

// maxNameBytes bounds self-asserted display names and per-guild nicknames so a
// peer can't publish a pathologically long string over the meta topic.
const maxNameBytes = 64

// maxTitleBytes bounds a forum post's title. A post's title IS its channel
// name, which is why it used to share maxNameBytes — but 64 bytes is a name,
// not a question. It is 32 Arabic characters, 21 Devanagari, 16 emoji, and the
// seeded board carries an ordinary support-desk headline ("Can we get a
// dark-mode toggle that is not tied to the system theme?") that does not fit in
// it. Most forums allow 100–200; this is the top of that range, still small
// enough that a title stays a title on a 390px card.
const maxTitleBytes = 200

// maxBioBytes bounds the profile "about me" so profile broadcasts stay small.
const maxBioBytes = 600

// clampBytes trims s to at most max bytes WITHOUT splitting a rune.
//
// Every one of these caps used to be `s = s[:max]`, and a byte slice through a
// multi-byte character produces invalid UTF-8 — which was then stored, signed
// and replicated to every member, so one over-long Arabic category name painted
// a literal `�` in every device's sidebar for good. `AB ورشة الترجمة والتدقيق
// اللغوي العربية` is 39 characters and 71 bytes: two bytes over the 64-byte
// name cap, and the cut landed inside the ع.
//
// A cap in bytes is the right unit here — these bound what goes on the wire,
// and the wire counts bytes — so the fix is not to count characters, it is to
// stop cutting between them. Nothing is appended: an ellipsis would push the
// result back over the budget the caller just asked for.
func clampBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	// Walk back to the start of the rune that straddles the boundary. A UTF-8
	// continuation byte is 10xxxxxx; the lead byte is anything else.
	end := max
	for end > 0 && s[end]&0xC0 == 0x80 {
		end--
	}
	return s[:end]
}

// birthdayRe admits a month-day pair only ("MM-DD", "01".."12" / "01".."31").
// Deliberately no year group: even if a peer broadcasts one, it must never be
// stored or re-gossiped — the shape itself is the privacy guarantee.
var birthdayRe = regexp.MustCompile(`^(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`)

// PeerPresence is a UI-facing view of a connected peer.
type PeerPresence struct {
	PeerID      string `json:"peerId"`
	Fingerprint string `json:"fingerprint"`
}

// Config configures a Service.
type Config struct {
	// DataDir is where the keystore and database live.
	DataDir string
	// mailboxClassicalOnly makes this service behave, for the mailbox, like a
	// build from before envelope version 2: no advert, version 1 only. Tests
	// use it to stand in for an older peer.
	mailboxClassicalOnly bool
	// mlsClassicalOnly makes this service's MLS engine behave like a build
	// from before the post-quantum welcome (mls.Options.Classical). Tests
	// only.
	mlsClassicalOnly bool
	// Passphrase unlocks the identity keystore.
	Passphrase string
	// Bot declares this account a bot (concord --bot): its profile says so,
	// and a moderator's client marks it at admission (chanaccess.go, D6).
	Bot bool
	// DeviceSlotID and DeviceSecret, when DeviceSecret is set, unlock it
	// through the phone's fingerprint slot instead (identity/deviceslot.go).
	// That path opens an existing keystore only: it never creates one.
	DeviceSlotID []byte
	DeviceSecret []byte
	// DisableMDNS turns off LAN discovery; tests set it for determinism.
	DisableMDNS bool
	// Unlisted keeps this node out of the rendezvous listing
	// (docs/UNLISTED.md), whatever the saved net config says. The headless
	// binary sets it from CONCORD_UNLISTED.
	Unlisted bool
	// BootstrapPeers are multiaddrs of rendezvous/relay nodes for internet-wide
	// discovery. When any are set, the DHT is enabled.
	BootstrapPeers []string

	// listenAddrs and blockedIPs shape reachability for tests in this package:
	// pinning each device to its own loopback alias and blocking the other's
	// simulates two NATs whose only shared path is a relay circuit. Unexported
	// on purpose — no production caller can reach them.
	listenAddrs []string
	blockedIPs  []string
	// wrapMLS, when set, wraps the MLS engine before the service uses it, so a
	// test in this package can make one operation fail. Unexported for the
	// same reason as the two above.
	wrapMLS func(mls.Engine) mls.Engine
}

// testListenAddrs is where a Service listens when its Config names no listen
// addresses. Only a _test.go file sets it (to loopback), so this package's
// tests never bind every interface; production leaves it nil and keeps the
// network package's defaults.
var testListenAddrs []string

// listenAddrsFor is cfg's own listen addresses, else testListenAddrs.
func listenAddrsFor(cfg Config) []string {
	if len(cfg.listenAddrs) > 0 {
		return cfg.listenAddrs
	}
	return testListenAddrs
}

// Start loads (or creates) the identity, then brings up storage, networking
// (with LAN discovery), gossipsub, and the MLS engine, and restores any
// previously-joined guilds. The returned Service must be Closed by the caller.
func Start(parent context.Context, cfg Config) (svc *Service, err error) {
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		if svc == nil {
			cancel()
		}
	}()
	// An erase of this device that began and did not finish is finished
	// before anything here is opened or created.
	if unlinked, err := finishInterruptedErase(cfg.DataDir); err != nil {
		return nil, err
	} else if unlinked {
		return nil, ErrDeviceUnlinked
	}
	// Held for the Service's life, so a command that must be alone on the
	// profile can tell the app is running (profilelock.go).
	releaseProfile := func() {}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err == nil {
		releaseProfile = holdProfile(cfg.DataDir)
	}
	defer func() {
		if svc == nil {
			releaseProfile()
		}
	}()
	var id *identity.Identity
	var freshIdentity bool
	if cfg.DeviceSecret != nil {
		id, err = identity.OpenWithDeviceSlot(keystorePathIn(cfg.DataDir), cfg.DeviceSlotID, cfg.DeviceSecret)
	} else {
		id, freshIdentity, err = identity.LoadOrCreate(keystorePathIn(cfg.DataDir), cfg.Passphrase)
	}
	if err != nil {
		return nil, fmt.Errorf("app: open identity: %w", err)
	}
	removeLeftoverEraseRecord(cfg.DataDir)

	st, err := store.Open(dbPathIn(cfg.DataDir), deriveStoreKey(id))
	if err != nil {
		return nil, fmt.Errorf("app: open store: %w", err)
	}
	capStoredReadMarks(st, time.Now())

	// Bootstrap sources, in precedence order: explicit config (env) first, then
	// the saved connection settings (set in-app on the login screen).
	netCfg := LoadNetConfig(cfg.DataDir)
	bootstrapAddrs := cfg.BootstrapPeers
	if len(bootstrapAddrs) == 0 {
		bootstrapAddrs = netCfg.Bootstrap
	}
	bootstrap, err := parseBootstrapPeers(bootstrapAddrs)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	bootstrap = withBuiltInDoors(bootstrap)
	// Peers we have met before are discovery we own outright: they need no
	// rendezvous, no DHT and no server, and they are why an existing group of
	// friends keeps working after the rendezvous dies.
	peerCache := LoadPeerCache(cfg.DataDir)
	remembered := peerCache.AddrInfos()
	// Linked-device mode: if a device marker is present and verifies, this
	// install uses its own device key for the libp2p PeerID and its device cert
	// as the MLS credential. Absent → default single-device behavior (account-key
	// PeerID, bare account credential), unchanged.
	marker, linked := loadDeviceMarker(cfg.DataDir, id.PublicKey(), id.DevicePublicKey())
	var hostKey ed25519.PrivateKey
	if linked {
		hostKey = id.DeviceKey()
	}
	unlisted := cfg.Unlisted || netCfg.Unlisted
	publicDHT := netCfg.PublicDHT
	if unlisted && publicDHT {
		// Unlisted wins: its lookups sent to public servers would tell
		// strangers whom it is looking for.
		log.Printf("concord/app: unlisted, so the public DHT stays off")
		publicDHT = false
	}
	host, err := cnet.New(ctx, cnet.Config{
		Identity: id,
		HostKey:  hostKey,
		Unlisted: unlisted,
		// mDNS would announce an unlisted node to everyone on the LAN.
		EnableMDNS:      !cfg.DisableMDNS && (!unlisted || netCfg.UnlistedLAN),
		ListenPort:      netCfg.ListenPort,
		EnableDHT:       wantDHT(bootstrap, publicDHT, remembered),
		BootstrapPeers:  bootstrap,
		PublicBootstrap: publicDHT,
		RememberedPeers: remembered,
		ListenAddrs:     listenAddrsFor(cfg),
		BlockedIPs:      append(append([]string(nil), cfg.blockedIPs...), e2eBlockedIPs()...),
	})
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("app: start network: %w", err)
	}

	ps, err := host.NewPubSub(ctx)
	if err != nil {
		_ = host.Close()
		_ = st.Close()
		return nil, fmt.Errorf("app: start pubsub: %w", err)
	}
	mlsDir, err := mlsDirIn(cfg.DataDir)
	if err != nil {
		_ = host.Close()
		_ = st.Close()
		return nil, fmt.Errorf("app: mls storage dir: %w", err)
	}
	// Persistent MLS storage + a deterministic signing key give full restart
	// recovery: group state from disk, signing key reproduced, so a restarted
	// node can both receive and send. mlsIdentity selects the account-key
	// credential (default) or the device cert + device signing key (linked).
	mlsCred, mlsSigning := mlsIdentity(id, marker)
	var engine mls.Engine
	engine, err = mls.NewWith(mlsCred, mlsSigning, mlsDir, mls.Options{Classical: cfg.mlsClassicalOnly})
	if err != nil {
		_ = host.Close()
		_ = st.Close()
		return nil, fmt.Errorf("app: start mls: %w", err)
	}
	// Groups stored by a build before 0.69.15 still hold the epoch's
	// encryption_secret; rewrite them now rather than at their next message,
	// which for an idle conversation may never come (review 37, S1). Once per
	// device: the sweep leaves a marker. A failure leaves those groups to
	// convert at their next save, as before.
	if n, err := mls.SweepStoredGroups(ctx, engine, mlsDir); err != nil {
		log.Printf("concord/app: rewriting older MLS group state: %d rewritten, %v", n, err)
	}
	if cfg.wrapMLS != nil {
		engine = cfg.wrapMLS(engine)
	}
	// The off-grid links (offgrid.go): keyed from the MLS exporter, shown
	// what this device publishes, and started at the end of Start, only the
	// ones the user switched on.
	offgrid := newOffGrid(ctx, cfg.DataDir, engine)
	engine = offgridEngine{Engine: engine, m: offgrid}
	ps.SetPublishTee(offgrid.Send)

	s := &Service{
		mailTalkKick:     make(chan struct{}, 1),
		releaseProfile:   releaseProfile,
		linkedDevice:     linked,
		started:          time.Now(),
		helloSession:     newHelloSession(),
		ctx:              ctx,
		cancel:           cancel,
		dataDir:          cfg.DataDir,
		id:               id,
		host:             host,
		ps:               ps,
		offgrid:          offgrid,
		mls:              engine,
		myCredential:     mlsCred,
		store:            st,
		peers:            peerCache,
		guilds:           map[string]*domain.Guild{},
		channelToGuild:   map[string]string{},
		pendingDMInvites: map[string]map[string]bool{},
		linkDMs:          map[string]string{},
		openDMs:          map[string]bool{},
		contactDrained:   map[string]time.Time{},
		contactAnswered:  map[string]time.Time{},
		hiddenDMs:        map[string]bool{},
		dmPeers:          map[string]string{},
		requests:         map[string]MessageRequest{},
		devices:          map[string]map[string]bool{},
		voiceRooms:       map[string]context.CancelFunc{},
		voiceWatched:     map[string]bool{},
		profiles:         map[string]Profile{},
		nicks:            map[string]map[string]string{},
		govOps:           map[string][]govOp{},
		govState:         map[string]GuildState{},
		ownerUnverified:  map[string]bool{},
		slowSeen:         map[string]int64{},
		govHashes:        map[string]map[string]bool{},
		govHighSeq:       map[string]map[string]uint64{},
		govTopSeq:        map[string]uint64{},
		admitting:        map[string]*admissionBatch{},
		admitCommitting:  map[string]int{},
		memberSets:       map[string]*memberSet{},
		meetingLife:      map[string]time.Time{},
		outOfSync:        map[string]bool{},
		evicted:          map[string]string{},
		evictedReason:    map[string]string{},
		forkedPeers:      map[string]map[peer.ID]bool{},
		behindSeen:       map[string]uint64{},
		takenOut:         map[string]bool{},
		behindClaimed:    map[string]uint64{},
		seenAhead:        map[string]map[peer.ID]bool{},
		lastReciprocal:   map[string]time.Time{},
		lastHealed:       map[string]time.Time{},
		blocked:          map[string]bool{},
		pendingMembers:   map[string]map[string]bool{},
		announcedProfile: map[string]profileAnnounce{},
		pendingPushed:    map[string]time.Time{},
		inviteJoinNoted:  map[string]bool{},
		previews:         newPreviewCache(),
		bootstrap:        bootstrap,
		erase:            newEraseGate(),
		declaredBot:      cfg.Bot,
	}
	// A direct conversation's gossip goes only to its devices (dmgate.go).
	ps.SetPeerGate(s.dmGateAllows)
	if err := s.initMailboxKeys(cfg.mailboxClassicalOnly); err != nil {
		_ = host.Close()
		_ = st.Close()
		return nil, fmt.Errorf("app: mailbox keys: %w", err)
	}
	ps.OnOverflow(s.noteLiveGap)

	// Before ANYTHING else reads the account: has this device been unlinked?
	// A previous session was told and did not finish erasing, or the record
	// survived a crash. Checked here rather than at the end of Start so a revoked
	// install never serves a roster, answers a sync, or joins a topic.
	s.loadRevoked()
	s.loadPeerRevoked()
	// A revocation of this device whose marker cannot be read now is not a
	// device that was never linked: it is not opened. wipeSelf checks again
	// under the keystore lock and says what it found.
	if revoked, cannotTell := s.selfRevoked(); revoked || cannotTell != nil {
		if err := s.wipeSelf(); err != nil {
			return nil, err
		}
		return nil, ErrDeviceUnlinked
	}

	// Restore learned member profiles so names survive restarts (they are also
	// repaired by invite handshakes and history sync, but this avoids a window
	// of fingerprint-only names right after unlock).
	if m, err := st.DeclaredBots(); err == nil {
		s.declaredBots = m
	}
	if rows, err := st.Profiles(); err == nil {
		for _, r := range rows {
			p := Profile{Name: r.Name, Status: r.Status, Emoji: r.Emoji, Color: r.Color, Avatar: r.Avatar, Banner: r.Banner, Presence: r.Presence, Bio: r.Bio, Birthday: r.Birthday, MailboxPub: r.MailboxPub, Games: decodeGames(r.Games), Color2: r.Color2, Frame: r.Frame, Effect: r.Effect, Style: decodeStyle(r.Style)}
			// A stored copy is held to today's rules, not the ones it was
			// stored under: a field an older build accepted is dropped here,
			// field by field, exactly as learnProfile would drop it now.
			if len(p.Banner) > maxProfileBannerBytes || !validBanner(p.Banner) {
				p.Banner = ""
			}
			sanitizeProfileExtras(&p)
			p.Name = clampBytes(p.Name, maxNameBytes)
			s.profiles[r.Fingerprint] = p
		}
	}

	// Stamp a profile that predates edit stamps (once). Every device-to-device
	// lane — link handover, device hello, sync roster — offers the profile with
	// its stamp and adopts only strictly newer, so a stampless (0) profile
	// would never travel anywhere. The RAW display_name setting, not
	// DisplayName(): that helper falls back to a fingerprint block, which reads
	// as "a name is set" on every install — stamping a genuinely blank device
	// here would crown it the account's newest editor and push its blankness
	// over every device that actually has the profile.
	if s.profileStamp() == 0 {
		rawName, _ := st.GetSetting("display_name")
		if p := s.selfStoredProfile(); strings.TrimSpace(rawName) != "" || p.Status != "" ||
			p.Emoji != "" || p.Color != "" || p.Color2 != "" || p.Avatar != "" ||
			p.Banner != "" || p.Presence != "" || p.Bio != "" ||
			p.Birthday != "" || p.Frame != "" ||
			p.Effect != "" || len(p.Games) > 0 {
			s.bumpProfileStamp()
		}
	}

	// Restore per-guild nicknames so server-scoped names survive restarts.
	if nicks, err := st.Nicknames(); err == nil {
		s.nicks = nicks
	}

	// Restore governance op logs and fold them into per-guild state (roles/bans).
	if all, err := st.AllGuildOps(); err == nil {
		for gid, raw := range all {
			for _, b := range raw {
				var o govOp
				if json.Unmarshal(b, &o) == nil {
					s.recordGovOpLocked(gid, o)
					if s.govHashes[gid] == nil {
						s.govHashes[gid] = map[string]bool{}
					}
					s.govHashes[gid][o.hash()] = true
				}
			}
		}
	}

	// Owner side of the join handshake.
	host.HandleInvites(s.handleInviteRequest)

	// Issuer side of the device-linking handshake, and the refusal for a
	// device that still speaks the protocol from before the confirm step.
	host.HandleLinkConfirmed(s.handleLinkRequest)
	host.HandleLink(s.refuseOldLinkRequest)

	// "Here is which account I belong to." The one thing a linked device's PeerID
	// cannot say for itself — see hello.go.
	host.HandleHello(s.handleHello)
	host.HandleProfile(s.handleProfileRequest)

	// Serve history catch-up requests from reconnecting peers.
	host.HandleSync(s.handleSyncRequest)

	// Serve attachment blobs to peers rendering images we hold.
	host.HandleAttachments(s.handleAttachRequest)

	// Large files: the chunk store, swept of what nothing keeps, and the
	// stream members pull them over.
	if files, ferr := newLargeFiles(largeFilesDir(cfg.DataDir)); ferr != nil {
		log.Printf("concord/app: large files unavailable: %v", ferr)
	} else {
		s.files = files
		s.sweepLargeFiles()
		host.HandleFiles(s.handleFileRequest)
	}

	// Serve pages of a guild's history archive to members reading it.
	host.HandleChronicle(s.handleChronicleRequest)

	// Hand our own release binary to peers running an older one.
	host.HandleRelease(s.handleReleaseRequest)

	// Auto-redeem direct-message invitations pushed by a peer.
	host.HandleDMInvites(s.handleDMInvite)

	// The call media relay: serve it (desktop, switch on) and use it.
	s.startMediaRelay()

	// Inbound WebRTC signaling for voice/video.
	host.HandleSignals(func(from peer.ID, data []byte) {
		// Dropping their presence announcement is not enough on its own: the
		// mesh opens a peer connection for any signalling blob from a peer it
		// does not already hold, so a blocked account could still offer its
		// way into a call and put audio in your ears without ever appearing in
		// the roster.
		// …and neither is being unblocked: the sender has to be a current
		// member of the guild whose call the blob is about (signalAllowed).
		ch, kind, typ := s.signalAllowed(from, data)
		if ch == "" {
			return
		}
		// …and a member has to be IN the room, not just in the guild
		// (voiceroom.go); one who is about to be is held for their join.
		// A peek blob goes by its own gate, and to its own callback, so
		// that it can never reach the mesh (voicepeek.go).
		if !s.signalGate(from, ch, kind, typ, data) {
			return
		}
		if kind == sigPeek {
			s.emitPeekSignal(from.String(), ch, data)
			return
		}
		s.emitVoiceSignal(from.String(), ch, data)
	})

	// Trust-on-first-use: record every peer we connect to so it can later be
	// verified out-of-band. Also re-broadcast our display name to all guilds a
	// moment after any peer connects: the gossipsub mesh needs to warm up, so a
	// one-shot announce at join time can be missed — this makes names converge
	// reliably (each side re-announces, and learning a new profile triggers a
	// reply, so both peers end up with each other's names).
	//
	// Registered at the end of Start, not here: see the registration below.
	onConnected := func(p peer.ID) {
		pp := s.presence(p)
		// The presence feed, gated on the peer being somebody we have (see
		// OnPeerConnected). A peer we cannot place yet is silent here and is
		// announced by peerResolved instead, the instant its hello lands.
		if s.knownContact(pp.Fingerprint) {
			s.emitPeerUp(pp)
		}
		// Introduce ourselves, so a device whose PeerID says nothing about its
		// account stops being a stranger within one round trip instead of
		// whenever unrelated traffic next happens to carry its certificate.
		go s.greet(p)
		// A committer of a guild we could not offer one of our devices may now
		// be dialable for it.
		go s.reofferOnCommitterConnect(p)
		// rememberPeer records the contact too, behind the shares-a-guild gate
		// (see peercache.go) — and rememberMembers re-runs it when membership
		// moves, which is what covers the peer whose invite is still in flight.
		go s.rememberPeer(p, pp.Fingerprint)
		// When a rendezvous node connects, register our mailbox with it and
		// drain anything deposited while we were offline.
		if s.isMailboxNode(p) {
			go func() {
				s.registerMailbox(p)
				s.drainMailbox(p)
			}()
		}
		// If this peer is an outstanding group-DM invitee we couldn't reach
		// earlier, invite them now that they're online.
		go s.deliverPendingDMInvites(p)
		go func() {
			time.Sleep(1500 * time.Millisecond)
			// Everything below is for a peer we have a relationship with. The
			// host also connects to the rendezvous, DHT routing peers and relay
			// candidates — several per 15s discovery tick — and running this
			// tail for each of those meant re-announcing our profile to every
			// guild (42 encrypted publishes on a real install), attempting a
			// history sync with someone who shares nothing, retrying it 10s
			// later, and probing stranded guilds. Per stranger. That is network
			// noise at best; at login, when discovery fires hardest, it is part
			// of why starting up dragged.
			//
			// The second look at 10s is not decoration: a member's linked device
			// can resolve to its own key for a moment after connecting, until
			// the roster commit carrying its certificate is applied. One recheck
			// on the existing retry beat covers that window without handing
			// every stranger a polling loop.
			known := s.knownContact(s.presence(p).Fingerprint)
			if known {
				s.announceProfileAll()
				// If we're in a call, say so now rather than on the next
				// heartbeat — see reannounceVoice.
				s.reannounceVoice()
			}
			// Pull any history we missed while apart from this peer; one retry
			// covers a stream that failed while the connection settled.
			if !known || !s.syncFromPeer(p) {
				time.Sleep(10 * time.Second)
				if !known {
					if known = s.knownContact(s.presence(p).Fingerprint); !known {
						return
					}
					s.announceProfileAll()
				}
				s.syncFromPeer(p)
			}
			// If sync couldn't bridge a gap and this peer can commit, this
			// newly-reachable committer is exactly who can re-add us.
			s.healStrandedGuilds()
		}()
	}

	s.startLinkJournal()

	host.OnPeerDisconnected(func(p peer.ID) {
		// A fresh connection deserves a fresh introduction, in both directions.
		s.greeted.release(p)
		s.answered.release(p)
		s.solicited.release(p)
		s.forgetOfferGap(p)
		s.ownProfile.forget(p)
		s.forgetPeerSession(p)
		s.forgetGreetRetry(p)
		s.markDeviceLeft(p)
		s.emitPeerDown(p, s.presence(p))
	})

	// A remembered address that no longer answers is worse than useless: it
	// costs a dial on every launch forever. Let the cache count the misses and
	// forget the peer once it's clearly gone.
	host.OnRedialFailed(func(p peer.ID) {
		s.peers.DialFailed(p.String())
		_ = s.peers.Flush(s.dataDir)
	})

	// Restore guilds we already belong to and re-subscribe to their topics.
	// MLS group state was reloaded from disk above, so a restarted member can
	// immediately decrypt and send at the epoch it left off.
	guilds, err := st.Guilds()
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("app: load guilds: %w", err)
	}
	for i := range guilds {
		// A leave-tombstone outranks a stored row. A row can only coexist with
		// one if a crash split deleteGuildLocal's two writes or something
		// re-saved the guild after the leave — and loading it would resurrect
		// a guild the user deliberately removed. Finish the delete instead.
		if st.GuildIsLeft(guilds[i].ID) {
			_ = st.DeleteGuild(guilds[i].ID)
			continue
		}
		// A guild that was already here is not arriving (arrival.go).
		s.trackGuildFromDisk(&guilds[i])
	}

	// Say, by name, which restored guilds have no group state on disk. Before
	// this the condition was invisible until the member panel asked for a
	// roster, and the answer went nowhere anyone would look.
	s.noteStrandedGuilds()

	// Restore DM lifecycle state (closed conversations, intended peers, pending
	// invites) now that the guild set is known, pruning entries for guilds that
	// no longer exist.
	s.loadDMState()
	s.migrateDMDoor()
	s.loadContactBook()

	// Unlinked-device records are kept for accounts we share a guild with;
	// the guild set is known now (peerrevoke.go).
	s.prunePeerRevocations()

	// Everyone has a Notes, from the moment the account exists.
	//
	// It used to be minted on first use, and "first use" for most accounts came
	// after a second device already existed. A device linked before its owner
	// had ever opened the scratchpad inherited no Notes group, minted its own
	// the first time it was asked for one, and left the account holding two
	// groups both called Notes with nothing to merge them. Notes is also the
	// only wire read state travels on, so from that moment the two devices were
	// publishing read markers into groups the other could not decrypt and the
	// unread badges stopped converging entirely.
	//
	// Making it a property of having an ACCOUNT rather than of having used a
	// feature means it exists before the first hello: there is exactly one to
	// hand over, and a joiner adopts it instead of inventing a rival.
	//
	// WHICH IS WHY THIS IS NOT "on every start". A device that has just redeemed
	// a link has an identity — RedeemLink wrote the keystore before this Service
	// ever ran — and no guilds yet, because the handover's invites are joined
	// after Start returns. Minting for it here would create the second Notes
	// this exists to prevent, from the other end, and the regression test for
	// the original bug catches exactly that. So: a brand-new account gets one
	// now, an account that already holds guilds is backfilled, and a device
	// standing at the door with an identity and nothing else waits for the
	// handover to give it the account's.
	//
	// Idempotent, and a failure is not fatal: the group can still be minted by
	// the first thing that asks for it, exactly as it always was, and refusing
	// to open the app over a scratchpad would be the wrong trade.
	//
	// A LINKED device is never backfilled here, settled or not. Its account
	// existed before it did, and the handover minted the account's Notes before
	// handing it over, so the one it lacks is on its way: one that joined some
	// groups and was restarted (Android kills apps freely) before Notes arrived
	// used to mint a rival here, and the next hello gave it the account's as
	// well. It adopts the account's from its siblings' hello instead; notesGroup
	// says when it may mint. A restored ORIGINAL device can still mint one here
	// that the account already has elsewhere, because nothing on it says so;
	// notesBefore is what makes that harmless.
	s.mu.RLock()
	settled := len(s.guilds) > 0
	s.mu.RUnlock()
	if freshIdentity || (settled && !linked) {
		if _, err := s.ensureNotesDM(); err != nil {
			log.Printf("concord/app: could not create the Notes group: %v", err)
		}
	}
	// Restore the guilds this device was thrown out of. Without this a restart
	// reads as a fresh stranding — the local group still lists us as a member at
	// the epoch we were removed at — and the client goes back to asking to be
	// re-added instead of saying what happened.
	s.loadEvicted()
	s.loadBehindSeen()
	s.loadTakenOut()
	s.loadBlocked()
	s.loadPendingMembers()
	s.loadMessageRequests()
	s.loadTypingPref()
	s.loadReceiptsPref()
	s.loadOffDeviceSearchPrefs()
	// Seed the per-contact device roster before anything can raise an alert, so
	// a restart doesn't report every device we already knew about as new.
	s.loadDeviceRoster()
	s.loadDeviceLive()
	// The "added a new device" lines up to 0.64 wrote into 1:1s (devicewatch.go)
	// are not shown any more; they were this device's own, and go.
	if n, err := s.store.DeleteMessagesOfKind("device"); err == nil && n > 0 {
		log.Printf("concord/app: removed %d old new-device lines", n)
	}
	s.noteDeviceLeaves()
	// …and the devices of OUR OWN account, which no roster has to be readable
	// for us to know about (see devices.go). Revocations were loaded before any
	// of this, so nothing here can re-adopt a device we unlinked.
	s.loadOwnDevices()

	// Instant meetings are disposable — clear any that outlived their chosen
	// lifetime. Load the lifetimes FIRST, or the sweep judges every meeting by
	// the 24h default and deletes rooms whose links are good for a week. The
	// sweep runs on a timer, not here: at startup nothing is known yet of a
	// call that may still be live in an expired room (runMeetingSweeper).
	s.loadMeetingLife()
	s.runMeetingSweeper(s.ctx, meetingSweepFirst, meetingSweepEvery)

	// Browser guests: token validation + the relayed-session handler. Tokens are
	// restored here too: a link the host mailed out is meant to survive them
	// closing the app, which an in-memory-only token set could never do.
	s.initGuests()

	// Public booking page: availability config + the relayed slots/book
	// protocol. After initGuests — a booking answers with a guest link.
	s.initBookings()

	// Guest-opened calendar events: restore which meeting rooms this node
	// hosts for its events, pruning records whose room is already gone.
	s.initEventGuests()

	// Drop contacts an older build recorded for every peer it happened to dial.
	// Once per launch is enough: recording is gated now, so the table can only
	// grow with people you actually share a group with.
	s.pruneContacts()

	// Pack records created before author signatures existed carry none, and the
	// catch-up lane refuses unsigned ones. Any guild where this account holds
	// Manage Guild gets its legacy emoji and GIFs signed here, so they keep
	// reaching new members instead of quietly stopping (recordsig.go).
	s.adoptUnsignedPackRecords()

	// Only now hear about connections. The host has been dialling since
	// cnet.New, and the handler drains the mailbox and syncs history: run
	// against a half-loaded service it would drain envelopes for guilds not
	// yet tracked, ack them, and drop them. The host replays every peer that
	// connected in the meantime, so nothing that landed early goes unannounced.
	host.OnPeerConnected(onConnected)

	// Background recovery: periodically re-attempt re-add for any stranded guild.
	go s.runHealLoop()
	go s.runMailTalkLoop()
	go s.runContactLoop()

	// Channel-located calendar events: post the one in-channel "it's starting"
	// announcement when an event this account authored enters its start window.
	go s.runEventAnnounceLoop()

	// Keep this account's own devices reachable. Rendezvous discovery would get
	// there eventually; our own devices are the one set of peers we can look up
	// by name instead of searching for (see devices.go).
	if s.host.Unlisted() {
		s.host.SetContacts(s.unlistedLookupSet, s.unlistedAllowSet)
	}
	go s.keepDevicesClose()

	// Send-later queue: fire scheduled messages whose time has come, so a
	// queued send survives the window that queued it closing (background.go).
	go s.runScheduledSendLoop()

	// Stories expire after a day; sweep the dead ones at open and hourly
	// (story.go). Reads filter by expiry themselves, so this is disk hygiene,
	// not correctness.
	go s.runStoryGCLoop()
	go s.runRetentionLoop()
	go s.runPinvRetryLoop()
	go s.resumeCustody()
	go s.resumeAutoLocate()
	go s.runEphemeralLoop()
	// The blob index backfill, then, once per device, every deleted body
	// already at rest and its blobs (deletedbodies.go), which need the index.
	go func() {
		s.runBlobRefsBackfill()
		if s.ctx.Err() == nil {
			s.clearDeletedBodiesOnce()
		}
		if s.ctx.Err() == nil {
			// Large files whose messages went while the index was
			// incomplete (nothing was released then).
			s.reapOrphanFiles()
		}
		if s.ctx.Err() == nil {
			s.scopeImportPinsOnce()
		}
	}()

	// Resume rich presence if the user had it on.
	if s.RichPresenceEnabled() {
		s.startRichPresence()
	}

	s.startOffGrid()

	return s, nil
}

// Fingerprint returns this peer's safety-number fingerprint.
func (s *Service) Fingerprint() string { return s.id.Fingerprint() }

// Mnemonic returns this identity's BIP39 recovery phrase (secret material).
func (s *Service) Mnemonic() (string, error) { return s.id.Mnemonic() }

// PeerID returns this peer's libp2p peer ID as a string.
func (s *Service) PeerID() string { return s.host.PeerID().String() }

// PublicKey returns this peer's Ed25519 account public key (its MLS credential).
func (s *Service) PublicKey() []byte { return []byte(s.id.PublicKey()) }

// Peers returns the currently connected peers.
func (s *Service) Peers() []PeerPresence {
	ids := s.host.Peers()
	out := make([]PeerPresence, 0, len(ids))
	for _, p := range ids {
		out = append(out, s.presence(p))
	}
	return out
}

// NetStatus is an aggregate view of connectivity for the UI's connection
// indicator. It's cheap to compute and safe to poll.
type NetStatus struct {
	Peers            int  `json:"peers"`            // total connected peers
	BootstrapReached bool `json:"bootstrapReached"` // at least one rendezvous node connected
	HasBootstrap     bool `json:"hasBootstrap"`     // any rendezvous node is configured
	OutOfSyncGuilds  int  `json:"outOfSyncGuilds"`  // guilds currently stranded (healing)
	// PinnedPortTaken: the fixed listen port was unavailable at startup and the
	// node fell back to an ephemeral one, so the user's router forward is dead
	// this session. Riding along here because it is the one status the settings
	// screen cannot work out for itself.
	PinnedPortTaken bool `json:"pinnedPortTaken"`
}

// NetworkStatus reports current connectivity for the UI banner: how many peers
// are connected, whether a rendezvous/relay node is reachable, and how many
// guilds are mid-heal. Mobile surfaces this as a connecting/online/offline pill.
func (s *Service) NetworkStatus() NetStatus {
	ns := NetStatus{
		Peers:           len(s.host.Peers()),
		HasBootstrap:    len(s.bootstrapPeers()) > 0,
		PinnedPortTaken: s.host.PinnedPortTaken(),
	}
	ns.BootstrapReached = len(s.mailboxNodes()) > 0
	s.mu.RLock()
	for _, g := range s.guilds {
		if s.outOfSync[g.ID] {
			ns.OutOfSyncGuilds++
		}
	}
	s.mu.RUnlock()
	return ns
}

// ReachStatus answers "can somebody reach me?" for the diagnostic panel. Every
// field is either measured on the running node or read from the connection
// config; none is guessed from another. In particular Reachable is not inferred
// from having a rendezvous configured, which would report the opposite of the
// truth for the user who set one up precisely because they are unreachable.
type ReachStatus struct {
	// Reachable: this node holds a routable public address on an interface it
	// actually listens on, so peers can dial it without any relay.
	//
	// Read from the same condition that starts the peer-relay service, not from
	// libp2p's AutoNAT. AutoNAT's verdict is unavailable by construction here:
	// net.New pins reachability to Private (ForceReachabilityPrivate) so
	// AutoRelay reserves a circuit immediately instead of waiting minutes for a
	// verdict, which means the probe never runs and its answer would be a
	// constant.
	Reachable bool `json:"reachable"`
	// PublicIPv4 / PublicIPv6 say which address family made Reachable true, and
	// they are not interchangeable. A public IPv4 address means this machine is
	// not behind NAT. A public IPv6 address is what nearly every home router now
	// hands out while still dropping unsolicited inbound traffic to it, and it is
	// unusable by a friend on an IPv4-only network — so "reachable over IPv6
	// only" is a much weaker claim than "reachable", and the UI states it as one.
	PublicIPv4 bool `json:"publicIPv4"`
	PublicIPv6 bool `json:"publicIPv6"`
	// InboundIPv4 / InboundIPv6: somebody on the internet opened a connection
	// straight to this machine over that family, unprompted, since its addresses
	// last changed. This is the only field here that is a measurement of inbound
	// connectivity rather than a reading of our own configuration, and it is what
	// the peer-relay service is gated on.
	//
	// It settles the two cases the address fields get backwards. A desktop with
	// a filtered global IPv6 address reports Reachable with nothing ever coming
	// in; a home server behind a port-forward reports the opposite while packets
	// arrive on its private 192.168 address all day. Absence is not proof of the
	// negative — a node nobody has dialled yet has none — so the UI leads with
	// this when it is present and falls back to the address reading when it is
	// not.
	InboundIPv4 bool `json:"inboundIPv4"`
	InboundIPv6 bool `json:"inboundIPv6"`
	// HasRendezvous: at least one rendezvous address is configured;
	// RendezvousReached: one of them is answering right now.
	HasRendezvous     bool `json:"hasRendezvous"`
	RendezvousReached bool `json:"rendezvousReached"`
	// PinnedPort is the fixed listen port the user asked for, 0 when the node
	// takes a fresh one each launch. PinnedPortTaken means they asked and
	// something else already held it, so their router rule leads nowhere.
	PinnedPort      int  `json:"pinnedPort"`
	PinnedPortTaken bool `json:"pinnedPortTaken"`
	// PublicDHT: the public-IPFS-DHT opt-in. It buys discovery, not
	// reachability, which is why it is reported separately from the rest.
	PublicDHT bool `json:"publicDHT"`
	// LANDiscovery: mDNS is running, so people on this same network are found
	// with no server at all. False on Android always, and wherever multicast is
	// filtered.
	LANDiscovery bool `json:"lanDiscovery"`
}

// Reachability reports how (and whether) other people can currently reach this
// node. Cheap enough to call on modal open; it reads live host state and the
// plaintext connection config, and touches the network not at all.
func (s *Service) Reachability() ReachStatus {
	cfg := LoadNetConfig(s.dataDir)
	v4, v6 := s.host.PublicAddrFamilies()
	in4, in6 := s.host.InboundProven()
	return ReachStatus{
		Reachable:         v4 || v6,
		PublicIPv4:        v4,
		PublicIPv6:        v6,
		InboundIPv4:       in4,
		InboundIPv6:       in6,
		HasRendezvous:     len(s.bootstrapPeers()) > 0,
		RendezvousReached: len(s.mailboxNodes()) > 0,
		PinnedPort:        cfg.ListenPort,
		PinnedPortTaken:   s.host.PinnedPortTaken(),
		PublicDHT:         cfg.PublicDHT,
		LANDiscovery:      s.host.LANDiscovery(),
	}
}

// Nudge forces a fast reconnect + catch-up, called when the OS resumes the app
// (mobile) or the user hits "reconnect". It re-dials bootstrap nodes, re-drains
// the mailbox on any that are up, re-syncs history from every connected peer,
// and retries heal for stranded guilds. Safe to call repeatedly; each step is
// idempotent. Runs in the background so callers don't block on the network.
func (s *Service) Nudge() {
	go func() {
		// Re-dial configured rendezvous nodes we've lost.
		connected := map[peer.ID]bool{}
		for _, p := range s.host.Peers() {
			connected[p] = true
		}
		for _, pi := range s.bootstrapPeers() {
			if !connected[pi.ID] {
				ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
				_ = s.host.Connect(ctx, pi)
				cancel()
			}
		}
		// Drain the mailbox on every reachable rendezvous node, and do not wait
		// for one that is slow.
		for _, node := range s.mailboxNodes() {
			go func() {
				s.registerMailbox(node)
				s.drainMailbox(node)
			}()
		}
		// Our own devices, by name rather than by search — the OS just told us
		// we were asleep, which is exactly when one of them has moved.
		s.reachOwnDevices()
		// Catch up history from every connected peer, then heal stragglers.
		for _, p := range s.host.Peers() {
			s.greet(p)
			s.syncFromPeer(p)
		}
		s.healStrandedGuilds()
	}()
}

// OnPeerConnected registers a presence-up callback.
//
// These two are the UI's presence feed, and they are gated on the peer being
// somebody the user actually has: the transport's connect/disconnect events are
// NOT. The host fires for every connection it makes — the rendezvous, the DHT
// routing peers it walks to find anyone, the relay candidates AutoRelay dials
// and drops, and with the public-DHT opt-in on, arbitrary IPFS nodes. Discovery
// re-runs on a 15s beat and dials everyone advertised under the rendezvous key,
// so on a rendezvous-configured install those arrive in bursts: measured, eight
// connect/disconnect transitions inside one second, none of them a person.
//
// That mattered because one presence event is not cheap upstairs. The UI treats
// it as "somebody's dot may have moved" and refetches the guild list, the member
// list, roles, contacts and its own profile, then re-renders the rail, the
// channel list and the member panel — which is why a burst read as the app
// refreshing over and over on its own, most visibly while switching between a DM
// and a server, when a re-render lands on top of a feed that is still loading.
//
// knownContact is the same predicate recordPeer uses to decide whether a
// connection is worth remembering (see peercache.go): verified, or we opened a
// conversation with them, or we share a guild. Anyone it rejects has no dot in
// this UI to move, so their connection is not presence. It costs a roster read
// per guild, which is what the callback's own recordPeer already spends, and it
// runs on the notifier's goroutine, not the network thread.
//
// A linked device whose certificate we haven't learned yet resolves to its own
// key and so reads as a stranger here. It used to STAY that way for the session
// unless unrelated traffic happened to carry the certificate past us. Now the
// device introduces itself over /concord/hello the moment it connects, and
// peerResolved fires this event after the fact (see hello.go) — which is why the
// callbacks live on the Service instead of being closed over inside the host
// hook, and why presenceShown exists to keep it to one up per connection.
func (s *Service) OnPeerConnected(fn func(PeerPresence)) {
	s.mu.Lock()
	s.onPeerUp = append(s.onPeerUp, fn)
	s.mu.Unlock()
}

// OnPeerDisconnected registers a presence-down callback. Gated exactly as
// OnPeerConnected is — a stranger going away is no more a presence change than
// a stranger arriving.
func (s *Service) OnPeerDisconnected(fn func(PeerPresence)) {
	s.mu.Lock()
	s.onPeerDown = append(s.onPeerDown, fn)
	s.mu.Unlock()
}

// emitPeerUp announces a peer's presence exactly once per connection.
func (s *Service) emitPeerUp(pp PeerPresence) {
	// A guild still waiting for its history says whether anyone is online to
	// send it (histsync.go); a member arriving changes that.
	if s.anyHistoryPending() {
		defer s.emitGuildUpdate()
	}
	id, err := peer.Decode(pp.PeerID)
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.presenceShown == nil {
		s.presenceShown = map[peer.ID]bool{}
	}
	if s.presenceShown[id] {
		s.mu.Unlock()
		return
	}
	s.presenceShown[id] = true
	cbs := append([]func(PeerPresence){}, s.onPeerUp...)
	s.mu.Unlock()
	for _, cb := range cbs {
		cb(pp)
	}
}

// emitPeerDown announces a departure for a peer whose arrival we announced,
// or who is one of ours now. The second half matters: a peer that connected
// while still a stranger (found through the rendezvous before an invite was
// redeemed, say) had its arrival swallowed by the gate in onConnected, became
// a member over that same connection, and then left with nobody told — the
// interface kept it green until some unrelated refresh happened to re-ask,
// which could be minutes. A down for a stranger stays silent.
func (s *Service) emitPeerDown(p peer.ID, pp PeerPresence) {
	if s.anyHistoryPending() {
		defer s.emitGuildUpdate()
	}
	s.mu.Lock()
	shown := s.presenceShown[p]
	delete(s.presenceShown, p)
	cbs := append([]func(PeerPresence){}, s.onPeerDown...)
	s.mu.Unlock()
	if !shown && !s.knownContact(pp.Fingerprint) {
		return
	}
	for _, cb := range cbs {
		cb(pp)
	}
}

// OnMessage registers a callback fired for every message — sent or received —
// after it has been persisted. This is the UI's live message feed.
func (s *Service) OnMessage(fn func(domain.Message)) {
	s.mu.Lock()
	s.onMessage = append(s.onMessage, fn)
	s.mu.Unlock()
}

func (s *Service) emitMessage(m domain.Message) {
	// A message hidden with "Delete for me" never reaches a UI or a
	// notification, whether it is arriving for the first time or was edited.
	if s.store.IsHidden(m.ID) {
		return
	}
	s.mu.RLock()
	cbs := append([]func(domain.Message){}, s.onMessage...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(m)
	}
}

// SetBootstrapLive replaces the saved rendezvous list and dials the new nodes
// immediately (best-effort), so an in-app change helps the current session too.
// Full DHT re-init still happens on next launch.
func (s *Service) SetBootstrapLive(addrs []string) error {
	if err := SaveBootstrap(s.dataDir, addrs); err != nil {
		return err
	}
	if infos, err := parseBootstrapPeers(addrs); err == nil {
		infos = withBuiltInDoors(infos)
		// Adopt them for THIS session as well, not just on disk. Without this the
		// address is saved and dialled but s.bootstrap still holds the old set,
		// so for the rest of the session the mailbox never registers with the new
		// rendezvous, Nudge() won't re-dial it, and the diagnostics panel reports
		// "not configured" while an open connection to that very node is sitting
		// in the peer list — which reads, correctly, as "the rendezvous is
		// broken".
		s.setBootstrapPeers(infos)
		// Relay candidates too, or AutoRelay keeps offering the rendezvous the
		// user just replaced until the process restarts.
		s.host.SetBootstrapPeers(infos)
		for _, pi := range infos {
			pi := pi
			go func() { _ = s.host.Connect(s.ctx, pi) }()
		}
	}
	return nil
}

// bootstrapPeers returns the current rendezvous set. The slice is copied: the
// caller iterates it without the lock, and SetBootstrapLive can replace the
// field underneath them at any moment.
func (s *Service) bootstrapPeers() []peer.AddrInfo {
	s.bootstrapMu.RLock()
	defer s.bootstrapMu.RUnlock()
	if len(s.bootstrap) == 0 {
		return nil
	}
	out := make([]peer.AddrInfo, len(s.bootstrap))
	copy(out, s.bootstrap)
	return out
}

func (s *Service) setBootstrapPeers(infos []peer.AddrInfo) {
	s.bootstrapMu.Lock()
	s.bootstrap = infos
	s.bootstrapMu.Unlock()
}

// DisplayName returns this peer's chosen display name, defaulting to the first
// block of its fingerprint when unset.
func (s *Service) DisplayName() string {
	name, _ := s.store.GetSetting("display_name")
	if strings.TrimSpace(name) != "" {
		return name
	}
	fpr := s.id.Fingerprint()
	if i := strings.IndexByte(fpr, ' '); i > 0 {
		return fpr[:i]
	}
	return fpr
}

// SetDisplayName persists a display name (self-asserted; the fingerprint remains
// the authenticated identity) and re-announces it to every guild.
func (s *Service) SetDisplayName(name string) error {
	name, err := cleanDisplayName(name)
	if err != nil {
		return err
	}
	s.profileMu.Lock()
	if err := s.store.SetSetting("display_name", name); err != nil {
		s.profileMu.Unlock()
		return err
	}
	s.bumpProfileStamp()
	s.profileMu.Unlock()
	s.announceProfileAll()
	s.tellOwnDevices()
	return nil
}

// SetProvisionalName names a device restored from its recovery phrase while
// its real profile has not been found yet. Unlike SetDisplayName it is not an
// edit: the stamp stays at zero, so the account's real profile — from another
// of its devices or a member who holds its record — still wins the moment it
// arrives, and nothing is offered to the account's other devices meanwhile. A
// name typed on the restore screen used to be stamped as the newest edit of the
// whole profile, with every other field blank, and the next device it met
// adopted it: one restore wiped the avatar, bio and status everywhere.
// Refused once the profile has a stamp: then it is an edit like any other.
func (s *Service) SetProvisionalName(name string) error {
	name, err := cleanDisplayName(name)
	if err != nil {
		return err
	}
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	if s.profileStamp() != 0 {
		return errors.New("app: this account already has a profile; edit it instead")
	}
	if err := s.store.SetSetting("display_name", name); err != nil {
		return err
	}
	s.emitGuildUpdate()
	return nil
}

// SelfProfile returns this peer's own profile.
//
// The edit stamp it reports is read BEFORE the fields. Every edit writes its
// fields one by one and its stamp last, and this used to read the stamp last
// too, so a read that overlapped an edit could pair the old pictures with the
// new stamp. That copy fits inline in a device hello, the other device adopted
// it as the edit, and the real record that followed was then not newer: the
// device kept the old pictures for good. With the stamp read first, a read
// that overlaps an edit can only pair newer fields with an older stamp, and the
// edit's own stamp, which follows, replaces it. The read is repeated while the
// stamp moves, so even that is rare.
func (s *Service) SelfProfile() Profile {
	at := s.profileStamp()
	p := s.selfProfileFields()
	for try := 0; try < 3; try++ {
		now := s.profileStamp()
		if now == at {
			break
		}
		at = now
		p = s.selfProfileFields()
	}
	p.UpdatedAt = at
	return p
}

// selfProfileFields reads the stored fields of our profile without the stamp;
// SelfProfile adds the stamp.
func (s *Service) selfProfileFields() Profile {
	status, _ := s.store.GetSetting("status_text")
	emoji, _ := s.store.GetSetting("avatar_emoji")
	color, _ := s.store.GetSetting("accent_color")
	avatar, _ := s.store.GetSetting("avatar_image")
	banner, _ := s.store.GetSetting("banner_image")
	presence, _ := s.store.GetSetting("presence")
	bio, _ := s.store.GetSetting("bio")
	birthday, _ := s.store.GetSetting("birthday")
	// Rich presence travels as structured Activity alongside the manual status
	// — it does NOT replace a status the user chose. The 🎵 substitution for an
	// empty status is this device's own view of itself; selfWireProfile is what
	// goes to peers, and it leaves the status alone.
	s.activityMu.Lock()
	var act *Activity
	if s.activity != "" {
		if status == "" {
			status = s.activity
		}
		act = s.activityInfo
	}
	s.activityMu.Unlock()
	rawGames, _ := s.store.GetSetting(gamesSettingKey)
	color2, _ := s.store.GetSetting("accent_color2")
	frame, _ := s.store.GetSetting("avatar_frame")
	effect, _ := s.store.GetSetting("card_effect")
	var style *Style
	if raw, _ := s.store.GetSetting("card_style"); raw != "" {
		var st Style
		if json.Unmarshal([]byte(raw), &st) == nil {
			style = sanitizeStyle(&st)
		}
	}
	return Profile{
		Name: s.DisplayName(), Status: status, Emoji: emoji, Color: color, Avatar: avatar,
		Banner: banner, Presence: presence, Bio: bio, Birthday: birthday,
		MailboxPub: s.mbxPub[:], MailboxPQ: s.ownMailboxAdverts(), Activity: act,
		Games: decodeGames(rawGames), Color2: color2, Frame: frame, Effect: effect, Style: style,
		// This device read its own games out of the store, so whatever it says
		// — including "none" — is the truth about this account's collection.
		GamesSet: true,
	}
}

// selfStoredProfile is the profile as STORED, for the account's own devices:
// link handover, device hello, sync roster. It differs from SelfProfile in one
// deliberate way — no rich-presence substitution. SelfProfile stands the 🎵
// now-playing line in for an empty status because that is what THIS device's
// own card should show; writing that presentation copy into another device's
// settings would make a passing song a permanent manual status.
func (s *Service) selfStoredProfile() Profile {
	p := s.SelfProfile()
	p.Activity = nil
	p.Status, _ = s.store.GetSetting("status_text")
	return p
}

// selfWireProfile is what we BROADCAST: the stored profile plus the structured
// now-playing activity. The status line stays the one the user typed — the 🎵
// substitution is a rendering decision, and a receiver that has the activity
// can make it for itself (clients already prefer the activity over the status
// line, and suppressed the duplicate when both arrived).
//
// Keeping the substitution off the wire is what makes a track change cheap.
// A profile's sync inventory hash is taken over its content with Activity
// stripped, precisely so that a change of song cannot re-ship everybody's
// avatars — but while the song was ALSO the status line, it moved that hash
// anyway, and every anti-entropy beat found a difference and served the whole
// profile to settle it. Now nothing a song touches is hashed at all.
func (s *Service) selfWireProfile() Profile {
	p := s.selfStoredProfile()
	p.Bot = s.declaredBot
	// Invisible means appearing offline, and an offline member is not
	// listening to anything: what is playing would say otherwise.
	if p.Presence == "invisible" {
		return p
	}
	s.activityMu.Lock()
	if s.activity != "" {
		p.Activity = s.activityInfo
	}
	s.activityMu.Unlock()
	return p
}

// invisible reports whether the user chose to appear offline. Signals only a
// present user sends (typing) are withheld while it holds.
func (s *Service) invisible() bool {
	v, _ := s.store.GetSetting("presence")
	return strings.TrimSpace(v) == "invisible"
}

// profileStamp reads this account's profile edit stamp (UnixMilli, 0 = a
// profile that predates stamps or was never edited).
func (s *Service) profileStamp() int64 {
	raw, _ := s.store.GetSetting("profile_updated_at")
	if raw == "" {
		return 0
	}
	at, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return at
}

// bumpProfileStamp advances the edit stamp to now, strictly past the previous
// value — two edits inside one clock tick (or across skewed device clocks)
// must never tie, or the second edit loses last-writer-wins.
//
// Every profile writer must hold profileMu, write its fields first and call
// this last: SelfProfile reads the stamp before the fields and relies on that
// order to never report a stamp newer than the fields it returns.
func (s *Service) bumpProfileStamp() int64 {
	at := time.Now().UnixMilli()
	if prev := s.profileStamp(); at <= prev {
		at = prev + 1
	}
	_ = s.store.SetSetting("profile_updated_at", strconv.FormatInt(at, 10))
	return at
}

// AdoptLinkedProfile applies a profile edit authored by ANOTHER device of this
// very account (link handover, device hello, sync roster — the caller has
// already authenticated the author as this account). Last-writer-wins on the
// edit stamp: an older or equal copy changes nothing, which is also what stops
// two devices greeting each other from ping-ponging the same profile forever.
// Reports whether anything was adopted.
func (s *Service) AdoptLinkedProfile(p Profile) bool {
	// The check and the writes are one step. Two hellos land together all the
	// time (an edit's push crossing a reconnect's greeting), and while they
	// were two steps both copies passed the check and wrote field by field
	// over each other: the older one's games could land last under the newer
	// one's stamp, and no later copy was ever "newer" again to repair it.
	s.profileMu.Lock()
	adopted := s.adoptLinkedProfileLocked(p)
	s.profileMu.Unlock()
	if !adopted {
		return false
	}
	s.releaseHeldReceipts() // presence may have left invisible
	s.emitGuildUpdate()
	// Our guilds' members may only be hearing from THIS device — tell them too.
	s.announceProfileAll()
	// And any other device of ours that is behind (a third device, or one
	// that reconnected after the author pushed).
	s.tellOwnDevices()
	return true
}

func (s *Service) adoptLinkedProfileLocked(p Profile) bool {
	if p.UpdatedAt <= s.profileStamp() {
		return false
	}
	// Bound every field exactly as a local edit would be. The author is our own
	// account, but a bug (or compromise) on one device must not be able to wedge
	// every other device with an oversized or malformed field.
	if p.Avatar != "" && !validImageDataURI(p.Avatar, maxAvatarBytes) {
		p.Avatar = ""
	}
	if len(p.Banner) > maxProfileBannerBytes || !validBanner(p.Banner) {
		p.Banner = ""
	}
	p.Bio = clampBytes(p.Bio, maxBioBytes)
	sanitizeProfileExtras(&p)
	fields := map[string]string{
		"display_name": strings.TrimSpace(p.Name),
		"status_text":  strings.TrimSpace(p.Status),
		"avatar_emoji": strings.TrimSpace(p.Emoji),
		"accent_color": strings.TrimSpace(p.Color),
		"avatar_image": p.Avatar,
		"banner_image": p.Banner,
		"presence":     strings.TrimSpace(p.Presence),
		"bio":          strings.TrimSpace(p.Bio),
		"birthday":     p.Birthday, // "MM-DD" or "" — sanitize already refused anything with a year

		"accent_color2": p.Color2,
		"avatar_frame":  p.Frame,
		"card_effect":   p.Effect,
		"card_style":    encodeStyle(p.Style),
	}
	// Games are only overwritten by a sender that is AUTHORITATIVE about them.
	// Games is `omitempty`, so a device that simply didn't send the field is
	// indistinguishable on the wire from one holding zero games — and this
	// function used to write "" for both, silently DESTROYING a real
	// collection the moment any other device's profile won the stamp race.
	// Now: an explicit GamesSet (or a non-empty list) may write; a silent
	// sender leaves the local collection alone. Deleting your last game still
	// propagates, because SelfProfile always sets GamesSet.
	if games := sanitizeGames(p.Games); len(games) > 0 {
		if raw, err := json.Marshal(games); err == nil {
			fields["games"] = string(raw)
		}
	} else if p.GamesSet {
		fields["games"] = ""
	}
	for k, v := range fields {
		if err := s.store.SetSetting(k, v); err != nil {
			return false
		}
	}
	// Keep the AUTHOR's stamp, not a fresh one: re-stamping would make this
	// device look like the newest editor and reflect the same profile back.
	_ = s.store.SetSetting("profile_updated_at", strconv.FormatInt(p.UpdatedAt, 10))
	return true
}

// SetGames replaces this peer's game collection and re-announces the profile
// to every guild so members' profile cards update.
func (s *Service) SetGames(games []Game) error {
	raw, err := json.Marshal(sanitizeGames(games))
	if err != nil {
		return err
	}
	s.profileMu.Lock()
	if err := s.store.SetSetting(gamesSettingKey, string(raw)); err != nil {
		s.profileMu.Unlock()
		return err
	}
	s.bumpProfileStamp()
	s.profileMu.Unlock()
	s.announceProfileAll()
	s.tellOwnDevices()
	return nil
}

// SetProfile persists the full self profile and re-announces it to every guild.
func (s *Service) SetProfile(p Profile) error {
	var err error
	if p.Avatar, err = cleanImageURI(p.Avatar); err != nil {
		return err
	}
	if p.Banner, err = cleanImageURI(p.Banner); err != nil {
		return err
	}
	if p.Style != nil {
		st := *p.Style // a copy: the caller's Style is not ours to change
		if st.Sat, err = cleanImageURI(st.Sat); err != nil {
			return err
		}
		p.Style = &st
	}
	if len(p.Avatar) > maxAvatarBytes {
		return fmt.Errorf("app: avatar image too large (max %d KB)", maxAvatarBytes/1024)
	}
	if p.Avatar != "" && !validImageDataURI(p.Avatar, maxAvatarBytes) {
		return fmt.Errorf("app: avatar must be a base64 png/jpeg/gif/webp data URI")
	}
	if len(p.Banner) > maxProfileBannerBytes {
		return fmt.Errorf("app: banner image too large (max %d KB)", maxProfileBannerBytes/1024)
	}
	if !validBanner(p.Banner) {
		return fmt.Errorf("app: banner must be an image or a preset")
	}
	// The bio is refused, not cut, when it is too long: the editor counts the
	// same bytes this does (frontend lib/profilefields.js), so the only way
	// here is a caller that skipped it — and a silent cut is the one outcome
	// nobody can see happen. 600 Arabic characters used to save as 323.
	if len(strings.TrimSpace(p.Bio)) > maxBioBytes {
		return fmt.Errorf("app: about me is too long (max %d bytes)", maxBioBytes)
	}
	name, err := cleanDisplayName(p.Name)
	if err != nil {
		return err
	}
	p.Name = name
	sanitizeProfileExtras(&p)
	s.profileMu.Lock()
	// The picture this replaces goes into this device's past pictures
	// (pichistory.go), which never leave it: noted once the new one is
	// written, so a failed save records nothing.
	prevAvatar, _ := s.store.GetSetting("avatar_image")
	for k, v := range map[string]string{
		"display_name": strings.TrimSpace(p.Name),
		"status_text":  strings.TrimSpace(p.Status),
		"avatar_emoji": strings.TrimSpace(p.Emoji),
		"accent_color": strings.TrimSpace(p.Color),
		"avatar_image": p.Avatar,
		"banner_image": p.Banner,
		"presence":     strings.TrimSpace(p.Presence),
		"bio":          strings.TrimSpace(p.Bio),
		"birthday":     p.Birthday, // "MM-DD" or "" — sanitize already refused anything with a year

		"accent_color2": p.Color2,
		"avatar_frame":  p.Frame,
		"card_effect":   p.Effect,
		"card_style":    encodeStyle(p.Style),
	} {
		if err := s.store.SetSetting(k, v); err != nil {
			s.profileMu.Unlock()
			return err
		}
		if k == "avatar_image" && prevAvatar != v {
			s.notePastPicture(prevAvatar, v)
		}
	}
	s.bumpProfileStamp()
	s.profileMu.Unlock()
	s.releaseHeldReceipts() // presence may have left invisible
	s.announceProfileAll()
	// Every page of this backend redraws its own rows, archived and
	// mirrored rows of a linked persona included (MIGRATION-DISCORD 2.10),
	// whichever session made the edit.
	s.emitGuildUpdate()
	// The gossip announce above reaches PEERS; our own devices ignore our own
	// announce and take the stored profile over the device hello instead (see
	// selfStoredProfile for why the two copies differ), pushed and retried
	// until each has it (profilesync.go).
	s.tellOwnDevices()
	return nil
}

// ProfileOf returns a peer's learned profile for a fingerprint (zero if unknown).
func (s *Service) ProfileOf(fingerprint string) Profile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.profiles[fingerprint]
}

// NickOf returns the per-guild nickname for a member, or "" if none is set.
func (s *Service) NickOf(guildID, fingerprint string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if g := s.nicks[guildID]; g != nil {
		return g[fingerprint]
	}
	return ""
}

// rememberNick records (or clears, on empty nick) a per-guild nickname in the
// in-memory cache and persists it. Caller holds no lock.
func (s *Service) rememberNick(guildID, fingerprint, nick string) {
	s.mu.Lock()
	if nick == "" {
		if g := s.nicks[guildID]; g != nil {
			delete(g, fingerprint)
		}
	} else {
		if s.nicks[guildID] == nil {
			s.nicks[guildID] = map[string]string{}
		}
		s.nicks[guildID][fingerprint] = nick
	}
	s.mu.Unlock()
	_ = s.store.SaveNickname(guildID, fingerprint, nick)
}

// learnProfile validates, records, persists, and surfaces a peer's self-asserted
// profile. It is the single sink for every way a profile can arrive (gossip
// announce, invite handshake, history sync). Reports whether the fingerprint
// was previously unknown.
func (s *Service) learnProfile(fingerprint string, p Profile) bool {
	// Adverts first, and for our own account too: they are signed by the
	// account they name and pinned on their own, whatever the profile's
	// fate below. Never kept in the profile itself.
	s.learnMailboxAdverts(fingerprint, p.MailboxPQ)
	p.MailboxPQ = nil
	if fingerprint == "" || fingerprint == s.id.Fingerprint() {
		return false
	}
	if p.Avatar != "" && !validImageDataURI(p.Avatar, maxAvatarBytes) {
		p.Avatar = "" // reject oversized / malformed / non-image avatars from peers
	}
	if len(p.Banner) > maxProfileBannerBytes || !validBanner(p.Banner) {
		p.Banner = "" // reject oversized / malformed banners from peers
	}
	p.Activity = sanitizeActivity(p.Activity)
	p.Games = sanitizeGames(p.Games) // bound peers' collections like our own
	sanitizeProfileExtras(&p)        // and their decorative extras
	// A name is drawn and folded on every roster refresh on every peer: a
	// peer's is held to the length our own is (maxNameBytes).
	p.Name = clampBytes(p.Name, maxNameBytes)
	// Don't let a partial update wipe fields we already learned. Peers relay each
	// other's profiles over the sync roster, and a peer that only knows someone
	// as "unknown" (empty name) would otherwise blank a good name — which the UI
	// then shows as a fingerprint stub, causing the name to flicker. An empty
	// name is never an intentional clear (users always have a display name), so
	// keep the previous one; likewise keep a known mailbox key.
	s.mu.Lock()
	prev, known := s.profiles[fingerprint]
	// Last-writer-wins when both copies carry an edit stamp: a peer relaying a
	// STALE copy (an old roster, a device that slept through the edit) must not
	// roll back a newer one. Equal stamps still apply — activity/now-playing
	// updates ride announces without bumping the stamp. A stampless legacy copy
	// (0) keeps the old newest-arrival-wins behavior.
	if known && p.UpdatedAt != 0 && prev.UpdatedAt != 0 && p.UpdatedAt < prev.UpdatedAt {
		s.mu.Unlock()
		return false
	}
	if known {
		if p.Name == "" && prev.Name != "" {
			p.Name = prev.Name
		}
		if len(p.MailboxPub) == 0 && len(prev.MailboxPub) > 0 {
			p.MailboxPub = prev.MailboxPub
		}
	}
	s.profiles[fingerprint] = p
	s.mu.Unlock()
	if known && profilesEqual(prev, p) {
		return false // nothing new; skip the store write and UI refresh
	}
	gamesJSON := ""
	if len(p.Games) > 0 {
		if raw, err := json.Marshal(p.Games); err == nil {
			gamesJSON = string(raw)
		}
	}
	_ = s.store.SaveProfile(store.ProfileRow{
		Fingerprint: fingerprint,
		Name:        p.Name, Status: p.Status, Emoji: p.Emoji, Color: p.Color, Avatar: p.Avatar,
		Banner: p.Banner, Presence: p.Presence, Bio: p.Bio, Birthday: p.Birthday, MailboxPub: p.MailboxPub,
		Games: gamesJSON, Color2: p.Color2, Frame: p.Frame, Effect: p.Effect, Style: encodeStyle(p.Style),
	})
	s.emitGuildUpdate()
	return !known
}

func profilesEqual(a, b Profile) bool {
	return a.Name == b.Name && a.Status == b.Status && a.Emoji == b.Emoji &&
		a.Color == b.Color && a.Avatar == b.Avatar && a.Banner == b.Banner &&
		a.Presence == b.Presence && a.Bio == b.Bio && a.Birthday == b.Birthday && bytes.Equal(a.MailboxPub, b.MailboxPub) &&
		a.Color2 == b.Color2 && a.Frame == b.Frame && a.Effect == b.Effect &&
		stylesEqual(a.Style, b.Style) &&
		activityEqual(a.Activity, b.Activity) && activityPosEqual(a.Activity, b.Activity) &&
		gamesEqual(a.Games, b.Games)
}

func gamesEqual(a, b []Game) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// activityPosEqual detects re-announced position snapshots (seeks) so they
// reach the UI even when the track itself didn't change.
func activityPosEqual(a, b *Activity) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.PositionMs == b.PositionMs && a.AtMs == b.AtMs
}

// learnNameHint backfills a display name from a chat message's self-asserted
// name ONLY when we have no learned name for that member yet. This keeps the
// chat and the member list consistent: without it, the roster (learned
// profile) can show a fingerprint code while the message shows a name, or vice
// versa. It never overwrites a richer learned profile (emoji/color/avatar) and
// never replaces a name we already have.
func (s *Service) learnNameHint(fingerprint, name string) {
	name = strings.TrimSpace(name)
	if fingerprint == "" || name == "" || fingerprint == s.id.Fingerprint() {
		return
	}
	s.mu.RLock()
	cur, known := s.profiles[fingerprint]
	s.mu.RUnlock()
	if known && cur.Name != "" {
		return // already have a name; don't clobber it with a stale message's
	}
	p := cur
	p.Name = name
	s.learnProfile(fingerprint, p)
}

// OutOfSync reports whether a guild is stranded at an old MLS epoch that no
// reachable peer's commit log could bridge (the member needs a re-invite).
func (s *Service) OutOfSync(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.outOfSync[guildID]
}

// setOutOfSync flips a guild's stranded flag, refreshing the UI on transitions.
func (s *Service) setOutOfSync(guildID string, stranded bool) {
	s.mu.Lock()
	// A guild we were thrown out of is not stranded and never will be. Letting
	// the two coexist would put "Catching up…" on top of "You're no longer a
	// member", and would keep the heal loop hammering a door that has been shut.
	if stranded && s.evicted[guildID] != "" {
		s.mu.Unlock()
		return
	}
	was := s.outOfSync[guildID]
	if stranded {
		s.outOfSync[guildID] = true
	} else {
		delete(s.outOfSync, guildID)
	}
	delete(s.outOfSyncClaimed, guildID)
	s.mu.Unlock()
	if was != stranded {
		s.emitGuildUpdate()
	}
	// Newly stranded: try to auto-recover immediately — history-sync from any
	// member first, a committer re-add only if nobody can bridge us (see
	// recoverOutOfSync). The heal loop retries if no one is reachable yet.
	if stranded && !was {
		go s.recoverOutOfSync(guildID)
	}
}

// setOutOfSyncClaim raises the flag on a peer's unproven word: an EpochGap
// or an empty answer naming an epoch past ours, which any member can send.
// The guild heals as it would for any flag, but the claim alone does not shut
// this device's door (catchingUp): otherwise one member could shut every
// moderator's door by answering their syncs with a made-up epoch.
func (s *Service) setOutOfSyncClaim(guildID string) {
	s.mu.Lock()
	already := s.outOfSync[guildID]
	s.mu.Unlock()
	s.setOutOfSync(guildID, true)
	if already {
		return
	}
	s.mu.Lock()
	if s.outOfSync[guildID] {
		if s.outOfSyncClaimed == nil {
			s.outOfSyncClaimed = map[string]bool{}
		}
		s.outOfSyncClaimed[guildID] = true
	}
	s.mu.Unlock()
}

// catchingUp reports whether this device must not admit anyone to the guild:
// it knows its own state is stale. A flag raised only on a peer's claim does
// not count; a proven gap does (mintBarred).
func (s *Service) catchingUp(guildID string) bool {
	s.mu.RLock()
	shut := s.outOfSync[guildID] && !s.outOfSyncClaimed[guildID]
	s.mu.RUnlock()
	return shut || s.mintBarred(guildID) != nil
}

// ProfileName returns a peer's learned display name for a fingerprint, or "".
func (s *Service) ProfileName(fingerprint string) string {
	return s.ProfileOf(fingerprint).Name
}

// Contacts returns known peers and their verification status.
// GuildInvite is an offer to join a server, pushed by a contact you verified.
// It is NOT membership: nothing happens until the invitee accepts and redeems
// the code themselves.
type GuildInvite struct {
	Code     string `json:"code"`
	Guild    string `json:"guild"`
	From     string `json:"from"`     // inviter's fingerprint
	FromName string `json:"fromName"` // inviter's display name
}

// OnGuildInvite fires when a verified contact offers to add us to a server.
func (s *Service) OnGuildInvite(fn func(GuildInvite)) {
	s.mu.Lock()
	s.onGuildInvite = append(s.onGuildInvite, fn)
	s.mu.Unlock()
}

func (s *Service) emitGuildInvite(inv GuildInvite) {
	s.mu.RLock()
	cbs := append([]func(GuildInvite){}, s.onGuildInvite...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(inv)
	}
}

func (s *Service) Contacts() ([]domain.Contact, error) {
	return s.store.Contacts()
}

// An AccountContact is one person in the contact list: an account, with
// every device of it this device has seen folded in.
type AccountContact struct {
	Fingerprint string
	// PeerID is the account's first device seen, or, when none has been, the
	// placeholder row's key, which VerifyContact accepts like a device's.
	PeerID string
	// Devices are the peer IDs seen for the account, first seen first.
	Devices []string
	// Verified holds when any row of the account is verified: verification
	// is of the account, and a device sighted after it records an unverified
	// row of its own.
	Verified  bool
	FirstSeen time.Time
}

// AccountContacts is Contacts with one entry per account, in the order each
// account was first seen. Contacts itself stays one row per device, which is
// what address lookups and pruning work on.
func (s *Service) AccountContacts() ([]AccountContact, error) {
	rows, err := s.store.Contacts()
	if err != nil {
		return nil, err
	}
	return foldContacts(rows), nil
}

// foldContacts groups device rows by the account fingerprint each was
// recorded under, and by nothing else. That fingerprint is what presence()
// answered when the device was sighted: the account its certificate proves,
// or for a device we hold no certificate for, its own key's fingerprint. So
// a row only ever joins the account it was recorded as, and a row with no
// fingerprint stays alone.
func foldContacts(rows []domain.Contact) []AccountContact {
	out := make([]AccountContact, 0, len(rows))
	at := map[string]int{}
	for _, r := range rows {
		i, ok := at[r.Fingerprint]
		if !ok || r.Fingerprint == "" {
			i = len(out)
			out = append(out, AccountContact{Fingerprint: r.Fingerprint, PeerID: r.PeerID, Devices: []string{}, FirstSeen: r.FirstSeen})
			if r.Fingerprint != "" {
				at[r.Fingerprint] = i
			}
		}
		c := &out[i]
		c.Verified = c.Verified || r.Verified
		if r.FirstSeen.Before(c.FirstSeen) {
			c.FirstSeen = r.FirstSeen
		}
		if r.Fingerprint != "" && r.PeerID == store.PlaceholderPeerID(r.Fingerprint) {
			continue
		}
		if len(c.Devices) == 0 {
			c.PeerID = r.PeerID
		}
		c.Devices = append(c.Devices, r.PeerID)
	}
	return out
}

// VerifyContact marks a peer as human-verified after an out-of-band fingerprint
// check. It is VerifyFingerprint for the account behind peerID, so it records
// the devices verified and clears a new-device mark the same way.
func (s *Service) VerifyContact(peerID string) error {
	contacts, err := s.store.Contacts()
	if err != nil {
		return err
	}
	for _, c := range contacts {
		if c.PeerID == peerID && c.Fingerprint != "" {
			return s.VerifyFingerprint(c.Fingerprint)
		}
	}
	return fmt.Errorf("app: unknown contact %s", peerID)
}

// VerifyFingerprint marks a fingerprint (a member's stable identity) as
// human-verified after an out-of-band comparison.
//
// Verifying must never depend on a contact row already existing. The underlying
// call is an UPDATE, so it failed — with a raw store string shown straight to the
// user — for anyone whose row we had not recorded or had since pruned: a guild
// member you have never had a direct connection to, or a contact the launch-time
// prune took. Fall back to the same placeholder-row insert device linking uses;
// the user comparing safety numbers is the whole of the evidence here, and it
// does not become less true because we have no row.
func (s *Service) VerifyFingerprint(fingerprint string) error {
	if fingerprint == "" {
		return fmt.Errorf("app: no fingerprint given")
	}
	err := s.store.SetVerifiedByFingerprint(fingerprint)
	if err != nil {
		err = s.store.ImportVerifiedFingerprint(fingerprint)
	}
	if err == nil {
		// What was verified includes the devices they have now: a mark for
		// a new one since (NewDeviceSinceVerified) starts over from here.
		s.snapshotVerifiedDevices(fingerprint)
	}
	return err
}

// ImportVerifiedFingerprints seeds verifications carried over from another
// device (device linking). Unlike VerifyFingerprint it doesn't require the
// peers to have been sighted on this device yet. Best-effort per entry.
func (s *Service) ImportVerifiedFingerprints(fprs []string) {
	for _, f := range fprs {
		_ = s.store.ImportVerifiedFingerprint(f)
	}
}

// VerifiedFingerprints returns which fingerprints the user has verified.
func (s *Service) VerifiedFingerprints() map[string]bool {
	m, err := s.store.VerifiedFingerprints()
	if err != nil {
		return map[string]bool{}
	}
	return m
}

// Close shuts everything down.
//
// It returns once no self-erase of this session is in flight, and none
// starts after it (see eraseGate). Closing again does nothing, so a Close
// after the session's erase writes nothing into the erased directory.
//
// Its waits share one bound, closeEraseWait, counted from the call: the wait
// for a beat's flush in flight (closeBeatWait, inside closeSession) and the
// wait for an erase in flight both fall within it.
func (s *Service) Close() error {
	deadline := time.Now().Add(closeEraseWait)
	s.closeSession()
	s.erase.shutAfterErase(deadline)
	return nil
}

// closeSession stops the session and closes what it holds, once.
func (s *Service) closeSession() {
	s.closeOnce.Do(s.closeNow)
}

func (s *Service) closeNow() {
	// Stop the loops and topic readers before pulling the store and host out
	// from under them.
	if s.cancel != nil {
		s.cancel()
	}
	s.stopBeats()
	s.waitBeats()
	s.stopOfferGaps()
	s.stopGreetRetries()
	s.closeLargeFiles()
	s.stopMediaRelay()
	if s.offgrid != nil {
		s.offgrid.Close()
	}
	if s.peers != nil {
		// Flush past the write throttle: everything learned in the last few
		// seconds of a session is exactly what the next launch wants. The
		// last write: a connection callback still running writes nothing after
		// it, so nothing comes back into a directory being erased.
		_ = s.peers.Close(s.dataDir)
	}
	if s.host != nil {
		_ = s.host.Close()
	}
	s.links.close()
	if s.mls != nil {
		_ = s.mls.Close()
	}
	if s.store != nil {
		_ = s.store.Close()
	}
	if s.releaseProfile != nil {
		s.releaseProfile()
	}
}

// stopBeats stops the coalescing timers (receipts, hides, read markers) and
// keeps them from being armed again. A timer left running would fire after
// Close, into a service whose store and engine are gone.
func (s *Service) stopBeats() {
	s.beatGate.Lock()
	s.beatsStopped.Store(true)
	s.beatGate.Unlock()
	for _, b := range []struct {
		mu *sync.Mutex
		t  **time.Timer
	}{{&s.receiptMu, &s.receiptTimer}, {&s.hideMu, &s.hideTimer}, {&s.readMarkMu, &s.readMarkTimer}} {
		b.mu.Lock()
		if *b.t != nil {
			(*b.t).Stop()
			*b.t = nil
		}
		b.mu.Unlock()
	}
}

// closeBeatWait bounds how long closing waits for a receipt, hide or
// read-marker flush in flight. A flush is a few encryptions and a publish,
// done in milliseconds; this only stops one stalled in the engine from
// holding Close, or a self-erase, without bound. Kept well inside
// closeEraseWait, so a Close that also waits for an erase in flight still
// returns within closeEraseWait. A variable for tests.
var closeBeatWait = 10 * time.Second

// waitBeats waits for the flushes in flight, at most closeBeatWait. It runs
// after cancel and stopBeats, so no flush starts during or after it. One
// still running when it gives up is left: closeNow then closes the host, the
// engine and the store before it returns, so that flush can send or write
// nothing from then on, and a self-erase starts only after closeNow returns.
func (s *Service) waitBeats() {
	done := make(chan struct{})
	go func() {
		s.beatFlights.Wait()
		close(done)
	}()
	t := time.NewTimer(closeBeatWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		log.Printf("concord/app: closing with a receipt, hide or read-marker flush still running; it is left, and can send nothing once the host is closed")
	}
}

// beat wraps a coalescing flush for its timer: it runs only before stopBeats,
// and Close waits for it to return.
func (s *Service) beat(flush func()) func() {
	return func() {
		s.beatGate.Lock()
		if s.beatsStopped.Load() {
			s.beatGate.Unlock()
			return
		}
		s.beatFlights.Add(1)
		s.beatGate.Unlock()
		defer s.beatFlights.Done()
		flush()
	}
}

// AddDeviceSlot turns on fingerprint unlock for this unlocked session's
// keystore (identity.AddDeviceSlot). The caller has proven the passphrase.
func (s *Service) AddDeviceSlot(slotID, u []byte) error {
	return identity.AddDeviceSlot(keystorePathIn(s.dataDir), s.id, slotID, u)
}

// RemoveDeviceSlot turns fingerprint unlock off (slotID nil: whatever slot
// there is).
func (s *Service) RemoveDeviceSlot(slotID []byte) error {
	return identity.RemoveDeviceSlot(keystorePathIn(s.dataDir), s.id, slotID)
}

// VerifyDeviceSecret reports whether u opens the keystore's slot slotID to
// this session's own keys: the App Lock gate's check.
func (s *Service) VerifyDeviceSecret(slotID, u []byte) error {
	id, err := identity.OpenWithDeviceSlot(keystorePathIn(s.dataDir), slotID, u)
	if err != nil {
		return err
	}
	if !bytes.Equal(id.PublicKey(), s.id.PublicKey()) {
		return identity.ErrDeviceSlotMismatch
	}
	return nil
}

// AppLockOff reports whether the user turned App Lock off. It is on by
// default once fingerprint unlock is on.
func (s *Service) AppLockOff() bool {
	v, _ := s.store.GetSetting("applock.off")
	return v == "1"
}

// SetAppLockOff records the user's App Lock choice.
func (s *Service) SetAppLockOff(off bool) error {
	v := ""
	if off {
		v = "1"
	}
	return s.store.SetSetting("applock.off", v)
}

// DeviceSlotID is the id of the keystore's fingerprint slot in dataDir, or
// nil. It reads nothing secret.
func DeviceSlotID(dataDir string) []byte {
	return identity.DeviceSlotID(keystorePathIn(dataDir))
}

// VerifyPassphrase reports whether passphrase decrypts the keystore in dataDir.
// Used to re-check the passphrase when a session is already unlocked, so a
// second unlock attempt can't silently succeed with the wrong passphrase.
func VerifyPassphrase(dataDir, passphrase string) bool {
	_, err := identity.LoadKeystore(keystorePathIn(dataDir), passphrase)
	return err == nil
}

// parseBootstrapPeers converts multiaddr strings (each ending in /p2p/<id>) to
// AddrInfos for DHT bootstrapping and relay.
func parseBootstrapPeers(addrs []string) ([]peer.AddrInfo, error) {
	var out []peer.AddrInfo
	for _, a := range addrs {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		ma, err := multiaddr.NewMultiaddr(a)
		if err != nil {
			return nil, fmt.Errorf("app: bad bootstrap addr %q: %w", a, err)
		}
		pi, err := peer.AddrInfoFromP2pAddr(ma)
		if err != nil {
			return nil, fmt.Errorf("app: bad bootstrap addr %q: %w", a, err)
		}
		out = append(out, *pi)
	}
	return out, nil
}

// withBuiltInDoors adds, to each bootstrap peer that is also one of this
// build's built-in rendezvous nodes (the same peer ID), the build's other
// addresses for it. A saved list is kept as the user's own and never replaced
// by a newer build's, so without this an install set up before a node gained a
// door (tcp/443 for networks that pass only HTTPS, cmd/rendezvous/p2pws.go)
// would never learn of it. Only a node the user already lists gains
// addresses, and the transport authenticates its peer ID on every one.
func withBuiltInDoors(peers []peer.AddrInfo) []peer.AddrInfo {
	built, err := parseBootstrapPeers(BuiltInRendezvous())
	if err != nil || len(built) == 0 {
		return peers
	}
	extra := map[peer.ID][]multiaddr.Multiaddr{}
	for _, b := range built {
		extra[b.ID] = append(extra[b.ID], b.Addrs...)
	}
	out := make([]peer.AddrInfo, len(peers))
	for i, p := range peers {
		out[i] = peer.AddrInfo{ID: p.ID, Addrs: append([]multiaddr.Multiaddr(nil), p.Addrs...)}
		for _, a := range extra[p.ID] {
			if !multiaddrIn(out[i].Addrs, a) {
				out[i].Addrs = append(out[i].Addrs, a)
			}
		}
	}
	return out
}

func multiaddrIn(list []multiaddr.Multiaddr, a multiaddr.Multiaddr) bool {
	for _, b := range list {
		if b.Equal(a) {
			return true
		}
	}
	return false
}

// deriveStoreKey derives the 32-byte at-rest message key from the identity seed
// via HKDF, so message-body encryption is bound to the passphrase-protected
// identity without a second secret.
func deriveStoreKey(id *identity.Identity) []byte {
	r := hkdf.New(sha256.New, id.Seed(), nil, []byte("concord-store-v1"))
	key := make([]byte, 32)
	_, _ = io.ReadFull(r, key)
	return key
}

// deriveMLSSigningKey derives a dedicated, deterministic Ed25519 key for signing
// MLS messages. It is HKDF-separated from the identity's libp2p key so the two
// protocols never share signing material, yet it is reproducible on every start
// (no storage needed) — which is what makes send-after-restart work.
func deriveMLSSigningKey(id *identity.Identity) ed25519.PrivateKey {
	r := hkdf.New(sha256.New, id.Seed(), nil, []byte("concord-mls-sig-v1"))
	seed := make([]byte, ed25519.SeedSize)
	_, _ = io.ReadFull(r, seed)
	return ed25519.NewKeyFromSeed(seed)
}

// rosterUnavailable reports whether an error from the MLS layer means "there is
// no group state here for that id" rather than something worse.
//
// Two halves of a guild live in two places — the row, channels and messages in
// SQL, the group state in a file under mls/ — and nothing has ever guaranteed
// they arrive or survive together. A crash between SaveGuild and the first
// persisted epoch, a half-finished leave on a build that predates the
// tombstone, a restore that copied the database and not the directory beside
// it: each leaves a guild that reads perfectly and cannot say who is in it.
//
// The check is on the sentinel, not on the message text: the string is
// upstream's and would break silently if it ever changed wording.
func rosterUnavailable(err error) bool {
	return errors.Is(err, mls.ErrGroupNotFound)
}

// noteStrandedGuilds says so, once per launch and by name, when a restored
// guild has no group state on disk.
//
// It exists because the alternative is silence until something asks for the
// member panel — which is how this cost a real user their whole account: the
// panel fetch failed thirty seconds into an unlock, the login screen swallowed
// it, and the only evidence anywhere was an RPC nobody was watching. A guild
// that cannot name its members is a fact about the install, and the log is
// where facts about the install belong.
//
// Not fatal, and deliberately not a repair: the group state legitimately comes
// back from any member the next time we sync, and deleting a guild's history
// because a file next to it is missing would be the worse trade by far.
func (s *Service) noteStrandedGuilds() {
	s.mu.RLock()
	type pair struct{ id, name string }
	guilds := make([]pair, 0, len(s.guilds))
	groups := make(map[string]mls.GroupID, len(s.guilds))
	for id, g := range s.guilds {
		guilds = append(guilds, pair{id, g.Name})
		groups[id] = g.GroupID
	}
	s.mu.RUnlock()

	for _, g := range guilds {
		if _, err := s.mls.Members(s.ctx, groups[g.id]); err != nil && rosterUnavailable(err) {
			log.Printf("concord/app: guild %s (%q) has no group state on this device: its channels and history are intact, but its member list stays empty until a member syncs to you", g.id, g.name)
		}
	}
}

// accountKeyOf returns the account public key that a member credential
// authenticates under — the single identity that ownership, bans, roles, and
// message attribution are all keyed on, regardless of which device produced the
// leaf. A legacy bare 32-byte credential IS the account key (single-device, and
// every pre-multi-device client), so it passes straight through — this keeps the
// whole authorization model unchanged for existing guilds. A device-cert
// credential (multi-device) carries its accountPub and is only honored when the
// account's signature over the device key verifies; an unverified/garbage cert
// returns the raw bytes so a forged cert can't silently masquerade as some other
// account (it just fails to match any real member).
// usableAccountKey: see identity.UsableAccountKey.
func usableAccountKey(k []byte) bool { return identity.UsableAccountKey(k) }

func accountKeyOf(cred []byte) []byte {
	return identity.AccountKeyOf(cred)
}

// accountFingerprintOf is the safety-number fingerprint of the account behind a
// credential — use this instead of FingerprintOf(cred) everywhere a credential
// is turned into a member identity, so device leaves map to their account.
func accountFingerprintOf(cred []byte) string {
	return identity.FingerprintOf(accountKeyOf(cred))
}

// AccountKeyOf / AccountFingerprintOf expose credential normalization to the
// bridge, so a member view collapses all of an account's device leaves onto the
// single account identity (one row, the account's name, not a per-device cert).
func (s *Service) AccountKeyOf(cred []byte) []byte         { return accountKeyOf(cred) }
func (s *Service) AccountFingerprintOf(cred []byte) string { return accountFingerprintOf(cred) }

// presenceFor derives the UI view for a peer from the key embedded in its
// PeerID. This is correct for a legacy account-key PeerID (PeerID == account);
// a linked device's PeerID is its device key, which this can't map to an
// account — use Service.presence for that.
func presenceFor(p peer.ID) PeerPresence {
	pp := PeerPresence{PeerID: p.String()}
	if pub, err := p.ExtractPublicKey(); err == nil {
		if raw, err := pub.Raw(); err == nil {
			pp.Fingerprint = identity.FingerprintOf(raw)
		}
	}
	return pp
}

// learnDeviceCert records the device→account mapping from a credential, so a
// later presence() lookup for that device's PeerID resolves to the account.
// A no-op for a legacy bare credential (PeerID already == account).
func (s *Service) learnDeviceCert(cred []byte) {
	cert, ok := identity.ParseDeviceCert(cred)
	if !ok || !cert.Verify() {
		return
	}
	// A device of ours that we unlinked must not be re-adopted, whatever carries
	// its certificate back to us — a leaf we could not remove from some guild, a
	// message that was already in flight, its own hello. This is the single place
	// every one of those paths goes through.
	if s.deviceIsRevoked(cert.DevicePub) || s.certRevoked(cert) {
		return
	}
	key := hex.EncodeToString(cert.DevicePub)
	fpr := identity.FingerprintOf(cert.AccountPub)
	s.deviceMu.Lock()
	if s.deviceAccounts == nil {
		s.deviceAccounts = map[string]string{}
	}
	// A key keeps the account it was first learnt for. A certificate is the
	// account's word about a device key, and the key never signs back, so a
	// second account's certificate for the same key proves nothing about it.
	if had, ok := s.deviceAccounts[key]; !ok || had == fpr {
		s.deviceAccounts[key] = fpr
	}
	s.deviceMu.Unlock()
}

// learnLeafDeviceCert is learnDeviceCert for a credential read off a leaf (a
// roster, a message's sender): it is learnt only when the certificate names
// the leaf's own signature key. Any committer of a group can seat a leaf whose
// certificate, signed by its own account, names somebody else's key; without
// the pairing that re-mapped the victim's peer to the committer's account.
func (s *Service) learnLeafDeviceCert(cred, leafKey []byte) {
	cert, ok := identity.ParseDeviceCert(cred)
	if !ok || len(leafKey) == 0 || !bytes.Equal(cert.DevicePub, leafKey) {
		return
	}
	s.learnDeviceCert(cred)
}

// relearnDevices rebuilds the device→account map from a guild's MLS roster.
//
// The map is otherwise only written when we serve someone's join or decrypt a
// message they sent, and it lives in memory. So it emptied on every restart,
// and a linked device that had been quiet since then resolved to the
// fingerprint of its own device key — which matches no member. Everything that
// asks "are you in this guild?" then said no: history sync answered its
// catch-up requests with zero bytes, and because that reply is indistinguishable
// from "nothing to send", the device retried every twenty seconds forever
// without one error to show for it. A phone that missed a commit while asleep
// could never come back.
//
// The roster is the authority we already trust for membership, and every leaf
// carries the device cert that states the mapping, so reading it back is enough.
func (s *Service) relearnDevices(groupID []byte) {
	leaves, err := s.mls.Leaves(s.ctx, groupID)
	if err != nil {
		return
	}
	for _, l := range leaves {
		s.learnLeafDeviceCert(l.Credential, l.Key)
	}
}

// lookupDevice returns the account fingerprint learned for a device key, or ""
// when we have never seen a cert for it.
func (s *Service) lookupDevice(devicePub []byte) string {
	s.deviceMu.RLock()
	defer s.deviceMu.RUnlock()
	return s.deviceAccounts[hex.EncodeToString(devicePub)]
}

// presence is the account-aware presenceFor: it resolves a linked device's
// PeerID (its device key) to the account fingerprint via the learned map,
// falling back to the raw key's fingerprint for a legacy account-key PeerID.
func (s *Service) presence(p peer.ID) PeerPresence {
	pp := PeerPresence{PeerID: p.String()}
	pub, err := p.ExtractPublicKey()
	if err != nil {
		return pp
	}
	raw, err := pub.Raw()
	if err != nil {
		return pp
	}
	s.deviceMu.RLock()
	fpr, isDevice := s.deviceAccounts[hex.EncodeToString(raw)]
	s.deviceMu.RUnlock()
	if isDevice {
		pp.Fingerprint = fpr
	} else {
		pp.Fingerprint = identity.FingerprintOf(raw)
	}
	return pp
}
