// Package mediarelay carries call media between two webviews that cannot
// reach each other directly, through the libp2p connection their cores
// already hold.
//
// A desktop runs an embedded TURN server (pion/turn) whose clients arrive as
// libp2p streams instead of TCP connections, and whose relayed addresses are
// in-memory queues instead of UDP sockets. Both webviews of a call allocate on
// the same server, so the packet path between their two allocations never
// leaves the process:
//
//	phone webview --TURN/TCP, loopback--> phone core --libp2p stream--> desktop core (pion/turn)
//	                                                                          | in-memory switch
//	desktop webview --TURN/TCP, loopback--------------------------------------+
//
// The phone side (Client) is a byte pipe: no TURN parsing and no pion. The
// media is DTLS-SRTP end to end between the two webviews; the relay forwards
// ciphertext it has no key for, and never holds one.
//
// Who may use the relay is decided before a byte of TURN is read: the stream's
// remote peer passes the app's Gate (a guild member or known contact), the
// first frame names a channel, and the app's Admit says that peer is a member
// of that channel's call by this node's own MLS roster. The TURN credential is
// then minted for that peer ID and is refused from any other.
package mediarelay

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/protocol"
)

// Protocol is the stream protocol. A desktop registers it only while its
// relay switch is on, so identify tells every peer whether it serves.
const Protocol = protocol.ID("/concord/mediarelay/1.0.0")

// Limits. Constants to tune after measurement, not promises.
const (
	// maxStreams bounds tunnelled streams on this node, all calls together
	// (the same figure as the circuit relay's MaxCircuits).
	maxStreams = 8
	// maxStreamsPerPeer bounds one peer's streams in one call. A stream is a
	// TURN/TCP connection and carries one allocation; an ICE restart opens a
	// new one before the old one goes, so one is not enough.
	maxStreamsPerPeer = 4
	// maxShimConns bounds connections on a phone-side pipe.
	maxShimConns = 16
	// maxGrantsPerPeer bounds the credentials one peer holds for one call.
	maxGrantsPerPeer = 4
	// maxLoopConns bounds connections on a call's own loopback listener.
	maxLoopConns = 8
	// maxAllocsPerCall bounds allocations in one call's switch.
	maxAllocsPerCall = maxStreams + maxLoopConns
	// maxAllocRequestsPerConn bounds Allocate requests on one connection over
	// its life. One allocation takes two (the first is answered with a
	// nonce), so this is four allocations.
	maxAllocRequestsPerConn = 8
	// maxCalls bounds calls relayed at once.
	maxCalls = 4

	// allocRate is the per-allocation ceiling, in bytes per second (4 Mbit/s),
	// and globalRate the ceiling for everything this node relays (20 Mbit/s).
	allocRate  = 4e6 / 8
	globalRate = 20e6 / 8
	// circuitRate is the ceiling, each way, on a tunnelled connection that
	// rides a relay circuit (the rendezvous) rather than a direct connection:
	// voice and low-bitrate video, about 512 kbit/s. The page caps its video
	// encoder to 300 kbit/s in that case; this is the backstop.
	circuitRate = 512e3 / 8
	// bucketSeconds is how much burst a bucket holds, in seconds of its rate.
	bucketSeconds = 0.25

	// grantTTL is how long a credential may wait for its first use. Once used
	// it lasts as long as its peer keeps passing the membership recheck, so an
	// ICE restart minutes later can allocate again with it.
	grantTTL = 60 * time.Second
	// recheckEvery is how often every live stream's peer is checked against
	// the roster again, and idle streams are cut.
	recheckEvery = 30 * time.Second
	// idleAfter cuts a stream or loopback connection nothing has crossed for
	// this long. A selected relay pair carries audio fifty times a second, and
	// ICE consent checks run every few seconds on it.
	idleAfter = 30 * time.Second
	// headerWait bounds the first frame of a stream.
	headerWait = 3 * time.Second
	// authWait cuts a connection that has not authenticated by then.
	authWait = 5 * time.Second
	// admitWait is how long a grant request waits for Admit to say yes: the
	// far page can ask a moment before this node's page lets its peer in.
	admitWait = 3 * time.Second
	admitPoll = 200 * time.Millisecond
	// maxPending bounds streams still in their first frame, all peers, and
	// maxPendingPerPeer one peer's share of them. A grant stream waiting on
	// Admit holds its slot for the whole wait.
	maxPending        = 16
	maxPendingPerPeer = 3
	// opensPerSecond and opensBurst bound how fast one peer opens streams.
	opensPerSecond = 2.0
	opensBurst     = 16.0
	// holePunchWait is how long the client gives a relayed libp2p connection
	// to become direct before opening a tunnel over the circuit.
	holePunchWait = time.Second

	// realm is the TURN realm. It carries no meaning; the credential does.
	realm = "concord"

	maxFrame = 1024
)

// Ops a stream may open with.
const (
	opGrant = "grant" // mint a credential, then close
	opTURN  = "turn"  // the rest of the stream is TURN over TCP
)

type request struct {
	Op      string `json:"op"`
	Channel string `json:"channel"`
}

type reply struct {
	OK   bool   `json:"ok,omitempty"`
	User string `json:"user,omitempty"`
	Pass string `json:"pass,omitempty"`
	Err  string `json:"err,omitempty"`
}

// Grant is a TURN server entry for one webview: the URL to put in its ICE
// servers and the credential minted for it.
type Grant struct {
	URL        string
	Username   string
	Credential string
	// Circuit reports that the libp2p connection under the tunnel is a relay
	// circuit, so the call should hold itself to voice and low-bitrate video.
	Circuit bool
}

var errFrame = errors.New("mediarelay: bad frame")

func writeMsg(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return errFrame
	}
	buf := make([]byte, 2+len(b))
	binary.BigEndian.PutUint16(buf, uint16(len(b)))
	copy(buf[2:], b)
	_, err = w.Write(buf)
	return err
}

func readMsg(r io.Reader, v any) error {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n == 0 || n > maxFrame {
		return errFrame
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
