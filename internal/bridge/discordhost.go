package bridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
)

// Running a guild's Discord bridge on this computer (docs/DISCORD-BRIDGE.md
// 1.1, as built in S8). The app starts its own binary as a child with
// hostproto.ChildFlag, one per guild, in <profile>/bridges/<guild id>/, and
// keeps it running while the app is: started at unlock, started again with
// a growing pause when it dies, stopped at lock and quit. The child's
// passphrase is random and kept sealed in this account's store. The bot
// token passes through here once, from the wizard to the child's stdin; it
// is not kept, logged or answered back, and this process never talks to
// Discord.

const (
	hostBackoffMin = time.Second
	hostBackoffMax = 5 * time.Minute
	// hostStable is how long a child must run before its next death is
	// treated as a first one again.
	hostStable = 10 * time.Minute
	// hostAnswer bounds one request to the child; its own question to
	// Discord is bounded at 30 seconds.
	hostAnswer = 45 * time.Second
	// hostReady bounds the child's start: opening its store and network.
	hostReady = 90 * time.Second
)

var guildIDShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// hostedMarker, in a bridge's directory, says its token was kept: the app
// starts it at every unlock from then on.
const hostedMarker = "hosted"

// markHosted notes that the guild's bridge is hosted here.
func markHosted(svc *appsvc.Service, guildID string) {
	_ = os.WriteFile(filepath.Join(bridgeHome(svc, guildID), hostedMarker), nil, 0o600)
}

// passSecret names the child's passphrase in the owner's store.
func passSecret(guildID string) string { return "bridge.pass." + guildID }

// HostView is the bridge child's state, for the Discord page.
type HostView struct {
	// Hosted: this computer runs the guild's bridge.
	Hosted bool `json:"hosted"`
	// State: "starting", "waiting" (for the owner's policy), "running",
	// "restarting" (it stopped; NextTry says when it starts again) or
	// "stopped" (Problem says why: "token-invalid").
	State    string `json:"state,omitempty"`
	Problem  string `json:"problem,omitempty"`
	Fpr      string `json:"fpr,omitempty"`
	HasToken bool   `json:"hasToken,omitempty"`
	Last4    string `json:"last4,omitempty"`
	Restarts int    `json:"restarts,omitempty"`
	Since    int64  `json:"since,omitempty"` // when the running child started
	NextTry  int64  `json:"nextTry,omitempty"`
}

// HostReply is a child's answer, as the wizard reads it: OK, or Error with
// a problem code (9.2's table), never free text.
type HostReply struct {
	OK    bool                     `json:"ok"`
	Error string                   `json:"error,omitempty"`
	Probe *hostproto.Probe         `json:"probe,omitempty"`
	Rooms []hostproto.Room         `json:"rooms,omitempty"`
	Last4 string                   `json:"last4,omitempty"`
	Fpr   string                   `json:"fpr,omitempty"`
	Pol   *appsvc.BridgePolicyView `json:"policy,omitempty"`
}

type discordHost struct {
	mu   sync.Mutex
	kids map[string]*hostKid
	// cmd builds the child's command; tests stand in a fake child.
	cmd func(home string) (*exec.Cmd, error)
	// backoffMin is hostBackoffMin but for tests.
	backoffMin time.Duration
}

func newDiscordHost() *discordHost {
	return &discordHost{kids: map[string]*hostKid{}, cmd: childCommand, backoffMin: hostBackoffMin}
}

// childCommand is this binary as a bridge child in home.
func childCommand(home string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, hostproto.ChildFlag)
	cmd.Env = childEnv(os.Environ(), home)
	return cmd, nil
}

// childEnv is the app's environment with the profile and passphrase
// variables replaced: the child opens its own directory and nothing else.
func childEnv(env []string, home string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CONCORD_HOME=") || strings.HasPrefix(kv, "CONCORD_PASSPHRASE=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "CONCORD_HOME="+home)
}

