package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"weak"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/calllog"
	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/memepack"
	"github.com/ZahakJ/concord/internal/pathpick"
	"github.com/ZahakJ/concord/internal/store"
	"github.com/ZahakJ/concord/internal/version"
)

// bridge is the transport-agnostic API surface the UI drives. It wraps Concord's
// Service (internal/app) and translates domain types into JSON-friendly view
// structs. Two front ends bind to it: the Wails desktop app (main_wails.go,
// which turns OnMessage/OnPresence into runtime events and binds bridge's
// exported methods to JavaScript) and the browser-served web app (main_web.go,
// which exposes the same methods over HTTP and streams events via SSE).
//
// Keeping this layer free of any Wails or HTTP dependency is what lets the
// identical UI run either as a native window or in a browser.
type Bridge struct {
	// The guilds' Discord bridges this computer runs (discordhost.go).
	hostOnce sync.Once
	dhost    *discordHost

	ctx context.Context

	// Fingerprint unlock (devslot.go). enrolUntil, wrapperID and
	// wrapperKnown are guarded by mu; gated is read without it by Dispatch.
	enrolUntil   time.Time
	wrapperID    []byte
	wrapperKnown bool
	gated        atomic.Bool
	// held: the phone has said it is about to close the gate (HoldGate)
	// and EngageAppLock has not finished yet. Set and read without mu, so a
	// core busy, or wedged, under mu still stops serving the page at once.
	held atomic.Bool
	// heldLinkCode: a device-link code from a deep link, waiting for the
	// login screen (pagevalues.go). Guarded by mu.
	heldLinkCode string
	heldLinkAt   time.Time
	// heldJoinCode: a personal invite from a concord://join link the OS
	// handed this process, waiting for the page (pagevalues.go).
	heldJoinCode    string
	heldContactCode string
	heldContactAt   time.Time
	heldJoinAt      time.Time
	// OnJoinLink is told that a join link is waiting; the page then takes it.
	OnJoinLink func()
	// sendClaims: which open page is sending which waiting message
	// (pagevalues.go ClaimSends). Memory only.
	sendClaims map[string]SendClaim
	// OnPageValues is told of each batch of page values the core accepted,
	// so the account's other open pages can take the change.
	OnPageValues func(PageValuesChange)
	// starts counts sessions started (under mu): Dispatch withholds an answer
	// only when a session started behind the gate while the call ran.
	starts uint64
	// OnAppLock is told when the App Lock gate closes or opens.
	OnAppLock func(gated bool)
	// CarryToken, set by the browser build, is its access token now, which a
	// self-update restart hands to the new image so open pages keep working
	// (restart_unix.go).
	CarryToken func() string
	// OnSessionEnd is told whenever the running session ends (Logout,
	// Close, an unlinked device, a wipe or reset). It is called with mu
	// held and must not call back into the bridge.
	OnSessionEnd func()

	mu  sync.Mutex
	svc *appsvc.Service
	// lockReason says why there is no session, for a window that had one (a
	// Lock* value; "" = nothing in this process ended a session, so the core
	// must have started since). See SessionState.
	lockReason string
	// unlinkedFrom is the session an unlink ended (see noteUnlinked), held
	// weakly: its erase may finish later, from a background retry.
	unlinkedFrom weak.Pointer[appsvc.Service]
	// unlockNotice is something the user must be told once after an unlock
	// (see takeUnlockNotice); guarded by mu.
	unlockNotice string
	// linking is set while RedeemLinkCode runs. The link spends up to a
	// minute and a half reaching the other device and up to another minute
	// waiting for its owner's yes, without b.mu, and then erases or
	// replaces the identity on this device; an unlock, restore or reset from
	// another window in that time would have the ground taken from under it.
	linking bool
	// linkWait is what the link shows while the other device asks its owner
	// (see LinkWaiting); nil outside that wait. Guarded by mu.
	linkWait *appsvc.LinkWaiting

	// startOver is the outstanding lock-screen erase confirmation (see
	// BeginStartOver): its ticket, the device state it was opened on, and
	// when. Guarded by mu.
	startOver startOverTicket
	// replace is the outstanding replace question's ticket (see
	// replaceconfirm.go). Guarded by mu.
	replace replaceTicket
	// The visibility vote. See visibility.go: shellBackground is the native
	// mobile lifecycle's answer, clientVisible is what each attached UI says
	// about itself, and the two are ANDed. All three are remembered across a
	// locked service so an identity unlocked while nobody is looking begins
	// life already throttled.
	shellBackground bool
	heardClient     bool
	clientVisible   map[string]bool
	// clientStreams counts the open /events streams per client id. A
	// reconnect reuses the id, so the old stream's teardown can land after
	// the new one attached; only the last stream to close means the client
	// has gone. See DropClient.
	clientStreams map[string]int
	// wantMetered remembers the shell's last SetMetered call for the same
	// reason: the network callback fires as soon as the process starts, long
	// before anybody types a passphrase, and a service born after that must not
	// spend its first minutes walking the DHT on a data plan.
	wantMetered bool

	// Which attached UI asked for each voice call, so a call can end when the
	// UI holding it goes away. See voicelife.go.
	voiceOwn  *voiceOwners
	voiceOnce sync.Once

	// Event sinks, set by whichever transport owns the bridge.
	OnMessage       func(MessageView)
	OnPresence      func()
	OnVoicePresence func(VoicePresence)
	OnVoiceSignal   func(VoiceSignal)
	// OnVoiceSeat fires as the "voice-seat" event when a call moves between
	// the pages attached to this node (voicelife.go).
	OnVoiceSeat func(VoiceSeats)
	OnTyping    func(TypingInfo)
	// OnPanel fires as the "panel" event when a panel's state changed here,
	// at most once a second per panel (internal/app/panels.go).
	OnPanel       func(PanelChange)
	OnGuildUpdate func()
	OnGuildInvite func(appsvc.GuildInvite)
	OnReadState   func(ReadStateView)
	// OnReceipts fires as the "receipts" event when delivery/read ticks for a
	// DM channel changed (ChannelID "" = the read-receipts setting changed).
	OnReceipts func(ReceiptsView)
	// OnHidden fires as the "message-hidden" event when a message is hidden or
	// unhidden with "Delete for me", here or on another of our devices.
	OnHidden    func(HiddenView)
	OnChatPrefs func(map[string]store.ChatPref)
	// OnStory fires as the "story" event when a guild's stories change
	// (GuildID "" = the expiry sweep; recheck every guild).
	OnStory func(StoryUpdate)
	// OnChronicleImport fires as the "chronicle-import" event roughly every five
	// hundred messages of a running chat-export import, and once more when it
	// ends. The terminal beat carries phase "done" or "failed"; the reason for a
	// failure is in ChronicleImportStatus, not in the event, so a progress bar
	// never has to parse one.
	OnChronicleImport func(appsvc.ChatImportProgress)

	// PickDirectory opens the platform's folder chooser and reports what was
	// chosen, or "" when the person cancelled. Set only by a shell that owns a
	// native window to hang a dialog on; nil everywhere else, which is what
	// CanPickDirectory reports so the caller can offer a text field instead of
	// a button that does nothing. It is a HOOK rather than a method because the
	// dialog belongs to the windowing toolkit, and this package must keep
	// building for the browser-served and mobile shells that have none.
	PickDirectory func(title string) (string, error)
	// PickSaveFile opens the platform's "save as" dialog with a suggested
	// name and reports the path chosen, or "" when the person cancelled. A
	// hook for the same reason as PickDirectory; SaveLargeFile uses it.
	PickSaveFile func(title, name string) (string, error)
	// PickPath opens the platform's chooser for a folder or a single file,
	// starting in start when it is not "". The desktop shell sets it to its
	// own dialogs; the browser-served core finds one on the machine through
	// FindChooser instead (pickpath.go).
	PickPath func(title string, folder bool, start string) (string, error)
	// FindChooser looks for a chooser this machine has (the desktop portal,
	// zenity, osascript, PowerShell). Asked lazily and again until it finds
	// one, since the portal may start after the core does.
	FindChooser func() pathpick.Chooser

	pickMu    sync.Mutex
	chooser   pathpick.Chooser
	pathRules *pathpick.Rules
}

// StoryUpdate names the guild whose stories changed ("" = several may have).
type StoryUpdate struct {
	GuildID string `json:"guildId"`
}

// ReadStateView reports a channel's read cursor advancing (locally, in another
// session of this backend, or on another linked device). At is UnixMilli.
type ReadStateView struct {
	ChannelID string `json:"channelId"`
	At        int64  `json:"at"`
}

// ReceiptsView names the DM channel whose message ticks changed.
type ReceiptsView struct {
	ChannelID string `json:"channelId"`
}

// HiddenView reports a "Delete for me" change: Hidden false means it was undone.
type HiddenView struct {
	ChannelID string `json:"channelId"`
	MessageID string `json:"messageId"`
	Hidden    bool   `json:"hidden"`
}

// TypingInfo reports that a peer is typing in a channel.
type TypingInfo struct {
	From      string `json:"from"` // fingerprint
	Name      string `json:"name"` // display name if known
	ChannelID string `json:"channelId"`
	Stop      bool   `json:"stop,omitempty"` // they emptied or left the draft
}

// VoicePresence reports a peer joining or leaving a channel's voice room.
type VoicePresence struct {
	From        string `json:"from"` // peer ID (for signaling)
	Fingerprint string `json:"fingerprint"`
	ChannelID   string `json:"channelId"`
	Action      string `json:"action"`           // join|leave|lock|unlock|knock|admit|move|disconnect
	Target      string `json:"target,omitempty"` // the fingerprint being admitted/moved/disconnected
	Dest        string `json:"dest,omitempty"`   // move: the voice channel to send them to
	Reason      string `json:"reason,omitempty"` // leave: "unload" when a page went away rather than hanging up
	// join: how many media connections that node's page reports, nil when it
	// has not said (an older node, or a page that has not reported yet).
	Links *int `json:"links,omitempty"`
	// join: what that node's page shares for people outside the call to peek
	// at ("s", "c", "sc"; empty for nothing), and the fingerprints it is
	// serving a peek to now. Sanitised by the core (app/voicepeek.go).
	Live string   `json:"live,omitempty"`
	Eyes []string `json:"eyes,omitempty"`
}

// VoiceSignal carries an opaque WebRTC signaling blob from a peer.
type VoiceSignal struct {
	From string `json:"from"`
	// ChannelID is the call the node checked the sender's membership for (or
	// the room a guest was admitted to). The page applies Data to that call;
	// what Data says about its own channel is not consulted.
	ChannelID string `json:"channelId"`
	Data      string `json:"data"`
	// Kind is what the node decided the blob is: "mesh", "decline" or
	// "peek". A peek is routed by the page before its mesh door and never
	// reaches the mesh; the blob has to agree (lib/peek.js).
	Kind string `json:"kind"`
}

func New(ctx context.Context) *Bridge { return &Bridge{ctx: ctx} }

// setContext lets the Wails OnStartup hook supply the runtime context.
func (b *Bridge) SetContext(ctx context.Context) { b.ctx = ctx }

func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		_ = b.svc.Close()
		b.svc = nil
		b.setGate(false)
		b.sessionEnded()
	}
}

// sessionEnded tells OnSessionEnd; mu is held. Every place that drops svc
// calls it, so nothing the shell shows outlives the session.
func (b *Bridge) sessionEnded() {
	if b.dhost != nil {
		b.dhost.stopAll()
	}
	b.clearVoiceSeats()
	b.sendClaims = nil
	if b.OnSessionEnd != nil {
		b.OnSessionEnd()
	}
}

var errLocked = &CodedError{Code: CodeLocked, Msg: "identity is locked; log in first"}

func (b *Bridge) service() (*appsvc.Service, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc == nil {
		return nil, errLocked
	}
	return b.svc, nil
}

// Service is the open session's service, or an error while the identity is
// locked. The launch socket's invites route runs the concord command's steps
// on it (internal/invitesrpc).
func (b *Bridge) Service() (*appsvc.Service, error) { return b.service() }

// ---- View types (JSON shapes the frontend consumes) ----

type IdentityInfo struct {
	PeerID      string           `json:"peerId"`
	Fingerprint string           `json:"fingerprint"`
	DisplayName string           `json:"displayName"`
	Status      string           `json:"status"`
	Emoji       string           `json:"emoji"`
	Color       string           `json:"color"`
	Avatar      string           `json:"avatar"`
	Banner      string           `json:"banner"`
	Presence    string           `json:"presence"`
	Bio         string           `json:"bio"`
	Birthday    string           `json:"birthday,omitempty"` // "MM-DD" only — never a year
	Activity    *appsvc.Activity `json:"activity,omitempty"` // structured now-playing
	Games       []appsvc.Game    `json:"games,omitempty"`    // curated game collection
	Color2      string           `json:"color2,omitempty"`   // gradient partner color
	Frame       string           `json:"frame,omitempty"`    // avatar frame enum id
	Effect      string           `json:"effect,omitempty"`   // card effect enum id
	Style       *appsvc.Style    `json:"style,omitempty"`    // fine-grained style dials
}

type ChannelView struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`     // "text" | "voice" | "announcement" | "forum" | "thread"
	Category string   `json:"category"` // category ID or ""
	Position int      `json:"position"`
	Topic    string   `json:"topic"`            // channel topic/description
	Parent   string   `json:"parent,omitempty"` // forum this thread (post) lives under
	Links    []string `json:"links,omitempty"`  // announcement: consumer channel IDs
	// LastActivity is the newest message time (UnixNano) — forum post ordering.
	LastActivity int64 `json:"lastActivity,omitempty"`
	// Channel access (app/chanaccess.go), for this account: Restricted is a
	// channel sealed under a channel key (the lock), Hidden one this account
	// may not see (D2: the list leaves it out), ReadOnly one it may read but
	// not post in.
	Restricted bool `json:"restricted,omitempty"`
	Hidden     bool `json:"hidden,omitempty"`
	ReadOnly   bool `json:"readOnly,omitempty"`
	// Access is who may read a restricted channel, in a few words
	// ("everyone except bots"): the header's access chip.
	Access string `json:"access,omitempty"`
	// BotsReading names the marked bots that may read the channel, so people
	// know who is listening before they write (docs/BOT-ACCESS.md §5).
	BotsReading []string `json:"botsReading,omitempty"`
	// SlowMode is the governed posting interval in seconds (0 = off); the
	// composer paces itself with it and managers see it in channel settings.
	SlowMode int64 `json:"slowMode,omitempty"`
	// Retention is how long messages are kept in this channel, in seconds
	// (0 = forever) — the channel's own override if set, otherwise the guild's
	// policy. Enforced locally by each client; see Service.SetRetention.
	Retention int64 `json:"retention,omitempty"`
	// Forum metadata, carried here because it IS channel state — the sidebar and
	// the forum settings modal read it from the guild snapshot they already have.
	// A forum board should read ForumBoard instead: it adds the derived author,
	// reply count and excerpt, and both are built from this same in-memory
	// channel, so the two can never disagree.
	ForumTags []domain.ForumTag `json:"forumTags,omitempty"` // forum: the tag palette
	Tags      []string          `json:"tags,omitempty"`      // post: tag IDs into that palette
	Pinned    bool              `json:"pinned,omitempty"`    // post: floated to the top of its board
	Solved    bool              `json:"solved,omitempty"`    // post: marked answered
	Locked    bool              `json:"locked,omitempty"`    // post: closed to new messages
	// Who closed it, and the name to print. Empty after a history sync, which
	// attests no actor — the honest answer is "closed", with no name attached.
	LockedBy   string `json:"lockedBy,omitempty"`
	LockedName string `json:"lockedName,omitempty"`
	Banner     string `json:"banner,omitempty"` // forum: its own artwork
	// View is "dashboard" for a text channel drawn as a grid of its panels
	// (docs/CHANNEL-PANELS.md §12.3), "" for the timeline.
	View string `json:"view,omitempty"`
}

type CategoryView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

type EmojiView struct {
	Name  string `json:"name"`
	Image string `json:"image,omitempty"`
}

type GuildView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind,omitempty"`   // "" guild, "dm" direct message
	DMPeer string `json:"dmPeer,omitempty"` // for a peer DM: the other member's fingerprint
	// MeetingExpires is when an instant meeting closes, in Unix milliseconds
	// (0 for anything else). The room says so ("closes in 3 h"), and a room
	// that disappears past it is said to have closed rather than just gone.
	MeetingExpires int64 `json:"meetingExpires,omitempty"`
	// For a 2-person peer DM, the other member's availability so the rail can
	// show a status dot on the DM bubble (empty for group DMs / non-DMs).
	DMPeerPresence string `json:"dmPeerPresence,omitempty"` // "" | online | idle | dnd | invisible
	DMPeerOnline   bool   `json:"dmPeerOnline,omitempty"`
	DMPeerAvatar   string `json:"dmPeerAvatar,omitempty"` // the other member's profile picture (data URI)
	DMMembers      int    `json:"dmMembers,omitempty"`    // total members in a DM (incl. self); lets the UI hide empty pending DMs
	// DMFaces is the other members (excluding self) of a DM, for the bubble: a
	// single face for a peer DM, several for a group DM (rendered as a collage).
	DMFaces []DMFace `json:"dmFaces,omitempty"`
	DMNamed bool     `json:"dmNamed,omitempty"` // group DM has a user-set custom name
	// DMLeft: a 1:1 whose other person is no longer in its group (they left
	// for good). DMPeer still names them; nothing sent here reaches them.
	DMLeft  bool `json:"dmLeft,omitempty"`
	DMNotes bool `json:"dmNotes,omitempty"` // the self-notes DM (stored name, immune to a peer named "Notes")
	// DMNotesCopy is another Notes group of this account, not the one it uses
	// as Notes: shown under its own name and never as a conversation with a
	// person. DMNotesCopyEmpty says it holds nothing, so it is not listed.
	DMNotesCopy      bool `json:"dmNotesCopy,omitempty"`
	DMNotesCopyEmpty bool `json:"dmNotesCopyEmpty,omitempty"`
	// The last thing said in this conversation, for the DM list's second line.
	// DM guilds only: it costs one row read and one open per conversation, which
	// is affordable for a handful of DMs and would not be for every channel of
	// every guild. DMPreview is already flattened by the inbox's rule, so a
	// poll or an attachment reads as a poll or an attachment rather than as a
	// token, and DMPreviewMine says whether to prefix it with "You:".
	DMPreview     string `json:"dmPreview,omitempty"`
	DMPreviewMine bool   `json:"dmPreviewMine,omitempty"`
	DMPreviewAt   int64  `json:"dmPreviewAt,omitempty"` // unix millis, 0 = nothing said yet
	IsOwner       bool   `json:"isOwner"`
	// OwnerFingerprint authenticates relayed guest messages: kind:"guest" is only
	// honoured in a meeting when the owner (the host) signed it. Without it a
	// member could forge an unaccountable "guest" author.
	OwnerFingerprint string `json:"ownerFingerprint,omitempty"`
	// Heir is the member the current owner pre-authorized to claim ownership
	// ("" = none). Drives the heir badge, the owner's revoke affordance, and
	// the heir's own "take ownership" affordance.
	Heir      string `json:"heir,omitempty"`
	CanManage bool   `json:"canManage"` // viewer may invite/kick/ban here
	MyPerms   uint32 `json:"myPerms"`   // viewer's effective permission bitmask
	// Door is who may come in: "" anyone with a code, "invited" only those the
	// guild invited. DoorOpen: it is invited, yet someone may still admit
	// anyone (app/door.go).
	Door     string `json:"door,omitempty"`
	DoorOpen bool   `json:"doorOpen,omitempty"`
	// ChannelAccess: this build can change channel access (the flag is on and
	// this is a guild, not a DM or meeting). Showing a restricted channel's
	// record needs no flag.
	ChannelAccess bool           `json:"channelAccess,omitempty"`
	Icon          string         `json:"icon"`        // guild logo (data URI)
	Banner        string         `json:"banner"`      // guild banner image (data URI)
	Description   string         `json:"description"` // guild blurb
	Channels      []ChannelView  `json:"channels"`
	Categories    []CategoryView `json:"categories"`
	Emoji         []EmojiView    `json:"emoji"`
	// OutOfSync: this member is stranded at an old MLS epoch that no reachable
	// peer could bridge; new messages can't be decrypted until re-invited.
	OutOfSync bool `json:"outOfSync,omitempty"`
	// OwnerUnverified: this device could not confirm who founded the guild
	// from its group, so nobody holds owner powers here until it can. No
	// owner fingerprint is sent while it holds.
	OwnerUnverified bool `json:"ownerUnverified,omitempty"`
	// OwnerConflict: this device refused a governance op dated before a
	// handover its signer had already made (app/ownerpin.go), unix seconds of
	// the last one; 0 for never.
	OwnerConflict int64 `json:"ownerConflict,omitempty"`
	// HeldLate: for the owner, held access records that arrived after this
	// device folded the handover, to review (app/ownerpin.go).
	HeldLate int `json:"heldLate,omitempty"`
	// Evicted is "removed" or "banned" when this device is no longer a member of
	// the guild — a TERMINAL state, entered only on proof (a commit that blanked
	// our leaf, or an authorized committer's refusal), never on a failure to
	// decrypt. It is what the UI branches on to stop offering a composer that
	// writes into nothing. Absent means we are still a member, whatever the
	// state of the ratchet: OutOfSync is the recoverable case and must never be
	// dressed up as this one.
	Evicted string `json:"evicted,omitempty"`
	// SeatFlags lists leaves of this guild that carry a credential which does
	// not match their key (app/seatcheck.go); SeatNotices what was already
	// done about such leaves. Both drive one banner.
	SeatFlags   []appsvc.SeatFlag   `json:"seatFlags,omitempty"`
	SeatNotices []appsvc.SeatNotice `json:"seatNotices,omitempty"`
	// EvictedReason is the optional note from the signed kick or ban, shown
	// on the terminal banner. Empty when the moderator wrote nothing.
	EvictedReason string `json:"evictedReason,omitempty"`
	// Alone: nobody else is left in this guild's group. It is what lets the
	// sync banner stop claiming to be waiting for someone to come online when
	// there is no longer anyone who could come.
	Alone bool `json:"alone,omitempty"`
	// HistoryPending: this device joined and no catch-up has run to the end
	// yet, so an empty channel is loading rather than empty. HistoryPeers is
	// how many members it is connected to, the devices that history comes
	// from: zero means it waits for one to come online. NeedsUpdate names what
	// this guild holds in a format newer than this build reads ("history",
	// "archive"). All three in app/histsync.go.
	// EmojiTag changes whenever the guild's custom emoji do. In GuildsLean
	// Emoji carries names only, and GuildEmoji the pictures.
	EmojiTag       string `json:"emojiTag,omitempty"`
	HistoryPending bool   `json:"historyPending,omitempty"`
	HistoryPeers   int    `json:"historyPeers,omitempty"`
	NeedsUpdate    string `json:"needsUpdate,omitempty"`
	// CannotRepair: this device fell behind members it can see, and it is the
	// guild's only possible committer, so no re-add can ever reach it. The
	// banner says so instead of offering "Continue from here", which ResolveSync
	// refuses in this state.
	CannotRepair bool `json:"cannotRepair,omitempty"`
	// LastActivity is the newest message time (UnixNano) across the guild's
	// channels — the UI sorts DM conversations by it, most recent first.
	LastActivity int64 `json:"lastActivity,omitempty"`
	// MyMutedUntil is when THIS account's mute in this guild lapses (unix
	// seconds; 0 = not muted). The member roster already carries everyone's,
	// including yours — but the composer does not have the roster, and it is
	// the one surface that has to know: a muted member could type a whole
	// message with nothing on screen to say it would bounce.
	MyMutedUntil int64 `json:"myMutedUntil,omitempty"`
}

// DMFace is one member's avatar data for a DM bubble (used to build the group
// DM collage). Mirrors the fields Avatar needs to render an image or initials.
type DMFace struct {
	Name    string `json:"name"`
	Avatar  string `json:"avatar,omitempty"`
	Color   string `json:"color,omitempty"`
	Emoji   string `json:"emoji,omitempty"`
	Pending bool   `json:"pending,omitempty"` // invited but hasn't joined yet
}

type MessageView struct {
	ID         string `json:"id"`
	ChannelID  string `json:"channelId"`
	Sender     string `json:"sender"`     // authenticated fingerprint
	SenderName string `json:"senderName"` // self-asserted display name
	Kind       string `json:"kind"`       // "" normal chat, "system" join/create notice, "app" machine payload (never rendered as chat)
	ReplyTo    string `json:"replyTo"`    // ID of the replied-to message, or ""
	// Backfill: this event carries history that arrived by sync, not a message
	// somebody just wrote. Chimes, OS notifications and the inbox refresh stay
	// silent for it; the row still renders and still counts if it is newer
	// than the channel's read mark. Only ever true on the event stream.
	Backfill bool   `json:"backfill,omitempty"`
	Content  string `json:"content"`
	// Dir is the base direction the AUTHOR laid the message out in: "rtl",
	// "ltr", or "" for the per-line heuristic. It has to reach the view layer
	// because the reader cannot derive it — the heuristic is precisely what
	// the author overrode. Omitted when empty so the overwhelming majority of
	// messages, which never set one, cost nothing on this wire either.
	Dir       string              `json:"dir,omitempty"`
	Deleted   bool                `json:"deleted"`
	Expired   bool                `json:"expired"` // disappeared via a timer (not a manual delete)
	Edited    bool                `json:"edited"`
	Pinned    bool                `json:"pinned"`
	Reactions map[string][]string `json:"reactions"` // emoji -> fingerprints
	// Unverified says this row reached this device THROUGH ANOTHER MEMBER with
	// nothing proving who wrote it — a history-sync backfill of a message that
	// carried no author signature. It has to reach the view layer because the
	// reader cannot derive it and it changes what the row means: the name on it
	// is the serving peer's claim, not a proof. Live messages never carry it.
	Unverified bool `json:"unverified,omitempty"`
	// Unprotected: the row arrived in the clear in a channel the guild's bot
	// rule seals, so every bot in the guild could read it
	// (docs/BOT-ACCESS.md §3.6). Optional; a client may ignore it.
	Unprotected bool   `json:"unprotected,omitempty"`
	Sent        string `json:"sent"`
	// Mirror is set on a row the guild's bridge mirrored from Discord and every
	// rule of docs/DISCORD-BRIDGE.md 3.1 honours: the remote author's name,
	// portrait and original time, drawn with the Discord mark. Decided by the
	// core when the row is drawn (app.MirrorViews), never taken from the wire.
	Mirror *appsvc.MirrorView `json:"mirror,omitempty"`
	// MentionsMe and MentionReasons say whether the row addresses this
	// account and how: "user", "role:<id>", "everyone", "here" (app/
	// mentions.go). Set on the live "message" event only, judged against the
	// roles held when it arrived; absent on rows read back from a list.
	MentionsMe     bool     `json:"mentionsMe,omitempty"`
	MentionReasons []string `json:"mentionReasons,omitempty"`
}

type MemberView struct {
	Fingerprint string           `json:"fingerprint"`
	Name        string           `json:"name"`     // effective display name (nickname if set, else profile name)
	Username    string           `json:"username"` // underlying profile name, surfaced when a nickname shadows it
	Status      string           `json:"status"`
	Emoji       string           `json:"emoji"`
	Color       string           `json:"color"`
	Avatar      string           `json:"avatar"`
	Banner      string           `json:"banner"`
	Presence    string           `json:"presence"` // "" | online | idle | dnd | invisible
	Bio         string           `json:"bio"`
	Birthday    string           `json:"birthday,omitempty"` // "MM-DD" only — never a year; 🎂 is a per-VIEWER render off their local clock
	Activity    *appsvc.Activity `json:"activity,omitempty"` // structured now-playing
	Games       []appsvc.Game    `json:"games,omitempty"`    // curated game collection
	Color2      string           `json:"color2,omitempty"`   // gradient partner color
	Frame       string           `json:"frame,omitempty"`    // avatar frame enum id
	Effect      string           `json:"effect,omitempty"`   // card effect enum id
	Style       *appsvc.Style    `json:"style,omitempty"`    // fine-grained style dials
	IsSelf      bool             `json:"isSelf"`
	Online      bool             `json:"online"`
	Verified    bool             `json:"verified"`
	// NewDevice: verified, with a device linked since (the verified badge
	// carries "New device since you verified" until they are verified again).
	NewDevice  bool     `json:"newDevice,omitempty"`
	IsOwner    bool     `json:"isOwner"`    // guild owner (implicit full authority)
	IsHeir     bool     `json:"isHeir"`     // named heir (may claim ownership at any time)
	Perms      uint32   `json:"perms"`      // effective permission bitmask
	CanManage  bool     `json:"canManage"`  // owner or manage-members holder
	RoleIDs    []string `json:"roleIds"`    // assigned role IDs (highest-first from Roles())
	MutedUntil int64    `json:"mutedUntil"` // unix seconds muted-until (0 = not muted)
	// Outranked: the viewer stands above this member (owner, or a strictly
	// higher top role), so mute/kick/ban may be offered.
	Outranked bool `json:"outranked"`
	Pending   bool `json:"pending"` // added but not yet joined (shown greyed)
	// Bot is the moderators' governance mark, what "deny bots" acts on.
	// DeclaresBot is the account's own claim (concord --bot), shown to those
	// who could mark it until they do (app/chanaccess.go, D6).
	Bot         bool `json:"bot,omitempty"`
	DeclaresBot bool `json:"declaresBot,omitempty"`
	// BotOwner: whose bot the guild owner's mark says it is, which is only
	// ever the owner who signed the mark (app/agentlink.go), and that
	// account's name here. Empty for everyone else.
	BotOwner     string `json:"botOwner,omitempty"`
	BotOwnerName string `json:"botOwnerName,omitempty"`
	// Guard: the name collides, and is drawn with the fingerprint mark
	// after it (docs/MIGRATION-DISCORD.md 2.16, app/nameguard.go).
	Guard *appsvc.NameGuard `json:"guard,omitempty"`
}

