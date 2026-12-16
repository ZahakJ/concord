package discord

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Discord's API host and API version. Pinned: the token goes nowhere else.
const (
	apiHost    = "discord.com"
	apiVersion = "10"
	userAgent  = "DiscordBot (https://github.com/ZahakJ/concord, 1) Concord-Bridge"
)

// gatewayHostRe is the gateway hosts Discord hands out: gateway.discord.gg
// from /gateway/bot, and regional resume hosts such as
// gateway-us-east1-b.discord.gg in READY. Nothing else is dialled.
var gatewayHostRe = regexp.MustCompile(`^[a-z0-9-]{1,63}\.discord\.gg$`)

// Client is one bot's connection to Discord: REST and, through Gateway, the
// live stream. Safe for concurrent use.
type Client struct {
	// heard is when the gateway last read a frame (unix nanoseconds): an
	// ACK, a dispatch, anything. GatewayHeard reports it, so the bridge can
	// say live only while Discord is actually talking to it.
	heard atomic.Int64

	tok  *Token // behind a pointer, so fmt prints an address (token.go)
	http *http.Client
	tls  *tls.Config

	// The pinned hosts. Tests point them at discordfake; nothing else can.
	apiBase   string                 // "https://discord.com/api/v10"
	gwHostOK  func(host string) bool // which gateway hosts may be dialled
	gwVersion string                 // query suffix for the gateway URL
	anyPort   bool                   // tests: the fake's port; Discord's is 443

	limits *limiter

	// backoffMin and backoffMax bound the retry delay for 5xx and network
	// errors and for gateway reconnects (4.6: one second to five minutes).
	backoffMin, backoffMax time.Duration
	// maxAttempts bounds one REST call's tries across 429s and 5xx.
	maxAttempts int

	// minBeatMS is the shortest heartbeat interval taken from a hello.
	minBeatMS int64
	// identifyGap is the least time between two identifies (identifySpacing
	// but for tests). rateFloor, stableAfter and hardFrame are the review 20
	// limits (gateway.go, rest.go); tests shorten them.
	identifyGap time.Duration
	rateFloor   time.Duration
	stableAfter time.Duration
	hardFrame   int64
	// sessionWait is the pause Discord asks for before identifying after an
	// invalid session: one to five seconds.
	sessionWait func() time.Duration

	logf func(format string, args ...any)

	mu      sync.Mutex
	stopped error // set on a 401: the token is wrong or was reset
}

// ErrUnauthorized: Discord refused the token (HTTP 401 or gateway close
// 4004). Never retried: the bridge stops and says so (4.6).
var ErrUnauthorized = errors.New("discord: the bot token was refused; it is wrong or was reset on Discord")

// New makes a client for token against Discord itself.
func New(tok Token) (*Client, error) {
	if !tok.Valid() {
		return nil, ErrTokenShape
	}
	return newClient(tok, "https://"+apiHost+"/api/v"+apiVersion, func(h string) bool { return gatewayHostRe.MatchString(h) }, nil), nil
}

// newClient is New with the hosts and roots open, for discordfake. roots nil
// means the system's.
func newClient(tok Token, apiBase string, gwHostOK func(string) bool, roots *x509.CertPool) *Client {
	t := tok
	tc := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
	}
	c := &Client{
		tok:         &t,
		tls:         tc,
		apiBase:     apiBase,
		gwHostOK:    gwHostOK,
		gwVersion:   "v=" + apiVersion + "&encoding=json",
		limits:      newLimiter(),
		backoffMin:  time.Second,
		backoffMax:  5 * time.Minute,
		maxAttempts: 8,
		minBeatMS:   1000,
		identifyGap: identifySpacing,
		rateFloor:   time.Second,
		stableAfter: time.Minute,
		hardFrame:   maxFrameBytes * 8,
		sessionWait: func() time.Duration { return time.Second + rand.N(4*time.Second) },
		logf:        log.Printf,
	}
	base, _ := url.Parse(apiBase)
	pinned := base.Host
	tr := &http.Transport{
		// No proxy from the environment: the token's request goes to
		// Discord's host and to nothing that stands in for it.
		Proxy:               nil,
		TLSClientConfig:     tc,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 15 * time.Second,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	c.http = &http.Client{
		Transport: pinnedTransport{rt: tr, host: pinned},
		Timeout:   60 * time.Second,
		// Discord's API does not redirect. A redirect is refused rather than
		// followed with the token or without it.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("discord: refused a redirect from the API host")
		},
	}
	return c
}

// pinnedTransport refuses any request not to the pinned host over https, a
// last check under the code that builds requests.
type pinnedTransport struct {
	rt   http.RoundTripper
	host string
}

func (p pinnedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != p.host {
		return nil, fmt.Errorf("discord: refused a request to a host other than the API's")
	}
	return p.rt.RoundTrip(r)
}

// SetLogger replaces where the client logs (log.Printf by default). Every
// line is redacted before it is handed over.
func (c *Client) SetLogger(f func(format string, args ...any)) {
	if f != nil {
		c.logf = f
	}
}

func (c *Client) log(format string, args ...any) {
	c.logf("%s", redactWith(fmt.Sprintf(format, args...), c.tok))
}

func (c *Client) stop(err error) {
	c.mu.Lock()
	if c.stopped == nil {
		c.stopped = err
	}
	c.mu.Unlock()
}

// Stopped reports the error that stopped the client, or nil.
func (c *Client) Stopped() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

// gatewayURL checks a gateway URL Discord handed out and makes the one to
// dial. Only wss to a pinned host, no user info, no path beyond "/".
func (c *Client) gatewayURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "wss" || u.User != nil || !c.gwHostOK(u.Hostname()) || (u.Path != "" && u.Path != "/") {
		return "", errHostRefused
	}
	if p := u.Port(); p != "" && p != "443" && !c.anyPort {
		return "", errHostRefused
	}
	host := u.Host
	return "wss://" + host + "/?" + c.gwVersion, nil
}

// errHostRefused: Discord handed out a gateway address that is not one of
// its gateway hosts. The client stops rather than dial it with the token.
var errHostRefused = fmt.Errorf("%w: it named a gateway address that is not Discord's", ErrGatewayFatal)

// hdr is a response header's value, trimmed.
func hdr(h http.Header, k string) string { return strings.TrimSpace(h.Get(k)) }

// gatewayTLS is the TLS config for the gateway's WebSocket: a copy of the
// client's, offering HTTP/1.1 only. The REST transport attempts HTTP/2, and
// net/http adds "h2" to the NextProtos of the config it is given on its first
// request. The gateway shared that config, so after any REST call it offered
// h2, Discord's edge chose it, and every WebSocket upgrade failed with
// "malformed HTTP response" (an HTTP/2 SETTINGS frame). A WebSocket upgrade
// is an HTTP/1.1 request; RFC 6455 has no other.
func (c *Client) gatewayTLS() *tls.Config {
	t := c.tls.Clone()
	t.NextProtos = []string{"http/1.1"}
	return t
}