type hostKid struct {
	h           *discordHost
	guild, home string
	pass        string
	bootstrap   []string
	done        chan struct{}

	mu       sync.Mutex
	stdin    io.WriteCloser
	alive    bool
	readyCh  chan struct{}
	ready    hostproto.Event
	waiters  map[int]chan hostproto.Event
	next     int
	state    string
	problem  string
	restarts int
	since    time.Time
	nextTry  time.Time
	stopped  bool
	stopCh   chan struct{}
}

// start runs a child for guildID, unless one runs already.
func (h *discordHost) start(guildID, home, pass string, bootstrap []string) *hostKid {
	h.mu.Lock()
	defer h.mu.Unlock()
	if k := h.kids[guildID]; k != nil {
		k.mu.Lock()
		live := !k.stopped && k.state != "stopped"
		k.mu.Unlock()
		if live {
			return k
		}
		k.stop()
	}
	k := &hostKid{h: h, guild: guildID, home: home, pass: pass, bootstrap: bootstrap, done: make(chan struct{}),
		waiters: map[int]chan hostproto.Event{}, state: "starting", readyCh: make(chan struct{}), stopCh: make(chan struct{})}
	h.kids[guildID] = k
	go k.supervise()
	return k
}

func (h *discordHost) kid(guildID string) *hostKid {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.kids[guildID]
}

// stopAll stops every child: the session ended.
func (h *discordHost) stopAll() {
	h.mu.Lock()
	kids := h.kids
	h.kids = map[string]*hostKid{}
	h.mu.Unlock()
	for _, k := range kids {
		k.stop()
	}
}

// stop closes the child's stdin, which ends it, and starts no other.
func (k *hostKid) stop() {
	k.mu.Lock()
	if k.stopped {
		k.mu.Unlock()
		return
	}
	k.stopped = true
	close(k.stopCh)
	if k.stdin != nil {
		_ = k.stdin.Close()
	}
	k.mu.Unlock()
}

// supervise runs the child, and runs it again when it dies, waiting
// longer each time it dies young.
func (k *hostKid) supervise() {
	defer close(k.done)
	delay := k.h.backoffMin
	for {
		started := time.Now()
		code := k.runOnce()
		k.mu.Lock()
		if k.stopped {
			k.state = "stopped"
			k.mu.Unlock()
			return
		}
		if code == hostproto.ExitTokenRefused {
			// Starting again would only be refused again: wait for a new
			// token from the wizard.
			k.state, k.problem = "stopped", "token-invalid"
			k.mu.Unlock()
			return
		}
		if time.Since(started) >= hostStable {
			delay = k.h.backoffMin
		}
		k.restarts++
		k.state = "restarting"
		k.nextTry = time.Now().Add(delay)
		k.mu.Unlock()
		log.Printf("bridge host: the Discord bridge stopped (exit %d); starting it again in %s", code, delay)
		select {
		case <-k.stopCh:
			k.mu.Lock()
			k.state = "stopped"
			k.mu.Unlock()
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, hostBackoffMax)
	}
}

// runOnce starts the child and waits for it to end; it returns the exit
// status, or -1 when it could not start.
func (k *hostKid) runOnce() int {
	cmd, err := k.h.cmd(k.home)
	if err != nil {
		log.Printf("bridge host: %v", err)
		return -1
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return -1
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return -1
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return -1
	}
	if err := cmd.Start(); err != nil {
		log.Printf("bridge host: starting the bridge: %v", err)
		return -1
	}
	k.mu.Lock()
	k.stdin, k.alive, k.since, k.problem = stdin, true, time.Now(), ""
	// A fresh wait for this start's hello, unless nobody has seen the last
	// one close (a request may be waiting on it already).
	select {
	case <-k.readyCh:
		k.readyCh = make(chan struct{})
	default:
	}
	if k.stopped {
		_ = stdin.Close()
	}
	k.mu.Unlock()
	hello, _ := json.Marshal(hostproto.Hello{Pass: k.pass, Bootstrap: k.bootstrap})
	_, _ = stdin.Write(append(hello, '\n'))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); k.read(stdout) }()
	go func() { defer wg.Done(); logChild(stderr) }()
	wg.Wait()
	err = cmd.Wait()
	k.mu.Lock()
	k.alive = false
	k.stdin = nil
	for id, ch := range k.waiters {
		close(ch)
		delete(k.waiters, id)
	}
	k.mu.Unlock()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// read takes the child's events.