type ContactView struct {
	// PeerID is one device of the account: the first seen, so it is stable.
	// Any of Devices does as well wherever a contact's peer ID is asked for.
	PeerID      string `json:"peerId"`
	Fingerprint string `json:"fingerprint"`
	// Devices is every device of the account this device has seen, by peer
	// ID, first seen first. Empty for someone verified on another of our
	// devices and not met here yet.
	Devices  []string `json:"devices"`
	Name     string   `json:"name"` // profile display name (may be "" if unknown)
	Verified bool     `json:"verified"`
	// The learned profile's face, so people pickers (New message, Add members,
	// Invite) show the same avatar as every other surface instead of an
	// initials disc. Empty when we've never learned a profile for them.
	Avatar string `json:"avatar,omitempty"`
	Emoji  string `json:"emoji,omitempty"`
	Color  string `json:"color,omitempty"`
}

// ---- Connection settings (usable before unlock) ----

// Logout closes the running Service and locks the app again (back to the login
// screen) without deleting anything.
func (b *Bridge) Logout() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		_ = b.svc.Close()
		b.svc = nil
		b.setGate(false)
		b.sessionEnded()
	}
	b.enrolUntil = time.Time{}
	b.lockReason = LockSignedOut
	return nil
}

// HasIdentity reports whether an identity keystore already exists, so the UI
// can show "Unlock" vs "Create a passphrase".
func (b *Bridge) HasIdentity() (bool, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return false, err
	}
	return appsvc.HasIdentity(dir), nil
}

// labelAlteredNotice is said once when an unlock found that the part of the
// keystore readable without the passphrase (the account it names) had been
// changed, and corrected it. It means someone, or something, wrote to this
// device's files; the account itself was never at risk from it.
const labelAlteredNotice = "This device's keystore had been altered: the account it showed before unlocking didn't match the account inside. Concord has corrected it. If you didn't do this, someone may have had access to this device's files."

// takeUnlockNotice returns the notice the last unlock left, once.
func (b *Bridge) takeUnlockNotice() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := b.unlockNotice
	b.unlockNotice = ""
	return n
}

// redeemLink is appsvc.RedeemLinkWatch, a variable so a test can make it fail.
var redeemLink = appsvc.RedeemLinkWatch

// errLinkInProgress refuses an identity-changing call while another window
// is linking this device.
var errLinkInProgress = errors.New("this device is being linked to an account in another window; wait for that to finish")

// RestoreFromMnemonic reconstructs the identity from a recovery phrase, sealing
// it under a new passphrase. Refused if an identity already exists here (the
// user must "start over" first) or while unlocked.
//
// confirm is the ticket of the replace question the user said yes to, and
// typed what they typed there (StartOverWord); see replaceconfirm.go.
func (b *Bridge) RestoreFromMnemonic(phrase, passphrase, confirm, typed string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		return errors.New("already unlocked; restart the app to restore")
	}
	if b.linking {
		return errLinkInProgress
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	if appsvc.HasIdentity(dir) {
		return errors.New("an identity already exists on this device — choose \"start over\" first")
	}
	if strings.TrimSpace(passphrase) == "" {
		return errors.New("choose a passphrase to protect the restored identity")
	}
	if _, err := identity.SeedFromMnemonic(phrase); err != nil {
		return errBadPhrase
	}
	token, err := b.takeReplaceLocked(confirm, typed)
	if err != nil {
		return err
	}
	// Data already on the device (a lost keystore, an unfinished erase) goes
	// through the replace gate: kept if it is the phrase's account's, else
	// asked about with the same confirmation as a restore over an account.
	return b.afterRestore(appsvc.RestoreOverExisting(dir, phrase, passphrase, token))
}

// RestoreOverExisting is the forgot-passphrase recovery path: a (locked,
// inaccessible) identity already exists on this device, and the user is
// recovering the SAME account from its recovery phrase under a new passphrase.
// The phrase is validated FIRST — a typo can never destroy data — and only then
// is the old local keystore/data replaced. Account, guilds, and history re-sync
// from peers on the next login.
//
// It is NOT always the same account, and it used to erase whatever was here
// whichever account the phrase belonged to. Now the same account on a
// never-linked install keeps everything (only the keystore is re-sealed);
// any other case erases the device, and is refused with CodeReplaceRefused
// unless confirm is the fingerprint of the phrase's account — what the UI
// sends after showing CheckRecoveryPhrase's answer and getting a yes.
func (b *Bridge) RestoreOverExisting(phrase, passphrase, confirm, typed string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		return errors.New("already unlocked; restart the app to restore")
	}
	if b.linking {
		return errLinkInProgress
	}
	if strings.TrimSpace(passphrase) == "" {
		return errors.New("choose a new passphrase to protect the restored identity")
	}
	// Validate the recovery phrase before touching anything on disk.
	if _, err := identity.SeedFromMnemonic(phrase); err != nil {
		return errBadPhrase
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	token, err := b.takeReplaceLocked(confirm, typed)
	if err != nil {
		return err
	}
	return b.afterRestore(appsvc.RestoreOverExisting(dir, phrase, passphrase, token))
}

// afterRestore maps a restore's result for the UI. A restore that went
// through also ends any start-over confirmation opened before it: it was for
// the device as it was. Called with b.mu held.
func (b *Bridge) afterRestore(err error) error {
	if err == nil {
		b.startOver = startOverTicket{}
		b.replace = replaceTicket{}
	}
	return b.codeReplaceLocked(err)
}

// StartOverView is what the lock screen's erase confirmation is built from.
type StartOverView struct {
	// Ticket goes back to ResetIdentity. It proves the call follows a
	// confirmation opened on this device as it is now, not a secret.
	Ticket string `json:"ticket"`
	// Word is what the user must type (StartOverWord).
	Word string `json:"word"`
}

// startOverTicket is an outstanding start-over confirmation.
type startOverTicket struct {
	ticket, token string
	issued        time.Time
}

// startOverTTL bounds how long a start-over confirmation stays valid.
const startOverTTL = 5 * time.Minute

// BeginStartOver opens the lock screen's erase confirmation (start over from
// the Forgot menu, or erasing data found without its keystore). It destroys
// nothing. The ticket it returns is bound to the keystore and data on the
// device now; ResetIdentity refuses it if they changed.
func (b *Bridge) BeginStartOver() (StartOverView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		return StartOverView{}, errors.New("already unlocked; restart the app to reset")
	}
	if b.linking {
		return StartOverView{}, errLinkInProgress
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return StartOverView{}, err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return StartOverView{}, err
	}
	ticket := hex.EncodeToString(raw)
	b.startOver.ticket, b.startOver.token, b.startOver.issued = ticket, appsvc.StartOverToken(dir), time.Now()
	return StartOverView{Ticket: ticket, Word: StartOverWord}, nil
}

// ResetIdentity deletes the identity and all data tied to it so a new identity
// can be created (forgotten passphrase / corrupted keystore). Only allowed
// while locked — a logged-in user who wants to erase this device goes through
// BeginWipe/ConfirmWipe instead (wipe.go), which is the same erase behind a
// typed confirmation. This refusal stays as it is on purpose: it is what stops
// a single unqualified RPC call from destroying an open account.
//
// ticket is from BeginStartOver, and typed is what the user typed into the
// confirmation; it must be StartOverWord (surrounding space and letter case
// ignored). Both are checked here, not only in the screen, so no caller can
// skip them. The word is fixed on purpose: it never comes from a name or
// anything else on the device, which could make it untypeable (a name of
// zero-width characters once made the in-app wipe impossible to confirm).
// The ticket is spent on any attempt that gets that far, and is refused when
// it expired or the keystore or data changed since it was issued: a page left
// open while another window changed the device erases nothing. The one
// attempt that does not spend it is one that could not take the keystore
// lock: nothing was checked or deleted, and the user is asked to try again.
func (b *Bridge) ResetIdentity(ticket, typed string) error {
	if !strings.EqualFold(strings.TrimSpace(typed), StartOverWord) {
		return &CodedError{Code: CodeConfirmWord, Msg: "Nothing was deleted. To erase this device, type " + StartOverWord + " to confirm."}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		return errors.New("already unlocked; restart the app to reset")
	}
	if b.linking {
		return errLinkInProgress
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	want, issued := b.startOver.token, b.startOver.issued
	valid := ticket != "" && ticket == b.startOver.ticket
	if valid {
		b.startOver.ticket, b.startOver.token = "", ""
	}
	// Not valid: no ticket, one already used, or one replaced because erasing
	// was opened again (here or in another window). Only the time limit is
	// an expiry.
	switch {
	case !valid:
		return &CodedError{Code: CodeConfirmStale, Msg: "This confirmation can no longer be used: it was used already, or erasing was opened again here or in another window. Nothing was deleted. Open it again to erase this device."}
	case time.Since(issued) > startOverTTL:
		return &CodedError{Code: CodeConfirmStale, Msg: "This confirmation has expired. Nothing was deleted. Open it again to erase this device."}
	case appsvc.StartOverToken(dir) != want:
		return &CodedError{Code: CodeConfirmStale, Msg: "What is on this device changed since this confirmation opened. Nothing was deleted. Look again before erasing."}
	}
	// Checked again where it counts: under the keystore lock, with the erase.
	// Waiting for that lock can take seconds, and what another window or
	// process wrote meanwhile was never shown to this confirmation.
	err = appsvc.ResetIdentityIf(dir, func() bool { return appsvc.StartOverToken(dir) == want }, nil)
	switch {
	case errors.Is(err, identity.ErrKeystoreChanged):
		return &CodedError{Code: CodeConfirmStale, Msg: "What is on this device changed since this confirmation opened. Nothing was deleted. Look again before erasing."}
	case errors.Is(err, identity.ErrKeystoreBusy):
		// Nothing was looked at or deleted: the confirmation still stands
		// for the device as it was shown, and trying again uses it.
		b.startOver.ticket, b.startOver.token = ticket, want
		return &CodedError{Code: CodeKeystoreBusy, Msg: "Another Concord window or process is using the keystore. Nothing was deleted. Try again."}
	case errors.Is(err, identity.ErrEraseDeferred) || errors.Is(err, appsvc.ErrDataNotErased):
		return erasePendingError(err)
	}
	return err
}

// noteUnlinked drops svc's session after its device was unlinked and says
// why on the lock screen. The erase may not have finished; a background
// retry then calls this again when it does, and the reason follows, as long
// as nothing else has happened here since (no unlock in between).
func (b *Bridge) noteUnlinked(svc weak.Pointer[appsvc.Service], erased error) {
	b.mu.Lock()
	switch {
	case b.svc != nil && weak.Make(b.svc) == svc:
		b.svc = nil
		b.setGate(false)
		b.sessionEnded()
		b.lockReason = unlinkedReason(erased)
		b.unlinkedFrom = svc
	case b.svc == nil && b.unlinkedFrom == svc && b.lockReason == LockUnlinkedNotErased:
		b.lockReason = unlinkedReason(erased)
	}
	b.mu.Unlock()
	if b.OnPresence != nil {
		b.OnPresence()
	}
}

// AppVersion returns the release tag stamped into this binary ("dev" for
// unstamped local builds). Needs no session — the login screen can show it too.
func (b *Bridge) AppVersion() string { return version.Version }

// bootID names this process image. A self-update restart re-executes in place
// — same PID, often the same version string — so an open page asks for this
// when its event stream comes back, and reloads when it changed.
var bootID = strconv.FormatInt(time.Now().UnixNano(), 36)

// BootID names this run of the core (see bootID). Needs no session.
func (b *Bridge) BootID() string { return bootID }

// Session reports whether the identity is already unlocked (a Service is
// running) — lets the UI skip the login screen after a page refresh.
func (b *Bridge) Session() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.svc != nil
}

// SetBootstrapLive saves rendezvous addresses and dials them now (post-login).
func (b *Bridge) SetBootstrapLive(addrs string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	var list []string
	for _, a := range strings.FieldsFunc(addrs, func(r rune) bool { return r == '\n' || r == ',' }) {
		if a = strings.TrimSpace(a); a != "" {
			list = append(list, a)
		}
	}
	return svc.SetBootstrapLive(list)
}

// GetBootstrap returns the saved rendezvous/relay addresses.
func (b *Bridge) GetBootstrap() ([]string, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return nil, err
	}
	return appsvc.LoadNetConfig(dir).Bootstrap, nil
}

// SetBootstrap saves rendezvous/relay addresses (newline- or comma-separated).
// Takes effect on the next unlock.
func (b *Bridge) SetBootstrap(addrs string) error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	var list []string
	for _, a := range strings.FieldsFunc(addrs, func(r rune) bool { return r == '\n' || r == ',' }) {
		if a = strings.TrimSpace(a); a != "" {
			list = append(list, a)
		}
	}
	return appsvc.SaveBootstrap(dir, list)
}

// RestoreRendezvous is what the restore screen prefills its rendezvous field
// with: the list this device has saved (a forgotten-passphrase restore keeps
// it), else the build's default (a fresh install would start from it too).
type RestoreRendezvous struct {
	Saved   []string `json:"saved"`
	BuiltIn []string `json:"builtIn"`
}

// GetRestoreRendezvous reports both, before unlock.
func (b *Bridge) GetRestoreRendezvous() (RestoreRendezvous, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return RestoreRendezvous{}, err
	}
	var saved []string
	if appsvc.HasNetConfig(dir) {
		saved = appsvc.LoadNetConfig(dir).Bootstrap
	}
	return RestoreRendezvous{Saved: saved, BuiltIn: appsvc.BuiltInRendezvous()}, nil
}

// RendezvousSource says where the rendezvous list in use came from, for
// Settings > Connection and About: the list built in to this copy (with its
// hosts, for people), and whether what is in use is exactly that list.
type RendezvousSource struct {
	BuiltIn      []string `json:"builtIn"`
	BuiltInHosts []string `json:"builtInHosts"`
	FromBuild    bool     `json:"fromBuild"`
}

// GetRendezvousSource reports it, before or after unlock.
func (b *Bridge) GetRendezvousSource() (RendezvousSource, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return RendezvousSource{}, err
	}
	built := appsvc.BuiltInRendezvous()
	inUse := appsvc.LoadNetConfig(dir).Bootstrap
	same := len(built) > 0 && len(built) == len(inUse)
	for i := range built {
		if same && built[i] != inUse[i] {
			same = false
		}
	}
	return RendezvousSource{BuiltIn: built, BuiltInHosts: version.RendezvousHosts(), FromBuild: same}, nil
}

// SetRendezvousInput saves what was typed in a rendezvous field: addresses, or
// an invite code whose rendezvous list is taken (the guild is not joined).
// Returns the list saved. Before unlock: it takes effect at the unlock.
func (b *Bridge) SetRendezvousInput(text string) ([]string, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return nil, err
	}
	list, err := appsvc.RendezvousFromInput(text)
	if err != nil {
		return nil, err
	}
	return list, appsvc.SaveBootstrap(dir, list)
}

// SetProvisionalName names a restored account until its real profile is found
// (see app.Service.SetProvisionalName).
func (b *Bridge) SetProvisionalName(name string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetProvisionalName(name)
}

// GetPublicDHT reports whether the public-IPFS-DHT fallback is enabled.
func (b *Bridge) GetPublicDHT() (bool, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return false, err
	}
	return appsvc.LoadNetConfig(dir).PublicDHT, nil
}

// SetPublicDHT turns the public-DHT fallback on or off. Takes effect on the
// next launch, since the DHT's bootstrap set is fixed when the host starts.
func (b *Bridge) SetPublicDHT(on bool) error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	return appsvc.SavePublicDHT(dir, on)
}

// GuildPostQuantum reports whether a recording of a guild's or direct
// conversation's traffic is closed to a quantum computer, as far as this
// device knows, and why not when it is not (docs/POST-QUANTUM.md §3.6).
func (b *Bridge) GuildPostQuantum(guildID string) (mls.PQState, error) {
	svc, err := b.service()
	if err != nil {
		return mls.PQState{}, err
	}
	return svc.GuildPostQuantum(guildID)
}

// GetUnlisted reports whether this node stays out of the rendezvous listing
// (docs/UNLISTED.md).
func (b *Bridge) GetUnlisted() (bool, error) {
	// A running node answers for itself: CONCORD_UNLISTED makes it unlisted
	// whatever the saved config says.
	if svc, err := b.service(); err == nil {
		return svc.Unlisted(), nil
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return false, err
	}
	return appsvc.LoadNetConfig(dir).Unlisted, nil
}

// SetUnlisted turns unlisted mode on or off. Takes effect on the next launch;
// refused while the public DHT is on.
func (b *Bridge) SetUnlisted(on bool) error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	return appsvc.SaveUnlisted(dir, on)
}

// GetMediaRelay reports "Carry my own calls through this computer": whether
// this device can serve a call media relay and whether it does.
func (b *Bridge) GetMediaRelay() (appsvc.MediaRelayState, error) {
	if svc, err := b.service(); err == nil {
		return svc.MediaRelay(), nil
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return appsvc.MediaRelayState{}, err
	}
	avail := appsvc.MediaRelayAvailable()
	return appsvc.MediaRelayState{Available: avail, On: avail && !appsvc.LoadNetConfig(dir).MediaRelayOff}, nil
}

// SetMediaRelay turns it on or off, now and for later launches.
func (b *Bridge) SetMediaRelay(on bool) error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	if err := appsvc.SaveMediaRelay(dir, on); err != nil {
		return err
	}
	if svc, err := b.service(); err == nil {
		svc.SetMediaRelay(on)
	}
	return nil
}

// GetListenPort returns the pinned listen port, 0 when the node takes an
// ephemeral one.
func (b *Bridge) GetListenPort() (int, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return 0, err
	}
	return appsvc.LoadNetConfig(dir).ListenPort, nil
}

// SetListenPort pins the listen port so it can be forwarded on the router (0 =
// automatic). Takes effect on the next launch, since the sockets are bound when
// the host starts.
func (b *Bridge) SetListenPort(port int) error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	return appsvc.SaveListenPort(dir, port)
}

// ---- API methods ----

// Login unlocks (or creates) the identity and starts the Service, wiring live
// events into the configured sinks. A second successful call is a no-op.
func (b *Bridge) Login(passphrase string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	dataDir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	if b.linking {
		return errLinkInProgress
	}
	// Already unlocked (e.g. a second tab): still require the correct passphrase
	// rather than silently succeeding.
	if b.svc != nil {
		if !appsvc.VerifyPassphrase(dataDir, passphrase) {
			return wrongPassphrase()
		}
		return nil
	}
	// No account here yet: this unlock creates one, and its passphrase is
	// held to the floor. An existing account is never asked.
	if appsvc.WouldCreateAccount(dataDir) && utf8.RuneCountInString(passphrase) < MinNewPassphrase {
		return shortPassphrase()
	}
	if err := b.startLocked(appsvc.Config{DataDir: dataDir, Passphrase: passphrase}); err != nil {
		return err
	}
	// The passphrase was just typed: for about a minute, turning on
	// fingerprint unlock may take that as its proof, once (see
	// EnrolDeviceSecret). It replaces holding the passphrase in the page.
	b.enrolUntil = time.Now().Add(enrolWindow)
	b.dropOrphanSlotLocked()
	b.dropStraySlotLocked() // a restart's one-time slot that was never claimed (unlockcarry.go)
	return nil
}

// startLocked opens the session cfg unlocks, for a caller holding b.mu that
// has checked nothing is open.
func (b *Bridge) startLocked(cfg appsvc.Config) error {
	// The gate guards a session; with none open it must not be closed.
	b.setGate(false)
	b.starts++
	dataDir := cfg.DataDir
	if bs := os.Getenv("CONCORD_BOOTSTRAP"); bs != "" {
		cfg.BootstrapPeers = strings.Split(bs, ",")
	}
	if os.Getenv("CONCORD_DISABLE_MDNS") == "1" {
		cfg.DisableMDNS = true
	}
	svc, err := appsvc.Start(b.ctx, cfg)
	if err != nil {
		if errors.Is(err, identity.ErrWrongPassphrase) {
			return wrongPassphrase()
		}
		if cerr := b.startError(err); cerr != err {
			return cerr
		}
		if errors.Is(err, appsvc.ErrDataWithoutKeystore) {
			// Nothing was created and nothing deleted (see the create guard in
			// internal/app). Logged too: a headless unlock has nobody to show.
			log.Printf("concord: this device has an account's data but no keystore; not creating a new account beside it")
			keepable, linked := appsvc.NoKeystoreKeepable(dataDir)
			msg := "This device holds an account's data, but not the keystore that opens it. Nothing was deleted, and no new account was created beside it. Choose below: restore with that account's recovery phrase or re-link it from another of its devices (either keeps everything here), or erase it and start over."
			if !keepable {
				msg = "This device holds an account's data, but not the keystore that opens it. Nothing was deleted, and no new account was created beside it. This data can't be kept: restoring or re-linking the account erases it, after asking. Choose below."
			}
			return &CodedError{Code: CodeDataWithoutKeystore, Msg: msg, Detail: NoKeystoreView{Keepable: keepable, Linked: linked}}
		}
		return err
	}
	if ks, kerr := appsvc.KeystorePath(); kerr == nil && identity.TakeLabelAltered(ks) {
		// Kept for the next Login through the UI, and logged now: an unlock
		// from a headless path (a passphrase file) has nobody to return it to.
		b.unlockNotice = labelAlteredNotice
		log.Printf("concord: %s", labelAlteredNotice)
	}
	svc.OnMessage(func(m domain.Message) {
		// A blocked sender's message is stored and synced like any other, but
		// it never reaches the UI — so it raises no chime, no unread badge and
		// no OS notification. Silence is most of what blocking is for; letting
		// the message through and hiding it later would still buzz the phone.
		if svc.SenderBlocked(m.Sender) {
			return
		}
		if b.OnMessage != nil {
			// A re-emit carries the message's reactions, so this is also how a
			// blocked account's reaction on somebody else's message would
			// arrive live.
			v := withoutBlockedReactions(svc, messageView(m))
			v.Mirror = svc.MirrorOf(m)
			v.MentionReasons = svc.MentionReasons(m)
			v.MentionsMe = len(v.MentionReasons) > 0
			b.OnMessage(v)
		}
	})
	presence := func(appsvc.PeerPresence) {
		if b.OnPresence != nil {
			b.OnPresence()
		}
	}
	svc.OnPeerConnected(presence)
	svc.OnPeerDisconnected(presence)
	// This device was unlinked from its account and has just erased itself. Drop
	// the session rather than leaving the UI talking to a closed store, and poke
	// the presence feed so the shell notices it needs to go back to the lock
	// screen — where HasIdentity is now false, which is the truth.
	unlinked := weak.Make(svc) // the retry of the erase must not keep the session alive
	svc.OnUnlinked(func(erased error) { b.noteUnlinked(unlinked, erased) })
	svc.OnVoicePresence(func(from, fingerprint, channelID, action, target, dest string) {
		{
			p := VoicePresence{From: from, Fingerprint: fingerprint, ChannelID: channelID, Action: action, Target: target, Dest: dest}
			// app.watchVoice hands a leave's reason over in the dest slot.
			if action == "leave" {
				p.Reason, p.Dest = dest, ""
			}
			// …and a join's link count (app.watchVoice formats it).
			if action == "join" {
				p.Dest = ""
				if n, ok := strings.CutPrefix(dest, "links:"); ok {
					if v, err := strconv.Atoi(n); err == nil && v >= 0 {
						p.Links = &v
					}
				}
				// What it shares for peeks and whom it serves (voicepeek.go).
				p.Live, p.Eyes = svc.VoicePeekInfo(from, channelID)
			}
			b.noteVoiceSeen(p, svc.Fingerprint())
			if b.OnVoicePresence != nil {
				b.OnVoicePresence(p)
			}
		}
	})
	svc.OnVoiceSignal(func(from, channelID string, data []byte) {
		if b.OnVoiceSignal != nil {
			kind := "mesh"
			if appsvc.IsDeclineBlob(data) {
				kind = "decline"
			}
			b.OnVoiceSignal(VoiceSignal{From: from, ChannelID: channelID, Data: string(data), Kind: kind})
		}
	})
	svc.OnPeekSignal(func(from, channelID string, data []byte) {
		if b.OnVoiceSignal != nil {
			b.OnVoiceSignal(VoiceSignal{From: from, ChannelID: channelID, Data: string(data), Kind: "peek"})
		}
	})
	svc.OnPanel(func(channelID, panelID string) {
		if b.OnPanel != nil {
			b.OnPanel(PanelChange{ChannelID: channelID, PanelID: panelID})
		}
	})
	svc.OnTyping(func(from, channelID string, stop bool) {
		// "Badr is typing…" for someone whose messages you will never see is
		// the loudest thing a blocked account can still do to you: it names
		// them, it moves, and it promises a message that never arrives.
		if svc.IsBlocked(from) {
			return
		}
		if b.OnTyping != nil {
			name := svc.ProfileName(from)
			// Your own account: typing relayed from your other device. The
			// profile cache deliberately holds no self row (a peer echoing a
			// stale profile must not rename you), so resolve your own name
			// here or the strip would fall back to a truncated fingerprint.
			if name == "" && from == svc.Fingerprint() {
				name = svc.DisplayName()
			}
			b.OnTyping(TypingInfo{From: from, Name: name, ChannelID: channelID, Stop: stop})
		}
	})
	svc.OnGuildUpdate(func() {
		if b.OnGuildUpdate != nil {
			b.OnGuildUpdate()
		}
	})
	svc.OnGuildInvite(func(inv appsvc.GuildInvite) {
		if b.OnGuildInvite != nil {
			b.OnGuildInvite(inv)
		}
	})
	svc.OnReadState(func(channelID string, at int64) {
		if b.OnReadState != nil {
			b.OnReadState(ReadStateView{ChannelID: channelID, At: at})
		}
	})
	svc.OnReceipts(func(channelID string) {
		if b.OnReceipts != nil {
			b.OnReceipts(ReceiptsView{ChannelID: channelID})
		}
	})
	svc.OnHidden(func(channelID, messageID string, hidden bool) {
		if b.OnHidden != nil {
			b.OnHidden(HiddenView{ChannelID: channelID, MessageID: messageID, Hidden: hidden})
		}
	})
	svc.OnChatPrefs(func() {
		if b.OnChatPrefs != nil {
			if m, err := svc.ChatPrefs(); err == nil {
				b.OnChatPrefs(m)
			}
		}
	})
	svc.OnStory(func(guildID string) {
		if b.OnStory != nil {
			b.OnStory(StoryUpdate{GuildID: guildID})
		}
	})
	svc.OnChatImport(func(p appsvc.ChatImportProgress) {
		if b.OnChronicleImport != nil {
			b.OnChronicleImport(p)
		}
	})
	b.svc = svc
	// The Discord bridges this computer runs start with the session.
	b.host().open()
	go b.startHostedBridges(svc)
	// A start-over confirmation was opened on the lock screen as it was before
	// this unlock; it is for nothing now.
	b.startOver = startOverTicket{}
	b.lockReason = ""
	// The shell may have declared the app backgrounded before the unlock
	// happened; a service born after that call must not start on the eager
	// foreground cadence.
	if backgroundNow(b.shellBackground, b.heardClient, b.clientVisible) {
		svc.SetBackground(true)
	}
	// Likewise the connection the shell told us about before the unlock.
	if b.wantMetered {
		svc.SetMetered(true)
	}
	// Learn (once per version) that our own binary is a published release, so
	// peers running an older one can pull it from us. Off the critical path:
	// it hashes the executable and may touch the network.
	go adoptOwnRelease()
	// An unlock that finished with the app already off screen: onStop came
	// before there was a session to gate, and will not come again.
	b.gateIfBackgroundedLocked()
	return nil
}

// MarkRead records the user read a channel through at (UnixMilli) and fans the
// new cursor out to every session/device.
// It answers with the mark the channel holds afterwards (see app.MarkRead).
func (b *Bridge) MarkRead(channelID string, at int64) (int64, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.MarkRead(channelID, at)
}

// HideMessage hides a message on this account's devices only ("Delete for
// me"); nothing is sent to the channel.
func (b *Bridge) HideMessage(channelID, messageID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.HideMessage(channelID, messageID)
}

// HiddenMessages lists the message ids hidden in a channel with "Delete for
// me", so the UI can word a reply to one as hidden rather than not loaded.
func (b *Bridge) HiddenMessages(channelID string) ([]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.HiddenMessages(channelID)
}

// UnhideMessage undoes HideMessage.
func (b *Bridge) UnhideMessage(channelID, messageID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.UnhideMessage(channelID, messageID)
}

// MarkReadLatest marks channels read through the newest message held in each.
func (b *Bridge) MarkReadLatest(channelIDs []string) (map[string]int64, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.MarkReadLatest(channelIDs)
}

// ReadState returns every channel's read-through time (UnixMilli).
func (b *Bridge) ReadState() (map[string]int64, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ReadState()
}

// ChatPrefs returns every chat's pin/archive record (this account's devices
// only; never sent to anyone else).
func (b *Bridge) ChatPrefs() (map[string]store.ChatPref, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChatPrefs()
}

// SetChatPinned pins or unpins a direct chat or a guild channel.
func (b *Bridge) SetChatPinned(chatID string, pinned bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChatPinned(chatID, pinned)
}

