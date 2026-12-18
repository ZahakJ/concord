package main

// The PROXY protocol, version 2, as far as the relay needs it.
//
// Over TCP the relay's socket peer on fly.io is the edge, not the client, so
// a limit per client address would be one limit for everybody. The service is
// therefore declared with the PROXY protocol (infra/rendezvous/fly.rendezvous.toml), and the
// edge opens every connection with a binary header naming the client. The
// header is read only behind fly (behindFly), where the edge writes it; a
// client's own header then arrives after the edge's, as TURN bytes, and the
// connection fails at its first frame. Anywhere else no header is read at
// all.
//
// Only what the relay uses is parsed: the command, the family and the source
// address. TLVs are skipped. A header that is malformed, too long, or names a
// family other than TCP over IPv4 or IPv6 fails the connection; a LOCAL header
// (the edge's own health check) keeps the socket peer.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
)

// proxySig is the twelve bytes every version 2 header begins with.
var proxySig = []byte("\r\n\r\n\x00\r\nQUIT\n")

// proxyHeaderLen is the fixed part: signature, version and command, family,
// and the length of what follows.
const proxyHeaderLen = 16

// proxyMaxBody bounds what follows the fixed part. Addresses take at most 36
// bytes; the rest is TLVs, which the edge may add and the relay skips.
const proxyMaxBody = 512

var errProxyHeader = errors.New("proxy: malformed PROXY v2 header")

// proxyHeader is a parsed header. src is nil for LOCAL.
type proxyHeader struct {
	src *net.TCPAddr
}

// isProxySig reports whether the fixed part b starts like a version 2 header.
func isProxySig(b []byte) bool {
	return len(b) >= len(proxySig) && bytes.Equal(b[:len(proxySig)], proxySig)
}

// readProxyBody parses a header whose fixed part, fixed, has been read
// already, reading exactly the rest of it from r and nothing more.
func readProxyBody(fixed []byte, r io.Reader) (proxyHeader, error) {
	if len(fixed) != proxyHeaderLen || !isProxySig(fixed) {
		return proxyHeader{}, errProxyHeader
	}
	verCmd, fam := fixed[12], fixed[13]
	n := int(binary.BigEndian.Uint16(fixed[14:16]))
	if verCmd>>4 != 2 || n > proxyMaxBody {
		return proxyHeader{}, errProxyHeader
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return proxyHeader{}, errProxyHeader
	}
	switch verCmd & 0x0f {
	case 0x0: // LOCAL: the edge speaking for itself
		return proxyHeader{}, nil
	case 0x1: // PROXY
	default:
		return proxyHeader{}, errProxyHeader
	}
	switch fam {
	case 0x11: // TCP over IPv4
		if n < 12 {
			return proxyHeader{}, errProxyHeader
		}
		ip := net.IP(append([]byte(nil), body[0:4]...))
		return proxyHeader{src: &net.TCPAddr{IP: ip, Port: int(binary.BigEndian.Uint16(body[8:10]))}}, nil
	case 0x21: // TCP over IPv6
		if n < 36 {
			return proxyHeader{}, errProxyHeader
		}
		ip := net.IP(append([]byte(nil), body[0:16]...))
		return proxyHeader{src: &net.TCPAddr{IP: ip, Port: int(binary.BigEndian.Uint16(body[32:34]))}}, nil
	}
	return proxyHeader{}, errProxyHeader
}
