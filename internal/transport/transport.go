// Package transport carries a guild's messages over links that are not the
// internet. Version one has one such link, a file a person carries on a USB
// stick; the layer is shaped so a radio can be added behind a build tag
// without touching what is here. The design and its critique are the
// "Off-grid links" entry in docs/IDEAS.md.
//
// What a link carries is the MLS ciphertext gossipsub would have carried,
// sealed a second time. MLS frames name their group and epoch in the clear,
// and commits are public messages that list who joins, so the raw frames are
// not fit to leave on a stick or to broadcast. Every bundle is therefore
// sealed again under a key exported from the group's current MLS epoch, with
// its header as associated data (seal.go). Only a member at that epoch can
// recognise a bundle as its guild's, open it, or forge one; the inner MLS
// layer still decides whether the message inside is genuine.
//
// The pieces:
//
//   - Transport (this file) is one physical link, described by its Caps.
//   - seal.go is the wire format: the sealed bundle, its day and tag, and the
//     fragments a bundle is cut into when a link's frames are smaller.
//   - Keyring (keyring.go) holds the exported keys of the last few epochs of
//     every guild this device carries.
//   - Manager (manager.go) owns the links, the outboxes, the deduplication set
//     (seen.go) and the hand-off to the app, which decides whether MLS accepts
//     what arrived.
//
// Scope is deliberately narrow: channel messages and commits of guilds. Direct
// conversations, attachments, Welcomes and joins do not travel here, and a
// device never carries a bundle for a guild it is not in.
package transport

import (
	"context"
	"time"
)

// Mode says how a link moves frames.
type Mode string

const (
	// Live links send as soon as they are handed a frame.
	Live Mode = "live"
	// Manual links hold frames in an outbox until the person acts: saves the
	// file, shows the codes. Nothing on a manual link leaves behind the
	// user's back.
	Manual Mode = "manual"
)

// Caps is what a link can do, as plainly as the settings page shows it.
type Caps struct {
	// MTU is the largest frame Send accepts, in bytes. Bundles larger than
	// this are fragmented (seal.go).
	MTU int `json:"mtu"`
	// Bitrate is the sustained useful throughput in bits per second, after
	// framing and duty cycle. Zero for a link a person carries.
	Bitrate int `json:"bitrate"`
	// Mode is Live or Manual.
	Mode Mode `json:"mode"`
	// Range is a human description of reach.
	Range string `json:"range"`
}

// State is a link's availability, independent of whether the user turned it
// on.
type State string

const (
	Available  State = "available"   // hardware present and usable
	NoHardware State = "no-hardware" // nothing to talk to
	Failed     State = "error"       // present but misbehaving; Detail says how
)

// Status is a point-in-time availability report.
type Status struct {
	State  State  `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Deliver hands a frame that arrived on a link to the Manager.
type Deliver func(frame []byte)

// Transport is one physical link.
//
// Implementations must be safe for concurrent use. Start is only called once
// the user has enabled the link: a transport must not power a radio,
// advertise, or open a device before that.
type Transport interface {
	// Name is a short, stable identifier, such as "file".
	Name() string
	// Label is what the settings page calls it.
	Label() string
	Caps() Caps
	// Probe reports availability without starting or transmitting anything.
	Probe() Status
	// Start begins receiving; every arriving frame goes to deliver. It
	// returns once the link is up; reception continues until ctx ends or
	// Stop.
	Start(ctx context.Context, deliver Deliver) error
	Stop() error
	// Send transmits one frame of at most Caps().MTU bytes. A Manual link is
	// never asked to.
	Send(ctx context.Context, frame []byte) error
}

// liveAirtime is the longest a Live link may spend on one bundle before the
// Manager leaves it off that link: a minute-long burst for a chat line starves
// everyone else on the channel.
const liveAirtime = 60 * time.Second
