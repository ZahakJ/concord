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
	// KindEdit replaces a message's text.
	KindEdit
	// KindDelete removes a message.
	KindDelete
)

// Author is a remote author, as the adapter saw them.
type Author struct {
	ID   string // remote user id; the runner turns it into a persona id
	Name string // display name, unsanitised
	Bot  bool
}

// Event is one remote change, in neutral terms. Text is already in
// Concord's markdown with the network's own references resolved to text; it
// is not yet sanitised, which the runner does.
type Event struct {
	Kind    Kind
	Room    RoomID
	ID      string // the remote message id
	Author  Author
	Text    string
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
}

// Space is the remote space: what Describe reports.
type Space struct {
	ID    string
	Name  string
	Rooms []Room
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
	// Gone asks for one message and reports true only when the network
	// answers that it does not exist. Any other answer, an error included,
	// is not proof of a delete (review 25, G1).
	Gone(ctx context.Context, room RoomID, id string) (bool, error)
}