func (k *hostKid) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), hostproto.MaxLine)
	for sc.Scan() {
		var ev hostproto.Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		k.mu.Lock()
		switch ev.T {
		case "ready":
			k.ready = ev
			if k.state == "starting" || k.state == "restarting" {
				k.state = "waiting"
				if !ev.HasToken {
					k.state = "setup"
				}
			}
			select {
			case <-k.readyCh:
			default:
				close(k.readyCh)
			}
		case "run":
			k.state = ev.State
			if ev.State == "stopped" {
				k.problem = ev.Error
			}
		case "reply":
			if ch, ok := k.waiters[ev.ID]; ok {
				ch <- ev
				delete(k.waiters, ev.ID)
			}
		}
		k.mu.Unlock()
	}
}

// tokenish is anything long enough to be a token, in a line from the
// child's stderr. The child redacts its own log; this is the second lock,
// for what the runtime prints past the logger (a crash).
var tokenish = regexp.MustCompile(`[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{20,}`)

func logChild(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), hostproto.MaxLine)
	for sc.Scan() {
		log.Printf("bridge child: %s", tokenish.ReplaceAllString(sc.Text(), "[redacted]"))
	}
}

var errHostDown = errors.New("the bridge on this computer is not running")

// ask sends one request and waits for its answer.
func (k *hostKid) ask(ctx context.Context, req hostproto.Request) (hostproto.Event, error) {
	k.mu.Lock()
	readyCh := k.readyCh
	k.mu.Unlock()
	select {
	case <-readyCh:
	case <-k.done:
		return hostproto.Event{}, errHostDown
	case <-ctx.Done():
		return hostproto.Event{}, ctx.Err()
	case <-time.After(hostReady):
		return hostproto.Event{}, errHostDown
	}
	k.mu.Lock()
	if !k.alive || k.stdin == nil {
		k.mu.Unlock()
		return hostproto.Event{}, errHostDown
	}
	k.next++
	req.ID = k.next
	ch := make(chan hostproto.Event, 1)
	k.waiters[req.ID] = ch
	b, _ := json.Marshal(req)
	_, err := k.stdin.Write(append(b, '\n'))
	k.mu.Unlock()
	clear(b)
	if err != nil {
		return hostproto.Event{}, errHostDown
	}
	select {
	case ev, ok := <-ch:
		if !ok {
			return hostproto.Event{}, errHostDown
		}
		return ev, nil
	case <-ctx.Done():
		return hostproto.Event{}, ctx.Err()
	case <-time.After(hostAnswer):
		return hostproto.Event{}, errors.New("the bridge on this computer did not answer")
	}
}

func (k *hostKid) readyChan() <-chan struct{} {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.readyCh
}

func (k *hostKid) view() HostView {
	k.mu.Lock()
	defer k.mu.Unlock()
	v := HostView{Hosted: true, State: k.state, Problem: k.problem, Fpr: k.ready.Fpr, HasToken: k.ready.HasToken,
		Last4: k.ready.Last4, Restarts: k.restarts}
	if k.alive {
		v.Since = k.since.Unix()
	}
	if k.state == "restarting" {
		v.NextTry = k.nextTry.Unix()
	}
	return v
}

// ---- the methods the page calls

func (b *Bridge) host() *discordHost {
	b.hostOnce.Do(func() { b.dhost = newDiscordHost() })
	return b.dhost
}

// ownerService is the session's service when this account owns the guild.
func (b *Bridge) ownerService(guildID string) (*appsvc.Service, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	if !guildIDShape.MatchString(guildID) || !svc.IsGuildOwner(guildID, svc.Fingerprint()) {
		return nil, fmt.Errorf("only the guild's owner can connect it to Discord")
	}
	return svc, nil
}

// bridgeHome is where the guild's bridge child keeps its profile.
func bridgeHome(svc *appsvc.Service, guildID string) string {
	return filepath.Join(svc.Home(), "bridges", guildID)
}

