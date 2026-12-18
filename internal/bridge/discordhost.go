package bridge

import (
	"bufio"
	"bytes"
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
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	// hostGrace is how long a stopped child has to end by itself, once its
	// stdin is closed, before it is killed.
	hostGrace = 10 * time.Second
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
	// backoffMin is hostBackoffMin but for tests; grace is hostGrace.
	backoffMin time.Duration
	grace      time.Duration
	// off: the session ended. Nothing starts until the next one opens it,
	// so a start that was on its way when the app locked runs no child.
	off bool
}

func newDiscordHost() *discordHost {
	return &discordHost{kids: map[string]*hostKid{}, cmd: childCommand, backoffMin: hostBackoffMin, grace: hostGrace}
}

// childCommand is this binary as a bridge child in home.
func childCommand(home string) (*exec.Cmd, error) {
	exe, err := childExe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, hostproto.ChildFlag)
	cmd.Env = childEnv(os.Environ(), home)
	return cmd, nil
}

// childExe is the image the child runs: this one, so parent and child
// speak the same protocol. After a self-update the running image was
// renamed to <exe>.bak, and the updater may since have deleted it
// (review 38). On Linux /proc/self/exe runs this image even then; elsewhere
// the path is used while it exists, and the installed copy beside it after.
func childExe() (string, error) {
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/proc/self/exe"); err == nil {
			return "/proc/self/exe", nil
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return existingExe(exe, func(p string) bool { _, err := os.Stat(p); return err == nil }), nil
}

// existingExe is exe, or when it is gone, the path it had before the
// updater parked it as .bak (or .old).
func existingExe(exe string, exists func(string) bool) string {
	if exists(exe) {
		return exe
	}
	if orig := strings.TrimSuffix(strings.TrimSuffix(exe, ".old"), ".bak"); orig != exe && exists(orig) {
		return orig
	}
	return exe
}