// SetChatPinOrder reorders the pinned chats (first = top).
func (b *Bridge) SetChatPinOrder(chatIDs []string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChatPinOrder(chatIDs)
}

// SetChatArchived archives or unarchives a direct chat.
func (b *Bridge) SetChatArchived(chatID string, archived bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChatArchived(chatID, archived)
}

// SetGuildArchived archives or unarchives a guild for this account (its own
// devices only; never part of the guild's state).
func (b *Bridge) SetGuildArchived(guildID string, archived bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGuildArchived(guildID, archived)
}

// ToggleReaction adds/removes an emoji reaction on a message.
//
// sendID is the client's id for this one action ("" for none): a retry under
// it is the same action, never a second toggle (app.ToggleReaction).
func (b *Bridge) ToggleReaction(channelID, messageID, emoji string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ToggleReaction(channelID, messageID, emoji, sendID...)
}

// EditMessage edits one of this peer's own messages.
func (b *Bridge) EditMessage(channelID, messageID, newContent, dir string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.EditMessage(channelID, messageID, newContent, dir, sendID...)
}

// DeleteMessage deletes one of this peer's own messages.
func (b *Bridge) DeleteMessage(channelID, messageID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeleteMessage(channelID, messageID)
}

// ExpireMessage erases this device's copy of an expired disappearing message.
func (b *Bridge) ExpireMessage(channelID, messageID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ExpireMessage(channelID, messageID)
}

// EmptyTrash permanently erases retained bodies of deleted messages (guildID
// scopes to that guild; "" is the whole device). Returns rows scrubbed.
func (b *Bridge) EmptyTrash(guildID string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.EmptyTrash(guildID)
}

// CancelPendingMember cancels a not-yet-joined member you added to a guild.
func (b *Bridge) CancelPendingMember(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.CancelPendingMember(guildID, fingerprint)
}

// BlockUser blocks an account fingerprint (drops its DM/guild invites).
func (b *Bridge) BlockUser(fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.BlockUser(fingerprint)
}

// UnblockUser removes an account fingerprint from the block list.
func (b *Bridge) UnblockUser(fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.UnblockUser(fingerprint)
}

// BlockedUsers lists blocked account fingerprints.
func (b *Bridge) BlockedUsers() ([]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.BlockedUsers(), nil
}

// GuildStats returns storage + membership + sync stats for one guild/DM.
func (b *Bridge) GuildStats(guildID string) (appsvc.GuildStatsView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.GuildStatsView{}, err
	}
	return svc.GuildStats(guildID)
}

// GuildInsights is the ACTIVITY half of the stats panel: which rooms are alive,
// who is talking, and what the last quarter looked like. Local queries only.
func (b *Bridge) GuildInsights(guildID string) (appsvc.GuildInsightsView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.GuildInsightsView{}, err
	}
	return svc.GuildInsights(guildID)
}

// PropsTally returns a guild's received-props counts keyed by member
// fingerprint — computed from the local reaction history, so it costs no
// network and answers instantly.
func (b *Bridge) PropsTally(guildID string) (map[string]int, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PropsTally(guildID)
}

// NetworkStats returns a whole-device network + storage snapshot.
func (b *Bridge) NetworkStats() (appsvc.NetworkStatsView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.NetworkStatsView{}, err
	}
	return svc.NetworkStats(), nil
}

// HistoryDiagnostics: history this device was owed and did not get, with the
// reasons, and what it holds of each guild's history records (histdiag.go).
func (b *Bridge) HistoryDiagnostics() (appsvc.HistDiagnostics, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.HistDiagnostics{}, err
	}
	return svc.HistoryDiagnostics(), nil
}

// LinkDiagnostics: the link journal (linkjournal.go), the last limit lines
// of it (0: all it holds). Read-only.
func (b *Bridge) LinkDiagnostics(limit int) (appsvc.LinkDiagnostics, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LinkDiagnostics{}, err
	}
	return svc.LinkDiagnostics(limit), nil
}

// LinkedDevices lists the devices signed in to THIS account (see
// app.LinkedDeviceView). Separate from NetworkStats' peer list on purpose: your
// own phone is not one of the strangers your rendezvous introduced you to.
// ContactDevicesView is a contact's devices for their details: how many are
// on their account in the groups shared now, and the ones this device saw
// added. Every one is chained to their account; this is never a notice.
type ContactDevicesView struct {
	Count int                    `json:"count"`
	Added []appsvc.ContactDevice `json:"added"`
	// NewSinceVerified: verified, and a device is on their account now that
	// was not when they were verified (appsvc.NewDeviceSinceVerified).
	NewSinceVerified bool `json:"newSinceVerified,omitempty"`
}

func (b *Bridge) ContactDevices(fingerprint string) (ContactDevicesView, error) {
	svc, err := b.service()
	if err != nil {
		return ContactDevicesView{}, err
	}
	n, added := svc.ContactDevices(fingerprint)
	if added == nil {
		added = []appsvc.ContactDevice{}
	}
	return ContactDevicesView{Count: n, Added: added, NewSinceVerified: svc.NewDeviceSinceVerified(fingerprint)}, nil
}

func (b *Bridge) LinkedDevices() ([]appsvc.LinkedDeviceView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.LinkedDevices(), nil
}

// UnlinkDevice revokes one of this account's devices. Read the threat model in
// app/unlink.go before describing this to anyone: the leaf removal is real, the
// self-erase is advisory, and a device in hostile hands still holds the account
// seed.
func (b *Bridge) UnlinkDevice(deviceKey string) (UnlinkResult, error) {
	svc, err := b.service()
	if err != nil {
		return UnlinkResult{}, err
	}
	return unlinkResult(svc.UnlinkDevice(deviceKey))
}

// UnlinkResult is what a successful unlink left undone. Pending: guilds and
// direct messages that still list the device until someone there who can
// remove members does so (this device may not, and a removal it is not
// allowed to make would cut it out of the conversation). Failed: places where
// an allowed removal did not go through; unlinking again retries it.
type UnlinkResult struct {
	Pending []appsvc.UnlinkSpot `json:"pending"`
	Failed  []appsvc.UnlinkSpot `json:"failed"`
}

func unlinkResult(err error) (UnlinkResult, error) {
	r := UnlinkResult{Pending: []appsvc.UnlinkSpot{}, Failed: []appsvc.UnlinkSpot{}}
	var inc *appsvc.UnlinkIncompleteError
	if errors.As(err, &inc) {
		r.Pending = append(r.Pending, inc.Pending...)
		r.Failed = append(r.Failed, inc.Failed...)
		return r, nil
	}
	return r, err
}

// LeaveGuild removes a guild from this peer (local delete).
func (b *Bridge) LeaveGuild(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.LeaveGuild(guildID)
}

// RenameGuild renames a guild (owner only).
func (b *Bridge) RenameGuild(guildID, name string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RenameGuild(guildID, name)
}

// CreateChannel adds a channel to a guild. ctype is ""/"text"/"voice"/
// "announcement"; category is a category ID or "".
func (b *Bridge) CreateChannel(guildID, name, ctype, category string) (ChannelView, error) {
	svc, err := b.service()
	if err != nil {
		return ChannelView{}, err
	}
	ch, err := svc.CreateChannel(guildID, name, ctype, category)
	if err != nil {
		return ChannelView{}, err
	}
	return channelView(ch), nil
}

// SetChannelLinks records an announcement channel's consumer channels.
func (b *Bridge) SetChannelLinks(guildID, channelID string, links []string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChannelLinks(guildID, channelID, links)
}

// CreateThread opens a forum post (thread) — any member may. tagIDs are entries
// of the forum's own palette (at most maxPostTags); an unknown id is an error,
// not a silent drop.
func (b *Bridge) CreateThread(guildID, forumID, title, firstMessage string, tagIDs []string) (ChannelView, error) {
	svc, err := b.service()
	if err != nil {
		return ChannelView{}, err
	}
	ch, err := svc.CreateThread(guildID, forumID, title, firstMessage, tagIDs)
	if err != nil {
		return ChannelView{}, err
	}
	return channelView(ch), nil
}

// ForumBoard returns a forum's tag palette plus its posts, each with the
// metadata a card needs (author, reply count, excerpt) derived from the post's
// own messages. One call: a board that fetched the palette separately could
// render a chip whose tag it cannot name yet.
func (b *Bridge) ForumBoard(guildID, forumID string) (appsvc.ForumBoard, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ForumBoard{}, err
	}
	return svc.ForumBoard(guildID, forumID)
}

// SetForumTags replaces a forum's tag palette (ManageChannels). A tag with no id
// gets one minted; the returned palette carries the ids to send back on a post.
func (b *Bridge) SetForumTags(guildID, forumID string, tags []domain.ForumTag) ([]domain.ForumTag, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.SetForumTags(guildID, forumID, tags)
}

// SetPostTags sets which of its forum's tags a post carries (author or
// ManageMessages).
func (b *Bridge) SetPostTags(guildID, postID string, tagIDs []string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetPostTags(guildID, postID, tagIDs)
}

// SetPostPinned floats a post to the top of its board (ManageMessages).
func (b *Bridge) SetPostPinned(guildID, postID string, pinned bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetPostPinned(guildID, postID, pinned)
}

// SetPostSolved marks a post answered or reopens it (author or ManageMessages).
func (b *Bridge) SetPostSolved(guildID, postID string, solved bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetPostSolved(guildID, postID, solved)
}

// SetPostLocked closes a forum post to new messages, or reopens it.
func (b *Bridge) SetPostLocked(guildID, postID string, locked bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetPostLocked(guildID, postID, locked)
}

// SetForumBanner sets a forum's own artwork: a data URI, "preset:<id>", or ""
// to clear it.
func (b *Bridge) SetForumBanner(guildID, forumID, banner string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetForumBanner(guildID, forumID, banner)
}

// CreateEvent adds a calendar event to a guild (any member). Times are UTC
// Unix seconds; endUnix zero means "no stated end". locationChannelID ties the
// event to one of the guild's own channels ("" = free-text location only).
func (b *Bridge) CreateEvent(guildID, title, details string, startUnix, endUnix int64, location, locationChannelID, repeat string, repeatUntil int64) (domain.Event, error) {
	svc, err := b.service()
	if err != nil {
		return domain.Event{}, err
	}
	return svc.CreateEvent(guildID, title, details, startUnix, endUnix, location, locationChannelID, repeat, repeatUntil)
}

// UpdateEvent edits an event (author or ManageMessages).
func (b *Bridge) UpdateEvent(guildID, eventID, title, details string, startUnix, endUnix int64, location, locationChannelID, repeat string, repeatUntil int64) (domain.Event, error) {
	svc, err := b.service()
	if err != nil {
		return domain.Event{}, err
	}
	return svc.UpdateEvent(guildID, eventID, title, details, startUnix, endUnix, location, locationChannelID, repeat, repeatUntil)
}

// DeleteEvent removes an event (author or ManageMessages).
func (b *Bridge) DeleteEvent(guildID, eventID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeleteEvent(guildID, eventID)
}

// Events returns a guild's calendar, ordered by start time.
func (b *Bridge) Events(guildID string) ([]domain.Event, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.Events(guildID)
}

// StoryView is one Moments story as the frontend consumes it: the signed
// record's display fields plus the resolved author name and this device's
// local seen flag. The signature stays in the core — the UI has no use for it.
type StoryView struct {
	ID         string `json:"id"`
	GuildID    string `json:"guildId"`
	Author     string `json:"author"` // account fingerprint
	AuthorName string `json:"authorName"`
	Preset     string `json:"preset"`
	Caption    string `json:"caption"`
	Color1     string `json:"color1"`
	Color2     string `json:"color2"`
	PostedAt   int64  `json:"postedAt"`  // unix seconds
	ExpiresAt  int64  `json:"expiresAt"` // unix seconds
	Seen       bool   `json:"seen"`
}

// PostStory publishes a text-on-banner story to each of the given guilds.
func (b *Bridge) PostStory(guildIDs []string, preset, caption string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PostStory(guildIDs, preset, caption)
}

// GuildStories returns a guild's unexpired stories, newest first.
func (b *Bridge) GuildStories(guildID string) ([]StoryView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	recs, err := svc.GuildStories(guildID)
	if err != nil {
		return nil, err
	}
	self := svc.Fingerprint()
	out := make([]StoryView, 0, len(recs))
	for _, r := range recs {
		// A story is a full-screen thing with the author's name on it, offered
		// from a ring that sits above the member list. Hiding a blocked
		// account's messages and then putting their face in that ring is the
		// same hole the reaction filter closes, only larger.
		if svc.IsBlocked(r.Author) {
			continue
		}
		// Resolve the author's display name the way the member list does: own
		// profile for ourselves (the cache holds no self row), a per-guild
		// nickname shadowing the profile name for everyone.
		name := svc.ProfileOf(r.Author).Name
		if r.Author == self {
			name = svc.SelfProfile().Name
		}
		if nick := svc.NickOf(guildID, r.Author); nick != "" {
			name = nick
		}
		out = append(out, StoryView{
			ID: r.StoryID, GuildID: r.GuildID, Author: r.Author, AuthorName: name,
			Preset: r.Preset, Caption: r.Caption, Color1: r.Color1, Color2: r.Color2,
			PostedAt: r.PostedAt, ExpiresAt: r.ExpiresAt, Seen: svc.StoryIsSeen(r.StoryID),
		})
	}
	return out, nil
}

// MarkStorySeen records locally that the user opened a story (no view
// receipts — nothing leaves this device).
func (b *Bridge) MarkStorySeen(storyID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.MarkStorySeen(storyID)
}

// DeleteStory retracts one of this account's own stories everywhere.
func (b *Bridge) DeleteStory(storyID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeleteStory(storyID)
}

// RSVPEvent records this account's answer to an event: going|maybe|no, or ""
// to clear it.
func (b *Bridge) RSVPEvent(guildID, eventID, state string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RSVP(guildID, eventID, state)
}

// EventICS exports one event as RFC 5545 text (a file for the user's own
// calendar app — the format, not a vendor).
func (b *Bridge) EventICS(guildID, eventID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.EventICS(guildID, eventID)
}

// EventsICS exports a guild's whole calendar as RFC 5545 text.
func (b *Bridge) EventsICS(guildID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.EventsICS(guildID)
}

// OpenEventGuests opens a calendar event to browser guests: mints (or
// returns) the event's disposable meeting room and its shareable link, which
// lands on the event record itself. autoAdmit false = arrivals knock.
func (b *Bridge) OpenEventGuests(guildID, eventID string, autoAdmit bool) (domain.Event, error) {
	svc, err := b.service()
	if err != nil {
		return domain.Event{}, err
	}
	return svc.OpenEventGuests(guildID, eventID, autoAdmit)
}

// RevokeEventGuests closes an event to guests: link dead, room gone.
func (b *Bridge) RevokeEventGuests(guildID, eventID string) (domain.Event, error) {
	svc, err := b.service()
	if err != nil {
		return domain.Event{}, err
	}
	return svc.RevokeEventGuests(guildID, eventID)
}

// JoinEventRoom joins an event's meeting room as a full member (one-tap Join
// for people already in the event's guild/DM; guests keep the browser link).
func (b *Bridge) JoinEventRoom(guildID, eventID string) (domain.Guild, error) {
	svc, err := b.service()
	if err != nil {
		return domain.Guild{}, err
	}
	return svc.JoinEventRoom(guildID, eventID)
}

// BookingSettings returns the public-booking config, the page URL (when
// live) and the upcoming bookings, for the Settings → Bookings panel.
func (b *Bridge) BookingSettings() (appsvc.BookingView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.BookingView{}, err
	}
	return svc.BookingSettings(), nil
}

// SetBookingConfig saves office-hours availability and the page toggle.
func (b *Bridge) SetBookingConfig(in appsvc.BookingConfigInput) (appsvc.BookingView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.BookingView{}, err
	}
	return svc.SetBookingConfig(in)
}

// CancelBooking frees a booked slot: calendar event and meeting room go, and
// the visitor's link stops answering.
func (b *Bridge) CancelBooking(eventID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.CancelBooking(eventID)
}

// CreateCategory adds a sidebar category to a guild and hands the new record
// back. The id is the point: a starter template has to put channels INSIDE the
// category it just made, and the alternative — create, refresh, match by name —
// picks the wrong one the first time two categories share a name.
func (b *Bridge) CreateCategory(guildID, name string) (CategoryView, error) {
	svc, err := b.service()
	if err != nil {
		return CategoryView{}, err
	}
	c, err := svc.CreateCategory(guildID, name)
	if err != nil {
		return CategoryView{}, err
	}
	return CategoryView{ID: c.ID, Name: cleanName(c.Name), Position: c.Position}, nil
}

// RenameCategory renames a sidebar category (ManageChannels).
func (b *Bridge) RenameCategory(guildID, categoryID, name string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RenameCategory(guildID, categoryID, name)
}

// DeleteChannel removes a channel (ManageChannels).
func (b *Bridge) DeleteChannel(guildID, channelID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeleteChannel(guildID, channelID)
}

// DeleteCategory removes a category, un-categorizing its channels (ManageChannels).
func (b *Bridge) DeleteCategory(guildID, categoryID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeleteCategory(guildID, categoryID)
}

// SetGuildProfile updates the guild's name/icon/banner/description (ManageGuild).
func (b *Bridge) SetGuildProfile(guildID, name, icon, banner, description string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGuildProfile(guildID, name, icon, banner, description)
}

// SetChannelMeta changes a channel's type/category/position/topic.
func (b *Bridge) SetChannelMeta(guildID, channelID, ctype, category string, position int, topic string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChannelMeta(guildID, channelID, ctype, category, position, topic)
}

// RenameChannel renames a channel for every member (ManageChannels).
func (b *Bridge) RenameChannel(guildID, channelID, name string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RenameChannel(guildID, channelID, name)
}

// StopTyping ends this user's typing line in a channel.
func (b *Bridge) StopTyping(channelID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.StopTyping(channelID)
}

// SendTyping broadcasts an ephemeral typing hint for a channel.
func (b *Bridge) SendTyping(channelID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SendTyping(channelID)
}

// JoinVoice enters a channel's voice room.
func (b *Bridge) JoinVoice(channelID string) error {
	return b.JoinVoiceFor(channelID, "", false)
}

// JoinVoiceFor is JoinVoice, told which attached UI is asking. That client's
// /events stream then bounds the call: when it ends for good the node stops
// announcing a participant who is no longer there. An empty clientID keeps the
// old behaviour exactly — the call is nobody's to end. See voicelife.go.
//
// A room another live page of this node holds is refused with
// CodeHeldElsewhere unless take is set; with it, the call moves to this page
// and the other is told on "voice-seat".
func (b *Bridge) JoinVoiceFor(channelID, clientID string, take bool) error {
	if len(clientID) > maxClientIDLen {
		return errClientIDTooLong
	}
	svc, err := b.service()
	if err != nil {
		return err
	}
	if clientID != "" {
		v := b.voice()
		v.claim.Lock()
		defer v.claim.Unlock()
		joined := slices.Contains(svc.VoiceRoomIDs(), channelID)
		if err := b.claimSeat(channelID, clientID, take, joined); err != nil {
			return err
		}
	}
	if err := svc.JoinVoice(channelID); err != nil {
		return err
	}
	b.noteVoiceOwner(channelID, clientID)
	b.noteVoiceOurs(channelID)
	return nil
}

// LeaveVoice leaves a channel's voice room.
func (b *Bridge) LeaveVoice(channelID string) error {
	return b.LeaveVoiceBecause(channelID, "")
}

// LeaveAllVoice leaves every voice room this node is in. In process only, not
// an RPC: the phone's shell calls it when a call ends with no page to say so
// (swiped out of Recents, the activity finishing, a page that reloaded
// mid-call). The page joins with no client id there, so nothing else would
// ever take the room away, and the App Lock gate would keep passing a call's
// signalling for a call that is over.
func (b *Bridge) LeaveAllVoice() {
	svc, err := b.service()
	if err != nil {
		return
	}
	for _, ch := range svc.VoiceRoomIDs() {
		_ = b.LeaveVoice(ch)
	}
}

// LeaveVoiceBecause is LeaveVoice with the goodbye's reason: "unload" from a
// page being torn down (lib/api.js leaveVoiceOnUnload), "" otherwise. Any
// other value is dropped rather than published.
func (b *Bridge) LeaveVoiceBecause(channelID, reason string) error {
	b.forgetVoiceOwner(channelID)
	svc, err := b.service()
	if err != nil {
		return err
	}
	if reason != appsvc.LeaveReasonUnload && reason != appsvc.LeaveReasonMoved {
		reason = ""
	}
	return svc.LeaveVoiceBecause(channelID, reason)
}

// TakeCall asks this account's other devices to hand over channelID's call,
// which this device has joined ("Switch here"): the one in it leaves.
func (b *Bridge) TakeCall(channelID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.TakeCall(channelID)
}

// SignalCall broadcasts a soft-lock control action
// (lock/unlock/knock/admit/refuse/move/disconnect). A target of
// "guest:<name>#<session>" acts on a browser guest and stays on this node.
func (b *Bridge) SignalCall(channelID, action, target, dest string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PublishCallControl(channelID, action, target, dest)
}

// PeekVoice starts or renews this node's peek at a voice room
// (app/voicepeek.go). clientID names the page asking: the room's peek
// signals go to it. The page must call it again within five seconds.
func (b *Bridge) PeekVoice(channelID, clientID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	if err := svc.PeekVoice(channelID); err != nil {
		return err
	}
	v := b.voice()
	v.mu.Lock()
	clear(v.peeks) // one peek at a time, as the core keeps it
	v.peeks[channelID] = clientID
	v.mu.Unlock()
	return nil
}

// UnpeekVoice ends this node's peek at a room. A page that no longer holds
// the peek (another page of this node took it over) ends nothing.
func (b *Bridge) UnpeekVoice(channelID, clientID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	v := b.voice()
	v.mu.Lock()
	holder, ok := v.peeks[channelID]
	if ok && holder != clientID {
		v.mu.Unlock()
		return nil
	}
	delete(v.peeks, channelID)
	v.mu.Unlock()
	return svc.UnpeekVoice(channelID)
}

// SetVoicePeekState says what this node's page shares in a room for peeks
// ("s", "c", "sc" or "") and whom it serves, for the heartbeat to carry.
func (b *Bridge) SetVoicePeekState(channelID, live string, eyes []string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	svc.SetVoicePeekState(channelID, live, eyes)
	return nil
}

// RelaySignal forwards a WebRTC signaling blob to a peer.
func (b *Bridge) RelaySignal(toPeerID, data string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RelaySignal(toPeerID, []byte(data))
}

func (b *Bridge) Identity() (IdentityInfo, error) {
	svc, err := b.service()
	if err != nil {
		return IdentityInfo{}, err
	}
	p := svc.SelfProfile()
	return IdentityInfo{
		PeerID:      svc.PeerID(),
		Fingerprint: svc.Fingerprint(),
		DisplayName: p.Name,
		Status:      p.Status,
		Emoji:       p.Emoji,
		Color:       p.Color,
		Avatar:      p.Avatar,
		Banner:      p.Banner,
		Presence:    p.Presence,
		Bio:         p.Bio,
		Birthday:    p.Birthday,
		Activity:    p.Activity,
		Games:       p.Games,
		Color2:      p.Color2,
		Frame:       p.Frame,
		Effect:      p.Effect,
		Style:       p.Style,
	}, nil
}

// SetGames replaces this peer's game collection (profile card section).
func (b *Bridge) SetGames(games []appsvc.Game) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGames(games)
}

// SearchGames suggests real games (name + box art) for the collection
// editor's autocomplete. Best-effort; empty on network trouble.
func (b *Bridge) SearchGames(query string) ([]appsvc.GameSearchResult, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.SearchGames(query), nil
}

// SetProfile updates this peer's profile (incl. avatar + banner images) and
// re-announces. Args are positional over the RPC, so a new field
// birthday — "MM-DD", never a year) go LAST: older callers just stop early.
func (b *Bridge) SetProfile(name, status, emoji, color, avatar, banner, presence, bio, color2, frame, effect, styleJSON, birthday string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetProfile(appsvc.Profile{
		Name: name, Status: status, Emoji: emoji, Color: color, Avatar: avatar,
		Banner: banner, Presence: presence, Bio: bio, Birthday: birthday,
		Color2: color2, Frame: frame, Effect: effect, Style: parseStyle(styleJSON),
	})
}

// parseStyle turns the UI's style JSON into the app struct ("" = defaults).
func parseStyle(raw string) *appsvc.Style {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var st appsvc.Style
	if json.Unmarshal([]byte(raw), &st) != nil {
		return nil
	}
	return &st
}

// VerifyFingerprint marks a member's identity as verified after an out-of-band
// fingerprint comparison.
func (b *Bridge) VerifyFingerprint(fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.VerifyFingerprint(fingerprint)
}

// PinMessage toggles a message's pinned state for everyone.
func (b *Bridge) PinMessage(channelID, messageID string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PinMessage(channelID, messageID, sendID...)
}

// SearchMessages searches this peer's full local history. `from` and `in` are
// the parsed operators, passed down so a query that is ONLY operators still has
// something to run: they narrow the scan in SQL rather than filtering a page of
// results that the needle already chose.
func (b *Bridge) SearchMessages(query, from, in string) ([]MessageView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	// A query with no words in it is a filter query: `from:` and `in:` are in
	// the WHERE clause above, but `has:link|image|file` is a shape test on
	// decrypted content that only the caller applies, so it needs a deeper page
	// to apply it to. Still one bounded scan either way.
	limit := 50
	if strings.TrimSpace(query) == "" {
		limit = 300
	}
	msgs, err := svc.SearchMessages(query, limit, store.SearchFilter{FromSender: from, InChannel: in})
	if err != nil {
		return nil, err
	}
	return visibleViews(svc, msgs), nil
}

// Saved messages (bookmarks) — device-local; the panel reuses the same
// MessageView shape the feed renders, so jump-to-message just works.
func (b *Bridge) BookmarkMessage(messageID, channelID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.BookmarkMessage(messageID, channelID)
}

func (b *Bridge) UnbookmarkMessage(messageID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.UnbookmarkMessage(messageID)
}

func (b *Bridge) SavedMessages() ([]MessageView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	msgs, err := svc.BookmarkedMessages()
	if err != nil {
		return nil, err
	}
	return visibleViews(svc, msgs), nil
}

func (b *Bridge) SavedMessageIDs() ([]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	msgs, err := svc.BookmarkedMessages()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// SetDisplayName updates this peer's display name.
func (b *Bridge) Guilds() ([]GuildView, error) {
	return b.guildsView(false)
}

// guildsView is Guilds; lean leaves the custom emoji pictures out (see
// viewContext.leanEmoji). The app's client calls GuildsLean; Guilds still
// carries every picture, as the stable API promised.
func (b *Bridge) guildsView(lean bool) ([]GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	guilds := svc.Guilds()
	vc := newViewContext(svc, guilds)
	vc.leanEmoji = lean
	out := make([]GuildView, 0, len(guilds))
	for _, g := range guilds {
		out = append(out, vc.guildView(g))
	}
	return out, nil
}

func (b *Bridge) CreateGuild(name string) (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.CreateGuild(name)
	if err != nil {
		return GuildView{}, err
	}
	return guildView(svc, g), nil
}

func (b *Bridge) InviteCode(guildID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.ShareableInviteCode(guildID)
}

// InviteLink is the guild's invite code as a link a person can tap in any
// chat: https://…/j#c=<code>. The page behind it opens Concord at Join with
// the code filled in; joining still takes a press.
func (b *Bridge) InviteLink(guildID string) (string, error) {
	code, err := b.InviteCode(guildID)
	if err != nil {
		return "", err
	}
	return appsvc.GuildInviteLink(code), nil
}

func (b *Bridge) JoinViaInvite(code string) (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.JoinViaInvite(code)
	if err != nil {
		return GuildView{}, codedJoinError(err)
	}
	return guildView(svc, g), nil
}

// codedJoinError gives a personal invite's refusal, or its wait, the reason
// as a field the page branches on, never the wording.
func codedJoinError(err error) error {
	var pe *appsvc.PersonalInviteError
	if errors.As(err, &pe) {
		return &CodedError{Code: CodePersonalInvite, Msg: err.Error(), Detail: map[string]string{"reason": pe.Reason}}
	}
	return err
}

// MessageRequests lists DM invites from strangers that are waiting for a yes.
// Nothing in the list has been redeemed — see internal/app/request.go.
func (b *Bridge) MessageRequests() ([]appsvc.MessageRequest, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.MessageRequests(), nil
}

// AcceptMessageRequest redeems a held invite and opens the conversation.
func (b *Bridge) AcceptMessageRequest(fingerprint string) (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.AcceptMessageRequest(fingerprint)
	if err != nil {
		return GuildView{}, err
	}
	return guildView(svc, g), nil
}

// DeclineMessageRequest drops a request, optionally blocking the sender. The
// sender is never told.
func (b *Bridge) DeclineMessageRequest(fingerprint string, block bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeclineMessageRequest(fingerprint, block)
}

// Receipts returns delivery/read ticks for our messages in a DM channel.
func (b *Bridge) Receipts(channelID string) (map[string]appsvc.ReceiptView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.Receipts(channelID)
}

// ReadReceiptsEnabled reports whether read receipts are exchanged (off by
// default; mutual).
func (b *Bridge) ReadReceiptsEnabled() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, nil
	}
	return svc.ReadReceiptsEnabled(), nil
}

// SetReadReceiptsEnabled turns read receipts on or off, in both directions,
// for every device of the account.
func (b *Bridge) SetReadReceiptsEnabled(on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetReadReceiptsEnabled(on)
}

