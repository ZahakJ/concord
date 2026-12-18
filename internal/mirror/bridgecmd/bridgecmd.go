// Package bridgecmd is the bridge process (docs/DISCORD-BRIDGE.md 1.1):
// `concord --bridge` at a terminal, and the child the desktop app starts
// (child.go). It is the one place outside the adapter that holds a Discord
// token, and only the two binaries' main packages import it, to run it as
// a process of its own before any account is opened (isolation_test.go in
// internal/discord). The process that holds the owner's account key runs
// none of it.
package bridgecmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/mirror"
	"github.com/ZahakJ/concord/internal/mirror/discordnet"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
)

// Env is what the process needs from the binary that runs it.
type Env struct {
	// Pass reads the keystore passphrase (CONCORD_PASSPHRASE or a prompt).
	Pass func() (string, error)
	// Config is the service configuration for a data directory.
	Config func(dataDir, pass string) app.Config
}

// Run is `concord --bridge [setup [code]]`. `setup` stores the bot token,
// typed at this machine's terminal; with an invite code from the wizard it
// also joins the guild and prints the line the wizard asks for.
func Run(args []string, env Env) error {
	if len(args) > 2 || (len(args) >= 1 && args[0] != "setup") {
		return fmt.Errorf("usage: concord --bridge [setup [code]]")
	}
	// Every log line of this process passes the redactor: whatever prints,
	// nothing of a token's shape reaches the log (1.4).
	log.SetOutput(RedactWriter{os.Stderr})
	dataDir, err := app.DataDir()
	if err != nil {
		return err
	}
	log.SetOutput(RedactWriter{logTo(dataDir)})
	pass, err := env.Pass()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) >= 1 {
		code := ""
		if len(args) == 2 {
			code = args[1]
		}
		return setup(ctx, env, dataDir, pass, code)
	}
	// One bridge process per directory on this machine, and none in a copy
	// of the directory while the original runs (review 21, E2).
	release, err := mirror.LockDir(dataDir)
	if err != nil {
		return err
	}
	defer release()
	cfg := env.Config(dataDir, pass)
	cfg.Bot = true // a bridge is a bot (1.1); the owner's client marks it
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		return err
	}
	defer svc.Close()
	tok, ok, err := storedToken(svc)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("no bot token here yet: run concord --bridge setup first")
	}
	fmt.Fprintf(os.Stderr, "concord bridge %s running in %s\n", svc.Fingerprint(), dataDir)
	err = runMirror(ctx, svc, dataDir, tok, nil, true)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// storedToken is the token sealed in this directory's store.
func storedToken(svc *app.Service) (discordnet.Token, bool, error) {
	raw, ok, err := svc.BridgeState().MirrorSecret(mirror.SecretToken)
	if err != nil || !ok {
		return discordnet.Token{}, false, err
	}
	defer clear(raw)
	tok, err := discordnet.ParseToken(string(raw))
	if err != nil {
		return discordnet.Token{}, false, err
	}
	return tok, true, nil
}

// ErrTokenRefused: Discord refused the stored token.
var ErrTokenRefused = errors.New("Discord refused the bot token: it is wrong or was reset")

// runMirror waits for the owner's policy, then mirrors until ctx ends.
// waiting, when set, is told once the policy is in hand.
//
// watch: look for the owner's end here. The app's child watches at its
// session instead (runChild), for as long as it runs.
func runMirror(ctx context.Context, svc *app.Service, dataDir string, tok discordnet.Token, waiting func(bool), watch bool) error {
	guild, pol, err := waitForPolicy(ctx, svc)
	if err != nil {
		return err
	}
	// Ended (14.1): the token is erased before Discord is asked anything.
	if pol, err = awaitLive(ctx, svc, guild, pol); err != nil {
		return err
	}
	if waiting != nil {
		waiting(false)
	}
	ad, err := discordnet.New(tok, pol.Space, log.Printf)
	if err != nil {
		return err
	}
	problems, err := ad.Check(ctx)
	if err != nil {
		return err
	}
	for _, p := range problems {
		if p == "token-invalid" {
			return ErrTokenRefused
		}
		log.Printf("bridge: problem: %s", p)
	}
	// Downloads in flight live in the bridge's own directory, under random
	// names, and nothing there outlives a start (6.2).
	tmp := filepath.Join(dataDir, "bridge-tmp")
	_ = os.RemoveAll(tmp)
	defer os.RemoveAll(tmp)
	r, err := mirror.New(mirror.Config{Guild: guild, Core: svc, State: svc.BridgeState(), Adapter: ad, Logf: log.Printf,
		TempDir: tmp, Limits: mirror.DefaultLimits})
	if err != nil {
		return err
	}
	log.Printf("bridge: mirroring Discord server %s into guild %s (instance %s)", pol.Space, guild, r.Instance())
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var ended atomic.Bool
	left := make(chan struct{})
	var leftOnce sync.Once
	if watch {
		// Stopped first, then the bridge leaves the guild; the end is
		// reported once it has, so its word goes out before this exits.
		go watchEnd(rctx, svc, func() { ended.Store(true); cancel() }, func() { leftOnce.Do(func() { close(left) }) })
	}
	err = r.Run(rctx)
	if ended.Load() {
		select {
		case <-left:
		case <-ctx.Done():
		case <-time.After(endLeaveWait):
		}
		// Erased under the lock that keeps a reconnect's token apart.
		log.Printf("bridge: the owner ended the mirror; the bot token is erased")
		return ErrMirrorEnded
	}
	return err
}

