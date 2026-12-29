// Package mirror is the bridge runner (docs/DISCORD-BRIDGE.md 4 and 10): the
// part of a bridge that is the same for every network. An Adapter turns one
// network into a stream of neutral events; the runner decides what to do
// with each, sends it into Concord with a derived id, and remembers how far
// it got. It runs only in the bridge process (concord --bridge).
package mirror

import (
	"context"
	"io"
	"time"
)

// RoomID is a remote room (a Discord channel id).
type RoomID string

// Cursor is a position in a room, opaque to the runner and ordered by the
// adapter's Compare. For Discord it is a message id.
type Cursor string

// Kind is what an Event is.
type Kind int

const (
	// KindMessage is a new remote message.
	KindMessage Kind = iota + 1
	// KindEdit replaces a message's text and card.
	KindEdit
	// KindDelete removes a message.
	KindDelete
	// KindReact: a message's reactions changed. What they are now is read
	// with State, at most once a message every few seconds (3.4).
	KindReact
	// KindPins: a room's pins changed; Pinned says which they are now.
	KindPins
	// KindThread: a thread of a room was made or found. Room is the thread,
	// Parent the room it is under.
	KindThread
)

// Author is a remote author, as the adapter saw them.
type Author struct {
	ID   string // remote user id; the runner turns it into a persona id
	Name string // display name, unsanitised
	Bot  bool
	// Picture is where the author's picture is, on the network's file
	// hosts: fetched with Fetch and redrawn into the persona (3.2). Empty
	// for none.
	Picture string
}

// Event is one remote change, in neutral terms. Text is already in
// Concord's markdown with the network's own references resolved to text; it
// is not yet sanitised, which the runner does.
type Event struct {
	Kind   Kind
	Room   RoomID
	ID     string // the remote message id
	Author Author
	Text   string
	// Card is what the message shows under its text that its author did
	// not type: a bot's card, a link's preview, a sticker's name. Treated as
	// Text is, but kept apart from it: a page's owner chooses what its
	// preview says, so it must never count as the author's words, which can
	// carry a link code (Person).
	Card    string
	Sent    time.Time // when the message was posted
	Edited  time.Time // KindMessage and KindEdit: the edit this text is; zero for none
	ReplyTo string    // the remote id of the message this one answers, in the same room
	// Files are the message's attachments, at most maxFiles of them kept
	// by the runner.
	Files []MediaRef
	// Skip: a message of a kind that is not carried (a join notice, a
	// pin notice, the bridge's own): the cursor moves past it, nothing is
	// sent.
	Skip bool
	// Parent is the room a thread is under; "" for a room's own events.
	Parent RoomID
	// HasState: Counts and Pinned are what the message shows now (a
	// message as History lists it).
	HasState bool
	Counts   map[string]int
	Pinned   bool
	// Person: the network says a person wrote this, as a new message: on
	// Discord no webhook, no bot, no system author, a default message or a
	// reply. Only such a message can carry a link code the bridge checks
	// (DISCORD-BRIDGE 15.5).
	Person bool
	// Stand is the word shown for a message with no text and no file the
	// mirror carries ("embed", "sticker"): what it was, in place of a body.
	Stand string
}

// MsgState is a remote message's state that is not its text: the count of
// each reaction, the bridge's own left out, and whether it is pinned.
type MsgState struct {
	Counts map[string]int
	Pinned bool
}

// Thread is a remote thread or forum post.
type Thread struct {
	ID     RoomID
	Parent RoomID
	Name   string
	Tags   []string // the names of the forum tags it carries
}

// MediaRef names one remote file. The runner reads Name and Size (the
// size the remote announces, which is not trusted); the rest is the
// adapter's.
type MediaRef struct {
	ID   string // stable per file within its message
	Name string // as the remote names it, unsanitised
	Size int64  // announced
	URL  string // the adapter's; the runner never fetches it itself
}

// MediaInfo is what Fetch learned.
type MediaInfo struct {
	Size int64 // bytes written
}