// TypingEnabled reports whether typing indicators are exchanged (reciprocal).
func (b *Bridge) TypingEnabled() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return true, nil
	}
	return svc.TypingEnabled(), nil
}

// SetTypingEnabled turns typing indicators on or off, in both directions.
func (b *Bridge) SetTypingEnabled(on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetTypingEnabled(on)
}

// GameSearchEnabled reports whether the collection editor may ask Valve for
// title suggestions. A locked session answers false: the panel that renders
// this is behind login, and a switch that guesses "on" would be the one guess
// that costs something.
func (b *Bridge) GameSearchEnabled() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, nil
	}
	return svc.GameSearchEnabled(), nil
}

// SetGameSearchEnabled persists the game-search switch (see
// internal/app/offdevice.go).
func (b *Bridge) SetGameSearchEnabled(on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGameSearchEnabled(on)
}

// GifSearchEnabled reports whether the GIF picker's Search tab may send terms
// to the user's rendezvous.
func (b *Bridge) GifSearchEnabled() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return true, nil // the default, for a UI asking before login
	}
	return svc.GifSearchEnabled(), nil
}

// SetGifSearchEnabled persists the GIF-search switch.
func (b *Bridge) SetGifSearchEnabled(on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGifSearchEnabled(on)
}

func (b *Bridge) Messages(channelID string) ([]MessageView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	msgs, err := svc.Messages(channelID, 200)
	if err != nil {
		return nil, err
	}
	views := visibleViews(svc, msgs)
	e2eSlowFeed()
	return views, nil
}

// MessagesBefore returns the page of messages older than the RFC3339 cursor
// (the sent time of the oldest row the client currently holds), oldest first.
// An empty/unparseable cursor returns nothing. This is the scroll-up pagination
// that surfaces history beyond the initial 200-row load.
func (b *Bridge) MessagesBefore(channelID, beforeISO string, limit int) ([]MessageView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	t, err := time.Parse("2006-01-02T15:04:05Z07:00", beforeISO)
	if err != nil {
		return []MessageView{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	msgs, err := svc.MessagesBefore(channelID, t.UnixNano(), limit)
	if err != nil {
		return nil, err
	}
	return visibleViews(svc, msgs), nil
}

// UnreadCounts returns the per-channel unread message count. sinceISO maps a
// channel ID to the RFC3339 read cursor ("" = from the beginning). Counting
// happens in SQL with no decryption — this replaces a full-history decrypt of
// every channel on login and on cross-device read-state events.
func (b *Bridge) UnreadCounts(sinceISO map[string]string) (map[string]int, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	sinceNano := make(map[string]int64, len(sinceISO))
	for ch, iso := range sinceISO {
		if iso == "" {
			sinceNano[ch] = 0
			continue
		}
		if t, err := time.Parse("2006-01-02T15:04:05Z07:00", iso); err == nil {
			sinceNano[ch] = t.UnixNano()
		}
	}
	return svc.UnreadCounts(sinceNano)
}

// UnreadMessages returns, per channel, the rows that count towards its unread
// badge sent after the given cursor (RFC 3339, "" for none), at most 200 per
// channel, blocked senders removed — one call for all the channels the client
// is refining after an unlock, instead of one full history page per channel.
func (b *Bridge) UnreadMessages(sinceISO map[string]string) (map[string][]MessageView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]MessageView, len(sinceISO))
	for ch, iso := range sinceISO {
		var after int64
		if iso != "" {
			t, err := time.Parse("2006-01-02T15:04:05Z07:00", iso)
			if err != nil {
				continue
			}
			after = t.UnixNano()
		}
		msgs, err := svc.UnreadRows(ch, after, 200)
		if err != nil {
			continue // that channel keeps its cheap count
		}
		out[ch] = visibleViews(svc, msgs)
	}
	return out, nil
}

// dir is the author's explicit base direction — "rtl", "ltr", or "" for the
// per-line heuristic. Absent from an older caller's argument list it arrives as
// "", which is exactly the behaviour every message had before the field
// existed, so the extra argument is additive rather than breaking.
func (b *Bridge) SendMessage(channelID, content, replyTo, dir string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendMessage(channelID, content, replyTo, dir)
	return err
}

// SendMessageOnce is SendMessage with the client's send id, the same on every
// attempt at one message, so a retry never sends it twice (app.SendMessageOnce).
func (b *Bridge) SendMessageOnce(channelID, content, replyTo, dir, sendID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendMessageOnce(channelID, content, replyTo, dir, sendID)
	return err
}

// SentOnce reports whether the message a send id stands for has gone out
// (app.SentOnce).
func (b *Bridge) SentOnce(channelID, sendID string, withFiles bool) (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, err
	}
	return svc.SentOnce(channelID, sendID, withFiles)
}

// SendCallNotice posts a call event line (e.g. "call-missed") into a channel.
// The caller's client emits it when a DM ring goes unanswered.
func (b *Bridge) SendCallNotice(channelID, kind, content string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendCallNotice(channelID, kind, content)
	return err
}

// NoteCall writes this device's own record of a DM call (see app.NoteCall).
func (b *Bridge) NoteCall(channelID, content string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.NoteCall(channelID, content)
	return err
}

// ScheduledSendView is one queued send-later message for the manager UI.
// fireAt is unix seconds.
type ScheduledSendView struct {
	ID        string `json:"id"`
	ChannelID string `json:"channelId"`
	Content   string `json:"content"`
	FireAt    int64  `json:"fireAt"`
}

// ScheduleSend queues a message to be sent later by the Go service, so it
// fires as long as this device's Concord is running — the window that queued
// it can close. fireAtUnix is unix seconds. Returns the queue row id.
func (b *Bridge) ScheduleSend(channelID, content, replyTo string, fireAtUnix int64) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.ScheduleSend(channelID, content, replyTo, fireAtUnix)
}

// CancelScheduledSend removes a queued send before it fires.
func (b *Bridge) CancelScheduledSend(id string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.CancelScheduledSend(id)
}

// ScheduledSends returns the send-later queue, soonest first.
func (b *Bridge) ScheduledSends() ([]ScheduledSendView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	list, err := svc.ScheduledSends()
	if err != nil {
		return nil, err
	}
	out := make([]ScheduledSendView, 0, len(list))
	for _, ss := range list {
		out = append(out, ScheduledSendView{ID: ss.ID, ChannelID: ss.ChannelID, Content: ss.Content, FireAt: ss.FireAt})
	}
	return out, nil
}

// LinkCardView is a link card the SENDER's device built for a link it is
// about to send (internal/app/linkcard.go). Block is the text to append to the
// message; "" means send it as typed.
type LinkCardView struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Site     string `json:"site"`
	Duration string `json:"duration"`
	Block    string `json:"block"`
}

// LinkCard fetches a link's title and picture once, at send time, for a
// message this device is sending. This is the only link-preview entry point:
// readers never call it, because a card travels inside the message.
func (b *Bridge) LinkCard(url string, withThumb bool) (LinkCardView, error) {
	svc, err := b.service()
	if err != nil {
		return LinkCardView{}, err
	}
	c, err := svc.LinkCard(url, withThumb)
	if err != nil {
		return LinkCardView{}, err
	}
	return LinkCardView{URL: c.URL, Title: c.Title, Site: c.Site, Duration: c.Duration, Block: c.Block}, nil
}

// SendAttachment seals an image into a local encrypted blob and posts the
// reference token as a chat message (see internal/app/attach.go).
//
// It returns the new blob's id. Callers that only post an image ignore it; the
// meme editor keys the recipe it saves for "edit this meme again" by exactly
// this id, and the id is minted inside the seal — there is nothing the frontend
// could compute it from.
func (b *Bridge) SendAttachment(channelID, dataURL string, w, h int, replyTo string, spoiler bool, name, desc, text, dir string, sendID ...string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	msg, err := svc.SendAttachment(channelID, dataURL, w, h, replyTo, spoiler, name, desc, text, dir, sendID...)
	if err != nil {
		return "", err
	}
	return appsvc.AttachBlobID(msg.Content), nil
}

// SendVideo sends a video with the poster frame the composer drew for it
// (see app.SendVideo). mode is "clean", "asis" or "droptext".
func (b *Bridge) SendVideo(channelID, dataURL, filename, replyTo, text, dir, mode, poster string, w, h int, durMS int64, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendVideo(channelID, dataURL, filename, replyTo, text, dir, mode, poster, w, h, durMS, sendID...)
	return err
}

// SendOriginalAttachment is SendAttachment for "Send original": the picture
// keeps its size and encoding, and its metadata is removed all the same.
func (b *Bridge) SendOriginalAttachment(channelID, dataURL string, w, h int, replyTo string, spoiler bool, name, desc, text, dir string, sendID ...string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	msg, err := svc.SendOriginalAttachment(channelID, dataURL, w, h, replyTo, spoiler, name, desc, text, dir, sendID...)
	if err != nil {
		return "", err
	}
	return appsvc.AttachBlobID(msg.Content), nil
}

// EditAttachment re-points one of this peer's own image messages at a newly
// sealed picture, and returns the new blob's id. One message in, one message
// out — see app.EditAttachment for why this isn't "send then delete".
func (b *Bridge) EditAttachment(channelID, messageID, dataURL string, w, h int) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.EditAttachment(channelID, messageID, dataURL, w, h)
}

// FetchAttachment resolves an attachment token to a plaintext image data URL,
// fetching the blob from guild members if it isn't cached locally.
func (b *Bridge) FetchAttachment(channelID, blobID, keys, subtype string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.FetchAttachment(channelID, blobID, keys, subtype)
}

// SetChatTimer sets a chat's disappearing timer in seconds (0 = off), kept by
// the core and synced to this account's other devices.
func (b *Bridge) SetChatTimer(chatID string, secs int64) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChatTimer(chatID, secs)
}

// SweepUnstampedAttachments counts (apply false) or repairs (apply true) the
// pictures and files sent into disappearing chats without a deadline; see
// app/stampsweep.go. Run it dry first: the counts are all it returns.
func (b *Bridge) SweepUnstampedAttachments(apply bool) (appsvc.StampSweep, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.StampSweep{}, err
	}
	return svc.SweepUnstampedAttachments(apply)
}

// SendFile seals an arbitrary file into an encrypted blob and posts a file
// reference token (rendered as a download card, not inline).
func (b *Bridge) SendFile(channelID, dataURL, filename, replyTo, text, dir string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendFile(channelID, dataURL, filename, replyTo, text, dir, sendID...)
	return err
}

// SendFileAsIs is SendFile for a video or HEIF picture the cleaner refused,
// after the person chose to send it as it is (see app.SendFileAsIs).
func (b *Bridge) SendFileAsIs(channelID, dataURL, filename, replyTo, text, dir string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendFileAsIs(channelID, dataURL, filename, replyTo, text, dir, sendID...)
	return err
}

// SendFileWithoutText is SendFile for a video whose subtitle or text tracks
// the person chose to remove (see app.SendFileWithoutText).
func (b *Bridge) SendFileWithoutText(channelID, dataURL, filename, replyTo, text, dir string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendFileWithoutText(channelID, dataURL, filename, replyTo, text, dir, sendID...)
	return err
}

// SendVoiceClip sends a voice message the composer recorded (see
// app.SendVoiceClip).
func (b *Bridge) SendVoiceClip(channelID, dataURL, filename string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendVoiceClip(channelID, dataURL, filename, sendID...)
	return err
}

// CheckFile answers as SendFile would, without sending (see app.CheckFile).
func (b *Bridge) CheckFile(dataURL string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.CheckFile(dataURL)
}

// FileGoesAsIs answers whether SendFile would send a file that starts with
// these bytes (base64, at most app.FileHeadBytes) unchanged and without
// asking (see app.FileGoesAsIs). The composer asks before it says so.
func (b *Bridge) FileGoesAsIs(headB64 string) (bool, error) {
	if len(headB64) > base64.StdEncoding.EncodedLen(appsvc.FileHeadBytes) {
		return false, fmt.Errorf("bridge: file head too long")
	}
	head, err := base64.StdEncoding.DecodeString(headB64)
	if err != nil {
		return false, fmt.Errorf("bridge: bad file head: %w", err)
	}
	return appsvc.FileGoesAsIs(head), nil
}

// FetchFile resolves a file token to a plaintext data URL of the given mime,
// fetching the blob from guild members if not cached locally.
func (b *Bridge) FetchFile(channelID, blobID, keys, mime string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.FetchFile(channelID, blobID, keys, mime)
}

func (b *Bridge) Members(guildID string) ([]MemberView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	creds, err := svc.GuildMembers(guildID)
	if err != nil {
		return nil, err
	}
	self := svc.PublicKey()

	// A member is "online" if we currently hold a connection to the peer whose
	// key yields that fingerprint (ourselves always count).
	online := map[string]bool{}
	for _, p := range svc.Peers() {
		online[p.Fingerprint] = true
	}

	verified := svc.VerifiedFingerprints()
	heir := svc.GuildHeir(guildID)
	guards := svc.NameGuards(guildID)
	out := make([]MemberView, 0, len(creds))
	// One row per ACCOUNT: an account's linked devices are separate MLS leaves,
	// but they're the same person — collapse them by account fingerprint so a
	// phone+desktop shows as one member, not a phantom "cryptic" second user.
	seenAccount := map[string]bool{}
	for _, cred := range creds {
		fpr := svc.AccountFingerprintOf(cred)
		if seenAccount[fpr] {
			continue
		}
		seenAccount[fpr] = true
		isSelf := bytes.Equal(svc.AccountKeyOf(cred), self)
		p := svc.ProfileOf(fpr)
		if isSelf {
			p = svc.SelfProfile()
		}
		// A per-guild nickname shadows the profile name inside this guild; keep
		// the profile name in Username so the UI can show "nick (username)".
		name, username := p.Name, ""
		if nick := svc.NickOf(guildID, fpr); nick != "" {
			name, username = nick, p.Name
		}
		isOwner := svc.IsGuildOwner(guildID, fpr)
		perms := uint32(svc.MemberPermission(guildID, fpr))
		seen, seenOnline := seenAs(p, isSelf || online[fpr], isSelf)
		out = append(out, MemberView{
			Fingerprint: fpr,
			Name:        cleanName(name),
			Username:    username,
			Status:      p.Status,
			Emoji:       p.Emoji,
			Color:       p.Color,
			Avatar:      p.Avatar,
			Activity:    seen.Activity,
			Games:       p.Games,
			Color2:      p.Color2,
			Frame:       p.Frame,
			Effect:      p.Effect,
			Style:       p.Style,
			Banner:      p.Banner,
			Presence:    seen.Presence,
			Bio:         p.Bio,
			Birthday:    p.Birthday,
			IsSelf:      isSelf,
			Online:      seenOnline,
			Verified:    isSelf || verified[fpr],
			NewDevice:   !isSelf && verified[fpr] && svc.NewDeviceSinceVerifiedAmong(fpr, verified),
			IsOwner:     isOwner,
			IsHeir:      heir != "" && fpr == heir,
			Perms:       perms,
			CanManage:   isOwner || perms&uint32(appsvc.PermManageMembers) != 0,
			RoleIDs:     svc.MemberRoleIDs(guildID, fpr),
			MutedUntil:  svc.MutedUntil(guildID, fpr),
			Outranked:   !isSelf && svc.Outranks(guildID, svc.Fingerprint(), fpr),
			Bot:         svc.IsMarkedBot(guildID, fpr),
			DeclaresBot: p.Bot,
		})
		if g, ok := guards[fpr]; ok {
			out[len(out)-1].Guard = &g
		}
		if owner := svc.BotOwner(guildID, fpr); owner != "" {
			row := &out[len(out)-1]
			row.BotOwner = owner
			if row.BotOwnerName = svc.NickOf(guildID, owner); row.BotOwnerName == "" {
				row.BotOwnerName = svc.ProfileName(owner)
			}
			if owner == svc.Fingerprint() {
				row.BotOwnerName = svc.DisplayName()
			}
		}
	}
	// The MLS library yields members in map order (random per call), which made
	// the roster reshuffle on every refresh. Sort deterministically: online
	// first, then by display name, then by fingerprint as the tiebreaker.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Online != b.Online {
			return a.Online
		}
		an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if an != bn {
			if an == "" || bn == "" {
				return bn == "" // named members before unnamed ones
			}
			return an < bn
		}
		return a.Fingerprint < b.Fingerprint
	})
	// Invited-but-not-joined fingerprints stay in pending.go for re-pushing
	// the invite. They are not roster rows: showing them here made an offer
	// look like they were already in the room.
	_ = svc.PendingMembersFor(guildID) // still clears anyone who has since joined
	return out, nil
}

// NameClash is the guard a nickname would draw the account with in the
// guild, or nil; the nickname field asks it as the member types. An empty
// fingerprint is this account.
func (b *Bridge) NameClash(guildID, fingerprint, name string) (*appsvc.NameGuard, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.NameClash(guildID, fingerprint, name), nil
}

// ProfileNameClash lists the guilds where a profile name would be drawn
// with the guard's mark; the profile editor says so before saving.
func (b *Bridge) ProfileNameClash(name string) ([]appsvc.NameClashView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ProfileNameClash(name), nil
}

// SetNickname sets this member's own per-guild display name (empty clears it).
func (b *Bridge) SetNickname(guildID, nick string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetNickname(guildID, nick)
}

// SetMemberNickname sets ANOTHER member's per-guild nickname. Requires
// MANAGE_MEMBERS and outranking them — enforced again on every peer that
// receives the change, not just here.
// RevealDeleted returns a moderator the original text of a soft-deleted guild
// message (see Service.RevealDeleted). DM deletes are unrecoverable.
func (b *Bridge) RevealDeleted(channelID, messageID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.RevealDeleted(channelID, messageID)
}

// MessageVersions returns a message's edit history, oldest first, as
// [{content, at}]. Empty for a message that was never edited.
func (b *Bridge) MessageVersions(channelID, messageID string) ([]appsvc.MessageVersion, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.MessageVersions(channelID, messageID)
}

// CallRelayFor returns one more ICE server, a member's own call media relay,
// for the connection to peerID in channelID's call, or null. See
// internal/app/mediarelay.go.
func (b *Bridge) CallRelayFor(channelID, peerID string) (*appsvc.CallRelay, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.CallRelayFor(channelID, peerID)
}

// LogCallEvent records one call event from the page in the local call log.
// The log sanitizes it (internal/calllog): unknown events and fields are
// dropped, addresses and tokens never reach the file.
func (b *Bridge) LogCallEvent(kind string, fields map[string]any) error {
	svc, err := b.service()
	if err != nil {
		return nil // no account open: nothing to log against, and nothing to tell the page
	}
	svc.LogCall(kind, fields)
	return nil
}

// CallLogState is the call log's setting and where it lives.
type CallLogState struct {
	On   bool   `json:"on"`
	Path string `json:"path"`
}

// GetCallLog reports whether the local call log records, and its file.
func (b *Bridge) GetCallLog() (CallLogState, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return CallLogState{}, err
	}
	st := CallLogState{On: !appsvc.LoadNetConfig(dir).CallLogOff, Path: filepath.Join(dir, calllog.FileName)}
	if svc, err := b.service(); err == nil {
		st.On = svc.CallLogOn()
	}
	return st, nil
}

// SetCallLog turns the local call log on or off, now and for later launches.
func (b *Bridge) SetCallLog(on bool) error {
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	if err := appsvc.SaveCallLog(dir, on); err != nil {
		return err
	}
	if svc, err := b.service(); err == nil {
		svc.SetCallLog(on)
	}
	return nil
}

// ClearCallLog deletes what the local call log holds.
func (b *Bridge) ClearCallLog() error {
	if svc, err := b.service(); err == nil {
		return svc.ClearCallLog()
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	return calllog.Open(dir, false).Clear()
}

// CallIceServers returns ICE config (STUN + optional TURN with fresh creds) for
// starting a call. See internal/app/ice.go.
func (b *Bridge) CallIceServers() (appsvc.IceConfig, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.IceConfig{}, err
	}
	return svc.CallIceServers(), nil
}

// PurgeMessages clears the last n messages in a channel (needs MANAGE_MESSAGES).
func (b *Bridge) PurgeMessages(channelID string, n int) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.PurgeMessages(channelID, n)
}

// AddMember adds a verified contact to a guild directly (see Service.AddMember).
func (b *Bridge) AddMember(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.AddMember(guildID, fingerprint)
}

func (b *Bridge) SetMemberNickname(guildID, fingerprint, nick string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetMemberNickname(guildID, fingerprint, nick)
}

// RoleView is a role definition for the UI.
type RoleView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Color    string `json:"color"`
	Perms    uint32 `json:"perms"`
	Position int    `json:"position"`
}

// Roles lists a guild's roles (highest position first).
func (b *Bridge) Roles(guildID string) ([]RoleView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	roles := svc.Roles(guildID)
	sort.Slice(roles, func(i, j int) bool { return roles[i].Position > roles[j].Position })
	out := make([]RoleView, 0, len(roles))
	for _, r := range roles {
		out = append(out, RoleView{ID: r.ID, Name: r.Name, Color: r.Color, Perms: uint32(r.Perms), Position: r.Position})
	}
	return out, nil
}

// UpsertRole creates (empty id) or edits a role; returns the role id.
func (b *Bridge) UpsertRole(guildID, roleID, name, color string, perms, position int) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.UpsertRole(guildID, roleID, name, color, appsvc.Permission(perms), position)
}

// DeleteRole removes a role.
func (b *Bridge) DeleteRole(guildID, roleID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeleteRole(guildID, roleID)
}

// AssignRole grants (add=true) or revokes a role from a member.
func (b *Bridge) AssignRole(guildID, fingerprint, roleID string, add bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.AssignRole(guildID, fingerprint, roleID, add)
}

// TransferOwnership hands the guild to another member (current owner only).
// One signed governance op — the MLS group and epoch are untouched.
func (b *Bridge) TransferOwnership(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.TransferOwnership(guildID, fingerprint)
}

// SetHeir pre-authorizes a member to claim guild ownership (owner only).
// The heir can use it AT ANY TIME — it is a standing, revocable authorization,
// not a dead-man switch, and the UI words it that way.
func (b *Bridge) SetHeir(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetHeir(guildID, fingerprint)
}

// ClearHeir revokes the guild's heir designation (owner only).
func (b *Bridge) ClearHeir(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ClearHeir(guildID)
}

// ClaimOwnership makes THIS peer the guild owner, if it is the named heir.
// One signed governance op — the MLS group and epoch are untouched.
func (b *Bridge) ClaimOwnership(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ClaimOwnership(guildID)
}

// BanMember bars a fingerprint and evicts them if present (manage-members).
// The reason is optional and lands in the signed op, so the moderation log can
// answer "why" as well as "who".
func (b *Bridge) BanMember(guildID, fingerprint, reason string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.BanMember(guildID, fingerprint, reason)
}

// UnbanMember lifts a ban (manage-members).
func (b *Bridge) UnbanMember(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.UnbanMember(guildID, fingerprint)
}

// MuteMember times a member out for `minutes` (mute-members); a negative
// value mutes with no end (app.MuteNoEnd).
func (b *Bridge) MuteMember(guildID, fingerprint string, minutes int, reason string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.MuteMember(guildID, fingerprint, minutes, reason)
}

// ExportMarkdown renders a readable transcript of one channel, or of the whole
// guild when channelID is empty. Reads the store, so it covers the entire
// history rather than the page the UI has loaded.
func (b *Bridge) ExportMarkdown(guildID, channelID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.ExportMarkdown(guildID, channelID)
}

// ExportArchive returns a sealed history archive as base64, plus a count of
// what went in. Base64 because the RPC surface is JSON — the caller writes it
// to a file. withAttachments carries the cached blobs too (large, and complete
// only as far as the cache still holds them).
func (b *Bridge) ExportArchive(passphrase string, withAttachments bool) (map[string]any, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	sealed, st, err := svc.ExportArchive(passphrase, withAttachments)
	if err != nil {
		return nil, err
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(sealed), "stats": st}, nil
}

// ImportArchive merges a base64 sealed archive into this device. Additive: it
// never overwrites or removes anything already here.
func (b *Bridge) ImportArchive(dataB64, passphrase string) (appsvc.ArchiveStats, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ArchiveStats{}, err
	}
	raw, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return appsvc.ArchiveStats{}, fmt.Errorf("bridge: archive is not valid base64: %w", err)
	}
	return svc.ImportArchive(raw, passphrase)
}

// ChronicleMessagesView is a page of a guild's history archive, plus the one
// thing a page of it can be instead of messages: a refusal to spend a data plan
// on a megabyte nobody urgently needs. Metered is a field rather than an error
// because the frontend's response to it is an offer ("fetch anyway?"), not a
// failure, and matching on an error string to tell the two apart is exactly the
// kind of coupling a view type exists to avoid.
type ChronicleMessagesView struct {
	Messages []appsvc.ChronicleMessageView `json:"messages"`
	Metered  bool                          `json:"metered,omitempty"`
	// Unavailable: no member who holds the page is connected. Not an error
	// either; the feed waits and asks again when somebody connects.
	Unavailable bool `json:"unavailable,omitempty"`
}

// chronicleMessagesView sorts an archive read into the view: the two outcomes
// that are states rather than failures become fields, and only a real failure
// stays an error.
func chronicleMessagesView(msgs []appsvc.ChronicleMessageView, err error) (ChronicleMessagesView, error) {
	switch {
	case errors.Is(err, appsvc.ErrChronicleMetered):
		return ChronicleMessagesView{Metered: true}, nil
	case errors.Is(err, appsvc.ErrChronicleUnavailable):
		// Rows read up to a page nobody holds yet come with the flag: drawn,
		// and the feed waits at the missing page.
		return ChronicleMessagesView{Messages: msgs, Unavailable: true}, nil
	case err != nil:
		return ChronicleMessagesView{}, err
	}
	return ChronicleMessagesView{Messages: msgs}, nil
}

// AttachChronicle records a signed history archive against a guild. Owner-only.
// The manifest and every page arrive base64-encoded because the RPC surface is
// JSON; the pages are keyed by the content address the manifest names them by,
// and a mismatch fails the whole call rather than storing a partial archive.
func (b *Bridge) AttachChronicle(guildID, manifestB64 string, chunksB64 map[string]string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	manifest, err := base64.StdEncoding.DecodeString(manifestB64)
	if err != nil {
		return fmt.Errorf("bridge: the archive index is not valid base64: %w", err)
	}
	chunks := make(map[string][]byte, len(chunksB64))
	for id, b64 := range chunksB64 {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return fmt.Errorf("bridge: archive page %s is not valid base64: %w", id, err)
		}
		chunks[id] = raw
	}
	return svc.AttachChronicle(guildID, manifest, chunks)
}

// ChronicleInfo describes a guild's archive: what it is, how big, and how much
// of it this device holds. The zero view means the guild has no archive.
func (b *Bridge) ChronicleInfo(guildID string) (appsvc.ChronicleView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChronicleView{}, err
	}
	return svc.ChronicleInfo(guildID)
}

// ChronicleMessages reads one page of the archive, newest-backwards from
// beforeNano (0 = the newest), returned oldest-first.
func (b *Bridge) ChronicleMessages(guildID, channelID string, beforeNano int64, limit int, allowMetered bool) (ChronicleMessagesView, error) {
	svc, err := b.service()
	if err != nil {
		return ChronicleMessagesView{}, err
	}
	msgs, err := svc.ChronicleMessages(guildID, channelID, beforeNano, limit, allowMetered)
	return chronicleMessagesView(msgs, err)
}

// ChronicleMessagesAfter is the archive page after a point (app
// ChronicleMessagesAfter), for reading on below a jump into the archive.
func (b *Bridge) ChronicleMessagesAfter(guildID, channelID string, afterNano int64, limit int, allowMetered bool) (ChronicleMessagesView, error) {
	svc, err := b.service()
	if err != nil {
		return ChronicleMessagesView{}, err
	}
	msgs, err := svc.ChronicleMessagesAfter(guildID, channelID, afterNano, limit, allowMetered)
	return chronicleMessagesView(msgs, err)
}

// SearchChronicle scans the archive pages this device holds, and reports how
// much of the archive that actually was — see appsvc.ChronicleSearchResult.
func (b *Bridge) SearchChronicle(guildID, query string) (appsvc.ChronicleSearchResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChronicleSearchResult{}, err
	}
	return svc.SearchChronicle(guildID, query, 50)
}

// ChronicleFetchPages brings up to n archive pages this device lacks, for
// "search the rest".
func (b *Bridge) ChronicleFetchPages(guildID string, n int) (appsvc.ChronicleFetchResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChronicleFetchResult{}, err
	}
	return svc.ChronicleFetchPages(guildID, n)
}

// ChroniclePins lists the archived messages pinned in the source channels
// under a live channel, for the Pins tab.
func (b *Bridge) ChroniclePins(guildID, channelID string) ([]appsvc.ChronicleMessageView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChroniclePins(guildID, channelID)
}

// ---- archive links (internal/app/chronlink.go) ----

// SearchChronicleFrom is SearchChronicle narrowed to the viewer's own
// linked personas when fromMe is set (the `from: me` filter).
func (b *Bridge) SearchChronicleFrom(guildID, query string, fromMe bool) (appsvc.ChronicleSearchResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChronicleSearchResult{}, err
	}
	return svc.SearchChronicleFrom(guildID, query, 50, fromMe)
}

// ChronicleAuthors lists the archive's authors matching query, with links.
func (b *Bridge) ChronicleAuthors(guildID, query string, limit int) ([]appsvc.ChronicleAuthorView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleAuthors(guildID, query, limit)
}

