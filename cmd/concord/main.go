// Command concord is the Concord entry point.
//
// The Wails desktop GUI is the primary front end, but it depends on native
// WebView libraries (webkit2gtk on Linux) that may not be installed on every
// machine. To keep the core independently runnable and testable, this binary
// also supports headless modes that drive the same internal/app Service the
// GUI will bind to:
//
//	concord --status   boot identity, print fingerprint/PeerID, exit
//	concord --serve    boot identity + networking, discover LAN peers, run
//	concord --bot      boot identity + networking, speak JSON lines on
//	                   stdin/stdout for a script (docs/BOTS.md)
//	concord agent      a bot with an owner and an AI runtime (agent.go)
//
// Passphrase handling: the passphrase is read from a hidden terminal prompt, or
// from CONCORD_PASSPHRASE when there is no TTY (CI / local multi-peer scripts).
// The GUI will prompt for it in-app.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/cli"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mirror/bridgecmd"
	"github.com/ZahakJ/concord/internal/pagestore"
	"golang.org/x/term"
)

const usage = `Usage: concord [--status | --serve | --bot | --bridge [setup] | --node | --version | --help]
       concord <command> [options] [arguments]

Runs Concord without a window: for your terminal, servers, scripts and bots.

Commands (concord <command> --help for more):
  chats      your conversations, unread first, with counts
  read       the latest messages in a chat
  send       send a message          reply   reply to a message
  react      react to a message      edit    change one of your messages
  search     search every chat       watch   follow new messages live
  rpcs       the methods a bot may call  call  call one (docs/BOTS.md)
  invites    a guild owner's personal invites (docs/PERSONAL-INVITES.md)
  agent      run an AI agent with its own account, paired to you in the app

Flags:
  --status   unlock (or create) the identity, print its fingerprint and exit;
             the default when no flag is given
  --serve    unlock the identity, join the network and run until interrupted,
             with a small command prompt on stdin
  --bot      unlock the identity, join the network and speak newline-delimited
             JSON on stdin/stdout (docs/BOTS.md)
  --allow    with --bot: the actions it may take, as command and method
             names, or "all"; the default is the typed commands and no call
  --allow-file  with --bot: read the --allow list from a file
  --bridge   run this profile as a guild's Discord bridge (docs/DISCORD-BRIDGE.md);
             --bridge setup asks for the bot token and keeps it sealed here
  --node     run this machine as a node with the role store, for Social pages;
             off unless CONCORD_SOCIAL=1 (concord --node --help)
  --version  print the version and exit
  --help     print this help and exit

Environment:
  CONCORD_PASSPHRASE    the identity's passphrase; required when stdin is not a
                        terminal, otherwise it is asked for. Never given on
                        the command line, which the process list shows
  CONCORD_HOME          keep the profile in this directory instead of the
                        default concord folder in the user config directory
  CONCORD_BOOTSTRAP     comma-separated rendezvous multiaddrs to bootstrap from
  CONCORD_DISABLE_MDNS  set to 1 to stop finding peers on the local network
  CONCORD_UNLISTED      set to 1 to stay out of the rendezvous listing: reach
                        your contacts by peer ID instead (docs/UNLISTED.md).
                        The rendezvous then sees which peer IDs you look up
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == "invites" {
		os.Exit(runInvites(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && rpcCommands[os.Args[1]] {
		os.Exit(runRPCCommand(os.Args[1], os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && chatCommands[os.Args[1]] {
		os.Exit(runChatCommand(os.Args[1], os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	// --bridge takes a word after it (setup), which the flag parser would
	// refuse as an argument; it is the whole command line, so it goes here.
	if len(os.Args) > 1 && (os.Args[1] == "--bridge" || os.Args[1] == "-bridge") {
		if err := runBridge(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "concord:", err)
			os.Exit(1)
		}
		return
	}
	// --node takes words after it too (store rm <id>, …).
	if len(os.Args) > 1 && (os.Args[1] == "--node" || os.Args[1] == "-node") {
		if err := runNode(os.Args[2:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			fmt.Fprintln(os.Stderr, "concord:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		os.Exit(runAgentCommand(os.Args[2:]))
	}
	fs := flag.NewFlagSet("concord", flag.ContinueOnError)
	serve := fs.Bool("serve", false, "boot identity + networking and run until interrupted (headless)")
	botMode := fs.Bool("bot", false, "boot identity + networking and speak newline-delimited JSON on stdin/stdout (see docs/BOTS.md)")
	bridgeMode := fs.Bool("bridge", false, "run this profile as a guild's Discord bridge; `--bridge setup` stores the bot token (see docs/DISCORD-BRIDGE.md)")
	allowFlag := fs.String("allow", "", "with --bot: the actions this bot may take, comma-separated command and method names, or \"all\" (default: the typed commands; see docs/BOTS.md)")
	allowFile := fs.String("allow-file", "", "with --bot: read the --allow list from this file")
	fs.Bool("status", false, "boot identity and print status, then exit (default mode)")
	if done, code := cli.Parse(fs, os.Args[1:], "headless", usage, os.Stdout, os.Stderr); done {
		os.Exit(code)
	}

	var err error
	switch {
	case *bridgeMode:
		err = runBridge(fs.Args())
	case *botMode:
		err = runBot(*allowFlag, *allowFile)
	case *serve:
		err = runServe()
	default:
		err = runStatus()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "concord:", err)
		os.Exit(1)
	}
}

// runStatus boots only the identity layer and reports it.
func runStatus() error {
	ksPath, err := app.KeystorePath()
	if err != nil {
		return err
	}
	pass, err := readPassphrase()
	if err != nil {
		return err
	}
	id, created, err := identity.LoadOrCreate(ksPath, pass)
	if err != nil {
		return err
	}
	if created {
		fmt.Println("Created a new Concord identity.")
	} else {
		fmt.Println("Loaded existing Concord identity.")
	}
	fmt.Println("Keystore:    ", ksPath)
	fmt.Println("Fingerprint: ", id.Fingerprint())
	return nil
}

// runServe brings up the full Service and logs peer presence until Ctrl-C.
func runServe() error {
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

	svc, err := app.Start(ctx, serviceConfig(dataDir, pass))
	if err != nil {
		return err
	}
	defer svc.Close()

	fmt.Println("Concord node running (mDNS LAN discovery on).")
	return runREPL(ctx, svc)
}

// serviceConfig is the Service configuration every headless mode shares,
// including the environment overrides local multi-peer scripts rely on.
func serviceConfig(dataDir, pass string) app.Config {
	cfg := app.Config{DataDir: dataDir, Passphrase: pass}
	if bs := os.Getenv("CONCORD_BOOTSTRAP"); bs != "" {
		cfg.BootstrapPeers = strings.Split(bs, ",")
	}
	if os.Getenv("CONCORD_DISABLE_MDNS") == "1" {
		cfg.DisableMDNS = true
	}
	if os.Getenv("CONCORD_UNLISTED") == "1" {
		cfg.Unlisted = true
	}
	return cfg
}

// readPassphrase reads the keystore passphrase without echoing it, falling back
// to the CONCORD_PASSPHRASE environment variable when stdin is not a terminal.
func readPassphrase() (string, error) {
	if env := os.Getenv("CONCORD_PASSPHRASE"); env != "" {
		return env, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("no TTY and CONCORD_PASSPHRASE is unset")
	}
	// The prompt is not output: on stderr, so `concord read … > file` holds
	// only what was read.
	fmt.Fprint(os.Stderr, "Passphrase: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if len(b) == 0 {
		return "", fmt.Errorf("passphrase must not be empty")
	}
	return string(b), nil
}

// runNode is `concord --node`: the guild-node store role for Social pages,
// off unless CONCORD_SOCIAL=1 (internal/pagestore, docs/SOCIAL.md §3.2). It
// has no account and asks for no passphrase; its data is node/ in the
// profile directory unless --dir says otherwise.
func runNode(args []string) error {
	dir := ""
	if d, err := app.DataDir(); err == nil {
		dir = filepath.Join(d, "node")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return pagestore.Command(ctx, args, dir, os.Getenv, os.Stdout, os.Stderr)
}

// runBridge is `concord --bridge` (internal/mirror/bridgecmd).
func runBridge(args []string) error {
	return bridgecmd.Run(args, bridgecmd.Env{Pass: readPassphrase, Config: serviceConfig})
}
