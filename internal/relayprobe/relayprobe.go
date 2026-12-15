// Package relayprobe proves that a TURN relay carries media, by carrying some.
//
// A relay can authenticate a client, grant it an allocation and still deliver
// nothing: the reference rendezvous did exactly that in July 2026, and every
// check that stopped at "the allocation succeeded" called it healthy. This
// probe takes two allocations on the relay, as the two ends of a call do, and
// sends datagrams from each to the other. It passes only if they arrive, byte
// for byte.
package relayprobe

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// What one direction sends: a second of voice-sized packets.
const (
	packets    = 50
	packetSize = 172
	spacing    = 20 * time.Millisecond
	// needed is how many of them must arrive, each way. The relay polices by
	// dropping and a UDP leg may lose a packet; a dead relay delivers none.
	needed = 45
)

// Result is what one relay URL did.
type Result struct {
	URL      string
	AtoB     int           // datagrams that arrived, of Sent
	BtoA     int           //
	Sent     int           // per direction
	Median   time.Duration // send to arrival, through the relay
	Allocate time.Duration // connect, authenticate and allocate, both ends
}

func (r Result) String() string {
	return fmt.Sprintf("%s: %d/%d and %d/%d datagrams carried, median %s through the relay, allocated in %s",
		r.URL, r.AtoB, r.Sent, r.BtoA, r.Sent, r.Median.Round(100*time.Microsecond), r.Allocate.Round(time.Millisecond))
}

// ErrNoRelay: the gateway lists no relay at all. Not a failure of a relay.
var ErrNoRelay = errors.New("relayprobe: the gateway lists no relay")

type iceServer struct {
	URLs       any    `json:"urls"`
	Username   string `json:"username"`
	Credential string `json:"credential"`
}

