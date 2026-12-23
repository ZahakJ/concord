package pages

import (
	"errors"
	"time"
)

// The checks a reader makes on what a door and its room give it, beyond the
// signatures and seals the parsers check (review finding 5). They are a pure
// rule, so they live here and not in each caller.

var (
	// ErrStale is a door or room past its expiry, or older than one the
	// reader has already accepted.
	ErrStale = errors.New("pages: that page is stale")
	// ErrPage is a page whose parts do not fit together.
	ErrPage = errors.New("pages: page refused")
	// ErrFork is a door of the same epoch as the last one accepted but with
	// another removed head: two owner devices made different removed sets for
	// one epoch (SOCIAL §3.6, "Forks"). The reader keeps what it shows, reads
	// the other branch if it likes, and waits for the owner's heal at e + 1.
	ErrFork = errors.New("pages: the owner's devices have forked this epoch")
	// ErrNoRow is a door with no row for the reader's pair key: the reader is
	// shut out of this epoch, or it is not this owner's door.
	ErrNoRow = errors.New("pages: the door has no row for this key")
)

// MinClock is the earliest clock AssemblePage takes: 2026-01-01 00:00:00 UTC,
// before the format existed, in unix seconds. A clock below it is zero, unset,
// or dead and counting from 1970, and would turn off every expiry check.
const MinClock = 1767225600

// Seen is what a reader keeps about the last page it accepted from one door:
// enough to refuse a rollback and to see a fork.
type Seen struct {
	DoorVersion uint64
	Epoch       uint32
	THead       [THashSize]byte
	RoomVersion uint64
}

// PageInput is one ring's page as a reader has fetched it: raw, so that
// AssemblePage does every opening and check itself and cannot be handed
// content that was opened under another key.
type PageInput struct {
	Ring    Ring
	Door    *Door               // from ParseDoor, for the slot the reader expects
	P       [KeySize]byte       // the reader's pair key with the owner
	Room    []byte              // the room head fetched from the slot the door's row names
	Objects map[[32]byte][]byte // older chunk objects fetched, by name
	Now     time.Time
	Last    *Seen // the last page accepted from this door, or nil for none
}

// Page is what a reader shows: the card (card ring) or the posts (page ring),
// newest chunk first, with expired posts dropped.
type Page struct {
	Card  *Card
	Items []Item
	Seen  Seen // keep this, and pass it as Last next time
}

// AssemblePage opens a door with the reader's pair key, parses and opens the
// room the row names, opens each older chunk the room lists against its name,
// checks that they make one page, and returns it. It refuses:
//   - a Now before MinClock (ErrPage): a zero, unset or reset clock would
//     turn off every expiry check;
//   - a door or room past its expiry;
//   - a door with no row for P (ErrNoRow);
//   - a door of the epoch last accepted with another removed head (ErrFork),
//     before any version is compared, because the two branches are different
//     rooms and their versions mean nothing to each other;
//   - a door version below the last accepted, an epoch below the last
//     accepted, or, in the same epoch, a room version below the last;
//   - a room that is not signed by the slot the row names, does not open
//     under the row's ring secret, or is of another epoch than the door;
//   - an older chunk that is missing, not the object its name hashes, or does
//     not open under the ring secret and this room's key, or a name listed
//     twice;
//   - posts in the card ring, a card in the page ring, or a card outside the
//     first chunk;
//   - more than MaxPosts posts across all chunks, or one id twice.
//
// Seen is only meaningful when AssemblePage succeeds; on any error the caller
// keeps its old one.
func AssemblePage(in PageInput) (*Page, error) {
	// A clock before the format existed would turn off every expiry check
	// below, so it is refused, not taken as "no clock": time.Time{} (review
	// N3), time.Unix(0, 0), and a dead or reset clock that reads 1970 plus
	// its uptime (review N123 finding 3, round 2 finding 2).
	if !in.Ring.valid() || in.Door == nil || in.Now.Unix() < MinClock {
		return nil, ErrPage
	}
	now := in.Now.Unix()
	if now > int64(in.Door.Expiry) {
		return nil, ErrStale
	}
	if l := in.Last; l != nil && in.Door.Epoch == l.Epoch && in.Door.THead != l.THead {
		return nil, ErrFork
	}
	if l := in.Last; l != nil && (in.Door.Version < l.DoorVersion || in.Door.Epoch < l.Epoch) {
		return nil, ErrStale
	}
	entry, ok := in.Door.Open(in.P)
	if !ok {
		return nil, ErrNoRow
	}
	room, err := ParseRoom(in.Room, entry.Room)
	if err != nil {
		return nil, ErrPage
	}
	if now > int64(room.Expiry) {
		return nil, ErrStale
	}
	if room.Epoch != in.Door.Epoch {
		return nil, ErrPage
	}
	seen := Seen{DoorVersion: in.Door.Version, Epoch: in.Door.Epoch, THead: in.Door.THead, RoomVersion: room.Version}
	if l := in.Last; l != nil && seen.Epoch == l.Epoch && seen.RoomVersion < l.RoomVersion {
		return nil, ErrStale
	}
	body, err := room.Open(entry.S)
	if err != nil {
		return nil, ErrPage
	}
	older := make([]Chunk, 0, len(body.Older))
	names := make(map[[32]byte]bool, len(body.Older))
	for _, n := range body.Older {
		obj, have := in.Objects[n]
		if names[n] || !have {
			return nil, ErrPage
		}
		names[n] = true
		c, err := OpenChunk(entry.S, room.WPub, obj, n)
		if err != nil {
			return nil, ErrPage
		}
		older = append(older, c)
	}

	p := &Page{Seen: seen}
	ids := map[string]bool{}
	for i, c := range append([]Chunk{body.First}, older...) {
		if c.Card != nil && (in.Ring != RingCard || i > 0) {
			return nil, ErrPage
		}
		if len(c.Items) > 0 && in.Ring != RingPage {
			return nil, ErrPage
		}
		for _, it := range c.Items {
			if ids[it.ID] || len(ids) >= MaxPosts {
				return nil, ErrPage
			}
			ids[it.ID] = true
			if it.Exp != 0 && it.Exp <= now {
				continue
			}
			p.Items = append(p.Items, it)
		}
	}
	p.Card = body.First.Card
	return p, nil
}
