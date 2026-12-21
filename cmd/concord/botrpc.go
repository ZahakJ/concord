package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ZahakJ/concord/internal/app"

	"github.com/ZahakJ/concord/internal/bridge"
)

// A bot can call any method the app's page calls ("call"), through the same
// Dispatch and the same permission checks as a person's client
// (internal/bridge/botrpc.go decides which methods are open to bots at all).
// On top of that the operator says, when starting the bot, which actions this
// bot may take: --allow or --allow-file. Nothing the bot reads or is sent can
// change the list; it is fixed for the life of the process, and it is
// checked before a command reaches the Service, so a guild permission the
// bot holds does not open an action the operator left off.

// typedCommands are the bot's own commands, the set every bot had before
// "call". Without --allow a bot may use these and no "call".
var typedCommands = []string{
	"list", "send", "attach", "react", "fetch", "join", "members", "name", "dm", "verify",
	"group", "icon", "timer", "bio", "status", "avatar", "presence",
	"edit", "delete", "pin", "unpin", "poll", "vote", "history", "replies", "threads", "thread",
	"typing", "leave", "search", "read", "nick", "block", "unblock", "invite",
	"kick", "ban", "unban", "mute", "unmute",
}

// alwaysAllowed are answered whatever the list: stopping, and asking what
// the list permits.
var alwaysAllowed = map[string]bool{"quit": true, "rpcs": true}

// allowlist is the operator's list of actions: typed command names
// (lowercase) and method names for "call" (as BotRPCs spells them).
type allowlist struct {
	all   bool // every typed command and every method open to bots
	names map[string]bool
}

func defaultAllow() allowlist {
	a := allowlist{names: map[string]bool{}}
	for _, c := range typedCommands {
		a.names[c] = true
	}
	return a
}

// parseAllow reads a list of names separated by commas, spaces or newlines;
// "#" starts a comment to the end of its line. "all" is everything a bot may
// do; "default" is the typed commands. A name that is neither a typed command
// nor a method open to bots is an error, so a typo cannot pass for a choice.
func parseAllow(spec string) (allowlist, error) {
	a := allowlist{names: map[string]bool{}}
	typed := map[string]bool{}
	for _, c := range typedCommands {
		typed[c] = true
	}
	var lines []string
	for _, l := range strings.Split(spec, "\n") {
		if i := strings.Index(l, "#"); i >= 0 {
			l = l[:i]
		}
		lines = append(lines, l)
	}
	fields := strings.FieldsFunc(strings.Join(lines, " "), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\r'
	})
	if len(fields) == 0 {
		return a, errors.New("--allow: the list is empty")
	}
	for _, f := range fields {
		switch {
		case f == "all":
			a.all = true
		case f == "default":
			for c := range typed {
				a.names[c] = true
			}
		case typed[f]:
			// Exact match only: "Members" is the core method, not the typed
			// command "members", and granting one must not grant the other.
			a.names[f] = true
		default:
			if ok, why := bridge.BotRPC(f); !ok {
				return a, fmt.Errorf("--allow: %s: %s", f, why)
			}
			a.names[f] = true
		}
	}
	return a, nil
}

// loadAllow reads the operator's choice: the flag, or the file, or neither
// (the typed commands).
func loadAllow(flagVal, file string) (allowlist, error) {
	switch {
	case flagVal != "" && file != "":
		return allowlist{}, errors.New("give --allow or --allow-file, not both")
	case flagVal != "":
		return parseAllow(flagVal)
	case file != "":
		raw, err := os.ReadFile(file)
		if err != nil {
			return allowlist{}, fmt.Errorf("--allow-file: %w", err)
		}
		return parseAllow(string(raw))
	}
	return defaultAllow(), nil
}

// permits reports whether the operator allowed c.
func (a allowlist) permits(c botCommand) bool {
	if alwaysAllowed[c.Cmd] {
		return true
	}
	if c.Cmd == "call" {
		if ok, _ := bridge.BotRPC(c.Method); !ok {
			return true // refused by the call itself, with the reason
		}
		return a.all || a.names[c.Method]
	}
	return a.all || a.names[c.Cmd]
}

// permitsMethod reports whether "call" may name method.
func (a allowlist) permitsMethod(method string) bool {
	return a.all || a.names[method]
}