// childEnv is the app's environment with the profile and passphrase
// variables replaced: the child opens its own directory and nothing else.
func childEnv(env []string, home string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		// CONCORD_PASSPHRASE_FILE names the file the web build reads the
		// owner's passphrase from: the child is told neither it nor where
		// it is kept.
		if strings.HasPrefix(kv, "CONCORD_HOME=") || strings.HasPrefix(kv, "CONCORD_PASSPHRASE=") ||
			strings.HasPrefix(kv, "CONCORD_PASSPHRASE_FILE=") {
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
	proc     *os.Process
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

// start runs a child for guildID, unless one runs already. It returns nil
// when the session has ended (stopAll): nothing starts behind a locked app.
func (h *discordHost) start(guildID, home, pass string, bootstrap []string) *hostKid {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.off {
		return nil
	}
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

// stopAll stops every child: the session ended. No other starts until open.
func (h *discordHost) stopAll() {
	h.mu.Lock()
	kids := h.kids
	h.kids = map[string]*hostKid{}
	h.off = true
	h.mu.Unlock()
	for _, k := range kids {
		k.stop()
	}
}

// killAll is stopAll for an erase: the children are killed at once and
// waited for, so none writes into its directory while it is removed.
func (h *discordHost) killAll() {
	h.mu.Lock()
	kids := h.kids
	h.kids = map[string]*hostKid{}
	h.off = true
	h.mu.Unlock()
	for _, k := range kids {
		k.stop()
		k.mu.Lock()
		p := k.proc
		k.mu.Unlock()
		if p != nil {
			_ = p.Kill()
		}
	}
	end := time.After(5 * time.Second)
	for _, k := range kids {
		select {
		case <-k.done:
		case <-end:
			return
		}
	}
}

// open lets children start again: a session began.
func (h *discordHost) open() {
	h.mu.Lock()
	h.off = false
	h.mu.Unlock()
}

// stop closes the child's stdin, which ends it, and starts no other. A
// child that has not ended by itself after the grace is killed: one stuck
// in a call does not go on running, with its store open and its token in
// memory, behind an app that locked.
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
	go func() {
		select {
		case <-k.done:
		case <-time.After(k.h.grace):
			k.mu.Lock()
			p := k.proc
			k.mu.Unlock()
			if p != nil {
				_ = p.Kill()
			}
		}
	}()
}

// ended stops a child whose mirror the owner ended and takes away its
// hosted marker. Its directory stays: the keys that keep a reconnect's ids
// the same are in it, and its token is gone.
func (k *hostKid) ended() {
	if err := os.Remove(filepath.Join(k.home, hostedMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("bridge host: %v", err)
	}
	k.stop()
}

// endedHere reports whether the guild's child has said its mirror ended.
func (k *hostKid) endedHere() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.problem == "ended"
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
	k.stdin, k.proc, k.alive, k.since, k.problem = stdin, cmd.Process, true, time.Now(), ""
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
	k.stdin, k.proc = nil, nil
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

// eachLine calls fn with every line of r. A line longer than max is passed
// over, not fatal: the reading goes on to the end of the stream, so a child
// that wrote one is neither left blocked on a full pipe nor unheard after.
func eachLine(r io.Reader, max int, fn func([]byte)) {
	br := bufio.NewReaderSize(r, 64*1024)
	var buf []byte
	over := false
	for {
		part, err := br.ReadSlice('\n')
		if !over {
			if len(buf)+len(part) > max {
				over, buf = true, buf[:0]
			} else {
				buf = append(buf, part...)
			}
		}
		switch err {
		case bufio.ErrBufferFull:
		case nil:
			if !over {
				fn(bytes.TrimRight(buf, "\r\n"))
			}
			buf, over = buf[:0], false
		default:
			if !over && len(buf) > 0 {
				fn(buf)
			}
			return
		}
	}
}

// read takes the child's events.
func (k *hostKid) read(r io.Reader) {
	eachLine(r, hostproto.MaxLine, func(line []byte) {
		var ev hostproto.Event
		if json.Unmarshal(line, &ev) != nil {
			return
		}
		ev, ok := cleanEvent(ev)
		if !ok {
			return
		}
		k.mu.Lock()
		defer k.mu.Unlock()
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
				if ev.Error == "ended" {
					// The owner ended the mirror and the child erased its
					// token (DISCORD-BRIDGE 14.1): it stops, and no unlock
					// starts it again.
					go k.ended()
				}
			}
		case "reply":
			if ch, ok := k.waiters[ev.ID]; ok {
				ch <- ev
				delete(k.waiters, ev.ID)
			}
		}
	})
}

// What the child says is taken by its shape only. The child is the process
// that reads Discord, and this one holds the owner's account: an answer is
// a problem code, ids, and names the page draws as text, and the link the
// owner follows to add the bot is made here, never taken from the child.
var (
	hostCodeShape  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	hostIDShape    = regexp.MustCompile(`^[0-9]{17,20}$`)
	hostFprShape   = regexp.MustCompile(`^[A-Za-z0-9 ]{16,80}$`)
	hostRunStates  = map[string]bool{"waiting": true, "running": true, "stopped": true}
	hostRoomKinds  = map[string]bool{"": true, "text": true, "announcement": true, "forum": true}
	hostMaxName    = 256
	hostMaxServers = 200
	hostMaxRooms   = 1000
	hostMaxTags    = 64
)

// hostInviteLink is the link that adds the application's bot to a server:
// View Channels and Read Message History (66560), the bot scope, and
// nothing else (9.2, step 4).
func hostInviteLink(appID string) string {
	if !hostIDShape.MatchString(appID) {
		return ""
	}
	return "https://discord.com/oauth2/authorize?client_id=" + appID + "&permissions=66560&scope=bot"
}

// clip cuts s to at most n bytes, on a character.
func clip(s string, n int) string {
	if !utf8.ValidString(s) {
		return ""
	}
	for len(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// cleanEvent is ev with everything outside its shape dropped; false for an
// event this side does not know.
func cleanEvent(ev hostproto.Event) (hostproto.Event, bool) {
	switch ev.T {
	case "ready", "reply":
	case "run":
		if !hostRunStates[ev.State] {
			return ev, false
		}
	default:
		return ev, false
	}
	if ev.Error != "" && !hostCodeShape.MatchString(ev.Error) {
		ev.Error = "unexpected"
	}
	if ev.Fpr != "" && !hostFprShape.MatchString(ev.Fpr) {
		ev.Fpr = ""
	}
	ev.Last4 = clip(ev.Last4, 8)
	if p := ev.Probe; p != nil {
		out := &hostproto.Probe{Name: clip(p.Name, hostMaxName), Content: p.Content, Servers: []hostproto.Server{}}
		if hostIDShape.MatchString(p.AppID) {
			out.AppID = p.AppID
		}
		out.Invite = hostInviteLink(out.AppID)
		for _, sv := range p.Servers {
			if hostIDShape.MatchString(sv.ID) && len(out.Servers) < hostMaxServers {
				// No icon: the page draws none, and is given no name of a
				// file on Discord's hosts to draw.
				out.Servers = append(out.Servers, hostproto.Server{ID: sv.ID, Name: clip(sv.Name, hostMaxName)})
			}
		}
		ev.Probe = out
	}
	if ev.Rooms != nil {
		rooms := make([]hostproto.Room, 0, len(ev.Rooms))
		for _, r := range ev.Rooms {
			if !hostIDShape.MatchString(r.ID) || len(rooms) >= hostMaxRooms {
				continue
			}
			if !hostRoomKinds[r.Kind] {
				r.Kind = ""
			}
			r.Name = clip(r.Name, hostMaxName)
			if len(r.Tags) > hostMaxTags {
				r.Tags = r.Tags[:hostMaxTags]
			}
			for i := range r.Tags {
				r.Tags[i] = clip(r.Tags[i], hostMaxName)
			}
			rooms = append(rooms, r)
		}
		ev.Rooms = rooms
	}
	return ev, true
}

// tokenish is anything long enough to be a token, in a line from the
// child's stderr. The child redacts its own log; this is the second lock,
// for what the runtime prints past the logger (a crash).
var tokenish = regexp.MustCompile(`[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{20,}`)

func logChild(r io.Reader) {
	eachLine(r, hostproto.MaxLine, func(line []byte) {
		log.Printf("bridge child: %s", tokenish.ReplaceAllString(string(line), "[redacted]"))
	})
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
	k := b.host().start(guildID, home, string(raw), appsvc.LoadNetConfig(svc.Home()).Bootstrap)
	if k == nil {
		return nil, errHostDown
	}
	// Once the child says who it is, the owner's device knows its bridge
	// runs here, and takes its correspondence without asking
	// (DISCORD-BRIDGE 15.2).
	go func() {
		select {
		case <-k.readyChan():
			if f := k.view().Fpr; f != "" {
				svc.SetHostedBridge(guildID, f)
			}
		case <-time.After(10 * time.Minute):
		}
	}()
	return k, nil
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
	svc, err := b.ownerService(guildID)
	if err != nil {
		return HostReply{}, err
	}
	// A new token must be a bot in the server the guild mirrors: a token
	// of another bot would leave the mirror reading nothing (review 38).
	if pol := svc.MirrorPolicy(guildID, "discord"); pol != nil && pol.Space != "" {
		r, _, err := b.hostAsk(guildID, hostproto.Request{Op: "servers"})
		if err != nil || !r.OK {
			return r, err
		}
		if !botInServer(r.Probe, pol.Space) {
			return HostReply{Error: "not-in-server"}, nil
		}
	}
	r, _, err := b.hostAsk(guildID, hostproto.Request{Op: "keep"})
	if err == nil && r.OK {
		if svc, e := b.service(); e == nil {
			markHosted(svc, guildID)
		}
	}
	return r, err
}

// botInServer reports whether the bot a probe describes is in space.
func botInServer(p *hostproto.Probe, space string) bool {
	if p == nil || space == "" {
		return false
	}
	for _, sv := range p.Servers {
		if sv.ID == space {
			return true
		}
	}
	return false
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
	// An invite on every connect: a bridge that left at an end may still
	// be on this roster if its word did not arrive, and the child joins
	// only when it holds no guild.
	invite, err := svc.InviteCode(guildID)
	if err != nil {
		return HostReply{}, err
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
