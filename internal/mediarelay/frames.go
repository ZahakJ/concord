package mediarelay

import (
	"encoding/binary"
	"errors"
)

// TURN over TCP is a sequence of frames: STUN messages (first two bits 00,
// 20-byte header) and ChannelData messages (first byte 0x40-0x7f, 4-byte
// header, padded to four bytes over TCP). A connection that rides a relay
// circuit is held to circuitRate by dropping whole media frames, and every
// connection is held to a few Allocate requests over its life; both need the
// frame boundaries. Nothing else here parses TURN.

// frameLen is the length of the frame at the head of b, 0 if b does not hold
// its header yet, or -1 if b does not start with a TURN frame.
func frameLen(b []byte) int {
	if len(b) < 4 {
		return 0
	}
	l := int(binary.BigEndian.Uint16(b[2:4]))
	switch {
	case b[0]&0xc0 == 0:
		return 20 + l
	case b[0]&0xc0 == 0x40:
		return 4 + (l+3)&^3
	}
	return -1
}

// isData reports whether frame carries media: ChannelData, a Send indication
// (client to relay) or a Data indication (relay to client).
func isData(frame []byte) bool {
	if len(frame) < 2 {
		return false
	}
	if frame[0]&0xc0 == 0x40 {
		return true
	}
	t := binary.BigEndian.Uint16(frame[:2])
	return t == 0x0016 || t == 0x0117
}

// isAllocate reports whether frame is an Allocate request.
func isAllocate(frame []byte) bool {
	return len(frame) >= 2 && binary.BigEndian.Uint16(frame[:2]) == 0x0003
}

// errAllocChurn ends a connection that has asked for more allocations than a
// TURN client ever needs on one: pion allows one live allocation per
// connection, but nothing stops a client from deleting and asking again, and
// each turn takes a fresh relayed address.
var errAllocChurn = errors.New("mediarelay: too many Allocate requests on one connection")

// frames reads whole frames from a connection, dropping media frames over
// its rate. Used only by the reading goroutine of that connection.
type frames struct {
	buf []byte // read, not yet split into frames
	out []byte // the frame being handed up
	tmp [4096]byte

	allocs int // Allocate requests seen
}

func (f *frames) read(c *conn, b []byte) (int, error) {
	for {
		if len(f.out) > 0 {
			n := copy(b, f.out)
			f.out = f.out[n:]
			return n, nil
		}
		n := frameLen(f.buf)
		if n < 0 {
			// Not TURN: hand it up as it is, and pion refuses it.
			f.out, f.buf = f.buf, nil
			continue
		}
		if n > 0 && len(f.buf) >= n {
			frame := f.buf[:n:n]
			f.buf = f.buf[n:]
			if c.limit != nil && isData(frame) && !c.limit.take(n) {
				continue
			}
			if isAllocate(frame) {
				if f.allocs++; f.allocs > maxAllocRequestsPerConn {
					return 0, errAllocChurn
				}
			}
			f.out = frame
			continue
		}
		m, err := c.Conn.Read(f.tmp[:])
		if m > 0 {
			c.touch()
			f.buf = append(f.buf, f.tmp[:m]...)
		}
		if err != nil {
			if len(f.buf) > 0 && m > 0 {
				continue // hand up what is whole first
			}
			return 0, err
		}
	}
}