// summary is the list as "ready" reports it.
func (a allowlist) summary() []string {
	if a.all {
		return []string{"all"}
	}
	out := make([]string, 0, len(a.names))
	for n := range a.names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// rpcCaller is what "call" and "rpcs" need: the bridge over the bot's own
// Service (bridge.Attach), or a fake in tests.
type rpcCaller interface {
	DispatchBot(method string, args json.RawMessage) (any, error)
}

// handleRPC runs "call" and "rpcs". ok is false for any other command.
func (b *bot) handleRPC(c botCommand) (ok bool) {
	switch c.Cmd {
	case "call":
		if b.rpc == nil {
			b.fail(c.ID, errors.New("call: this build's bot cannot call methods"))
			return true
		}
		v, err := b.rpc.DispatchBot(c.Method, c.Args)
		if err != nil {
			b.fail(c.ID, err)
			return true
		}
		b.reply(c.ID, map[string]any{"type": "result", "method": c.Method, "result": b.guestRows(v)})
		return true
	case "rpcs":
		out := []bridge.RPCInfo{}
		for _, r := range bridge.BotRPCs() {
			if b.allow.permitsMethod(r.Name) {
				out = append(out, r)
			}
		}
		b.reply(c.ID, map[string]any{"type": "rpcs", "rpcs": out, "allow": b.allow.summary()})
		return true
	}
	return false
}

// rpcCommands are the one-shot forms, run as "concord call ..." and
// "concord rpcs".
var rpcCommands = map[string]bool{"call": true, "rpcs": true}

const rpcUsage = `usage:
  concord rpcs                    list the methods open to bots, with their arguments
  concord call [--allow LIST | --allow-file FILE] METHOD [ARGS]
                                  call one, as the bot's "call" does; ARGS is a JSON
                                  array in order or an object naming them

The same --allow list as "concord --bot" applies: without one, no method may
be called. Use --allow all for every method open to bots.
`

// runRPCCommand runs "concord rpcs" and "concord call" on the profile in
// CONCORD_HOME, which it opens and never creates.
func runRPCCommand(cmd string, args []string, stdout, stderr io.Writer) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if cmd == "rpcs" {
		if len(args) > 0 {
			fmt.Fprint(stderr, rpcUsage)
			return 2
		}
		_ = enc.Encode(bridge.BotRPCs())
		return 0
	}
	fs := flag.NewFlagSet("concord call", flag.ContinueOnError)
	fs.SetOutput(stderr)
	allowFlag := fs.String("allow", "", "the methods this call may use, or \"all\"")
	allowFile := fs.String("allow-file", "", "read the --allow list from this file")
	fs.Usage = func() { fmt.Fprint(stderr, rpcUsage) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fmt.Fprint(stderr, rpcUsage)
		return 2
	}
	method := fs.Arg(0)
	var raw json.RawMessage
	if fs.NArg() == 2 {
		raw = json.RawMessage(fs.Arg(1))
		if !json.Valid(raw) {
			fmt.Fprintln(stderr, "concord: call: ARGS is not JSON")
			return 2
		}
	}
	allow, err := loadAllow(*allowFlag, *allowFile)
	if err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 2
	}
	if ok, why := bridge.BotRPC(method); !ok {
		fmt.Fprintf(stderr, "concord: %s is not open to bots: %s\n", method, why)
		return 1
	}
	if !allow.permitsMethod(method) {
		fmt.Fprintf(stderr, "concord: %s is not on the --allow list\n", method)
		return 1
	}
	dataDir, err := app.DataDir()
	if err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 1
	}
	if ks, err := app.KeystorePath(); err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 1
	} else if _, err := os.Stat(ks); err != nil {
		fmt.Fprintf(stderr, "concord: no Concord profile in %s; set one up with concord --status\n", dataDir)
		return 1
	}
	if os.Getenv("CONCORD_LOG") != "1" {
		log.SetOutput(io.Discard)
	}
	pass, err := readPassphrase()
	if err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := serviceConfig(dataDir, pass)
	cfg.Bot = true
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 1
	}
	defer svc.Close()
	v, err := bridge.Attach(ctx, svc).DispatchBot(method, raw)
	if err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 1
	}
	// A guest's line is reported under its own identity here too (guestRows).
	_ = enc.Encode(map[string]any{"method": method, "result": newBot(svc).guestRows(v)})
	// As a send does: linger so what the call announced reaches whoever is
	// connected before the process ends.
	select {
	case <-ctx.Done():
	case <-time.After(sendLinger):
	}
	return 0
}
