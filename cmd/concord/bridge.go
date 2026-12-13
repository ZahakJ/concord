package main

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
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/mirror"
	"github.com/ZahakJ/concord/internal/mirror/discordnet"
)

// runBridge is `concord --bridge` (docs/DISCORD-BRIDGE.md 1.1): the headless
// core with a bot identity, the bridge runner and the Discord adapter, in a
// data directory of its own. `concord --bridge setup` stores the bot token,
// typed at this machine's terminal; it is kept sealed in this directory's
// store and nowhere else.
func runBridge(args []string) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "setup") {
		return fmt.Errorf("usage: concord --bridge [setup]")
	}
	// Every log line of this process passes the redactor: whatever prints,
	// nothing of a token's shape reaches the log (1.4).
	log.SetOutput(redactWriter{os.Stderr})
	dataDir, err := app.DataDir()
	if err != nil {
		return err
	}
	pass, err := readPassphrase()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) == 1 {
		return bridgeSetup(ctx, dataDir, pass)
	}
	// One bridge process per directory on this machine, and none in a copy
	// of the directory while the original runs (review 21, E2).
	release, err := mirror.LockDir(dataDir)
	if err != nil {
		return err
	}
	defer release()
	cfg := serviceConfig(dataDir, pass)
	cfg.Bot = true // a bridge is a bot (1.1); the owner's client marks it
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		return err
	}
	defer svc.Close()
	st := svc.BridgeState()
	raw, ok, err := st.MirrorSecret(mirror.SecretToken)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("no bot token here yet: run concord --bridge setup first")
	}
	tok, err := discordnet.ParseToken(string(raw))
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "concord bridge %s running in %s\n", svc.Fingerprint(), dataDir)

	guild, pol, err := waitForPolicy(ctx, svc)
	if err != nil {
		return err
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
			return errors.New("Discord refused the bot token: it is wrong or was reset; run concord --bridge setup with the new one")
		}
		log.Printf("bridge: problem: %s", p)
	}
	// Downloads in flight live in the bridge's own directory, under random
	// names, and nothing there outlives a start (6.2).
	tmp := filepath.Join(dataDir, "bridge-tmp")
	_ = os.RemoveAll(tmp)
	defer os.RemoveAll(tmp)
	r, err := mirror.New(mirror.Config{Guild: guild, Core: svc, State: st, Adapter: ad, Logf: log.Printf,
		TempDir: tmp, Limits: mirror.DefaultLimits})
	if err != nil {
		return err
	}
	log.Printf("bridge: mirroring Discord server %s into guild %s (instance %s)", pol.Space, guild, r.Instance())
	err = r.Run(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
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

// bridgeSetup reads the bot token without echo, checks it with Discord and
// keeps it sealed. It is shown nowhere afterwards, only its last four.
func bridgeSetup(ctx context.Context, dataDir, pass string) error {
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
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	name, err := discordnet.Verify(cctx, tok)
	if err != nil {
		return err
	}
	release, err := mirror.LockDir(dataDir)
	if err != nil {
		return err
	}
	defer release()
	cfg := serviceConfig(dataDir, pass)
	cfg.Bot = true
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		return err
	}
	defer svc.Close()
	if err := svc.BridgeState().SetMirrorSecret(mirror.SecretToken, b); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Stored the token of bot %q (ending %s). This bridge's fingerprint is %s.\n", name, tok.Last4(), svc.Fingerprint())
	return nil
}

// redactWriter runs everything written through the token redactor.
type redactWriter struct{ w io.Writer }

func (r redactWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, discordnet.Redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