// waitForPolicy waits until a guild's policy names this account as its
// bridge: the owner signs it, and it reaches this device by sync. One
// bridge serves one guild (1.1): if more than one names it, it says so and
// stops rather than pick.
func waitForPolicy(ctx context.Context, svc *app.Service) (string, *app.BridgePolicy, error) {
	said := false
	for {
		var found []string
		var pol *app.BridgePolicy
		for _, g := range svc.Guilds() {
			if p := svc.MirrorPolicy(g.ID, "discord"); p != nil && p.Space != "" {
				found = append(found, g.ID)
				pol = p
			}
		}
		switch len(found) {
		case 1:
			return found[0], pol, nil
		case 0:
		default:
			slices.Sort(found)
			return "", nil, fmt.Errorf("%d guilds name this account as their bridge (%s); one bridge serves one guild: make a profile for each", len(found), strings.Join(found, ", "))
		}
		if !said {
			log.Printf("bridge: no guild names this account as its bridge yet; waiting (fingerprint %s)", svc.Fingerprint())
			said = true
		}
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// setup reads the bot token without echo, checks it with Discord and keeps
// it sealed. It is shown nowhere afterwards, only its last four. With an
// invite code it joins the guild, has the owner pick the server at the
// terminal, and prints the connect line for the wizard.
func setup(ctx context.Context, env Env, dataDir, pass, code string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("setup reads the token from a terminal")
	}
	fmt.Fprint(os.Stderr, "Bot token (not shown): ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	// What was typed is kept as typed once it parses; the run parses it
	// again. The Token itself never gives its secret out.
	defer clear(b)
	tok, err := discordnet.ParseToken(string(b))
	if err != nil {
		return fmt.Errorf("%s", problemText(discordnet.SetupProblem(err, string(b))))
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p, err := discordnet.ProbeToken(cctx, tok)
	if err != nil {
		return fmt.Errorf("%s", problemText(discordnet.SetupProblem(err, "")))
	}
	release, err := mirror.LockDir(dataDir)
	if err != nil {
		return err
	}
	defer release()
	cfg := env.Config(dataDir, pass)
	cfg.Bot = true
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		return err
	}
	defer svc.Close()
	if err := sealToken(svc, b); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Stored the token of bot %q (ending %s).\n", p.Name, tok.Last4())
	if !p.Content {
		fmt.Fprintln(os.Stderr, "Message Content Intent is off: turn it on under Bot in the Developer Portal, or messages arrive empty.")
	}
	if code == "" {
		fmt.Fprintf(os.Stderr, "This bridge's fingerprint is %s.\n", svc.Fingerprint())
		return nil
	}
	if err := joinGuild(ctx, svc, p.Name, code); err != nil {
		return err
	}
	space, err := pickServer(ctx, p)
	if err != nil {
		return err
	}
	rctx, rcancel := context.WithTimeout(ctx, 30*time.Second)
	defer rcancel()
	rooms, err := discordnet.ServerRooms(rctx, tok, p, space.ID)
	if err != nil {
		return fmt.Errorf("%s", problemText(discordnet.SetupProblem(err, "")))
	}
	line, err := hostproto.EncodeConnect(hostproto.Connect{Bridge: svc.Fingerprint(), Bot: p.Name, Space: space.ID, SpaceName: space.Name, Rooms: roomsOf(rooms)})
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "\nPaste this line into the wizard:")
	fmt.Println(line)
	fmt.Fprintln(os.Stderr, "\nThen start the mirror here with: concord --bridge")
	return nil
}

// joinGuild joins with the wizard's invite code and names the bridge
// after its bot.
func joinGuild(ctx context.Context, svc *app.Service, name, code string) error {
	if _, err := svc.JoinViaInvite(strings.TrimSpace(code)); err != nil {
		return fmt.Errorf("joining the guild: %w", err)
	}
	if name != "" {
		_ = svc.SetDisplayName(name)
	}
	return nil
}

// pickServer has the owner choose a server by its number in a list.
func pickServer(ctx context.Context, p discordnet.Probe) (discordnet.Server, error) {
	switch len(p.Servers) {
	case 0:
		return discordnet.Server{}, fmt.Errorf("the bot is in no server yet; add it with %s and run setup again", p.Invite)
	case 1:
		return p.Servers[0], nil
	}
	for i, s := range p.Servers {
		fmt.Fprintf(os.Stderr, "  %d. %s\n", i+1, s.Name)
	}
	fmt.Fprint(os.Stderr, "Which server? ")
	var n int
	if _, err := fmt.Fscan(os.Stdin, &n); err != nil || n < 1 || n > len(p.Servers) {
		return discordnet.Server{}, errors.New("no server chosen")
	}
	return p.Servers[n-1], nil
}

// problemText is a setup problem in words, for the terminal.
func problemText(code string) string {
	switch code {
	case "token-shape":
		return "that doesn't look like a bot token: it is the long text shown after Reset Token, in three parts joined by dots"
	case "token-app-id", "token-secret":
		return "that is the application's ID or secret; the token is on the Bot page, under Reset Token"
	case "token-user":
		return "that is a personal account's token; Concord only works with a bot"
	case "token-invalid":
		return "Discord doesn't accept this token; it may have been reset since you copied it"
	case "network":
		return "can't reach Discord from this machine"
	case "not-in-server":
		return "the bot is not in that server"
	}
	return "something unexpected went wrong talking to Discord"
}

// RedactWriter runs everything written through the token redactor.
type RedactWriter struct{ W io.Writer }

func (r RedactWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.W, discordnet.Redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// roomsOf is the server's channels as the wizard lists them.
func roomsOf(sp mirror.Space) []hostproto.Room {
	out := make([]hostproto.Room, 0, len(sp.Rooms))
	for _, r := range sp.Rooms {
		out = append(out, hostproto.Room{ID: string(r.ID), Name: r.Name, Kind: r.Kind, Private: r.Private, Tags: r.Tags})
	}
	return out
}