// Gateway asks the rendezvous gateway at base for its call servers, as the app
// does at each call start, and probes every relay it lists. With staged it
// asks for the relay a node runs but does not list yet. The error names the
// first relay that failed; a gateway that lists none gives ErrNoRelay.
func Gateway(ctx context.Context, base string, staged bool) ([]Result, error) {
	u := strings.TrimRight(base, "/") + "/turn"
	if staged {
		u += "?staged=1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("relayprobe: asking the gateway: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, ErrNoRelay
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("relayprobe: the gateway answered %d", res.StatusCode)
	}
	var body struct {
		IceServers []iceServer `json:"iceServers"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&body); err != nil {
		return nil, fmt.Errorf("relayprobe: the gateway's answer is not a server list: %w", err)
	}
	var out []Result
	for _, s := range body.IceServers {
		for _, raw := range urls(s.URLs) {
			if !strings.HasPrefix(raw, "turn:") && !strings.HasPrefix(raw, "turns:") {
				continue
			}
			r, err := Carry(ctx, raw, s.Username, s.Credential)
			out = append(out, r)
			if err != nil {
				return out, err
			}
		}
	}
	if len(out) == 0 {
		return nil, ErrNoRelay
	}
	return out, nil
}

func urls(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// End is one client's allocation on a relay.
type End struct {
	Client *turn.Client
	Relay  net.PacketConn // the relayed transport address
	conn   io.Closer
}

// Close gives the allocation up.
func (e *End) Close() {
	if e.Relay != nil {
		_ = e.Relay.Close()
	}
	if e.Client != nil {
		e.Client.Close()
	}
	if e.conn != nil {
		_ = e.conn.Close()
	}
}

// Dial connects to the relay at a turn: or turns: URL and takes an allocation.
func Dial(ctx context.Context, rawURL, user, pass string) (*End, error) {
	scheme, rest, _ := strings.Cut(rawURL, ":")
	addr, query, _ := strings.Cut(rest, "?")
	transport := "udp"
	if strings.Contains(query, "transport=tcp") || scheme == "turns" {
		transport = "tcp"
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		port := "3478"
		if scheme == "turns" {
			port = "5349"
		}
		addr = net.JoinHostPort(addr, port)
	}
	var (
		pc     net.PacketConn
		closer io.Closer
	)
	d := net.Dialer{Timeout: 10 * time.Second}
	switch {
	case scheme == "turns":
		host, _, _ := net.SplitHostPort(addr)
		c, err := (&tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		pc, closer = turn.NewSTUNConn(c), c
	case transport == "tcp":
		c, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		pc, closer = turn.NewSTUNConn(c), c
	default:
		c, err := net.ListenPacket("udp4", "0.0.0.0:0")
		if err != nil {
			return nil, err
		}
		pc, closer = c, c
	}
	return allocate(pc, closer, addr, user, pass)
}

// DialConn takes an allocation over c, a TCP connection to the relay that is
// already open (one that has sent something of its own first, say).
func DialConn(c net.Conn, user, pass string) (*End, error) {
	return allocate(turn.NewSTUNConn(c), c, c.RemoteAddr().String(), user, pass)
}

func allocate(pc net.PacketConn, closer io.Closer, addr, user, pass string) (*End, error) {
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelDisabled
	cl, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: addr, STUNServerAddr: addr,
		Username: user, Password: pass,
		Conn: pc, LoggerFactory: lf,
	})
	if err != nil {
		_ = closer.Close()
		return nil, err
	}
	e := &End{Client: cl, conn: closer}
	if err := cl.Listen(); err != nil {
		e.Close()
		return nil, err
	}
	rc, err := cl.Allocate()
	if err != nil {
		e.Close()
		return nil, fmt.Errorf("allocate: %w", err)
	}
	e.Relay = rc
	return e, nil
}

// Carry takes two allocations on the relay at rawURL and sends datagrams from
// each to the other. It fails unless they arrive unchanged.
func Carry(ctx context.Context, rawURL, user, pass string) (Result, error) {
	r := Result{URL: rawURL, Sent: packets}
	fail := func(what string, err error) (Result, error) {
		return r, fmt.Errorf("relayprobe: %s: %s: %w", rawURL, what, err)
	}
	t0 := time.Now()
	a, err := Dial(ctx, rawURL, user, pass)
	if err != nil {
		return fail("first allocation", err)
	}
	defer a.Close()
	b, err := Dial(ctx, rawURL, user, pass)
	if err != nil {
		return fail("second allocation", err)
	}
	defer b.Close()
	r.Allocate = time.Since(t0)
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		return fail("permission towards the other allocation", err)
	}
	if err := b.Client.CreatePermission(a.Relay.LocalAddr()); err != nil {
		return fail("permission towards the other allocation", err)
	}

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		times []time.Duration
	)
	run := func(from, to *End, got *int) {
		defer wg.Done()
		sent := make([][]byte, packets)
		done := make(chan struct{})
		go func() {
			defer close(done)
			buf := make([]byte, 2048)
			seen := map[uint32]bool{}
			_ = to.Relay.SetReadDeadline(time.Now().Add(packets*spacing + 5*time.Second))
			for len(seen) < packets {
				n, _, err := to.Relay.ReadFrom(buf)
				if err != nil {
					return
				}
				if n != packetSize {
					continue
				}
				seq := binary.BigEndian.Uint32(buf)
				mu.Lock()
				want := []byte(nil)
				if int(seq) < packets {
					want = sent[seq]
				}
				if want != nil && !seen[seq] && bytes.Equal(want, buf[:n]) {
					seen[seq] = true
					*got++
					times = append(times, time.Since(time.Unix(0, int64(binary.BigEndian.Uint64(buf[4:])))))
				}
				mu.Unlock()
			}
		}()
		for i := 0; i < packets; i++ {
			p := make([]byte, packetSize)
			_, _ = rand.Read(p)
			binary.BigEndian.PutUint32(p, uint32(i))
			binary.BigEndian.PutUint64(p[4:], uint64(time.Now().UnixNano()))
			mu.Lock()
			sent[i] = p
			mu.Unlock()
			_, _ = from.Relay.WriteTo(p, to.Relay.LocalAddr())
			select {
			case <-ctx.Done():
				_ = to.Relay.SetReadDeadline(time.Now())
				<-done
				return
			case <-time.After(spacing):
			}
		}
		select {
		case <-done:
		case <-ctx.Done():
			_ = to.Relay.SetReadDeadline(time.Now())
			<-done
		}
	}
	wg.Add(2)
	go run(a, b, &r.AtoB)
	go run(b, a, &r.BtoA)
	wg.Wait()

	if len(times) > 0 {
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		r.Median = times[len(times)/2]
	}
	if r.AtoB < needed || r.BtoA < needed {
		return r, fmt.Errorf("relayprobe: %s authenticated and allocated twice, then carried %d of %d datagrams one way and %d of %d the other: this relay does not carry a call",
			rawURL, r.AtoB, packets, r.BtoA, packets)
	}
	return r, nil
}
