package app

import (
	"testing"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/multiformats/go-multiaddr"
)

// statConn is a connection reduced to what connViews reads.
type statConn struct {
	network.Conn
	addr    multiaddr.Multiaddr
	dir     network.Direction
	limited bool
}

func (c statConn) RemoteMultiaddr() multiaddr.Multiaddr { return c.addr }
func (c statConn) Stat() network.ConnStats {
	var s network.ConnStats
	s.Direction, s.Limited = c.dir, c.limited
	return s
}

// Stats show every connection to a peer: a direct link beside a relayed one
// is both, and the one described on the row is the direct one, which is the
// one libp2p opens new streams on.
func TestConnectionStatsShowEveryConnection(t *testing.T) {
	relayed := statConn{addr: multiaddr.StringCast("/ip4/127.0.0.1/tcp/4001/p2p/12D3KooWEpWxCZQWzdfhaoLAonXHsrtPWxX1RMq5ocDFVJ5wDmje/p2p-circuit"), dir: network.DirInbound}
	direct := statConn{addr: multiaddr.StringCast("/ip4/127.0.0.2/udp/4001/quic-v1"), dir: network.DirOutbound}
	all := connViews([]network.Conn{relayed, direct})
	if len(all) != 2 || !all[0].Relayed || all[1].Relayed || all[1].Transport != "quic" || all[0].Direction != "inbound" {
		t.Fatalf("connViews = %+v, want the relayed and the direct one", all)
	}
	if p := primaryConn(all); p.Relayed || p.Transport != "quic" {
		t.Fatalf("primary = %+v, want the direct one", p)
	}
	limited := statConn{addr: relayed.addr, limited: true}
	if p := primaryConn(connViews([]network.Conn{limited, relayed})); p.Limited {
		t.Fatalf("primary = %+v, want the unlimited circuit", p)
	}
}