// startHosted starts the child for a guild with the passphrase this
// account keeps for it; create, a new passphrase when there is none.
func (b *Bridge) startHosted(svc *appsvc.Service, guildID string, create bool) (*hostKid, error) {
	st := svc.BridgeState()
	raw, ok, err := st.MirrorSecret(passSecret(guildID))
	if err != nil {
		return nil, err
	}
	if !ok {
		if !create {
			return nil, errHostDown
		}
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		raw = []byte(base64.RawURLEncoding.EncodeToString(buf))
		if err := st.SetMirrorSecret(passSecret(guildID), raw); err != nil {
			return nil, err
		}
	}
	home := bridgeHome(svc, guildID)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	return b.host().start(guildID, home, string(raw), appsvc.LoadNetConfig(svc.Home()).Bootstrap), nil
}

// startHostedBridges starts, at unlock, the child of every guild this
// computer hosts a bridge for.
func (b *Bridge) startHostedBridges(svc *appsvc.Service) {
	ents, err := os.ReadDir(filepath.Join(svc.Home(), "bridges"))
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, g := range svc.Guilds() {
		known[g.ID] = true
	}
	for _, e := range ents {
		if !e.IsDir() || !known[e.Name()] {
			continue
		}
		// Only a bridge that was kept: a wizard left before its token was
		// kept starts nothing at the next unlock.
		if _, err := os.Stat(filepath.Join(svc.Home(), "bridges", e.Name(), hostedMarker)); err != nil {
			continue
		}
		if _, err := b.startHosted(svc, e.Name(), false); err != nil && !errors.Is(err, errHostDown) {
			log.Printf("bridge host: %v", err)
		}
	}
}

// DiscordHostStatus is the state of the guild's bridge on this computer.
// Hosted false: it runs elsewhere, or nowhere.
func (b *Bridge) DiscordHostStatus(guildID string) (HostView, error) {
	if _, err := b.service(); err != nil {
		return HostView{}, err
	}
	if k := b.host().kid(guildID); k != nil {
		return k.view(), nil
	}
	return HostView{}, nil
}

// DiscordHostBegin starts the guild's bridge child on this computer for
// the wizard, making its profile the first time. Owner only.
func (b *Bridge) DiscordHostBegin(guildID string) (HostView, error) {
	svc, err := b.ownerService(guildID)
	if err != nil {
		return HostView{}, err
	}
	k, err := b.startHosted(svc, guildID, true)
	if err != nil {
		return HostView{}, err
	}
	ctx, cancel := context.WithTimeout(b.ctx, hostReady)
	defer cancel()
	select {
	case <-k.readyChan():
	case <-k.done:
	case <-ctx.Done():
	}
	return k.view(), nil
}

func (b *Bridge) hostAsk(guildID string, req hostproto.Request) (HostReply, *hostKid, error) {
	if _, err := b.ownerService(guildID); err != nil {
		return HostReply{}, nil, err
	}
	k := b.host().kid(guildID)
	if k == nil {
		return HostReply{}, nil, errHostDown
	}
	ev, err := k.ask(b.ctx, req)
	if err != nil {
		return HostReply{}, k, err
	}
	return HostReply{OK: ev.OK, Error: ev.Error, Probe: ev.Probe, Rooms: ev.Rooms, Last4: ev.Last4, Fpr: ev.Fpr}, k, nil
}

// DiscordHostCheck hands the pasted token to the child, which asks
// Discord about it and holds it until it is kept. The token is not kept
// here and not in the answer, which carries its last four only.
func (b *Bridge) DiscordHostCheck(guildID, token string) (HostReply, error) {
	r, _, err := b.hostAsk(guildID, hostproto.Request{Op: "check", Token: token})
	return r, err
}

// DiscordHostServers asks again which servers the bot is in: the wizard
// asks while it waits for the owner to add the bot.
func (b *Bridge) DiscordHostServers(guildID string) (HostReply, error) {
	r, _, err := b.hostAsk(guildID, hostproto.Request{Op: "servers"})
	return r, err
}

// DiscordHostRooms lists the channels of a server the bot is in.
func (b *Bridge) DiscordHostRooms(guildID, space string) (HostReply, error) {
	r, _, err := b.hostAsk(guildID, hostproto.Request{Op: "rooms", Space: space})
	return r, err
}