// ChronicleAuthorStats is each archived author's message count and span,
// over the pages this device holds (the old name's card).
func (b *Bridge) ChronicleAuthorStats(guildID string) (appsvc.ChronicleStatsView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChronicleStatsView{}, err
	}
	return svc.ChronicleAuthorStats(guildID)
}

// ChronicleLinks is every valid archive link in the guild.
func (b *Bridge) ChronicleLinks(guildID string) ([]appsvc.ChronicleLinkView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleLinks(guildID)
}

// ChronicleLinkClaim signs a claim on an archived author.
func (b *Bridge) ChronicleLinkClaim(guildID, chronicleID string, author int, discordName string) (appsvc.LinkClaimResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LinkClaimResult{}, err
	}
	return svc.ChronicleLinkClaim(guildID, chronicleID, author, discordName)
}

// ChronicleLinkMine is the viewer's own claims and what became of them.
func (b *Bridge) ChronicleLinkMine(guildID string) ([]appsvc.MyLinkClaim, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleLinkMine(guildID)
}

// PersonalInvites lists the personal invites this account redeemed, the
// unanswered first, for the consent screen and the welcome card.
func (b *Bridge) PersonalInvites() ([]appsvc.PersonalInviteView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PersonalInvites(), nil
}

// PersonalInviteAccept signs the consent to a redeemed invite's persona.
func (b *Bridge) PersonalInviteAccept(guildID, iid string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PersonalInviteAccept(guildID, iid)
}

// PersonalInviteDecline is "Join without my history".
func (b *Bridge) PersonalInviteDecline(guildID, iid string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PersonalInviteDecline(guildID, iid)
}

// PersonalInviteDismiss puts away an invite waiting for its host or refused.
func (b *Bridge) PersonalInviteDismiss(guildID, iid string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PersonalInviteDismiss(guildID, iid)
}

// ChronicleLinkWithdraw withdraws one of the viewer's claims, for good.
func (b *Bridge) ChronicleLinkWithdraw(guildID, claimID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkWithdraw(guildID, claimID)
}

// MirrorAuthors is the owner's view of the mirror's correspondence of
// personas to archive authors (DISCORD-BRIDGE 15.2).
func (b *Bridge) MirrorAuthors(guildID string) (appsvc.MirrorAuthorsView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.MirrorAuthorsView{}, err
	}
	return svc.MirrorAuthors(guildID)
}

// MirrorAuthorsApply is the owner's Apply of a remote bridge's proposal.
func (b *Bridge) MirrorAuthorsApply(guildID string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.MirrorAuthorsApply(guildID)
}

// MirrorRehome lists, and with apply moves, the mirrored rooms the mirror
// made a second channel for although the import had made one
// (DISCORD-BRIDGE 15.7). Nothing is deleted.
func (b *Bridge) MirrorRehome(guildID string, apply bool) ([]appsvc.RehomeRoom, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.MirrorRehome(guildID, apply)
}

// ChronicleLinkAttachPictures attaches the full-size picture to the links
// that have none (owner, located export).
func (b *Bridge) ChronicleLinkAttachPictures(guildID string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.ChronicleLinkAttachPictures(guildID)
}

// ChronicleLinkLookPreview is the name and picture the viewer may take from
// a persona linked to them (2.9).
func (b *Bridge) ChronicleLinkLookPreview(guildID string, author int) (appsvc.LinkLookPreview, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LinkLookPreview{}, err
	}
	return svc.ChronicleLinkLookPreview(guildID, author)
}

// PastPictures lists this device's past profile pictures, newest first.
// They never leave this device (app/pichistory.go).
func (b *Bridge) PastPictures() ([]appsvc.PastPicture, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PastPictures(), nil
}

// UsePastPicture makes a past picture the profile picture again.
func (b *Bridge) UsePastPicture(id string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.UsePastPicture(id)
}

// ForgetPastPicture removes one past picture from this device.
func (b *Bridge) ForgetPastPicture(id string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ForgetPastPicture(id)
}

// ChronicleLinkQueue is the owner's pending claims.
func (b *Bridge) ChronicleLinkQueue(guildID string) ([]appsvc.LinkRequestView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleLinkQueue(guildID)
}

// ChronicleLinkConfirm confirms a pending claim by hand.
func (b *Bridge) ChronicleLinkConfirm(guildID, member, claimID, basis, pastedText, messageLink string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkConfirm(guildID, member, claimID, basis, pastedText, messageLink)
}

// ChronicleLinkDecline turns a pending claim down.
func (b *Bridge) ChronicleLinkDecline(guildID, member, claimID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkDecline(guildID, member, claimID)
}

// ChronicleLinkRemove is the owner's unlink of one archived author.
func (b *Bridge) ChronicleLinkRemove(guildID string, author int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkRemove(guildID, author)
}

// ChroniclePeople is the owner's People page: every name of the history,
// the register, and the requests waiting.
func (b *Bridge) ChroniclePeople(guildID string) (appsvc.PeopleView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.PeopleView{}, err
	}
	return svc.ChroniclePeople(guildID)
}

// ChronicleClosedNames is the names the register closes to this account.
func (b *Bridge) ChronicleClosedNames(guildID string) ([]int, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleClosedNames(guildID)
}

// InvitesMintFor mints a personal link for one name of People, for the
// owner to send himself (PERSONAL-INVITES 13.1). Owner only.
func (b *Bridge) InvitesMintFor(guildID string, authors []int) ([]appsvc.InviteHandLine, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.InvitesMintFor(guildID, authors)
}

// InvitesWhyNot is why the owner cannot mint the name a personal link now
// ("" when he can), for the card's Invite. Owner only.
func (b *Bridge) InvitesWhyNot(guildID string, author int) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.InvitesWhyNot(guildID, author)
}

// InvitesMintAll mints a personal link for every name that can have one and
// has none. Owner only.
func (b *Bridge) InvitesMintAll(guildID string) (appsvc.InviteHandBatch, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.InviteHandBatch{}, err
	}
	return svc.InvitesMintAll(guildID)
}

// InvitesNewLink re-issues a name's personal link; unlink also unlinks a
// redeemed one first. Owner only.
func (b *Bridge) InvitesNewLink(guildID string, author int, unlink bool) (appsvc.InviteHandLine, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.InviteHandLine{}, err
	}
	return svc.InvitesNewLink(guildID, author, unlink)
}

// InvitesRevoke cancels a personal invite still out, or unlinks a redeemed
// one; remove also puts the account out of the guild. Owner only.
func (b *Bridge) InvitesRevoke(guildID, iid string, remove bool) (appsvc.InviteStatusView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.InviteStatusView{}, err
	}
	return svc.InvitesRevoke(guildID, iid, remove)
}

// InvitesConfirmCode is the owner's check of the four digits a person read
// back for a link he handed out. Owner only.
func (b *Bridge) InvitesConfirmCode(guildID, iid, member, code string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.InvitesConfirmCode(guildID, iid, member, code)
}

// ChroniclePortraits is the portraits of some names, for the rows on screen.
func (b *Bridge) ChroniclePortraits(guildID string, authors []int) (map[int]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChroniclePortraits(guildID, authors)
}

// ChronicleNameHistory is the log's lines for one name.
func (b *Bridge) ChronicleNameHistory(guildID string, author int) ([]appsvc.NameHistoryLine, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleNameHistory(guildID, author)
}

// ChronicleRegisterCheck is where the register and the moderation log disagree.
func (b *Bridge) ChronicleRegisterCheck(guildID string) ([]appsvc.CustodyDisagreement, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleRegisterCheck(guildID)
}

// ChronicleMyOffers lists the names offered to this account (blind offers).
func (b *Bridge) ChronicleMyOffers(guildID string) ([]appsvc.MyOffer, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleMyOffers(guildID)
}

// ChronicleOfferAccept accepts a name offered to this account.
func (b *Bridge) ChronicleOfferAccept(guildID, pid string) (appsvc.LinkClaimResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LinkClaimResult{}, err
	}
	return svc.ChronicleOfferAccept(guildID, pid)
}

// ChronicleOfferDecline turns down a name offered to this account.
func (b *Bridge) ChronicleOfferDecline(guildID, pid string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleOfferDecline(guildID, pid)
}

// ChronicleOwnerOffers is the owner's list of offers out, waiting or ended.
func (b *Bridge) ChronicleOwnerOffers(guildID string) ([]appsvc.OwnerOfferView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChronicleOwnerOffers(guildID)
}

// ChronicleOfferGive is Give to… a member.
func (b *Bridge) ChronicleOfferGive(guildID string, author int, member string) (appsvc.OfferGiveResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.OfferGiveResult{}, err
	}
	return svc.ChronicleOfferGive(guildID, author, member)
}

// ChronicleOfferInvite is Give to… someone not here.
func (b *Bridge) ChronicleOfferInvite(guildID string, author int) (appsvc.InviteHandLine, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.InviteHandLine{}, err
	}
	return svc.ChronicleOfferInvite(guildID, author)
}

// ChronicleOfferTakeBack takes back the offer on a name.
func (b *Bridge) ChronicleOfferTakeBack(guildID string, author int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleOfferTakeBack(guildID, author)
}

// ChronicleOfferMove moves a linked name to another account, as an offer.
func (b *Bridge) ChronicleOfferMove(guildID string, author int, member string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleOfferMove(guildID, author, member)
}

// ChronicleOfferRestore puts back the link a move took off.
func (b *Bridge) ChronicleOfferRestore(guildID string, author int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleOfferRestore(guildID, author)
}

// ChronicleCustodyHold holds names back: nobody may ask for them.
func (b *Bridge) ChronicleCustodyHold(guildID string, authors []int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleCustodyHold(guildID, authors)
}

// ChronicleCustodyRelease opens names to requests again.
func (b *Bridge) ChronicleCustodyRelease(guildID string, authors []int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleCustodyRelease(guildID, authors)
}

// ChronicleCustodyMode sets whether members may ask (ask) or the owner hands
// names out (handed).
func (b *Bridge) ChronicleCustodyMode(guildID, mode string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleCustodyMode(guildID, mode)
}

// ChronicleLinkPick links one asker of a name and declines the others.
func (b *Bridge) ChronicleLinkPick(guildID, member, claimID, basis, pastedText, messageLink string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkPick(guildID, member, claimID, basis, pastedText, messageLink)
}

// ChronicleLinkCheckedBatch links every request the mirror checked, at once.
func (b *Bridge) ChronicleLinkCheckedBatch(guildID string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.ChronicleLinkCheckedBatch(guildID)
}

// ChronicleLinkSettle publishes the next edition, ending a fork's hold.
func (b *Bridge) ChronicleLinkSettle(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkSettle(guildID)
}

// ChronicleLinkReconsent signs consent v2 for one of this account's links
// made without a persona id.
func (b *Bridge) ChronicleLinkReconsent(guildID string, author int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleLinkReconsent(guildID, author)
}

// ChronicleLocateExport rebuilds the owner's author map from the export.
func (b *Bridge) ChronicleLocateExport(guildID, dir string) (appsvc.LocateExportResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LocateExportResult{}, err
	}
	return svc.ChronicleLocateExport(guildID, dir)
}

// ChronicleExportAdopt uses the export the core found by itself in the
// register: the owner's "Update the register".
func (b *Bridge) ChronicleExportAdopt(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ChronicleExportAdopt(guildID)
}

// ChronicleLocatedExport reports the export the owner located, if any.
func (b *Bridge) ChronicleLocatedExport(guildID string) (appsvc.LocateExportResult, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LocateExportResult{}, err
	}
	return svc.ChronicleLocatedExport(guildID)
}

// SetChroniclePinned keeps a guild's archive on this device permanently, or
// returns its pages to the evictable cache.
func (b *Bridge) SetChroniclePinned(guildID string, pinned bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChroniclePinned(guildID, pinned)
}

// ---- importing a chat export into a guild ----
//
// Four calls, and the shape of them is dictated by the fact that the third one
// takes minutes. Scan and Estimate are ordinary request/response — the first
// reads the export once, the second is arithmetic over what the first found, so
// the wizard can re-estimate on every slider drag without touching a file.
// Import STARTS a job and hands back its id; progress arrives as
// chronicle-import events and the outcome is read back with Status. An RPC that
// blocked for twenty minutes would time out in every transport this bridge has.

// CanChooseFolder reports whether this shell has a native folder chooser. The
// wizard asks before it draws: an export lives at a path nobody has memorised,
// and "type it in" is a reasonable fallback but a poor first offer.
func (b *Bridge) CanChooseFolder() bool { return b.PickDirectory != nil }

// ChooseFolder opens that chooser and returns the chosen path, or "" when the
// dialog was dismissed — which is not an error and must not be reported as one.
func (b *Bridge) ChooseFolder(title string) (string, error) {
	if b.PickDirectory == nil {
		return "", nil
	}
	if title == "" {
		title = "Choose a folder"
	}
	return b.PickDirectory(title)
}

// ScanChatExport reads a directory of channel-export JSON files and reports what
// is in it — per channel, per author, per attachment size — without writing or
// fetching anything. The result is cached against the directory's fingerprint.
func (b *Bridge) ScanChatExport(dir string) (*chronimport.Stats, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ScanChatExport(dir)
}

// EstimateChatImport projects what importing that directory under a policy would
// cost: messages, pages, sealed media, and the total that lands on disk.
func (b *Bridge) EstimateChatImport(dir string, policy chronimport.Policy) (chronimport.Estimate, error) {
	svc, err := b.service()
	if err != nil {
		return chronimport.Estimate{}, err
	}
	return svc.EstimateChatImport(dir, policy)
}

// ImportChatExport starts the import and returns a job id. Owner-only, and
// refused while another import is running.
func (b *Bridge) ImportChatExport(guildID, dir string, policy chronimport.Policy) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.ImportChatExport(guildID, dir, policy)
}

// ChronicleImportStatus reports where an import got to. An empty job id asks
// about the most recent one — what a client that reloaded mid-import needs.
func (b *Bridge) ChronicleImportStatus(jobID string) (appsvc.ChatImportStatus, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChatImportStatus{}, err
	}
	return svc.ChronicleImportStatus(jobID)
}

// SetRetention sets how long messages are kept, in seconds (0 = forever).
// An empty channelID sets the guild-wide policy; a channel id overrides it for
// that channel. Needs manage-guild — it deletes other members' copies too.
func (b *Bridge) SetRetention(guildID, channelID string, seconds int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetRetention(guildID, channelID, int64(seconds))
}

// GuildDoor reads the guild's door: who may come in, and what keeps it
// shut (app/door.go).
func (b *Bridge) GuildDoor(guildID string) (appsvc.DoorView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.DoorView{}, err
	}
	return svc.GuildDoor(guildID)
}

// SetGuildDoor sets the door to "" (anyone with an invite code) or
// "invited". The owner's alone; shutting it needs the owner to be the only
// account that may admit members.
func (b *Bridge) SetGuildDoor(guildID, door string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGuildDoor(guildID, door)
}

// DoorTakeAdmitFromRoles takes the permission to admit members out of every
// role that carries it.
func (b *Bridge) DoorTakeAdmitFromRoles(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DoorTakeAdmitFromRoles(guildID)
}

// DoorOriginalGone records that the owner no longer has the account's
// original device (app/door.go).
func (b *Bridge) DoorOriginalGone() error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DoorOriginalGone()
}

// GuildRetention reads the guild-wide policy in seconds (0 = forever).
func (b *Bridge) GuildRetention(guildID string) (int64, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.RetentionSeconds(guildID, ""), nil
}

// ChannelAccess reads a channel's access record and who it adds up to among
// the guild's members. previewJSON, when not empty, is an unsaved record: the
// answer is what saving it would do (the settings screen's roster preview),
// computed by the node's own CanSee rather than re-implemented in JavaScript.
// ChannelMembers is the fingerprints of who may read the channel: its member
// list, which for a restricted channel is not the guild's.
func (b *Bridge) ChannelMembers(guildID, channelID string) ([]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChannelMembers(guildID, channelID), nil
}

func (b *Bridge) ChannelAccess(guildID, channelID, previewJSON string) (appsvc.ChannelAccessView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ChannelAccessView{}, err
	}
	var preview *appsvc.ChanACL
	if previewJSON != "" {
		var a appsvc.ChanACL
		if err := json.Unmarshal([]byte(previewJSON), &a); err != nil {
			return appsvc.ChannelAccessView{}, fmt.Errorf("bridge: bad access record: %w", err)
		}
		preview = &a
	}
	return svc.ChannelAccess(guildID, channelID, preview), nil
}

// BotAccess is the guild's bot rule as folded, its bots, and what the Bots
// screen needs to draw it (docs/BOT-ACCESS.md §5).
func (b *Bridge) BotAccess(guildID string) (appsvc.BotAccessView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.BotAccessView{}, err
	}
	return svc.BotAccess(guildID), nil
}

// SetBotAccess signs the guild's bot rule (owner only). baseVersion is the
// version the screen read; override signs although members were last seen on
// builds that cannot read what the rule seals.
func (b *Bridge) SetBotAccess(guildID, recordJSON string, baseVersion int64, override bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	var r appsvc.BotAccessRec
	if err := json.Unmarshal([]byte(recordJSON), &r); err != nil {
		return fmt.Errorf("bridge: bad bot rule: %w", err)
	}
	return svc.SetBotAccess(guildID, r, baseVersion, override)
}

// BotInviteCode makes a one-use invite that marks whoever redeems it a bot
// before it is admitted (owner only).
func (b *Bridge) BotInviteCode(guildID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.BotInviteCode(guildID)
}

// SetChannelAccess replaces a channel's access record (owner, manage-guild).
func (b *Bridge) SetChannelAccess(guildID, channelID, aclJSON string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	var a appsvc.ChanACL
	if err := json.Unmarshal([]byte(aclJSON), &a); err != nil {
		return fmt.Errorf("bridge: bad access record: %w", err)
	}
	return svc.SetChannelAccess(guildID, channelID, a)
}

// ConfirmHeld has the owner sign again access an earlier owner set: one
// channel's record, or with channelID "" all of it. Returns how many.
func (b *Bridge) ConfirmHeld(guildID, channelID string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.ConfirmHeld(guildID, channelID)
}

// DiscardHeld signs a held channel record open (owner).
func (b *Bridge) DiscardHeld(guildID, channelID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DiscardHeld(guildID, channelID)
}

// ResolveOwnerConflict ends a refused ownership rewrite by keeping the owner
// this device knew.
func (b *Bridge) ResolveOwnerConflict(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ResolveOwnerConflict(guildID)
}

// MarkBot sets or clears the governance bot mark (owner, manage-members).
func (b *Bridge) MarkBot(guildID, fingerprint string, bot bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.MarkBot(guildID, fingerprint, bot)
}

// SetSlowMode sets a channel's governed posting interval (manage-channels;
// 0 turns it off).
func (b *Bridge) SetSlowMode(guildID, channelID string, seconds int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetSlowMode(guildID, channelID, int64(seconds))
}

// UnmuteMember lifts a mute (mute-members).
func (b *Bridge) UnmuteMember(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.UnmuteMember(guildID, fingerprint)
}

