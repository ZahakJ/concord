package concord

import (
	"github.com/ZahakJ/concord/internal/bridge"
)

// Direct messages for one outside reader (Jayb), through Concord's own
// DmService (DM-SLICE §2, §6). The rows, the lease, the limits and the
// picture transcoder live in the core (internal/bridge/dmclient.go); Java
// only carries what these return. Every call that fails returns an error
// whose message is exactly one refusal reason of DmKeys v1: "off",
// "signed_out", "locked", "limit", "too_long", "warn", "not_found", "kind",
// "client", "chip" or "error". Java passes e.getMessage() through as
// "refused".
//
// None of these is an RPC method: the page cannot reach them, and none of
// them opens or closes the App Lock gate.

// DmSink receives the DM slice's events in process. Every argument is an id
// or a flag; no words travel here.
type DmSink interface {
	// Changed: a dm or group conversation gained, changed or lost a message,
	// or its ticks changed. rev rises with every call. fresh: a new incoming
	// message from someone else, not blocked (Java decides alert through
	// NotifyPolicy).
	Changed(conv string, rev int64, fresh bool)
	// Typing: a peer started (on) or stopped typing in conv.
	Typing(conv string, on bool)
	// SessionStarted: "login" (passphrase, create, restore, link), "device"
	// (the page's fingerprint unlock) or "dm" (DmGrant).
	SessionStarted(via string)
	// SessionEnded: "logout" (Bridge.Logout), "close", "unlinked" or "wipe".
	SessionEnded(why string)
}

// DmPicture is a re-encoded picture: a baseline JPEG with no metadata and
// its pixel size.
type DmPicture struct {
	Jpeg []byte
	W    int
	H    int
}

// DmSetOptIn tells the core whether the owner has turned on "Direct messages
// in Jayb". Java calls it at start and on every change; off ends the lease.
func (n *Node) DmSetOptIn(on bool) { n.srv.Bridge().Dm().SetOptIn(on) }

// DmGrant grants the DM lease with the device secret U (the same Keystore
// proof as the page's fingerprint unlock). With a session it only checks U;
// with none it opens the session behind a shut App Lock gate. It never opens
// the gate. Answers DeviceSecretOK, DeviceSecretDead or DeviceSecretFailed.
// The core zeroes u.
func (n *Node) DmGrant(slotID, u []byte) int {
	return deviceSecretCode(n.srv.Bridge().Dm().Grant(slotID, u))
}

// DmEndLease ends the lease (screen-off, LOCK, opt-out, binder death, the
// presence timeout).
func (n *Node) DmEndLease() { n.srv.Bridge().Dm().EndLease() }

// DmSessionEndHandled tells the core Java has finished handling the last
// SessionEnded (its marks are written). Until it is called, DmGrant opens no
// session: a hello racing the sign-out answers "signed_out".
func (n *Node) DmSessionEndHandled() { n.srv.Bridge().Dm().SessionEndHandled() }

// DmLease reports whether the lease is held.
func (n *Node) DmLease() bool { return n.srv.Bridge().Dm().Lease() }

// DmSession reports whether a session is open.
func (n *Node) DmSession() bool { return n.srv.Bridge().Session() }

// DmMaxText is Concord's text limit, in characters.
func (n *Node) DmMaxText() int { return n.srv.Bridge().Dm().MaxText() }

// DmConversations is the JSON array of conversation rows (at most 200, in
// Concord's order), keys as DmKeys v1.
func (n *Node) DmConversations() (string, error) {
	return n.srv.Bridge().Dm().ConversationsJSON()
}

// DmPage is one page of message rows as JSON {"rows":[...],"next":""}:
// before is a message id or "" for the newest, limit at most 50.
func (n *Node) DmPage(conv, before string, limit int) (string, error) {
	return n.srv.Bridge().Dm().PageJSON(conv, before, limit)
}

// DmSend queues text into conv, idempotent by sendID, and answers JSON
// {"queued":true,"id":"..."}. It never waits on the network.
func (n *Node) DmSend(conv, text, replyTo, dir, sendID string) (string, error) {
	return n.srv.Bridge().Dm().SendJSON(conv, text, replyTo, dir, sendID)
}

// DmMarkRead marks conv read through atMs, as the page's MarkRead does.
func (n *Node) DmMarkRead(conv string, atMs int64) error {
	return n.srv.Bridge().Dm().MarkRead(conv, atMs)
}

// DmTyping sends (on) or stops (off) our typing signal in conv.
func (n *Node) DmTyping(conv string, on bool) error {
	return n.srv.Bridge().Dm().Typing(conv, on)
}

// DmThumb is picture index of message msg as a thumb: at most 320 px and
// 32 KiB.
func (n *Node) DmThumb(conv, msg string, index int) (*DmPicture, error) {
	p, err := n.srv.Bridge().Dm().Thumb(conv, msg, index)
	if err != nil {
		return nil, err
	}
	return &DmPicture{Jpeg: p.JPEG, W: p.W, H: p.H}, nil
}

// DmImage is picture index of message msg at full size: one JPEG, at most
// 2048 px and 2 MiB. Java writes it to the pipe.
func (n *Node) DmImage(conv, msg string, index int) ([]byte, error) {
	p, err := n.srv.Bridge().Dm().Image(conv, msg, index)
	if err != nil {
		return nil, err
	}
	return p.JPEG, nil
}

// SetDmSink registers s for the DM events (nil detaches).
func (n *Node) SetDmSink(s DmSink) {
	if s == nil {
		n.srv.Bridge().Dm().SetHooks(nil)
		return
	}
	n.srv.Bridge().Dm().SetHooks(&bridge.DmHooks{
		Changed:        s.Changed,
		Typing:         s.Typing,
		SessionStarted: s.SessionStarted,
		SessionEnded:   s.SessionEnded,
	})
}
