package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/invitesrpc"
	"github.com/ZahakJ/concord/internal/launchsock"
)

// concord invites: the owner's side of personal invites
// (docs/PERSONAL-INVITES.md 6.1). It runs on the device that hosts the
// invites, the one that mints them, and opens its profile as the other
// commands do. The outbox and the event files are local, unauthenticated
// files: they are made 0600 in a directory of 0700, and an event is a
// request the registry may refuse.

const invitesUsage = `usage:
  concord invites plan    --guild G [--min-messages 10] [--exclude FILE]    > plan.tsv
  concord invites mint    --guild G --plan plan.tsv --out outbox.jsonl [--expires 30d] [--link-base URL]
  concord invites status  --guild G [--json]
  concord invites revoke  --guild G [--remove] <discord user id | invite id>
  concord invites reissue --guild G --out outbox.jsonl [--unlink] [--expires 30d] <discord user id>
  concord invites confirm --guild G <discord user id | invite id>
  concord invites events  --in events.jsonl
  concord invites watch   --guild G --out events-out.jsonl [--once]

plan lists every archived author; the owner edits it. Lines starting with #
are left out by mint. mint writes one line per invite to the outbox, the only
place an invite's link exists on this machine. revoke cancels an invite that
is still out, or unlinks one that was redeemed (--remove also puts the account
out of the guild). reissue supersedes a person's newest invite (--unlink ends
its link now). confirm marks a link confirmed by hand, for an invite delivered
by hand. events applies Binary's events (sent, failed, decline, confirm,
dispute) where the registry allows them. watch writes each redemption once,
for Binary to send the confirmation message, and keeps this device online to
host the invites until interrupted.
`

func runInvites(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, invitesUsage)
		return 0
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("concord invites "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	guild := fs.String("guild", "", "")
	minMsgs := fs.Int64("min-messages", 10, "")
	exclude := fs.String("exclude", "", "")
	planFile := fs.String("plan", "", "")
	outFile := fs.String("out", "", "")
	inFile := fs.String("in", "", "")
	expires := fs.String("expires", "30d", "")
	linkBase := fs.String("link-base", "", "")
	asJSON := fs.Bool("json", false, "")
	remove := fs.Bool("remove", false, "")
	unlink := fs.Bool("unlink", false, "")
	once := fs.Bool("once", false, "")
	var pos []string
	for {
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "concord invites %s: %v\n", sub, err)
			fmt.Fprint(stderr, invitesUsage)
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	need := map[string]int{"plan": 0, "mint": 0, "status": 0, "revoke": 1, "reissue": 1, "confirm": 1, "events": 0, "watch": 0}
	n, known := need[sub]
	if !known || len(pos) != n {
		fmt.Fprint(stderr, invitesUsage)
		return 2
	}
	if sub != "events" && *guild == "" {
		fmt.Fprintf(stderr, "concord invites %s: --guild is required\n", sub)
		return 2
	}
	life, err := parseLife(*expires)
	if err != nil {
		fmt.Fprintln(stderr, "concord invites:", err)
		return 2
	}
	// Files are checked before the profile opens: nothing is minted into a
	// place anyone else can read.
	switch sub {
	case "mint", "reissue", "watch":
		if *outFile == "" {
			fmt.Fprintf(stderr, "concord invites %s: --out is required\n", sub)
			return 2
		}
		if err := privateDir(filepath.Dir(*outFile)); err != nil {
			fmt.Fprintln(stderr, "concord invites:", err)
			return 1
		}
	case "events":
		if *inFile == "" {
			fmt.Fprintln(stderr, "concord invites events: --in is required")
			return 2
		}
	}
	if sub == "mint" && *planFile == "" {
		fmt.Fprintln(stderr, "concord invites mint: --plan is required")
		return 2
	}

	svc, ctx, stop, remote, err := openInvitesProfile(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "concord:", err)
		return 1
	}
	defer stop()
	gid := ""
	if *guild != "" {
		if gid, err = findGuildID(svc, *guild); err != nil {
			fmt.Fprintln(stderr, "concord invites:", err)
			return 1
		}
	}
	err = nil
	switch sub {
	case "plan":
		err = invitesPlan(svc, gid, *minMsgs, *exclude, stdout)
	case "mint":
		err = invitesMint(svc, gid, *planFile, *outFile, life, *linkBase, stdout)
	case "status":
		err = invitesStatus(svc, gid, *asJSON, stdout)
	case "revoke":
		var st app.InviteStatusView
		if st, err = svc.InvitesRevoke(gid, pos[0], *remove); err == nil {
			fmt.Fprintf(stdout, "%s %s: %s\n", st.IID, st.DiscordUser, st.Status)
		}
	case "reissue":
		var line app.InviteOutboxLine
		// A minted invite is written out even when what follows the mint
		// failed: the line is its only copy, and the rest is reconciled
		// by the next command or watch pass.
		line, err = svc.InvitesReissue(gid, pos[0], *unlink, life, *linkBase)
		if line.IID != "" {
			if werr := appendJSONLines(*outFile, []any{line}); werr != nil {
				err = werr
			} else {
				fmt.Fprintf(stdout, "re-issued for %s as %s\n", line.DiscordUser, line.IID)
			}
		}
	case "confirm":
		err = svc.InvitesConfirm(gid, pos[0])
	case "events":
		err = invitesEvents(svc, *inFile, stdout, stderr)
	case "watch":
		err = invitesWatch(ctx, svc, gid, *outFile, *once)
	}
	if err != nil {
		fmt.Fprintln(stderr, "concord invites:", err)
		return 1
	}
	// As a send does: linger so a table edition reaches whoever is online.
	// The running app stays online, so a step it took needs no lingering.
	if !remote && (sub == "revoke" || sub == "reissue" || sub == "confirm" || sub == "events") {
		select {
		case <-ctx.Done():
		case <-time.After(sendLinger):
		}
	}
	return 0
}