// BanView is a banned (or kicked) member surfaced for the moderation UI. The
// fingerprint is the durable identity — display names are self-asserted and
// collide, and this is the one screen where mistaking one person for another
// is unrecoverable — and the At/By/Reason trio is read out of the guild's own
// signed log, which is where those facts already live.
type BanView struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	At          int64  `json:"at,omitempty"` // unix millis
	By          string `json:"by,omitempty"`
	ByName      string `json:"byName,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// Bans lists a guild's banned members with the record behind each ban.
func (b *Bridge) Bans(guildID string) ([]BanView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	det := svc.ModerationDetails(guildID, "ban")
	out := []BanView{}
	for _, fpr := range svc.BannedFingerprints(guildID) {
		d := det[fpr]
		out = append(out, BanView{
			Fingerprint: fpr, Name: svc.ProfileName(fpr),
			At: d.At, By: d.By, ByName: d.ByName, Reason: d.Reason,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At // newest ban first
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out, nil
}

// RemovedMembers lists a guild's kicked members — the people a Readmit would
// let back in. Bans are excluded; those have their own screen and their own
// verb.
func (b *Bridge) RemovedMembers(guildID string) ([]BanView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	det := svc.ModerationDetails(guildID, "remove_member")
	out := []BanView{}
	for _, fpr := range svc.RemovedFingerprints(guildID) {
		d := det[fpr]
		out = append(out, BanView{
			Fingerprint: fpr, Name: svc.ProfileName(fpr),
			At: d.At, By: d.By, ByName: d.ByName, Reason: d.Reason,
		})
	}
	return out, nil
}

// Inbox lists what concerns you across every guild and DM: mentions, replies to
// your messages, and hits on this device's alert words.
//
// The alert words are an ARGUMENT, not stored state, and they stay that way on
// purpose. They live in this device's own settings, they are handed to the query
// that needs them, and no part of this process writes them down or sends them.
// That is the claim the settings copy makes, so it has to be true in the code.
func (b *Bridge) Inbox(words []string, beforeNano int64, limit int, unreadOnly bool) (appsvc.InboxPage, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.InboxPage{}, err
	}
	page, err := svc.Inbox(words, beforeNano, limit, unreadOnly)
	if err != nil {
		return appsvc.InboxPage{}, err
	}
	if page.Entries == nil {
		page.Entries = []appsvc.InboxEntry{}
	}
	return page, nil
}

// MarkInboxRead moves this device's inbox read mark. Local only: read state has
// never travelled anywhere but your own devices, and this does not change that.
func (b *Bridge) MarkInboxRead(atMs int64) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.MarkInboxRead(atMs)
}

// GovLogView is a page of the guild's governance log plus how long the log is,
// so the panel can say "42 of 380" without a second call. Total is the whole
// log, including any entry the replay refused — a refusal is a row too.
type GovLogView struct {
	Entries []appsvc.GovLogEntry `json:"entries"`
	Total   int                  `json:"total"`
}

// GovernanceLog reads the guild's moderation history. No permission gate: the
// ops are already on this device, already signed, and already verifiable — see
// the header of internal/app/govlog.go for why hiding the screen would hide
// nothing.
func (b *Bridge) GovernanceLog(guildID string, offset, limit int) (GovLogView, error) {
	svc, err := b.service()
	if err != nil {
		return GovLogView{}, err
	}
	entries, err := svc.GovernanceLog(guildID, offset, limit)
	if err != nil {
		return GovLogView{}, err
	}
	if entries == nil {
		entries = []appsvc.GovLogEntry{}
	}
	return GovLogView{Entries: entries, Total: svc.GovernanceLogSize(guildID)}, nil
}

// RemoveMember is the kick. It goes through KickMember rather than looping the
// MLS leaves itself, because the signed record has to be written BEFORE the
// eviction commit — see app.KickMember for why that order is the whole fix.
func (b *Bridge) RemoveMember(guildID, fingerprint, reason string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	if !svc.GuildHasMember(guildID, fingerprint) {
		return errors.New("member not found")
	}
	return svc.KickMember(guildID, fingerprint, reason)
}

// ReadmitMember lifts a kick so someone can come back through an invite. It is
// not an invite: it reopens a door the guild closed.
func (b *Bridge) ReadmitMember(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ReadmitMember(guildID, fingerprint)
}

// ResolveSync ends a stranding nothing can repair — the exit from a "waiting for
// the missing updates" bar with nobody left who could bring them.
func (b *Bridge) ResolveSync(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ResolveStranding(guildID)
}

// RemoveSeatDevice removes a flagged leaf this device can prove is not the
// account it claims to be (app.Service.RemoveSeatLeaf).
func (b *Bridge) RemoveSeatDevice(guildID string, index int, key string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	if index < 0 {
		return fmt.Errorf("bridge: bad device index")
	}
	return svc.RemoveSeatLeaf(guildID, uint32(index), key)
}

// DismissSeatNotices clears what a guild's banner had to report.
func (b *Bridge) DismissSeatNotices(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	svc.DismissSeatNotices(guildID)
	return nil
}

// seenAs is how someone else's presence is SHOWN. "Invisible" is a promise to
// appear offline to everyone else, so a member who chose it is reported
// exactly as a disconnected one: online false, no presence word, no
// now-playing activity. The word still crosses the wire — an older peer reads
// it to grey the dot, and one that did not know the word would paint the
// member green — so this is where it stops: no view this node serves carries
// it. Your own row (isSelf) keeps the truth.
func seenAs(p appsvc.Profile, online, isSelf bool) (appsvc.Profile, bool) {
	if isSelf || p.Presence != "invisible" {
		return p, online
	}
	p.Presence = ""
	p.Activity = nil
	return p, false
}

func (b *Bridge) Contacts() ([]ContactView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	// One row per account. Rows per device listed a friend once for every
	// device they had linked, under the same name, verified on some rows and
	// not others.
	contacts, err := svc.AccountContacts()
	if err != nil {
		return nil, err
	}
	out := make([]ContactView, 0, len(contacts))
	for _, c := range contacts {
		p := svc.ProfileOf(c.Fingerprint)
		out = append(out, ContactView{
			PeerID: c.PeerID, Fingerprint: c.Fingerprint, Devices: c.Devices, Name: p.Name, Verified: c.Verified,
			Avatar: p.Avatar, Emoji: p.Emoji, Color: p.Color,
		})
	}
	return out, nil
}

// NetworkStatus reports connectivity for the UI's connection indicator. Returns
// a zeroed (offline) status when the identity is locked rather than erroring, so
// the login screen can render the pill without special-casing.
func (b *Bridge) NetworkStatus() appsvc.NetStatus {
	svc, err := b.service()
	if err != nil {
		return appsvc.NetStatus{}
	}
	return svc.NetworkStatus()
}

// ReachabilityStatus reports whether other people can reach this node, and by
// which route, for the "Can people reach me?" panel. Returns a zeroed status
// when the identity is locked — the same convention as NetworkStatus, and the
// honest answer there anyway: a locked client is running no node at all.
func (b *Bridge) ReachabilityStatus() appsvc.ReachStatus {
	svc, err := b.service()
	if err != nil {
		return appsvc.ReachStatus{}
	}
	return svc.Reachability()
}

// Nudge forces a fast reconnect + mailbox drain + resync. The mobile shell calls
// it when the OS resumes the app. No-op (nil error) when locked.
func (b *Bridge) Nudge() error {
	svc, err := b.service()
	if err != nil {
		return nil
	}
	svc.Nudge()
	return nil
}

// SetMetered is the shell reporting whether the OS considers this connection
// metered — cellular, or a hotspot the user has flagged as billed. On a metered
// link the periodic DHT loops (advertise, bootstrap redial, peer discovery) are
// held to a gentler floor even with the app on screen; message delivery, mailbox
// drains and sync are untouched, because a data plan is not a reason to be
// late or to be wrong. Safe to call while locked — the answer is remembered and
// applied when the service starts.
func (b *Bridge) SetMetered(metered bool) error {
	b.mu.Lock()
	b.wantMetered = metered
	svc := b.svc
	b.mu.Unlock()
	if svc != nil {
		svc.SetMetered(metered)
	}
	return nil
}

// RegisterPush binds a device push token (platform "apns"/"fcm") to our mailbox
// on the rendezvous nodes, so offline deposits trigger a wake. The mobile shell
// calls it with the token from APNs/FCM after login. No-op when locked.
func (b *Bridge) RegisterPush(platform, token string) error {
	svc, err := b.service()
	if err != nil {
		return nil
	}
	svc.RegisterPush(platform, token)
	return nil
}

// LinkOffer starts a device-linking session on this (unlocked) device and
// returns the code to render as a QR for the new device to scan.
func (b *Bridge) LinkOffer() (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.LinkOffer()
}

// CancelLinkOffer clears the active linking offer (user closed the QR).
func (b *Bridge) CancelLinkOffer() error {
	svc, err := b.service()
	if err != nil {
		return nil
	}
	svc.CancelLinkOffer()
	return nil
}

// LinkStatus is the linking dialog's poll on the issuer: a device waiting for
// the owner's yes (its name and the six digits to compare), or whether the
// code was used, expired, or tried by a device too old to link.
func (b *Bridge) LinkStatus() (appsvc.LinkStatus, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LinkStatus{}, err
	}
	return svc.LinkStatus(), nil
}

// ConfirmLink is the owner's answer on the issuer to the device in the prompt
// with this id: yes sends it the account, no turns it away.
func (b *Bridge) ConfirmLink(id string, yes bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ConfirmLink(id, yes)
}

// LinkWaiting is the new device's poll while RedeemLinkCode runs: once the
// other device is asking its owner, the six digits this screen must show.
// nil before that, and after the link ends.
func (b *Bridge) LinkWaiting() (*appsvc.LinkWaiting, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.linkWait == nil {
		return nil, nil
	}
	w := *b.linkWait
	return &w, nil
}

// RedeemLinkCode is the new device's side of linking: from the LOCKED state, it
// dials the issuer, adopts the account, then logs in (now in linked mode) and
// joins every guild the issuer shared. The passphrase protects the new local
// keystore.
// The returned string is a non-fatal warning to show the user ("" = none).
// It is NOT an error: by the time it can be produced the device is linked and
// logged in, and reporting that as a failure would be a lie that also leaves
// the UI on the login screen in front of a working session.
//
// confirm is the ticket of the replace question the user said yes to, and
// typed what they typed there (StartOverWord; see replaceconfirm.go); a code
// from a different account than the one here is refused with
// CodeReplaceRefused, before anything is written, until then.
func (b *Bridge) RedeemLinkCode(code, passphrase, confirm, typed string) (string, error) {
	dataDir, err := appsvc.DataDir()
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	hasSvc, busy := b.svc != nil, b.linking
	var token string
	var werr error
	if !hasSvc && !busy {
		token, werr = b.takeReplaceLocked(confirm, typed)
		if werr == nil {
			b.linking = true
		}
	}
	b.mu.Unlock()
	if hasSvc {
		return "", errors.New("log out before linking this device to an account")
	}
	if busy {
		return "", errLinkInProgress
	}
	if werr != nil {
		return "", werr
	}
	res, err := func() (appsvc.LinkResult, error) {
		// Deferred, so a panic in the link (recovered by the HTTP server,
		// which keeps the process alive) cannot leave every later unlock,
		// restore and link refused until the app restarts.
		defer func() {
			b.mu.Lock()
			b.linking = false
			b.linkWait = nil
			b.mu.Unlock()
		}()
		return redeemLink(b.ctx, dataDir, code, passphrase, token, func(w appsvc.LinkWaiting) {
			b.mu.Lock()
			b.linkWait = &w
			b.mu.Unlock()
		})
	}()
	if err != nil {
		b.mu.Lock()
		defer b.mu.Unlock()
		return "", b.codeReplaceLocked(err)
	}
	// Start the service in linked mode (the marker written by RedeemLink flips it).
	if err := b.Login(passphrase); err != nil {
		return "", err
	}
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	// Adopt the account's profile (name/avatar/…) so the linked device presents
	// as the same person, not a blank fingerprint. AdoptLinkedProfile rather
	// than SetProfile: it carries the game collection too, and it keeps the
	// ISSUER's edit stamp — re-stamping here would make this blank device look
	// like the newest editor and push its empty look back at the account. A
	// no-profile issuer offers stamp 0, which adopts nothing.
	svc.AdoptLinkedProfile(res.Profile)
	// Verifications are the account's knowledge ("I compared safety numbers"),
	// not the device's — carry them over so contacts verified on the old device
	// stay verified here.
	svc.ImportVerifiedFingerprints(res.Verified)
	// Join each shared guild so the new device sees existing groups.
	// AdoptLinkedGuilds, not JoinViaInvite: this is machine-driven adoption,
	// and it must honour a leave-tombstone on THIS device (a re-link handing
	// over a guild the user deleted here must not resurrect it), where
	// JoinViaInvite is the human's own paste and clears that tombstone. It
	// joins Notes first, reports every guild it could not join, and keeps
	// retrying those in the background.
	failed := svc.AdoptLinkedGuilds(res.GuildInvites)
	return linkWarning(res.MissingGuilds, failed), nil
}

// linkWarning is what the link says when not every guild came across: the
// guilds the issuer could not hand over at all, and the ones handed over that
// this device could not join. "" when everything arrived.
//
// Guilds the issuer belongs to but does not administer can't be handed over
// from there when it cannot reach their owner. A device that looks linked and
// is quietly missing guilds is the failure this replaces.
func linkWarning(missing []string, failed []appsvc.LinkJoinFailure) string {
	var parts []string
	if n := len(failed); n > 0 {
		var again, final []string
		refused := false
		for _, f := range failed {
			name := f.Name
			if name == "" {
				name = "a guild"
			}
			if f.Retrying {
				again = append(again, name)
			} else {
				final = append(final, name)
			}
			refused = refused || f.Refused
		}
		guilds := func(k int) string {
			if k == 1 {
				return "guild"
			}
			return "guilds"
		}
		msg := fmt.Sprintf("this device couldn't join %d %s", n, guilds(n))
		if len(again) > 0 {
			msg += fmt.Sprintf(" yet. It tries %s again a few times over the next hour while Concord stays open here and the device that admits it is online",
				strings.Join(again, ", "))
		}
		if len(final) > 0 {
			if len(again) > 0 {
				msg += ". "
			} else {
				msg += ": "
			}
			msg += fmt.Sprintf("%s turned this device away, and it will not try again; ask an admin there for a new invite", strings.Join(final, ", "))
		}
		if refused {
			msg += "; if a guild still doesn't appear, the device that admits it may hold an earlier copy of this device and need a newer Concord to replace it"
		}
		parts = append(parts, msg+".")
	}
	if n := len(missing); n > 0 {
		noun, they := "guild", "it"
		if n != 1 {
			noun, they = "guilds", "each"
		}
		parts = append(parts, fmt.Sprintf("%d %s couldn't be handed over from that device (%s). "+
			"Ask an admin of %s to invite you, or link again from a device that administers them.",
			n, noun, strings.Join(missing, ", "), they))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Linked — but " + strings.Join(parts, " Also, ")
}

// ---- mapping helpers ----

// notesCopyName is what another copy of Notes is called in the list: by when
// it was made, in the short form the meeting rooms' names use, so that two
// copies can be told apart.
func notesCopyName(created time.Time) string {
	if created.IsZero() {
		return "Notes (other copy)"
	}
	return "Notes (copy from " + created.Local().Format("Jan 2, 15:04") + ")"
}

// notesView is how a guild reads as Notes in the views.
type notesView struct {
	notes     bool   // the Notes (pinned, opened by NotesDM)
	copy      bool   // another Notes group of this account
	copyEmpty bool   // a copy holding no message, so not listed
	name      string // the copy's name in the list; "" keeps the guild's
}

// notesViewOf decides it. An account can hold more than one Notes group
// (see appsvc.NotesCopy); only the one the core uses is Notes. A copy that
// holds notes is listed under its own name so nothing in it is out of reach.
// isNotes is the core's test (appsvc.IsNotesGroup): the record's shape and
// every leaf a device of this account. The stored name test is kept as well:
// it is what tells a self-DM from a peer's DM whatever the peer is called.
func notesViewOf(g domain.Guild, isNotes, isCopy, hasMessages bool) notesView {
	if g.Kind != "dm" {
		return notesView{}
	}
	if isCopy {
		return notesView{copy: true, copyEmpty: !hasMessages, name: notesCopyName(g.Created)}
	}
	return notesView{notes: isNotes && g.Name == "Notes"}
}

// isCustomDMName reports whether a DM guild's stored name is a user-chosen group
// name (vs. the auto-defaults), so guildView keeps it instead of recomputing the
// member-list name.
func isCustomDMName(n string) bool {
	switch n {
	case "", "Direct message", "Group message", "Notes":
		return false
	}
	return true
}

// cleanName repairs a name that an older build truncated with a raw byte slice.
//
// `name[:64]` through a two-byte rune left invalid UTF-8 in the store, and that
// record is SIGNED and replicated — every member holds the same broken bytes, so
// there is nothing to fix at the source without forging a new signature over
// somebody else's words. What can be fixed is what we draw: the record keeps its
// exact bytes, and the projection the UI reads drops the fragment, so the
// sidebar stops painting a `�` under a name that is otherwise fine.
//
// Deliberately narrow. Only a replacement character produced by DECODING an
// invalid byte is removed, and only where the string is genuinely malformed —
// a literal U+FFFD that somebody typed on purpose is left where they put it.
// Trailing whitespace goes with it, so "الع " does not gain a hanging space.
func cleanName(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == utf8.RuneError {
			continue // a byte that decodes to nothing: the tail of a split rune
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(b.String(), " \t\n\r")
}

func channelView(c domain.Channel) ChannelView {
	return ChannelView{ID: c.ID, Name: cleanName(c.Name), Type: c.ChannelType(), Category: c.Category,
		Position: c.Position, Topic: c.Topic, Parent: c.Parent, Links: c.Links,
		ForumTags: c.ForumTags, Tags: c.Tags, Pinned: c.Pinned, Solved: c.Solved,
		Locked: c.Locked, LockedBy: c.LockedBy, Banner: c.Banner, View: c.View}
}

// viewContext holds what building a guild view needs from outside the guild,
// fetched once for a whole guild list rather than once per guild. The sidebar
// rebuilds every view on each presence change and guild update; asking the
// store for each channel's activity separately (two statements per channel,
// and again for every forum post), and the host for its peer list once per DM,
// was most of what a refresh cost.
type viewContext struct {
	svc      *appsvc.Service
	activity map[string]int64 // channel ID -> newest sent/updated, UnixNano
	online   map[string]bool  // account fingerprints of connected peers; nil until a DM asks
	// leanEmoji leaves the emoji pictures out of each view (names and
	// EmojiTag stay): what the app's own client asks for, GuildEmoji
	// bringing the pictures once per tag.
	leanEmoji bool
}

func newViewContext(svc *appsvc.Service, guilds []domain.Guild) *viewContext {
	var ids []string
	for _, g := range guilds {
		for _, c := range g.Channels {
			ids = append(ids, c.ID)
		}
	}
	return &viewContext{svc: svc, activity: svc.ChannelsLastActivity(ids)}
}

func (vc *viewContext) isOnline(fingerprint string) bool {
	if vc.online == nil {
		vc.online = map[string]bool{}
		for _, p := range vc.svc.Peers() {
			vc.online[p.Fingerprint] = true
		}
	}
	return vc.online[fingerprint]
}

// guildView builds one guild's view on its own — the paths that hand back a
// single guild they just created or changed.
func guildView(svc *appsvc.Service, g domain.Guild) GuildView {
	return newViewContext(svc, []domain.Guild{g}).guildView(g)
}

func (vc *viewContext) guildView(g domain.Guild) GuildView {
	svc := vc.svc
	channels := make([]ChannelView, 0, len(g.Channels))
	var lastActivity int64
	for _, c := range g.Channels {
		lastActivity = max(lastActivity, vc.activity[c.ID])
	}
	// D2: a restricted channel this account may not see is left out, except
	// for those who may change its access (owner, Manage Guild), who keep a
	// row marked Hidden so they can let themselves back in.
	editor := svc.IsGuildOwner(g.ID, svc.Fingerprint()) ||
		svc.MemberPermission(g.ID, svc.Fingerprint())&appsvc.PermManageGuild != 0
	for _, c := range g.Channels {
		cv := channelView(c)
		if c.Parent != "" {
			cv.LastActivity = vc.activity[c.ID] // forum post ordering
		}
		cv.SlowMode = svc.SlowModeSeconds(g.ID, c.ID)
		cv.Retention = svc.RetentionSeconds(g.ID, c.ID)
		if restricted, canView, canSend := svc.ChannelAccessFlags(g.ID, c.ID); restricted || !canSend {
			cv.Restricted, cv.Hidden, cv.ReadOnly = restricted, !canView, canView && !canSend
			if restricted {
				cv.Links = nil // a restricted channel publishes nowhere
				cv.Access = svc.ChannelAccessSummary(g.ID, c.ID)
			}
			if cv.Hidden && !editor {
				continue
			}
		}
		if cv.LockedBy != "" {
			cv.LockedName = svc.GovActorName(g.ID, cv.LockedBy)
		}
		cv.BotsReading = svc.ChannelBotsReading(g.ID, c.ID)
		channels = append(channels, cv)
	}
	cats := []CategoryView{}
	if cc, err := svc.Categories(g.ID); err == nil {
		for _, c := range cc {
			cats = append(cats, CategoryView{ID: c.ID, Name: cleanName(c.Name), Position: c.Position})
		}
	}
	// The guild's emoji by name, and a tag that changes when any of them does;
	// a lean view leaves the pictures to GuildEmoji, fetched again only when
	// the tag moves.
	// Benzene's 353 emoji are 12 MB of data URIs, and they rode every Guilds
	// answer: on a phone, every guild-updated during a new member's catch-up
	// re-sent and re-parsed all of them.
	emoji := []EmojiView{}
	var emojiTag string
	// The tag is hashed once per change of the emoji, not per answer (the
	// store keeps it): 12 MB of pictures were read through on every call.
	if ee, tag, err := svc.CustomEmojiWithTag(g.ID); err == nil && len(ee) > 0 {
		for _, e := range ee {
			ev := EmojiView{Name: e.Name}
			if !vc.leanEmoji {
				ev.Image = e.Image
			}
			emoji = append(emoji, ev)
		}
		emojiTag = tag
	}
	name := cleanName(g.Name)
	// A peer DM shows the OTHER member (name + avatar handled UI-side via the
	// fingerprint); a self-DM stays "Notes".
	dmPeer, dmPeerPresence, dmPeerAvatar, dmPeerOnline, dmMembers := "", "", "", false, 0
	dmLeft := false
	var dmFaces []DMFace
	if g.Kind == "dm" {
		// One face per other member (joined + pending), for the bubble.
		face := func(f string, isPending bool) (DMFace, string) {
			prof := svc.ProfileOf(f)
			dn := prof.Name
			if dn == "" {
				dn = f[:min(9, len(f))]
			}
			return DMFace{Name: dn, Avatar: prof.Avatar, Color: prof.Color, Emoji: prof.Emoji, Pending: isPending}, dn
		}
		var intended, names []string
		readable := false
		if accounts, ok := svc.GuildMemberAccounts(g.ID); ok {
			readable = true
			self := svc.Fingerprint()
			joined := map[string]bool{}
			var others []string
			for _, f := range accounts {
				// Already one entry per ACCOUNT, device leaves folded in — so a
				// linked device never shows up as a phantom cryptic person in
				// the DM — and any of our own devices is "self", never an
				// other-member face.
				if f == self {
					continue
				}
				others = append(others, f)
				joined[f] = true
			}
			// Fold in people we've invited who haven't joined yet, so the group
			// shows everyone you picked even while some are away.
			var pending []string
			for _, f := range svc.PendingDMInvitees(g.ID) {
				if !joined[f] {
					pending = append(pending, f)
				}
			}
			intended = append(append([]string(nil), others...), pending...)
			dmMembers = len(intended) + 1 // + self

			names = make([]string, 0, len(intended))
			for _, f := range others {
				fc, dn := face(f, false)
				dmFaces = append(dmFaces, fc)
				names = append(names, dn)
			}
			for _, f := range pending {
				fc, dn := face(f, true)
				dmFaces = append(dmFaces, fc)
				names = append(names, dn)
			}
		}
		// Nobody else seated and nobody invited: the other person left the
		// group or never took the invite, or this device cannot read the
		// group's state. Whom a 1:1 was opened with or received from is
		// recorded apart from the group, and it still names the
		// conversation; without it every such DM read "Direct message", the
		// name all of them are stored under.
		if len(intended) == 0 {
			if p := svc.DMRecordedPeer(g.ID); p != "" {
				fc, dn := face(p, true)
				dmFaces, intended, names = []DMFace{fc}, []string{p}, []string{dn}
				dmMembers = 2
				// …and when the group could be read, nobody but us is in it:
				// they left. Sending there reaches nobody and a call rings
				// nobody, so the UI says so instead of looking live.
				dmLeft = readable
			}
		}
		// A genuine 2-person DM (one other, nobody pending) shows that member's
		// name + avatar + status dot. Otherwise it's a group: name it after its
		// members, unless the user gave it a custom name.
		//
		// "One other" counts someone invited who has not joined yet. A DM
		// opened to a contact who is offline holds only the invite until they
		// come online, and it was called "Direct message" (bubble "DI")
		// everywhere until then, though the contact was picked by name.
		if len(intended) == 1 {
			dmPeer = intended[0]
			prof := svc.ProfileOf(dmPeer)
			if prof.Name != "" {
				name = prof.Name
			} else {
				// The peer's profile hasn't synced yet — show a friendly
				// placeholder instead of a raw fingerprint stub.
				name = "New conversation"
			}
			dmPeerAvatar = prof.Avatar
			// Someone who left is not here to be online in it: a green dot
			// on a conversation nobody else is in made it look live.
			if !dmLeft {
				seen, on := seenAs(prof, vc.isOnline(dmPeer), false)
				dmPeerPresence = seen.Presence
				dmPeerOnline = on
			}
		} else if len(intended) > 1 {
			if isCustomDMName(g.Name) {
				name = g.Name // user renamed the group; keep it
			} else {
				sorted := append([]string(nil), names...)
				sort.Strings(sorted)
				name = strings.Join(sorted, ", ")
			}
		}
	}
	// The DM list's second line. Only for DMs, and only the newest row.
	dmPreview, dmPreviewMine, dmPreviewAt := "", false, int64(0)
	if g.Kind == "dm" && len(g.Channels) > 0 {
		dmPreview, dmPreviewMine, dmPreviewAt = svc.LastSaid(g.Channels[0].ID)
	}
	isNotes := g.Kind == "dm" && svc.IsNotesGroup(g.ID)
	nv := notesViewOf(g, isNotes, isNotes && svc.NotesCopy(g.ID), dmPreviewAt > 0)
	if nv.name != "" {
		name = nv.name
	}

	door, doorOpen := svc.DoorSummary(g.ID)
	histPending, histPeers := false, 0
	if g.Kind == "" && svc.HistoryLoading(g.ID) {
		histPending, histPeers = true, svc.HistoryPeers(g.ID)
	}
	var meetingExpires int64
	if g.Kind == "meeting" {
		meetingExpires = svc.MeetingExpiry(g.ID)
	}
	return GuildView{
		ID: g.ID, Name: name, Kind: g.Kind, DMPeer: dmPeer, IsOwner: svc.IsOwner(g.ID),
		MeetingExpires:   meetingExpires,
		OwnerFingerprint: svc.GuildOwnerFingerprint(g.ID),
		Heir:             svc.GuildHeir(g.ID),
		DMPeerPresence:   dmPeerPresence, DMPeerOnline: dmPeerOnline,
		DMPeerAvatar: dmPeerAvatar, DMMembers: dmMembers, DMFaces: dmFaces,
		DMLeft:           dmLeft,
		DMNamed:          g.Kind == "dm" && isCustomDMName(g.Name),
		DMNotes:          nv.notes,
		DMNotesCopy:      nv.copy,
		DMNotesCopyEmpty: nv.copyEmpty,
		DMPreview:        dmPreview,
		DMPreviewMine:    dmPreviewMine,
		DMPreviewAt:      dmPreviewAt,
		CanManage:        svc.CanManageMembers(g.ID),
		MyPerms:          uint32(svc.MemberPermission(g.ID, svc.Fingerprint())),
		Door:             door, DoorOpen: doorOpen,
		ChannelAccess: appsvc.ChannelAccessEnabled() && g.Kind == "",
		Icon:          g.Icon, Banner: g.Banner, Description: g.Description,
		Channels: channels, Categories: cats, Emoji: emoji, OutOfSync: svc.OutOfSync(g.ID) || svc.CannotRepairHere(g.ID),
		Evicted: svc.EvictedFrom(g.ID), EvictedReason: svc.EvictedReason(g.ID),
		SeatFlags: svc.SeatFlags(g.ID), SeatNotices: svc.SeatNotices(g.ID),
		Alone:           svc.AloneInGuild(g.ID),
		HistoryPending:  histPending,
		HistoryPeers:    histPeers,
		NeedsUpdate:     svc.NeedsUpdate(g.ID),
		EmojiTag:        emojiTag,
		CannotRepair:    svc.CannotRepairHere(g.ID),
		OwnerUnverified: svc.OwnerUnverified(g.ID),
		OwnerConflict:   svc.OwnerConflict(g.ID),
		HeldLate:        svc.HeldLate(g.ID),
		LastActivity:    lastActivity,
		MyMutedUntil:    svc.MutedUntil(g.ID, svc.Fingerprint()),
	}
}

// GuildEmoji returns a guild's custom emoji with their pictures: what Guilds
// leaves out (see EmojiTag).
func (b *Bridge) GuildEmoji(guildID string) ([]EmojiView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	ee, err := svc.CustomEmoji(guildID)
	if err != nil {
		return nil, err
	}
	out := make([]EmojiView, 0, len(ee))
	for _, e := range ee {
		out = append(out, EmojiView{Name: e.Name, Image: e.Image})
	}
	return out, nil
}

// AddCustomEmoji uploads a guild custom emoji (:name: → image).
func (b *Bridge) AddCustomEmoji(guildID, name, dataURI string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.AddCustomEmoji(guildID, name, dataURI)
}

// RemoveCustomEmoji deletes a guild custom emoji.
func (b *Bridge) RemoveCustomEmoji(guildID, name string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RemoveCustomEmoji(guildID, name)
}

// GifView is one entry of a guild's GIF pack. It carries the attachment
// reference (blob id + key + subtype), not the image — the picker resolves the
// bytes through the same FetchAttachment path a message image uses, so a GIF is
// downloaded once and cached, however many people post it.
type GifView struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Tags    []string `json:"tags,omitempty"`
	Keys    string   `json:"keys"`
	Subtype string   `json:"subtype"`
	Width   int      `json:"w,omitempty"`
	Height  int      `json:"h,omitempty"`
}

// GuildGifs lists a guild's GIF pack (newest first). Searching it is a local
// filter over name and tags in the client — no query ever leaves the device,
// which is the entire reason this exists instead of a Tenor/Giphy picker.
func (b *Bridge) GuildGifs(guildID string) ([]GifView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	gifs, err := svc.GuildGifs(guildID)
	if err != nil {
		return nil, err
	}
	out := []GifView{}
	for _, g := range gifs {
		out = append(out, GifView{
			ID: g.ID, Name: g.Name, Tags: g.Tags, Keys: g.Keys,
			Subtype: g.Subtype, Width: g.Width, Height: g.Height,
		})
	}
	return out, nil
}

// AddGuildGif adds an image to the guild's pack (a guild-management action).
func (b *Bridge) AddGuildGif(guildID, name string, tags []string, dataURL string, w, h int) (GifView, error) {
	svc, err := b.service()
	if err != nil {
		return GifView{}, err
	}
	g, err := svc.AddGuildGif(guildID, name, tags, dataURL, w, h)
	if err != nil {
		return GifView{}, err
	}
	return GifView{
		ID: g.ID, Name: g.Name, Tags: g.Tags, Keys: g.Keys,
		Subtype: g.Subtype, Width: g.Width, Height: g.Height,
	}, nil
}

// RemoveGuildGif deletes an entry from the guild's pack.
func (b *Bridge) RemoveGuildGif(guildID, id string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RemoveGuildGif(guildID, id)
}

// SendGuildGif posts a pack GIF as an ordinary image attachment message.
func (b *Bridge) SendGuildGif(channelID, gifID, replyTo, text string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendGuildGif(channelID, gifID, replyTo, text)
	return err
}

// GifHitView is one search result. It carries opaque handles, never a URL:
// the frontend has nothing it could fetch directly even if it wanted to, which
// is what stops a member's browser ever connecting to Google. Both the preview
// and the full image are pulled with GifSearchMedia, through the rendezvous.
type GifHitView struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Preview string `json:"preview"`
	Full    string `json:"full"`
	Width   int    `json:"w,omitempty"`
	Height  int    `json:"h,omitempty"`
}

// GifSearchView is a page of search results or, far more interestingly, an
// explained absence of them. Status is one of ok | unavailable | rate_limited |
// expired | upstream | bad_request (the node's answers) or no_rendezvous |
// unreachable | off (what the client concluded on its own — "off" being the
// user's own switch in Privacy & safety, which is not a failure and gets its own
// wording). Detail is a sentence the picker shows verbatim — the whole point
// being that the tab never presents an empty grid without saying why.
type GifSearchView struct {
	Status  string       `json:"status"`
	Detail  string       `json:"detail,omitempty"`
	Source  string       `json:"source,omitempty"`
	Via     string       `json:"via,omitempty"`
	Results []GifHitView `json:"results"`
	Next    string       `json:"next,omitempty"`
}

func gifSearchView(r appsvc.GifSearchResult) GifSearchView {
	out := GifSearchView{
		Status: r.Status, Detail: r.Detail, Source: r.Source,
		Via: r.Via, Next: r.Next, Results: []GifHitView{},
	}
	for _, h := range r.Results {
		out.Results = append(out.Results, GifHitView{
			ID: h.ID, Title: h.Title, Preview: h.Preview, Full: h.Full,
			Width: h.Width, Height: h.Height,
		})
	}
	return out
}

// GifSearchStatus reports whether the Search tab can work, without running a
// search. The picker calls it on open so an unusable tab explains itself before
// the user types, instead of after.
func (b *Bridge) GifSearchStatus() (GifSearchView, error) {
	svc, err := b.service()
	if err != nil {
		return GifSearchView{}, err
	}
	return gifSearchView(svc.GifSearchAvailable(b.ctx)), nil
}

// SearchGifs runs one search through the user's own rendezvous. It returns no
// error for a failed search: every failure mode is a status the UI has to put
// into words, so they all ride in the view.
func (b *Bridge) SearchGifs(query, pos string) (GifSearchView, error) {
	svc, err := b.service()
	if err != nil {
		return GifSearchView{}, err
	}
	return gifSearchView(svc.SearchGifs(b.ctx, query, pos)), nil
}

// GifSearchMedia resolves a result handle to an inline data URL, fetched by the
// rendezvous. The frontend puts the returned string straight into an <img src>,
// so it issues no request of its own.
func (b *Bridge) GifSearchMedia(ref string, full bool) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.GifSearchMedia(b.ctx, ref, full)
}

// SendSearchedGif posts a searched GIF as an ordinary encrypted attachment.
func (b *Bridge) SendSearchedGif(channelID, ref, replyTo string, w, h int, text string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SendSearchedGif(b.ctx, channelID, ref, replyTo, w, h, text)
	return err
}

// SaveSearchedGif adds a searched GIF to the guild's own pack, so it stops
// needing the proxy at all.
func (b *Bridge) SaveSearchedGif(guildID, name string, tags []string, ref string, w, h int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	_, err = svc.SaveSearchedGif(b.ctx, guildID, name, tags, ref, w, h)
	return err
}

// MeetingView is what StartMeeting hands the UI: the room plus its invite.
type MeetingView struct {
	Guild GuildView `json:"guild"`
	Code  string    `json:"code"`
}

// StartMeeting creates a disposable meeting room and returns it with its
// shareable invite code.
func (b *Bridge) StartMeeting() (MeetingView, error) {
	svc, err := b.service()
	if err != nil {
		return MeetingView{}, err
	}
	g, code, err := svc.StartMeeting()
	if err != nil {
		return MeetingView{}, err
	}
	return MeetingView{Guild: guildView(svc, g), Code: code}, nil
}

// CreateGuestLink issues a browser-guest URL for a meeting (no install
// needed on the other end). lifetimeHours picks how long the link lives from
// the menu in app.meetingLifetimes (1h / 24h / 7d / 30d); 0 leaves the
// meeting's lifetime as it is, which is what a caller from before link
// lifetimes existed sends.
func (b *Bridge) CreateGuestLink(guildID string, lifetimeHours int) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.CreateGuestLink(guildID, lifetimeHours)
}

// MeetingExpiry is when a meeting and its guest link stop working (Unix
// milliseconds, 0 if the guild is not a meeting) — so the UI that hands out the
// link can say so instead of leaving the host guessing.
func (b *Bridge) MeetingExpiry(guildID string) (int64, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.MeetingExpiry(guildID), nil
}

// RevokeGuestLink kills an instant meeting's guest link and ends every guest
// visit in it at once; the next CreateGuestLink mints a new one.
func (b *Bridge) RevokeGuestLink(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RevokeGuestLink(guildID)
}

// RevokeEventGuestLink replaces an event room's guest link (hosting device
// only) and returns the event with the new link stamped on it.
func (b *Bridge) RevokeEventGuestLink(guildID, eventID string) (domain.Event, error) {
	svc, err := b.service()
	if err != nil {
		return domain.Event{}, err
	}
	return svc.RevokeEventGuestLink(guildID, eventID)
}

// SetGuestLinkHistory chooses whether guests see the last 30 messages on
// arrival (off by default).
func (b *Bridge) SetGuestLinkHistory(guildID string, on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetGuestLinkHistory(guildID, on)
}

// GuestLinkHistory reports SetGuestLinkHistory's choice.
func (b *Bridge) GuestLinkHistory(guildID string) (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, err
	}
	return svc.GuestLinkHistory(guildID)
}

// NotesDM returns (creating if needed) the user's personal self-DM.
func (b *Bridge) NotesDM() (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.NotesDM()
	if errors.Is(err, appsvc.ErrNotesArriving) {
		return GuildView{}, &CodedError{Code: CodeNotesArriving, Msg: err.Error()}
	}
	if err != nil {
		return GuildView{}, err
	}
	return guildView(svc, g), nil
}

// StartDM opens (creating if needed) a direct message with a member by
// fingerprint. Returns the DM conversation for the UI to navigate to.
func (b *Bridge) StartDM(fingerprint string) (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.StartDM(fingerprint)
	if err != nil {
		return GuildView{}, err
	}
	return guildView(svc, g), nil
}

// StartDMAfterLeave opens a fresh 1:1 with someone who left the old one.
func (b *Bridge) StartDMAfterLeave(fingerprint string) (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.StartDMAfterLeave(fingerprint)
	if err != nil {
		return GuildView{}, err
	}
	return guildView(svc, g), nil
}

// CreateGroupDM opens a group DM with the given (verified) contacts and returns
// the new conversation for the UI to navigate to.
func (b *Bridge) CreateGroupDM(fingerprints []string) (GuildView, error) {
	svc, err := b.service()
	if err != nil {
		return GuildView{}, err
	}
	g, err := svc.CreateGroupDM(fingerprints)
	if err != nil {
		return GuildView{}, err
	}
	return guildView(svc, g), nil
}

// SetRichPresence toggles now-playing rich presence (auto status).
func (b *Bridge) SetRichPresence(enabled bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetRichPresence(enabled)
}

// RichPresenceEnabled reports whether rich presence is on.
func (b *Bridge) RichPresenceEnabled() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, nil
	}
	return svc.RichPresenceEnabled(), nil
}

// MailboxRecordView is one classical mailbox envelope the post-quantum policy
// met: Held is a message require_pq kept out of the conversation (Text is
// its words), otherwise a message delivered from a device that had moved to
// hybrid envelopes, recorded so the owner can see it happened.
type MailboxRecordView struct {
	ID        int64  `json:"id"`
	At        int64  `json:"at"` // unix ms
	Account   string `json:"account"`
	ChannelID string `json:"channelId"`
	MessageID string `json:"messageId"`
	Reason    string `json:"reason"`
	Held      bool   `json:"held"`
	Text      string `json:"text,omitempty"`
}

// MailboxRecords lists the classical mailbox envelopes the policy met.
func (b *Bridge) MailboxRecords() ([]MailboxRecordView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	rs, err := svc.MailboxRefused()
	if err != nil {
		return nil, err
	}
	out := make([]MailboxRecordView, 0, len(rs))
	for _, r := range rs {
		v := MailboxRecordView{ID: r.ID, At: r.At.UnixMilli(), Account: r.Account, ChannelID: r.ChannelID,
			MessageID: r.MessageID, Reason: r.Reason, Held: !r.Delivered}
		if v.Held {
			var m domain.Message
			if json.Unmarshal(r.Plaintext, &m) == nil {
				v.Text = m.Content
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// ReleaseMailboxRecord delivers a held message into its conversation (or
// forgets a delivered record).
func (b *Bridge) ReleaseMailboxRecord(id int64) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ReleaseMailboxRefused(id)
}

// DiscardMailboxRecord forgets a record, and a held message with it.
func (b *Bridge) DiscardMailboxRecord(id int64) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DiscardMailboxRefused(id)
}

// SetMailboxRequirePQ turns require_pq on or off: on, classical mailbox
// envelopes are held for the owner instead of delivered.
func (b *Bridge) SetMailboxRequirePQ(on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetMailboxRequirePQ(on)
}

// MailboxRequirePQ reports require_pq.
func (b *Bridge) MailboxRequirePQ() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, nil
	}
	return svc.MailboxRequirePQ(), nil
}

// RenameDM sets (or, with an empty name, resets) a group DM's name.
func (b *Bridge) RenameDM(guildID, name string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RenameDM(guildID, name)
}

// SetDMIcon sets (or, with an empty data URI, clears) a group DM's photo.
func (b *Bridge) SetDMIcon(guildID, dataURI string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetDMIcon(guildID, dataURI)
}

// NewDMInvite creates a fresh DM and returns a shareable invite code (start a DM
// with someone you don't share a guild with).
func (b *Bridge) NewDMInvite() (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.NewDMInvite()
}

// senderBlocker is what the view filters need from the service, named as an
// interface so they can be tested without booting a node. Two questions, not
// one: a MESSAGE carries a raw sender credential (which may be a linked
// device's certificate), while a REACTION is recorded against the account
// fingerprint that left it, and neither key can answer the other's question.
type senderBlocker interface {
	SenderBlocked(sender []byte) bool
	IsBlocked(fingerprint string) bool
}

// withoutBlockedReactions strips a blocked account's reactions off a message
// somebody else wrote.
//
// Hiding their messages and leaving their reactions is not a smaller version of
// blocking, it is a hole in it: the emoji is theirs, the tally counts them, and
// the hover card names them — so the one row a blocked person is guaranteed to
// reach is the one you wrote yourself. An emoji whose only reactor was blocked
// disappears entirely rather than sitting there at zero.
//
// The map is rebuilt rather than edited because it comes straight off the
// stored message: mutating it would write the local block list into the shared
// record, which is precisely what blocking must never do.
func withoutBlockedReactions(svc senderBlocker, v MessageView) MessageView {
	if len(v.Reactions) == 0 {
		return v
	}
	var out map[string][]string
	for emoji, fprs := range v.Reactions {
		kept := fprs
		for i, f := range fprs {
			if !svc.IsBlocked(f) {
				continue
			}
			// First blocked reactor on this emoji: copy what we have kept so
			// far and finish the walk by hand. Nothing is allocated for the
			// overwhelmingly common case of no blocked reactor at all.
			kept = append([]string{}, fprs[:i]...)
			for _, g := range fprs[i+1:] {
				if !svc.IsBlocked(g) {
					kept = append(kept, g)
				}
			}
			break
		}
		if len(kept) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string][]string, len(v.Reactions))
		}
		out[emoji] = kept
	}
	v.Reactions = out
	return v
}

// visibleViews converts a run of stored messages into views, dropping the ones
// whose sender this device has blocked.
//
// The filter lives here, at the bridge, because this is the one boundary every
// front end crosses: the desktop window, the web build and the phone all reach
// the service through these methods, so a message hidden here is hidden in the
// feed, in search, in bookmarks and in the live push, without four separate
// filters that can drift apart. Doing it in SQL would be faster and wrong —
// the store is the shared, converging record, and blocking is a local viewing
// preference that must not be able to alter it.
func visibleViews(svc senderBlocker, msgs []domain.Message) []MessageView {
	out := make([]MessageView, 0, len(msgs))
	mirrors := mirrorViews(svc, msgs)
	for _, m := range msgs {
		if svc.SenderBlocked(m.Sender) {
			continue
		}
		v := withoutBlockedReactions(svc, messageView(m))
		v.Mirror = mirrors[m.ID]
		out = append(out, v)
	}
	return out
}

// mirrorResolver is the part of the service that decides which rows are drawn
// as mirrored from Discord.
type mirrorResolver interface {
	MirrorViews(msgs []domain.Message) map[string]*appsvc.MirrorView
}

func mirrorViews(svc any, msgs []domain.Message) map[string]*appsvc.MirrorView {
	if r, ok := svc.(mirrorResolver); ok {
		return r.MirrorViews(msgs)
	}
	return nil
}

func messageView(m domain.Message) MessageView {
	name := m.Name
	if m.Kind == "system" {
		// A system row is a member's notice under their own key, and its
		// Name is their own claim. Dropped so no view can show a notice as
		// "Concord": the page names it from the authenticated sender, or
		// from the guild for an event reminder (frontend lib/systemnote.js).
		name = ""
	}
	return MessageView{
		ID:         m.ID,
		ChannelID:  m.ChannelID,
		Sender:     identity.FingerprintOf(m.Sender),
		SenderName: name,
		Kind:       m.Kind,
		ReplyTo:    m.ReplyTo,
		// Cleaned on the way out, whoever sent it and whenever it was stored
		// (domain.CleanBody): a hostile or older peer does not run our send
		// path, and history stored before 0.69.36 holds what it was sent.
		Content:     domain.CleanBody(m.Content),
		Dir:         domain.ValidDir(m.Dir),
		Deleted:     m.Deleted,
		Expired:     m.Expired,
		Edited:      m.Edited,
		Pinned:      m.Pinned,
		Reactions:   m.Reactions,
		Unverified:  m.Unverified,
		Unprotected: m.Unprotected,
		Backfill:    m.Backfill,
		// Full nanosecond precision, fixed width. This string is ALSO the
		// scroll-up pagination cursor (MessagesBefore parses it back to
		// UnixNano and the store compares `sent < cursor` exactly): truncating
		// it to whole seconds silently dropped every message that was older
		// than the page boundary but inside its same wall-clock second — a
		// permanent hole at every 200-row page edge. Fixed width (not
		// .999999999) so the strings stay lexicographically ordered, which
		// the frontend's sent/readAnchor comparisons rely on.
		Sent: m.Sent.Format("2006-01-02T15:04:05.000000000Z07:00"),
	}
}

// ---- Unified dispatch (shared by the web shell and the mobile shim) ----
//
// Both the browser (/rpc) and the future mobile binding call the same method
// surface. Keeping the name→method mapping here — instead of in main_web.go —
// means one place to add a method for every transport. Explicit, not
// reflective, for clarity and safety.

// Dispatch routes a method name + JSON-encoded positional args to a bridge
// call. Used by the web shell's /rpc handler.
func (b *Bridge) Dispatch(method string, args []json.RawMessage) (any, error) {
	// The App Lock gate: while it is closed the page may only ask whether it
	// is. Only the phone's fingerprint call opens it (devslot.go).
	// A gate the phone is closing (HoldGate) refuses on entry without
	// waiting for mu: the core may be busy under it, and the page must stop
	// being answered now. Only the entry: the check after the call, and a
	// call's methods, take mu and read the session count for real.
	if b.held.Load() && !gateAlwaysAllows(method) && !gateCallMethod(method) {
		return nil, ErrAppLocked
	}
	shut, starts := b.gateShutsAt(method)
	if shut {
		return nil, ErrAppLocked
	}
	v, err := b.dispatch(method, args)
	// A gate that shut while the call ran because a session started behind
	// it (in the background) keeps what the call found.
	// A gate that shut on the same session (screen-off) does not undo a call
	// that already ran. Login's answer is only its notice, which the gate
	// does not guard.
	if method != "Login" {
		if shutNow, startsNow := b.gateShutsAt(method); shutNow && startsNow != starts {
			return nil, ErrAppLocked
		}
	}
	if err != nil && plumbingError(err) {
		// The page shows "Something went wrong on this device" for an
		// error like this one (frontend lib/errors.js looksRaw); the core's
		// log keeps what it was, so a report can be read back.
		log.Printf("bridge: %s failed: %q", method, plumbingHead(err))
	}
	return v, err
}

// plumbingError: an error that reads as a chain of package clauses ("app:
// encrypt: mls: …"), the shape the page never shows a person.
func plumbingError(err error) bool {
	return plumbingRe.MatchString(err.Error())
}

var plumbingRe = regexp.MustCompile(`^[a-z][a-z0-9_ ]*: [a-z][a-z0-9_ ]*: `)

// plumbingHead is the part of such an error that is safe in a log: the
// leading run of lowercase words and colons, cut at the first character
// outside it. A URL, a path, a quoted value or anything a peer put in the
// error (and its newlines) never reaches the file. "app: encrypt: mls:
// encrypt: sending message: cannot send application data while proposals
// are pending" survives whole.
func plumbingHead(err error) string {
	return plumbingHeadRe.FindString(err.Error())
}

var plumbingHeadRe = regexp.MustCompile(`^[a-z0-9_ :]+`)

// gateShutsAt reports whether the gate refuses method, with the count of
// sessions started so far. The gate is read under b.mu: a call that arrives
// while a session is starting waits for the start, and sees the gate as the
// start left it.
func (b *Bridge) gateShutsAt(method string) (bool, uint64) {
	// A gate being closed (HoldGate) counts as shut, read under mu with the
	// session count, so the count is real.
	b.mu.Lock()
	gated := b.gated.Load() || b.held.Load()
	starts := b.starts
	b.mu.Unlock()
	return gated && !b.gateAllows(method), starts
}

func (b *Bridge) dispatch(method string, args []json.RawMessage) (any, error) {
	switch method {
	case "AppLock":
		return b.AppLock()
	case "SetAppLock":
		return nil, b.SetAppLock(argBool(args, 0))
	case "GetBootstrap":
		return b.GetBootstrap()
	case "PageValues":
		return b.PageValues()
	case "WritePageValues":
		return nil, b.WritePageValues(argStrMap(args, 0), argStrs(args, 1), argStr(args, 2))
	case "SentOnce":
		return b.SentOnce(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "ClaimSends":
		return b.ClaimSends(argStr(args, 0), argStrs(args, 1), argStrs(args, 2), argBool(args, 3))
	case "PageKey":
		return b.PageKey()
	case "HoldLinkCode":
		b.HoldLinkCode(argStr(args, 0))
		return nil, nil
	case "TakeLinkCode":
		return b.TakeLinkCode(), nil
	case "TakeJoinCode":
		return b.TakeJoinCode(), nil
	case "SetBootstrap":
		return nil, b.SetBootstrap(argStr(args, 0))
	case "SetBootstrapLive":
		return nil, b.SetBootstrapLive(argStr(args, 0))
	case "GetPublicDHT":
		return b.GetPublicDHT()
	case "SetPublicDHT":
		return nil, b.SetPublicDHT(argBool(args, 0))
	case "GetUnlisted":
		return b.GetUnlisted()
	case "GuildPostQuantum":
		return b.GuildPostQuantum(argStr(args, 0))
	case "SetUnlisted":
		return nil, b.SetUnlisted(argBool(args, 0))
	case "GetMediaRelay":
		return b.GetMediaRelay()
	case "SetMediaRelay":
		return nil, b.SetMediaRelay(argBool(args, 0))
	case "GetListenPort":
		return b.GetListenPort()
	case "SetListenPort":
		return nil, b.SetListenPort(argInt(args, 0))
	case "Session":
		return b.Session(), nil
	case "AppVersion":
		return b.AppVersion(), nil
	case "BootID":
		return b.BootID(), nil
	case "SetGames":
		var games []appsvc.Game
		if len(args) > 0 {
			_ = json.Unmarshal(args[0], &games)
		}
		return nil, b.SetGames(games)
	case "UserMemes":
		return b.UserMemes()
	case "UserMemeImage":
		return b.UserMemeImage(argStr(args, 0))
	case "ImportMemes":
		var files []memepack.Upload
		if len(args) > 0 {
			if err := json.Unmarshal(args[0], &files); err != nil {
				return nil, err
			}
		}
		return b.ImportMemes(files)
	case "RemoveUserMemes":
		return nil, b.RemoveUserMemes()
	case "SearchGames":
		return b.SearchGames(argStr(args, 0))
	case "NetworkStatus":
		return b.NetworkStatus(), nil
	case "MediaSupport":
		return b.MediaSupport(), nil
	case "ReachabilityStatus":
		return b.ReachabilityStatus(), nil
	case "Nudge":
		return nil, b.Nudge()
	case "SetForeground":
		return nil, b.SetForeground(argBool(args, 0))
	case "SetClientVisible":
		return nil, b.SetClientVisible(argStr(args, 0), argBool(args, 1))
	case "SetMetered":
		return nil, b.SetMetered(argBool(args, 0))
	case "OffGrid":
		return b.OffGrid()
	case "SetLinkEnabled":
		return nil, b.SetLinkEnabled(argStr(args, 0), argBool(args, 1))
	case "ExportLink":
		return b.ExportLink(argStr(args, 0))
	case "ImportLinkPack":
		return b.ImportLinkPack(argStr(args, 0))
	case "RegisterPush":
		return nil, b.RegisterPush(argStr(args, 0), argStr(args, 1))
	case "LinkOffer":
		return b.LinkOffer()
	case "CancelLinkOffer":
		return nil, b.CancelLinkOffer()
	case "LinkStatus":
		return b.LinkStatus()
	case "ConfirmLink":
		return nil, b.ConfirmLink(argStr(args, 0), argBool(args, 1))
	case "LinkWaiting":
		return b.LinkWaiting()
	case "RedeemLinkCode":
		return b.RedeemLinkCode(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "Logout":
		return nil, b.Logout()
	case "HasIdentity":
		return b.HasIdentity()
	case "StrandedData":
		return b.StrandedData()
	case "ResetIdentity":
		return nil, b.ResetIdentity(argStr(args, 0), argStr(args, 1))
	case "BeginStartOver":
		return b.BeginStartOver()
	case "BeginWipe":
		return b.BeginWipe()
	case "ConfirmWipe":
		return nil, b.ConfirmWipe(argStr(args, 0), argStr(args, 1))
	case "RevealMnemonic":
		return b.RevealMnemonicWith(argStr(args, 0))
	case "ChangePassphrase":
		return nil, b.ChangePassphrase(argStr(args, 0), argStr(args, 1))
	case "SessionState":
		return b.SessionState(), nil
	case "LockedAccount":
		return b.LockedAccount()
	case "GetRendezvousSource":
		return b.GetRendezvousSource()
	case "GetRestoreRendezvous":
		return b.GetRestoreRendezvous()
	case "SetRendezvousInput":
		return b.SetRendezvousInput(argStr(args, 0))
	case "SetProvisionalName":
		return nil, b.SetProvisionalName(argStr(args, 0))
	case "CheckRecoveryPhrase":
		return b.CheckRecoveryPhrase(argStr(args, 0))
	case "RestoreFromMnemonic":
		return nil, b.RestoreFromMnemonic(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "RestoreOverExisting":
		return nil, b.RestoreOverExisting(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "Login":
		// The result is a notice for the user after a successful unlock, ""
		// for none (see takeUnlockNotice).
		if err := b.Login(argStr(args, 0)); err != nil {
			return nil, err
		}
		return b.takeUnlockNotice(), nil
	case "Identity":
		return b.Identity()
	case "Guilds":
		return b.Guilds()
	case "GuildsLean":
		return b.guildsView(true)
	case "MarkRead":
		v, err := b.MarkRead(argStr(args, 0), argInt64(args, 1))
		if b.Gated() {
			// From the tray behind the gate: it runs, and answers nothing.
			return nil, err
		}
		return v, err
	case "HideMessage":
		return nil, b.HideMessage(argStr(args, 0), argStr(args, 1))
	case "HiddenMessages":
		return b.HiddenMessages(argStr(args, 0))
	case "UnhideMessage":
		return nil, b.UnhideMessage(argStr(args, 0), argStr(args, 1))
	case "MarkReadLatest":
		var ids []string
		if len(args) > 0 {
			_ = json.Unmarshal(args[0], &ids)
		}
		return b.MarkReadLatest(ids)
	case "ReadState":
		return b.ReadState()
	case "ChatPrefs":
		return b.ChatPrefs()
	case "SetChatPinned":
		return nil, b.SetChatPinned(argStr(args, 0), argBool(args, 1))
	case "SetChatArchived":
		return nil, b.SetChatArchived(argStr(args, 0), argBool(args, 1))
	case "SetGuildArchived":
		return nil, b.SetGuildArchived(argStr(args, 0), argBool(args, 1))
	case "SetChatPinOrder":
		var ids []string
		if len(args) > 0 {
			_ = json.Unmarshal(args[0], &ids)
		}
		return nil, b.SetChatPinOrder(ids)
	case "CreateGuild":
		return b.CreateGuild(argStr(args, 0))
	case "CreateGuestLink":
		return b.CreateGuestLink(argStr(args, 0), argInt(args, 1))
	case "RevokeGuestLink":
		return nil, b.RevokeGuestLink(argStr(args, 0))
	case "RevokeEventGuestLink":
		return b.RevokeEventGuestLink(argStr(args, 0), argStr(args, 1))
	case "SetGuestLinkHistory":
		return nil, b.SetGuestLinkHistory(argStr(args, 0), argBool(args, 1))
	case "GuestLinkHistory":
		return b.GuestLinkHistory(argStr(args, 0))
	case "MeetingExpiry":
		return b.MeetingExpiry(argStr(args, 0))
	case "StartMeeting":
		return b.StartMeeting()
	case "NotesDM":
		return b.NotesDM()
	case "NewDMInvite":
		return b.NewDMInvite()
	case "CreateGroupDM":
		return b.CreateGroupDM(argStrs(args, 0))
	case "RenameDM":
		return nil, b.RenameDM(argStr(args, 0), argStr(args, 1))
	case "SetDMIcon":
		return nil, b.SetDMIcon(argStr(args, 0), argStr(args, 1))
	case "SetRichPresence":
		return nil, b.SetRichPresence(argBool(args, 0))
	case "RichPresenceEnabled":
		return b.RichPresenceEnabled()
	case "MailboxRecords":
		return b.MailboxRecords()
	case "ReleaseMailboxRecord":
		return nil, b.ReleaseMailboxRecord(argInt64(args, 0))
	case "DiscardMailboxRecord":
		return nil, b.DiscardMailboxRecord(argInt64(args, 0))
	case "SetMailboxRequirePQ":
		return nil, b.SetMailboxRequirePQ(argBool(args, 0))
	case "MailboxRequirePQ":
		return b.MailboxRequirePQ()
	case "StartDM":
		return b.StartDM(argStr(args, 0))
	case "StartDMAfterLeave":
		// The "Message <name>" of a DM they left: a fresh conversation rather
		// than the old one. Not offered to bots (see Service.StartDMAfterLeave).
		return b.StartDMAfterLeave(argStr(args, 0))
	case "InviteCode":
		return b.InviteCode(argStr(args, 0))
	case "InviteLink":
		return b.InviteLink(argStr(args, 0))
	case "JoinViaInvite":
		return b.JoinViaInvite(argStr(args, 0))
	case "Messages":
		return b.Messages(argStr(args, 0))
	case "MessagesBefore":
		return b.MessagesBefore(argStr(args, 0), argStr(args, 1), int(argInt64(args, 2)))
	case "UnreadCounts":
		var since map[string]string
		if len(args) > 0 {
			_ = json.Unmarshal(args[0], &since)
		}
		return b.UnreadCounts(since)
	case "UnreadMessages":
		var since map[string]string
		if len(args) > 0 {
			_ = json.Unmarshal(args[0], &since)
		}
		return b.UnreadMessages(since)
	case "SendMessage":
		return nil, b.SendMessageOnce(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4))
	case "SendCallNotice":
		return nil, b.SendCallNotice(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "NoteCall":
		return nil, b.NoteCall(argStr(args, 0), argStr(args, 1))
	case "ScheduleSend":
		return b.ScheduleSend(argStr(args, 0), argStr(args, 1), argStr(args, 2), argInt64(args, 3))
	case "CancelScheduledSend":
		return nil, b.CancelScheduledSend(argStr(args, 0))
	case "ScheduledSends":
		return b.ScheduledSends()
	case "SendAttachment":
		return b.SendAttachment(argStr(args, 0), argStr(args, 1), argInt(args, 2), argInt(args, 3), argStr(args, 4),
			argBool(args, 5), argStr(args, 6), argStr(args, 7), argStr(args, 8), argStr(args, 9), argStr(args, 10))
	case "SendVideo":
		return nil, b.SendVideo(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5),
			argStr(args, 6), argStr(args, 7), argInt(args, 8), argInt(args, 9), argInt64(args, 10), argStr(args, 11))
	case "SendOriginalAttachment":
		return b.SendOriginalAttachment(argStr(args, 0), argStr(args, 1), argInt(args, 2), argInt(args, 3), argStr(args, 4),
			argBool(args, 5), argStr(args, 6), argStr(args, 7), argStr(args, 8), argStr(args, 9), argStr(args, 10))
	case "EditAttachment":
		return b.EditAttachment(argStr(args, 0), argStr(args, 1), argStr(args, 2), argInt(args, 3), argInt(args, 4))
	case "FetchAttachment":
		return b.FetchAttachment(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "MediaPage":
		return b.MediaPage(argStr(args, 0), argInt(args, 1), argStr(args, 2), argInt(args, 3))
	case "EnsureMedia":
		return b.EnsureMedia(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "MediaNewer":
		return b.MediaNewer(argStr(args, 0), argInt(args, 1), argStr(args, 2), argInt(args, 3))
	case "MediaFind":
		return b.MediaFind(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "MediaCounts":
		return b.MediaCounts(argStr(args, 0))
	case "RecentMedia":
		return b.RecentMedia(argInt(args, 0))
	case "SendFile":
		return nil, b.SendFile(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5), argStr(args, 6))
	case "SendFileAsIs":
		return nil, b.SendFileAsIs(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5), argStr(args, 6))
	case "BeginFileIngest":
		return b.BeginFileIngest(argInt64(args, 0), argStr(args, 1), argStr(args, 2))
	case "BeginSharedFileIngest":
		return b.BeginSharedFileIngest(argInt64(args, 0), argStr(args, 1), argStr(args, 2))
	case "SharedIngestRoom":
		return b.SharedIngestRoom()
	case "ResumeLargeFile":
		return nil, b.ResumeLargeFile(argStr(args, 0), argStr(args, 1))
	case "SendStagedFile":
		return nil, b.SendStagedFile(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5), argStr(args, 6))
	case "DiscardStagedFile":
		return nil, b.DiscardStagedFile(argStr(args, 0))
	case "PrepareAttachment":
		var item appsvc.AttachmentItem
		if len(args) > 0 {
			if err := json.Unmarshal(args[0], &item); err != nil {
				return nil, fmt.Errorf("PrepareAttachment: %w", err)
			}
		}
		return b.PrepareAttachment(item)
	case "DiscardPreparedAttachment":
		return nil, b.DiscardPreparedAttachment(argStr(args, 0))
	case "SendAlbum":
		var parts []appsvc.AlbumPart
		if len(args) > 1 {
			if err := json.Unmarshal(args[1], &parts); err != nil {
				return nil, fmt.Errorf("SendAlbum: %w", err)
			}
		}
		return b.SendAlbum(argStr(args, 0), parts, argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5))
	case "FileReadTicket":
		return b.FileReadTicket(argStr(args, 0), argStr(args, 1))
	case "DownloadLargeFile":
		return nil, b.DownloadLargeFile(argStr(args, 0), argStr(args, 1))
	case "LargeFileStatus":
		return b.LargeFileStatus(argStr(args, 0))
	case "LargeFileCeiling":
		return b.LargeFileCeiling()
	case "LargeFileLimit":
		return b.LargeFileLimit()
	case "LargeFileLimits":
		return b.LargeFileLimits()
	case "SetLargeFileCeiling":
		return nil, b.SetLargeFileCeiling(argInt64(args, 0))
	case "PauseLargeFile":
		return nil, b.PauseLargeFile(argStr(args, 0))
	case "RemoveLargeFile":
		return nil, b.RemoveLargeFile(argStr(args, 0))
	case "LargeTransfers":
		return b.LargeTransfers()
	case "CanSaveLargeFile":
		return b.CanSaveLargeFile(), nil
	case "SaveLargeFile":
		return b.SaveLargeFile(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "ConnectionMetered":
		return b.ConnectionMetered()
	case "SendFileWithoutText":
		return nil, b.SendFileWithoutText(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5), argStr(args, 6))
	case "SendVoiceClip":
		return nil, b.SendVoiceClip(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "CheckFile":
		return nil, b.CheckFile(argStr(args, 0))
	case "FileGoesAsIs":
		return b.FileGoesAsIs(argStr(args, 0))
	case "SetChatTimer":
		return nil, b.SetChatTimer(argStr(args, 0), int64(argInt(args, 1)))
	case "SweepUnstampedAttachments":
		return b.SweepUnstampedAttachments(argBool(args, 0))
	case "FetchFile":
		return b.FetchFile(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "LinkCard":
		return b.LinkCard(argStr(args, 0), argBool(args, 1))
	case "UpdateState":
		return b.UpdateState(), nil
	case "ApplyUpdate":
		return nil, b.ApplyUpdate()
	case "CancelUpdate":
		return nil, b.CancelUpdate()
	case "CanSelfUpdate":
		return b.CanSelfUpdate(), nil
	case "UpdateChannel":
		return b.UpdateChannel(), nil
	case "SetUpdateChannel":
		return nil, b.SetUpdateChannel(argStr(args, 0))
	case "CheckBackToStable":
		return b.CheckBackToStable()
	case "BackToStable":
		return nil, b.BackToStable()
	case "RestartApp":
		return nil, b.RestartApp()
	case "CheckForUpdate":
		return b.CheckForUpdate()
	case "CheckPeerUpdate":
		return b.CheckPeerUpdate()
	case "ApplyPeerUpdate":
		return nil, b.ApplyPeerUpdate()
	case "Members":
		return b.Members(argStr(args, 0))
	case "RemoveMember":
		return nil, b.RemoveMember(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "ReadmitMember":
		return nil, b.ReadmitMember(argStr(args, 0), argStr(args, 1))
	case "RemovedMembers":
		return b.RemovedMembers(argStr(args, 0))
	case "ResolveSync":
		return nil, b.ResolveSync(argStr(args, 0))
	case "RemoveSeatDevice":
		return nil, b.RemoveSeatDevice(argStr(args, 0), argInt(args, 1), argStr(args, 2))
	case "DismissSeatNotices":
		return nil, b.DismissSeatNotices(argStr(args, 0))
	case "SetNickname":
		return nil, b.SetNickname(argStr(args, 0), argStr(args, 1))
	case "CallIceServers":
		return b.CallIceServers()
	case "CallRelayFor":
		return b.CallRelayFor(argStr(args, 0), argStr(args, 1))
	case "LogCallEvent":
		return nil, b.LogCallEvent(argStr(args, 0), argAnyMap(args, 1))
	case "GetCallLog":
		return b.GetCallLog()
	case "SetCallLog":
		return nil, b.SetCallLog(argBool(args, 0))
	case "ClearCallLog":
		return nil, b.ClearCallLog()
	case "MessageVersions":
		return b.MessageVersions(argStr(args, 0), argStr(args, 1))
	case "PanelCreate":
		return b.PanelCreate(argStr(args, 0), argStr(args, 1))
	case "PanelConfigure":
		return nil, b.PanelConfigure(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "PanelAddItem":
		return b.PanelAddItem(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "PanelUpdateItem":
		return nil, b.PanelUpdateItem(argStr(args, 0), argStr(args, 1), argInt(args, 2), argStr(args, 3))
	case "PanelPush":
		return nil, b.PanelPush(argStr(args, 0), argStr(args, 1), argInt(args, 2), argStr(args, 3), argStr(args, 4))
	case "PanelRemoveItem":
		return nil, b.PanelRemoveItem(argStr(args, 0), argStr(args, 1), argStr(args, 2), argInt(args, 3))
	case "Panel":
		return b.Panel(argStr(args, 0), argStr(args, 1))
	case "ChannelPanels":
		return b.ChannelPanels(argStr(args, 0))
	case "DashboardPanels":
		return b.DashboardPanels(argStr(args, 0))
	case "PanelItemVersions":
		return b.PanelItemVersions(argStr(args, 0), argStr(args, 1), argStr(args, 2), argInt(args, 3))
	case "RevealDeleted":
		return b.RevealDeleted(argStr(args, 0), argStr(args, 1))
	case "PurgeMessages":
		return b.PurgeMessages(argStr(args, 0), argInt(args, 1))
	case "AddMember":
		return nil, b.AddMember(argStr(args, 0), argStr(args, 1))
	case "SetMemberNickname":
		return nil, b.SetMemberNickname(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "Roles":
		return b.Roles(argStr(args, 0))
	case "UpsertRole":
		return b.UpsertRole(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argInt(args, 4), argInt(args, 5))
	case "DeleteRole":
		return nil, b.DeleteRole(argStr(args, 0), argStr(args, 1))
	case "AssignRole":
		return nil, b.AssignRole(argStr(args, 0), argStr(args, 1), argStr(args, 2), argBool(args, 3))
	case "TransferOwnership":
		return nil, b.TransferOwnership(argStr(args, 0), argStr(args, 1))
	case "SetHeir":
		return nil, b.SetHeir(argStr(args, 0), argStr(args, 1))
	case "ClearHeir":
		return nil, b.ClearHeir(argStr(args, 0))
	case "ClaimOwnership":
		return nil, b.ClaimOwnership(argStr(args, 0))
	case "BanMember":
		return nil, b.BanMember(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "UnbanMember":
		return nil, b.UnbanMember(argStr(args, 0), argStr(args, 1))
	case "ExportMarkdown":
		return b.ExportMarkdown(argStr(args, 0), argStr(args, 1))
	case "ExportArchive":
		return b.ExportArchive(argStr(args, 0), argBool(args, 1))
	case "ImportArchive":
		return b.ImportArchive(argStr(args, 0), argStr(args, 1))
	case "AttachChronicle":
		return nil, b.AttachChronicle(argStr(args, 0), argStr(args, 1), argStrMap(args, 2))
	case "ChronicleInfo":
		return b.ChronicleInfo(argStr(args, 0))
	case "ChronicleMessages":
		return b.ChronicleMessages(argStr(args, 0), argStr(args, 1), argInt64(args, 2), argInt(args, 3), argBool(args, 4))
	case "ChronicleMessagesAfter":
		return b.ChronicleMessagesAfter(argStr(args, 0), argStr(args, 1), argInt64(args, 2), argInt(args, 3), argBool(args, 4))
	case "SearchChronicle":
		return b.SearchChronicle(argStr(args, 0), argStr(args, 1))
	case "ChronicleFetchPages":
		return b.ChronicleFetchPages(argStr(args, 0), argInt(args, 1))
	case "ChroniclePins":
		return b.ChroniclePins(argStr(args, 0), argStr(args, 1))
	case "SetChroniclePinned":
		return nil, b.SetChroniclePinned(argStr(args, 0), argBool(args, 1))
	case "ImportPicker":
		return b.ImportPicker(), nil
	case "ChooseImportPath":
		return b.ChooseImportPath(argBool(args, 0), argStr(args, 1))
	case "BrowseDir":
		return b.BrowseDir(argStr(args, 0), argBool(args, 1))
	case "SearchChronicleFrom":
		return b.SearchChronicleFrom(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "ChronicleAuthors":
		return b.ChronicleAuthors(argStr(args, 0), argStr(args, 1), argInt(args, 2))
	case "ChronicleLinks":
		return b.ChronicleLinks(argStr(args, 0))
	case "ChronicleAuthorStats":
		return b.ChronicleAuthorStats(argStr(args, 0))
	case "ChronicleLinkClaim":
		return b.ChronicleLinkClaim(argStr(args, 0), argStr(args, 1), argInt(args, 2), argStr(args, 3))
	case "ChronicleLinkMine":
		return b.ChronicleLinkMine(argStr(args, 0))
	case "PersonalInvites":
		return b.PersonalInvites()
	case "PersonalInviteAccept":
		return nil, b.PersonalInviteAccept(argStr(args, 0), argStr(args, 1))
	case "PersonalInviteDecline":
		return nil, b.PersonalInviteDecline(argStr(args, 0), argStr(args, 1))
	case "PersonalInviteDismiss":
		return nil, b.PersonalInviteDismiss(argStr(args, 0), argStr(args, 1))
	case "ChronicleLinkWithdraw":
		return nil, b.ChronicleLinkWithdraw(argStr(args, 0), argStr(args, 1))
	case "NameClash":
		return b.NameClash(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "ProfileNameClash":
		return b.ProfileNameClash(argStr(args, 0))
	case "MirrorAuthors":
		return b.MirrorAuthors(argStr(args, 0))
	case "MirrorAuthorsApply":
		return b.MirrorAuthorsApply(argStr(args, 0))
	case "MirrorRehome":
		return b.MirrorRehome(argStr(args, 0), argBool(args, 1))
	case "ChronicleLinkAttachPictures":
		return b.ChronicleLinkAttachPictures(argStr(args, 0))
	case "ChronicleLinkLookPreview":
		return b.ChronicleLinkLookPreview(argStr(args, 0), argInt(args, 1))
	case "PastPictures":
		return b.PastPictures()
	case "UsePastPicture":
		return nil, b.UsePastPicture(argStr(args, 0))
	case "ForgetPastPicture":
		return nil, b.ForgetPastPicture(argStr(args, 0))
	case "ChronicleLinkQueue":
		return b.ChronicleLinkQueue(argStr(args, 0))
	case "ChronicleLinkConfirm":
		return nil, b.ChronicleLinkConfirm(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5))
	case "ChronicleLinkDecline":
		return nil, b.ChronicleLinkDecline(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "ChronicleLinkRemove":
		return nil, b.ChronicleLinkRemove(argStr(args, 0), argInt(args, 1))
	case "ChroniclePeople":
		return b.ChroniclePeople(argStr(args, 0))
	case "ChronicleClosedNames":
		return b.ChronicleClosedNames(argStr(args, 0))
	case "InvitesMintFor":
		return b.InvitesMintFor(argStr(args, 0), argInts(args, 1))
	case "ChronicleMyOffers":
		return b.ChronicleMyOffers(argStr(args, 0))
	case "ChronicleOfferAccept":
		return b.ChronicleOfferAccept(argStr(args, 0), argStr(args, 1))
	case "ChronicleOfferDecline":
		return nil, b.ChronicleOfferDecline(argStr(args, 0), argStr(args, 1))
	case "ChronicleOwnerOffers":
		return b.ChronicleOwnerOffers(argStr(args, 0))
	case "ChronicleOfferGive":
		return b.ChronicleOfferGive(argStr(args, 0), argInt(args, 1), argStr(args, 2))
	case "ChronicleOfferInvite":
		return b.ChronicleOfferInvite(argStr(args, 0), argInt(args, 1))
	case "ChronicleOfferTakeBack":
		return nil, b.ChronicleOfferTakeBack(argStr(args, 0), argInt(args, 1))
	case "ChronicleOfferMove":
		return nil, b.ChronicleOfferMove(argStr(args, 0), argInt(args, 1), argStr(args, 2))
	case "ChronicleOfferRestore":
		return nil, b.ChronicleOfferRestore(argStr(args, 0), argInt(args, 1))
	case "InvitesWhyNot":
		return b.InvitesWhyNot(argStr(args, 0), argInt(args, 1))
	case "InvitesMintAll":
		return b.InvitesMintAll(argStr(args, 0))
	case "InvitesNewLink":
		return b.InvitesNewLink(argStr(args, 0), argInt(args, 1), argBool(args, 2))
	case "InvitesRevoke":
		return b.InvitesRevoke(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "InvitesConfirmCode":
		return nil, b.InvitesConfirmCode(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "ChroniclePortraits":
		return b.ChroniclePortraits(argStr(args, 0), argInts(args, 1))
	case "ChronicleNameHistory":
		return b.ChronicleNameHistory(argStr(args, 0), argInt(args, 1))
	case "ChronicleRegisterCheck":
		return b.ChronicleRegisterCheck(argStr(args, 0))
	case "ChronicleCustodyHold":
		return nil, b.ChronicleCustodyHold(argStr(args, 0), argInts(args, 1))
	case "ChronicleCustodyRelease":
		return nil, b.ChronicleCustodyRelease(argStr(args, 0), argInts(args, 1))
	case "ChronicleCustodyMode":
		return nil, b.ChronicleCustodyMode(argStr(args, 0), argStr(args, 1))
	case "ChronicleLinkPick":
		return nil, b.ChronicleLinkPick(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5))
	case "ChronicleLinkCheckedBatch":
		return b.ChronicleLinkCheckedBatch(argStr(args, 0))
	case "ChronicleLinkSettle":
		return nil, b.ChronicleLinkSettle(argStr(args, 0))
	case "ChronicleLinkReconsent":
		return nil, b.ChronicleLinkReconsent(argStr(args, 0), argInt(args, 1))
	case "ChronicleLocateExport":
		return b.ChronicleLocateExport(argStr(args, 0), argStr(args, 1))
	case "ChronicleLocatedExport":
		return b.ChronicleLocatedExport(argStr(args, 0))
	case "ChronicleExportAdopt":
		return nil, b.ChronicleExportAdopt(argStr(args, 0))
	case "CanChooseFolder":
		return b.CanChooseFolder(), nil
	case "ChooseFolder":
		return b.ChooseFolder(argStr(args, 0))
	case "ScanChatExport":
		return b.ScanChatExport(argStr(args, 0))
	case "EstimateChatImport":
		return b.EstimateChatImport(argStr(args, 0), argImportPolicy(args, 1))
	case "ImportChatExport":
		return b.ImportChatExport(argStr(args, 0), argStr(args, 1), argImportPolicy(args, 2))
	case "ChronicleImportStatus":
		return b.ChronicleImportStatus(argStr(args, 0))
	case "GuildDoor":
		return b.GuildDoor(argStr(args, 0))
	case "SetGuildDoor":
		return nil, b.SetGuildDoor(argStr(args, 0), argStr(args, 1))
	case "DoorTakeAdmitFromRoles":
		return nil, b.DoorTakeAdmitFromRoles(argStr(args, 0))
	case "DoorOriginalGone":
		return nil, b.DoorOriginalGone()
	case "SetRetention":
		return nil, b.SetRetention(argStr(args, 0), argStr(args, 1), argInt(args, 2))
	case "GuildRetention":
		return b.GuildRetention(argStr(args, 0))
	case "SetSlowMode":
		return nil, b.SetSlowMode(argStr(args, 0), argStr(args, 1), argInt(args, 2))
	case "ChannelAccess":
		return b.ChannelAccess(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "ChannelMembers":
		return b.ChannelMembers(argStr(args, 0), argStr(args, 1))
	case "SetChannelAccess":
		return nil, b.SetChannelAccess(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "MarkBot":
		return nil, b.MarkBot(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "BotAccess":
		return b.BotAccess(argStr(args, 0))
	case "SetBotAccess":
		return nil, b.SetBotAccess(argStr(args, 0), argStr(args, 1), argInt64(args, 2), argBool(args, 3))
	case "BotInviteCode":
		return b.BotInviteCode(argStr(args, 0))
	case "AgentInvite":
		return b.AgentInvite()
	case "CancelAgentInvite":
		return nil, b.CancelAgentInvite(argStr(args, 0))
	case "AgentPending":
		return b.AgentPending(argStr(args, 0))
	case "ApproveAgent":
		return nil, b.ApproveAgent(argStr(args, 0), argStr(args, 1))
	case "Agents":
		return b.Agents()
	case "AgentJoin":
		return nil, b.AgentJoin(argStr(args, 0), argStr(args, 1))
	case "SetAgentChannel":
		return nil, b.SetAgentChannel(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "RevokeAgent":
		return nil, b.RevokeAgent(argStr(args, 0))
	case "ConfirmHeld":
		return b.ConfirmHeld(argStr(args, 0), argStr(args, 1))
	case "DiscardHeld":
		return nil, b.DiscardHeld(argStr(args, 0), argStr(args, 1))
	case "ResolveOwnerConflict":
		return nil, b.ResolveOwnerConflict(argStr(args, 0))
	case "MuteMember":
		return nil, b.MuteMember(argStr(args, 0), argStr(args, 1), argInt(args, 2), argStr(args, 3))
	case "UnmuteMember":
		return nil, b.UnmuteMember(argStr(args, 0), argStr(args, 1))
	case "Bans":
		return b.Bans(argStr(args, 0))
	case "GovernanceLog":
		return b.GovernanceLog(argStr(args, 0), argInt(args, 1), argInt(args, 2))
	case "Inbox":
		return b.Inbox(argStrs(args, 0), argInt64(args, 1), argInt(args, 2), argBool(args, 3))
	case "MarkInboxRead":
		return nil, b.MarkInboxRead(argInt64(args, 0))
	case "Contacts":
		return b.Contacts()
	case "JoinVoice":
		// The client id rides at the end. A caller built before it existed
		// passes one argument and owns nothing, which is the old behaviour.
		// take, after it, moves a call another page of this node holds.
		return nil, b.JoinVoiceFor(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "VoiceRosters":
		return b.VoiceRosters(), nil
	case "VoiceHeldElsewhere":
		return b.VoiceHeldElsewhere(argStr(args, 0)), nil
	case "VoiceSeats":
		return b.VoiceSeatsNow(), nil
	case "VoiceBeat":
		// The page's count of media connections rides second; a caller that
		// leaves it out says nothing about them.
		links := -1
		if len(args) > 1 {
			links = argInt(args, 1)
		}
		return b.VoiceBeat(argStr(args, 0), links), nil
	case "TakeCall":
		return nil, b.TakeCall(argStr(args, 0))
	case "LeaveVoice":
		// The page's client id, third, keeps a page that no longer holds the
		// call from taking the node out of it.
		return nil, b.LeaveVoiceFrom(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "SignalCall":
		return nil, b.SignalCall(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "PeekVoice":
		return nil, b.PeekVoice(argStr(args, 0), argStr(args, 1))
	case "UnpeekVoice":
		return nil, b.UnpeekVoice(argStr(args, 0), argStr(args, 1))
	case "SetVoicePeekState":
		return nil, b.SetVoicePeekState(argStr(args, 0), argStr(args, 1), argStrs(args, 2))
	case "RelaySignal":
		return nil, b.RelaySignal(argStr(args, 0), argStr(args, 1))
	case "SendTyping":
		return nil, b.SendTyping(argStr(args, 0))
	case "StopTyping":
		return nil, b.StopTyping(argStr(args, 0))
	case "SetProfile":
		// birthday rides at the END of the positional list. A caller built
		// before it existed stops at style (12 args) — for it the field is
		// ABSENT, not cleared, so carry the stored value through instead of
		// letting argStr's "" erase it. Same lesson as the games wipe: silence
		// on the wire must never read as deletion. Clearing is still possible;
		// a new-arity caller passes it explicitly as "".
		birthday := argStr(args, 12)
		if len(args) <= 12 {
			if svc, err := b.service(); err == nil {
				birthday = svc.SelfProfile().Birthday
			}
		}
		return nil, b.SetProfile(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4), argStr(args, 5), argStr(args, 6), argStr(args, 7), argStr(args, 8), argStr(args, 9), argStr(args, 10), argStr(args, 11), birthday)
	case "VerifyFingerprint":
		return nil, b.VerifyFingerprint(argStr(args, 0))
	case "PinMessage":
		return nil, b.PinMessage(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "BookmarkMessage":
		return nil, b.BookmarkMessage(argStr(args, 0), argStr(args, 1))
	case "UnbookmarkMessage":
		return nil, b.UnbookmarkMessage(argStr(args, 0))
	case "SavedMessages":
		return b.SavedMessages()
	case "SavedMessageIDs":
		return b.SavedMessageIDs()
	case "SearchMessages":
		return b.SearchMessages(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "CreateChannel":
		return b.CreateChannel(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "SetChannelLinks":
		return nil, b.SetChannelLinks(argStr(args, 0), argStr(args, 1), argStrs(args, 2))
	case "CreateThread":
		return b.CreateThread(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStrs(args, 4))
	case "ForumBoard":
		return b.ForumBoard(argStr(args, 0), argStr(args, 1))
	case "SetForumTags":
		return b.SetForumTags(argStr(args, 0), argStr(args, 1), argForumTags(args, 2))
	case "SetPostTags":
		return nil, b.SetPostTags(argStr(args, 0), argStr(args, 1), argStrs(args, 2))
	case "SetPostPinned":
		return nil, b.SetPostPinned(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "SetPostSolved":
		return nil, b.SetPostSolved(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "SetPostLocked":
		return nil, b.SetPostLocked(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "SetForumBanner":
		return nil, b.SetForumBanner(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "CreateEvent":
		return b.CreateEvent(argStr(args, 0), argStr(args, 1), argStr(args, 2), argInt64(args, 3), argInt64(args, 4), argStr(args, 5), argStr(args, 6), argStr(args, 7), argInt64(args, 8))
	case "UpdateEvent":
		return b.UpdateEvent(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argInt64(args, 4), argInt64(args, 5), argStr(args, 6), argStr(args, 7), argStr(args, 8), argInt64(args, 9))
	case "DeleteEvent":
		return nil, b.DeleteEvent(argStr(args, 0), argStr(args, 1))
	case "Events":
		return b.Events(argStr(args, 0))
	case "PostStory":
		return nil, b.PostStory(argStrs(args, 0), argStr(args, 1), argStr(args, 2))
	case "GuildStories":
		return b.GuildStories(argStr(args, 0))
	case "DeleteStory":
		return nil, b.DeleteStory(argStr(args, 0))
	case "MarkStorySeen":
		return nil, b.MarkStorySeen(argStr(args, 0))
	case "RSVPEvent":
		return nil, b.RSVPEvent(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "EventICS":
		return b.EventICS(argStr(args, 0), argStr(args, 1))
	case "EventsICS":
		return b.EventsICS(argStr(args, 0))
	case "OpenEventGuests":
		return b.OpenEventGuests(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "RevokeEventGuests":
		return b.RevokeEventGuests(argStr(args, 0), argStr(args, 1))
	case "JoinEventRoom":
		return b.JoinEventRoom(argStr(args, 0), argStr(args, 1))
	case "BookingSettings":
		return b.BookingSettings()
	case "SetBookingConfig":
		return b.SetBookingConfig(argBookingConfig(args, 0))
	case "CancelBooking":
		return nil, b.CancelBooking(argStr(args, 0))
	case "CreateCategory":
		return b.CreateCategory(argStr(args, 0), argStr(args, 1))
	case "RenameCategory":
		return nil, b.RenameCategory(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "DeleteChannel":
		return nil, b.DeleteChannel(argStr(args, 0), argStr(args, 1))
	case "DeleteCategory":
		return nil, b.DeleteCategory(argStr(args, 0), argStr(args, 1))
	case "SetGuildProfile":
		return nil, b.SetGuildProfile(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4))
	case "AddCustomEmoji":
		return nil, b.AddCustomEmoji(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "RemoveCustomEmoji":
		return nil, b.RemoveCustomEmoji(argStr(args, 0), argStr(args, 1))
	case "GuildGifs":
		return b.GuildGifs(argStr(args, 0))
	case "AddGuildGif":
		return b.AddGuildGif(argStr(args, 0), argStr(args, 1), argStrs(args, 2), argStr(args, 3), argInt(args, 4), argInt(args, 5))
	case "RemoveGuildGif":
		return nil, b.RemoveGuildGif(argStr(args, 0), argStr(args, 1))
	case "SendGuildGif":
		return nil, b.SendGuildGif(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "GifSearchStatus":
		return b.GifSearchStatus()
	case "SearchGifs":
		return b.SearchGifs(argStr(args, 0), argStr(args, 1))
	case "GifSearchMedia":
		return b.GifSearchMedia(argStr(args, 0), argBool(args, 1))
	case "SendSearchedGif":
		return nil, b.SendSearchedGif(argStr(args, 0), argStr(args, 1), argStr(args, 2), argInt(args, 3), argInt(args, 4), argStr(args, 5))
	case "SaveSearchedGif":
		return nil, b.SaveSearchedGif(argStr(args, 0), argStr(args, 1), argStrs(args, 2), argStr(args, 3), argInt(args, 4), argInt(args, 5))
	case "RenameChannel":
		return nil, b.RenameChannel(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "SetChannelMeta":
		return nil, b.SetChannelMeta(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argInt(args, 4), argStr(args, 5))
	case "SetChannelView":
		return nil, b.SetChannelView(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	case "RenameGuild":
		return nil, b.RenameGuild(argStr(args, 0), argStr(args, 1))
	case "LeaveGuild":
		return nil, b.LeaveGuild(argStr(args, 0))
	case "DeleteMessage":
		return nil, b.DeleteMessage(argStr(args, 0), argStr(args, 1))
	case "ExpireMessage":
		return nil, b.ExpireMessage(argStr(args, 0), argStr(args, 1))
	case "CancelPendingMember":
		return nil, b.CancelPendingMember(argStr(args, 0), argStr(args, 1))
	case "EmptyTrash":
		return b.EmptyTrash(argStr(args, 0))
	case "BlockUser":
		return nil, b.BlockUser(argStr(args, 0))
	case "UnblockUser":
		return nil, b.UnblockUser(argStr(args, 0))
	case "BlockedUsers":
		return b.BlockedUsers()
	case "MessageRequests":
		return b.MessageRequests()
	case "ContactLinks":
		return b.ContactLinks()
	case "MintContactLink":
		return b.MintContactLink(argBool(args, 0), argStr(args, 1))
	case "RevokeContactLink":
		return nil, b.RevokeContactLink(argStr(args, 0))
	case "RenameContactLink":
		return nil, b.RenameContactLink(argStr(args, 0), argStr(args, 1))
	case "ContactRequests":
		return b.ContactRequests()
	case "AcceptContactRequest":
		return nil, b.AcceptContactRequest(argStr(args, 0))
	case "DeclineContactRequest":
		return nil, b.DeclineContactRequest(argStr(args, 0), argBool(args, 1))
	case "PreviewContactLink":
		return b.PreviewContactLink(argStr(args, 0))
	case "SendContactRequest":
		return b.SendContactRequest(argStr(args, 0), argStr(args, 1))
	case "ContactAliases":
		return b.ContactAliases()
	case "SetContactAlias":
		return nil, b.SetContactAlias(argStr(args, 0), argStr(args, 1))
	case "TakeContactCode":
		return b.TakeContactCode(), nil
	case "AcceptMessageRequest":
		return b.AcceptMessageRequest(argStr(args, 0))
	case "DeclineMessageRequest":
		return nil, b.DeclineMessageRequest(argStr(args, 0), argBool(args, 1))
	case "Receipts":
		return b.Receipts(argStr(args, 0))
	case "ReadReceiptsEnabled":
		return b.ReadReceiptsEnabled()
	case "SetReadReceiptsEnabled":
		return nil, b.SetReadReceiptsEnabled(argBool(args, 0))
	case "TypingEnabled":
		return b.TypingEnabled()
	case "SetTypingEnabled":
		return nil, b.SetTypingEnabled(argBool(args, 0))
	case "GameSearchEnabled":
		return b.GameSearchEnabled()
	case "SetGameSearchEnabled":
		return nil, b.SetGameSearchEnabled(argBool(args, 0))
	case "GifSearchEnabled":
		return b.GifSearchEnabled()
	case "SetGifSearchEnabled":
		return nil, b.SetGifSearchEnabled(argBool(args, 0))
	case "GuildInsights":
		return b.GuildInsights(argStr(args, 0))
	case "GuildStats":
		return b.GuildStats(argStr(args, 0))
	case "GuildEmoji":
		return b.GuildEmoji(argStr(args, 0))
	case "PropsTally":
		return b.PropsTally(argStr(args, 0))
	case "NetworkStats":
		return b.NetworkStats()
	case "HistoryDiagnostics":
		return b.HistoryDiagnostics()
	case "LinkDiagnostics":
		return b.LinkDiagnostics(argInt(args, 0))
	case "LinkedDevices":
		return b.LinkedDevices()
	case "ContactDevices":
		return b.ContactDevices(argStr(args, 0))
	case "UnlinkDevice":
		return b.UnlinkDevice(argStr(args, 0))
	case "EditMessage":
		return nil, b.EditMessage(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3), argStr(args, 4))
	case "ToggleReaction":
		return nil, b.ToggleReaction(argStr(args, 0), argStr(args, 1), argStr(args, 2), argStr(args, 3))
	case "BridgePolicy":
		return b.BridgePolicy(argStr(args, 0), argStr(args, 1))
	case "SetBridgePolicy":
		return b.SetBridgePolicy(argStr(args, 0), argStr(args, 1))
	case "BridgeStatus":
		return b.BridgeStatus(argStr(args, 0))
	case "SetBridgeState":
		return b.SetBridgeState(argStr(args, 0), argStr(args, 1))
	case "EndBridgeMirror":
		return b.EndBridgeMirror(argStr(args, 0))
	case "MoveRecord":
		return b.MoveRecord(argStr(args, 0))
	case "ArchiveCursors":
		return b.ArchiveCursors(argStr(args, 0))
	case "SetBridgeAuto":
		return b.SetBridgeAuto(argStr(args, 0), argStr(args, 1))
	case "AdoptBridgeRoom":
		return b.AdoptBridgeRoom(argStr(args, 0), argStr(args, 1), argBool(args, 2))
	case "RecheckBridgeRoom":
		return b.RecheckBridgeRoom(argStr(args, 0), argStr(args, 1), argInt(args, 2))
	case "DiscordHostStatus":
		return b.DiscordHostStatus(argStr(args, 0))
	case "DiscordHostBegin":
		return b.DiscordHostBegin(argStr(args, 0))
	case "DiscordHostCheck":
		return b.DiscordHostCheck(argStr(args, 0), argStr(args, 1))
	case "DiscordHostServers":
		return b.DiscordHostServers(argStr(args, 0))
	case "DiscordHostRooms":
		return b.DiscordHostRooms(argStr(args, 0), argStr(args, 1))
	case "DiscordHostKeep":
		return b.DiscordHostKeep(argStr(args, 0))
	case "DiscordHostConnect":
		return b.DiscordHostConnect(argStr(args, 0), argStr(args, 1))
	case "DiscordConnectLine":
		return b.DiscordConnectLine(argStr(args, 0), argStr(args, 1))
	case "DiscordConnectRemote":
		return b.DiscordConnectRemote(argStr(args, 0), argStr(args, 1), argStr(args, 2))
	default:
		if e2eDispatch != nil {
			if v, ok, err := e2eDispatch(b, method, args); ok {
				return v, err
			}
		}
		return nil, fmt.Errorf("unknown method %q", method)
	}
}

// DispatchJSON is the string-in/string-out form for gomobile (whose bindings
// only support a restricted type set). argsJSON is a JSON array of positional
// args; the result is a JSON object {result?, error?}. Never returns a Go
// error (mobile reads the error from the JSON), so the binding stays simple.
func (b *Bridge) DispatchJSON(method, argsJSON string) string {
	var args []json.RawMessage
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return `{"error":"bad args json"}`
		}
	}
	result, err := b.Dispatch(method, args)
	out := map[string]any{}
	if err != nil {
		out["error"] = err.Error()
	} else if result != nil {
		out["result"] = result
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func argStr(args []json.RawMessage, i int) string {
	if i >= len(args) {
		return ""
	}
	var s string
	_ = json.Unmarshal(args[i], &s)
	return s
}

// argStrMap decodes a string->string argument — the archive-page bundle, keyed
// by content address and base64-encoded because the envelope is JSON.
// argAnyMap is a JSON object argument, numbers as float64; nil if absent or
// not an object.
func argAnyMap(args []json.RawMessage, i int) map[string]any {
	if i >= len(args) {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(args[i], &m) != nil {
		return nil
	}
	return m
}

func argStrMap(args []json.RawMessage, i int) map[string]string {
	if i >= len(args) {
		return nil
	}
	var m map[string]string
	_ = json.Unmarshal(args[i], &m)
	return m
}

// argImportPolicy decodes a chat-import policy. A missing or unreadable
// argument becomes the ZERO policy, which imports text only — the same
// fail-quiet direction every other helper here takes, and the safe one for this
// argument in particular: a policy that arrived garbled must under-import, never
// seal forty gigabytes of video nobody asked for.
func argImportPolicy(args []json.RawMessage, i int) chronimport.Policy {
	if i >= len(args) {
		return chronimport.Policy{}
	}
	var p chronimport.Policy
	_ = json.Unmarshal(args[i], &p)
	return p
}

func argStrs(args []json.RawMessage, i int) []string {
	if i >= len(args) {
		return nil
	}
	var s []string
	_ = json.Unmarshal(args[i], &s)
	return s
}

// argForumTags decodes a forum tag palette. A malformed entry decodes to its
// zero value and is then refused by SetForumTags' validation, so a bad argument
// produces an error the user can read rather than a silently empty palette.
func argBookingConfig(args []json.RawMessage, i int) appsvc.BookingConfigInput {
	if i >= len(args) {
		return appsvc.BookingConfigInput{}
	}
	var c appsvc.BookingConfigInput
	_ = json.Unmarshal(args[i], &c)
	return c
}

func argForumTags(args []json.RawMessage, i int) []domain.ForumTag {
	if i >= len(args) {
		return nil
	}
	var t []domain.ForumTag
	_ = json.Unmarshal(args[i], &t)
	return t
}

func argInts(args []json.RawMessage, i int) []int {
	if i >= len(args) {
		return nil
	}
	var n []int
	_ = json.Unmarshal(args[i], &n)
	return n
}

func argInt(args []json.RawMessage, i int) int {
	if i >= len(args) {
		return 0
	}
	var n int
	_ = json.Unmarshal(args[i], &n)
	return n
}

func argInt64(args []json.RawMessage, i int) int64 {
	if i >= len(args) {
		return 0
	}
	var n int64
	_ = json.Unmarshal(args[i], &n)
	return n
}

func argBool(args []json.RawMessage, i int) bool {
	if i >= len(args) {
		return false
	}
	var b bool
	_ = json.Unmarshal(args[i], &b)
	return b
}