// DiscordHostKeep seals a newly checked token in the running bridge, which
// starts over with it: Replace the token.
func (b *Bridge) DiscordHostKeep(guildID string) (HostReply, error) {
	r, _, err := b.hostAsk(guildID, hostproto.Request{Op: "keep"})
	if err == nil && r.OK {
		if svc, e := b.service(); e == nil {
			markHosted(svc, guildID)
		}
	}
	return r, err
}

// hostJoinWait bounds the wait for the bridge's admission to the guild.
const hostJoinWait = 2 * time.Minute

// DiscordHostConnect finishes the wizard: the child seals the token and
// joins the guild with an invite this device mints, and once it is a
// member, this device signs the channels and the policy (StartBridge).
func (b *Bridge) DiscordHostConnect(guildID, inputJSON string) (HostReply, error) {
	svc, err := b.ownerService(guildID)
	if err != nil {
		return HostReply{}, err
	}
	var in appsvc.BridgeStartInput
	if len(inputJSON) > 1<<20 || json.Unmarshal([]byte(inputJSON), &in) != nil {
		return HostReply{}, fmt.Errorf("bad connection settings")
	}
	k := b.host().kid(guildID)
	if k == nil {
		return HostReply{}, errHostDown
	}
	k.mu.Lock()
	fpr := k.ready.Fpr
	k.mu.Unlock()
	invite := ""
	if !svc.GuildHasMember(guildID, fpr) {
		if invite, err = svc.InviteCode(guildID); err != nil {
			return HostReply{}, err
		}
	}
	ev, err := k.ask(b.ctx, hostproto.Request{Op: "keep", Invite: invite})
	if err != nil {
		return HostReply{}, err
	}
	if !ev.OK {
		return HostReply{Error: ev.Error}, nil
	}
	markHosted(svc, guildID)
	in.Bridge = ev.Fpr
	deadline := time.Now().Add(hostJoinWait)
	for !(svc.GuildHasMember(guildID, in.Bridge) && svc.IsDeclaredBot(in.Bridge)) {
		if time.Now().After(deadline) {
			return HostReply{Error: "join"}, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	p, err := svc.StartBridge(guildID, in)
	if err != nil {
		return HostReply{}, err
	}
	return HostReply{OK: true, Fpr: in.Bridge, Pol: svc.BridgePolicyFor(guildID, p.Net)}, nil
}

// DiscordConnectLine reads the line a bridge on another machine printed.
func (b *Bridge) DiscordConnectLine(guildID, line string) (*hostproto.Connect, error) {
	svc, err := b.ownerService(guildID)
	if err != nil {
		return nil, err
	}
	c, err := hostproto.DecodeConnect(line)
	if err != nil {
		return nil, err
	}
	if !svc.GuildHasMember(guildID, c.Bridge) || !svc.IsDeclaredBot(c.Bridge) {
		return nil, fmt.Errorf("the bridge hasn't joined this guild yet; run the setup command again")
	}
	return &c, nil
}

// DiscordConnectRemote finishes the wizard for a bridge on another
// machine: what the line says, and the owner's choice of channels.
func (b *Bridge) DiscordConnectRemote(guildID, line, inputJSON string) (HostReply, error) {
	svc, err := b.ownerService(guildID)
	if err != nil {
		return HostReply{}, err
	}
	c, err := b.DiscordConnectLine(guildID, line)
	if err != nil {
		return HostReply{}, err
	}
	var in appsvc.BridgeStartInput
	if len(inputJSON) > 1<<20 || json.Unmarshal([]byte(inputJSON), &in) != nil {
		return HostReply{}, fmt.Errorf("bad connection settings")
	}
	in.Bridge, in.Space, in.SpaceName = c.Bridge, c.Space, c.SpaceName
	p, err := svc.StartBridge(guildID, in)
	if err != nil {
		return HostReply{}, err
	}
	return HostReply{OK: true, Fpr: c.Bridge, Pol: svc.BridgePolicyFor(guildID, p.Net)}, nil
}