var lifeRe = regexp.MustCompile(`^([0-9]{1,3})([dh])$`)

func parseLife(s string) (time.Duration, error) {
	m := lifeRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("--expires is a number of days or hours, as 30d or 12h")
	}
	n, _ := strconv.Atoi(m[1])
	if m[2] == "d" {
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.Duration(n) * time.Hour, nil
}

// privateDir makes dir if it is missing, with mode 0700, and refuses one
// that others can enter.
func privateDir(dir string) error {
	if dir == "" {
		dir = "."
	}
	fi, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s can be read by other users (mode %o); the outbox holds live invites: chmod 700 it, or choose another directory", dir, fi.Mode().Perm())
	}
	return nil
}

// appendJSONLines appends one JSON line per value to a 0600 file.
func appendJSONLines(path string, vals []any) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is readable by other users; chmod 600 it", path)
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, v := range vals {
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// openInvitesProfile opens the profile for the invites commands: alone, or,
// when the app has it open, through the app's launch socket
// (internal/invitesrpc), so that the steps run on the app's own state. remote
// says which.
func openInvitesProfile(stderr io.Writer) (svc invitesrpc.Backend, ctx context.Context, stop func(), remote bool, err error) {
	dataDir, err := app.DataDir()
	if err != nil {
		return nil, nil, nil, false, err
	}
	ks, err := app.KeystorePath()
	if err != nil {
		return nil, nil, nil, false, err
	}
	if _, err := os.Stat(ks); err != nil {
		return nil, nil, nil, false, fmt.Errorf("no Concord profile in %s", dataDir)
	}
	if os.Getenv("CONCORD_LOG") != "1" {
		log.SetOutput(io.Discard)
	}
	// Alone on the profile, or through the app: beside a running app a
	// second copy of its state would write the guild's link table and its
	// group (review 28).
	release, err := app.LockProfile(dataDir)
	if errors.Is(err, app.ErrProfileInUse) {
		return openThroughApp(dataDir, err)
	}
	if err != nil {
		return nil, nil, nil, false, err
	}
	pass, err := readPassphrase()
	if err != nil {
		release()
		return nil, nil, nil, false, err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	s, err := app.Start(ctx, serviceConfig(dataDir, pass))
	if err != nil {
		cancel()
		release()
		return nil, nil, nil, false, err
	}
	return s, ctx, func() { _ = s.Close(); cancel(); release() }, false, nil
}

// openThroughApp reaches the app holding dataDir over its launch socket.
// Where there is none (the app listens on a unix socket, or it is a build
// without one), the refusal inUse stands.
func openThroughApp(dataDir string, inUse error) (invitesrpc.Backend, context.Context, func(), bool, error) {
	addr := os.Getenv("CONCORD_WEB_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	client, ok := launchsock.Client(launchsock.RunDir(), addr)
	if !ok {
		return nil, nil, nil, false, inUse
	}
	// Each step has the time it needs; the launch client's own two seconds
	// are for a launch code.
	client.Timeout = 10 * time.Minute
	// The passphrase opens the keystore here and never crosses the socket:
	// the app is shown only a proof made with the key it unlocks.
	pass, err := readPassphrase()
	if err != nil {
		return nil, nil, nil, false, err
	}
	key, err := app.InvitesRouteKeyFromKeystore(dataDir, pass)
	if err != nil {
		return nil, nil, nil, false, err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	c, err := invitesrpc.Dial(ctx, client, dataDir, key)
	if err != nil {
		cancel()
		return nil, nil, nil, false, err
	}
	return c, ctx, func() { _ = c.Close(); cancel() }, true, nil
}

func findGuildID(svc invitesrpc.Backend, ref string) (string, error) {
	var hits []string
	for _, g := range svc.Guilds() {
		if g.Kind != "" {
			continue
		}
		if g.ID == ref {
			return g.ID, nil
		}
		if strings.EqualFold(g.Name, ref) {
			hits = append(hits, g.ID)
		}
	}
	switch len(hits) {
	case 0:
		return "", fmt.Errorf("no guild named %q here", ref)
	case 1:
		return hits[0], nil
	}
	return "", fmt.Errorf("%d guilds are named %q; give the guild id", len(hits), ref)
}

func invitesPlan(svc invitesrpc.Backend, gid string, minMsgs int64, excludeFile string, w io.Writer) error {
	exclude := map[string]bool{}
	if excludeFile != "" {
		b, err := os.ReadFile(excludeFile)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(strings.SplitN(l, "#", 2)[0]); l != "" {
				exclude[strings.ToLower(l)] = true
			}
		}
	}
	rows, err := svc.InvitesPlan(gid, minMsgs, exclude)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "# discord_user\tdiscord_name\tdisplay\tmessages\tfirst\troles")
	fmt.Fprintln(w, "# Lines starting with # are not invited. Roles, optional: Name=#rrggbb|Other")
	for _, r := range rows {
		first := ""
		if r.First > 0 {
			first = time.Unix(r.First, 0).UTC().Format("2006-01-02")
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%d\t%s\t", r.DiscordUser, cleanLine(r.DiscordName), cleanLine(r.Display), r.Messages, first)
		if r.Skip != "" {
			line = "# " + line + "\t(" + r.Skip + ")"
		}
		if r.Twin != "" {
			fmt.Fprintf(w, "# same name and picture as %q: separate them at import, or a consent cannot tell them apart\n", cleanLine(r.Twin))
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

// readPlan is the plan file's invited lines: the Discord user and, if given,
// the roles column.
func readPlan(path string) ([]app.InviteMintSpec, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []app.InviteMintSpec
	for i, l := range strings.Split(string(b), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		cols := strings.Split(l, "\t")
		spec := app.InviteMintSpec{DiscordUser: strings.TrimSpace(cols[0])}
		if len(cols) >= 6 && strings.TrimSpace(cols[5]) != "" {
			for _, r := range strings.Split(cols[5], "|") {
				name, color, _ := strings.Cut(strings.TrimSpace(r), "=")
				if name != "" {
					spec.Roles = append(spec.Roles, app.InviteRole(name, color))
				}
			}
		}
		if spec.DiscordUser == "" {
			return nil, fmt.Errorf("%s:%d: no Discord user id", path, i+1)
		}
		out = append(out, spec)
	}
	return out, nil
}

func invitesMint(svc invitesrpc.Backend, gid, planFile, outFile string, life time.Duration, linkBase string, w io.Writer) error {
	specs, err := readPlan(planFile)
	if err != nil {
		return err
	}
	lines, err := svc.InvitesMint(gid, specs, life, linkBase)
	vals := make([]any, len(lines))
	for i, l := range lines {
		vals[i] = l
	}
	if werr := appendJSONLines(outFile, vals); werr != nil {
		return werr
	}
	fmt.Fprintf(w, "minted %d invites into %s\n", len(lines), outFile)
	return err
}

func invitesStatus(svc invitesrpc.Backend, gid string, asJSON bool, w io.Writer) error {
	rows, err := svc.InvitesStatus(gid)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(w)
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return nil
	}
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "DISCORD\tNAME\tSTATUS\tMEMBER\tNOTE\tINVITE")
	for _, r := range rows {
		var note []string
		if r.Conflict {
			note = append(note, "two keys on this persona: shown unlinked until you decide")
		}
		if r.Contested > 0 {
			note = append(note, fmt.Sprintf("contested: %d other key(s) tried it", r.Contested))
		}
		if r.ConfirmedBy == "owner" {
			note = append(note, "confirmed by hand")
		}
		if r.Removed {
			note = append(note, "account removed")
		}
		if r.Status == "dead" {
			note = append(note, "issued before a restore or a host move: re-issue")
		}
		if r.Note != "" {
			note = append(note, cleanLine(r.Note))
		}
		member := r.Member
		if len(member) > 9 {
			member = member[:9]
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.DiscordUser, cleanLine(r.DiscordName), r.Status, member, strings.Join(note, "; "), r.IID)
	}
	return tw.Flush()
}

func invitesEvents(svc invitesrpc.Backend, path string, stdout, stderr io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s can be written by other users; chmod 600 it", path)
	}
	sc := bufio.NewScanner(io.LimitReader(f, 16<<20))
	applied, refused := 0, 0
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		var ev app.InviteEvent
		if err := json.Unmarshal([]byte(text), &ev); err != nil {
			fmt.Fprintf(stderr, "line %d: not an event: %v\n", line, err)
			refused++
			continue
		}
		what, err := svc.ApplyInviteEvent(ev)
		if err != nil {
			fmt.Fprintf(stderr, "line %d: %v\n", line, err)
			refused++
			continue
		}
		fmt.Fprintf(stdout, "%s %s: %s\n", ev.IID, ev.DiscordUser, what)
		applied++
	}
	if err := sc.Err(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%d applied, %d refused\n", applied, refused)
	return nil
}

func invitesWatch(ctx context.Context, svc invitesrpc.Backend, gid, outFile string, once bool) error {
	for {
		// A removal or table edition that failed earlier is finished here;
		// a failure now is said and tried again on the next pass.
		if err := svc.InvitesReconcile(gid); err != nil {
			fmt.Fprintln(os.Stderr, "concord invites watch:", err)
		}
		evs, err := svc.InvitesRedeemedSince(gid)
		if err != nil {
			return err
		}
		if len(evs) > 0 {
			vals := make([]any, len(evs))
			for i, e := range evs {
				vals[i] = e
			}
			if err := appendJSONLines(outFile, vals); err != nil {
				return err
			}
		}
		if once {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
}