// Caps says what a network can carry (10).
type Caps struct {
	History, Edits, Deletes, Reactions, Threads, Pins bool
	PerSenderName, PerSenderPicture                   bool
	MaxText                                           int
	MaxFile                                           int64
}

// Problem is a code from the fixed list of 9.5 (app.bridgeNeeds); the
// interface maps each to words. Never free text.
type Problem string

// Room is one remote room as Describe reports it.
type Room struct {
	ID   RoomID
	Name string
	// Kind is what a room of this kind becomes here: "text", "announcement"
	// or "forum"; "" for a kind that is not carried (voice, a category).
	Kind string
	// Private: not everyone on the remote can read it (7.3). Never
	// mirrored without the owner's word.
	Private bool
	// Tags are a forum's tag names.
	Tags []string
}

// Space is the remote space: what Describe reports.
type Space struct {
	ID    string
	Name  string
	Rooms []Room
}

// Heard is an adapter that can say when its live connection last heard from
// the network. The runner calls the mirror live only while it has, and
// starts the stream again when it has gone silent.
type Heard interface {
	LastHeard() time.Time
}

// An Adapter is one remote network. Implementations own the wire protocol,
// the credentials and the remote's rate limits. They hold no Concord key and
// never see a Concord message. Files (Fetch) join the interface with S4;
// sending (Sender) with two-way.
type Adapter interface {
	Network() string
	Caps() Caps
	// Check reports what is wrong with the credentials and permissions.
	Check(ctx context.Context) ([]Problem, error)
	// Describe lists the space.
	Describe(ctx context.Context) (Space, error)
	// History returns message events after a cursor, oldest first, at most
	// max. done is true when there is nothing more.
	History(ctx context.Context, room RoomID, after Cursor, max int) (evs []Event, next Cursor, done bool, err error)
	// Stream delivers live events until ctx ends. It reconnects by itself
	// and calls gap when it may have missed something, so the runner
	// catches up through History. sink and gap must not block, and do not.
	Stream(ctx context.Context, sink func(Event), gap func()) error
	// Fetch writes one file to w, stopping at max bytes (ErrTooLarge), with
	// the network's own file client: no credential, the network's file hosts
	// only (6.2).
	Fetch(ctx context.Context, ref MediaRef, w io.Writer, max int64) (MediaInfo, error)
	// Latest is the cursor of a room's newest message: where a mirror that
	// wants only what is new starts (4.4, third case).
	Latest(ctx context.Context, room RoomID) (Cursor, error)
	// Compare orders two cursors: <0, 0 or >0. "" is before everything.
	Compare(a, b Cursor) int
	// CursorAt is a cursor before every message written at or after t and
	// after every one written before it: where a room mirrored from a
	// moment starts, and where a re-check of the last days begins (4.5).
	CursorAt(t time.Time) Cursor
	// Profile is the account the adapter acts as, as the network shows it:
	// what the bridge's own profile here is made from (15.8).
	Profile(ctx context.Context) (Profile, error)
	// MessageAuthor asks for one message and reports who wrote it. ok is
	// false when the network answers that it does not exist or may not be
	// read; an error is anything else (DISCORD-BRIDGE 15.2).
	MessageAuthor(ctx context.Context, room RoomID, id string) (a Author, ok bool, err error)
	// Gone asks for one message and reports true only when the network
	// answers that it does not exist. Any other answer, an error included,
	// is not proof of a delete (review 25, G1).
	Gone(ctx context.Context, room RoomID, id string) (bool, error)
	// State reads one message's reactions and pin (3.4).
	State(ctx context.Context, room RoomID, id string) (MsgState, error)
	// Pinned lists the ids of a room's pinned messages.
	Pinned(ctx context.Context, room RoomID) ([]string, error)
	// Thread reads one thread.
	Thread(ctx context.Context, id RoomID) (Thread, error)
	// Threads lists the threads under a room that are open, or were closed
	// at or after since.
	Threads(ctx context.Context, room RoomID, since time.Time) ([]Thread, error)
}

// Profile is the bridge's account on the network: its name, where its
// picture is on the network's file hosts ("" for none), and its about text.
type Profile struct {
	Name    string
	Picture string
	About   string
}
