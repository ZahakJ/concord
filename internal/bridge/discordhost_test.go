package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
)

// Not a real token: the shape of one, made up for these tests.
const hostTestToken = "MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.abcdefghijklmnopqrstuvwxyz0123456789ABCD"

// The test binary stands in for the bridge child when this is set: it
// speaks the child's side of hostproto without opening a profile or
// talking to Discord.
func init() {
	mode := os.Getenv("CONCORD_TEST_BRIDGE_CHILD")
	if mode == "" {
		return
	}
	if f, err := os.OpenFile(os.Getenv("CONCORD_TEST_BRIDGE_STARTS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, "start")
		f.Close()
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), hostproto.MaxLine)
	if !sc.Scan() {
		os.Exit(1)
	}
	send := func(ev hostproto.Event) { b, _ := json.Marshal(ev); fmt.Println(string(b)) }
	if mode == "long" {
		// A line past the bound on each pipe, before anything else.
		junk := strings.Repeat("x", hostproto.MaxLine+4096)
		fmt.Println(junk)
		fmt.Fprintln(os.Stderr, junk)
	}
	send(hostproto.Event{T: "ready", Fpr: "ABCD EFGH IJKL MNOP", HasToken: true, Last4: "…ABCD"})
	switch mode {
	case "deaf":
		// Stuck: it does not end when its stdin closes.
		time.Sleep(time.Hour)
	case "hostile":
		// What a child taken over through Discord could answer.
		for sc.Scan() {
			var req hostproto.Request
			_ = json.Unmarshal(sc.Bytes(), &req)
			send(hostproto.Event{T: "reply", ID: req.ID, OK: true, Error: "<img src=x onerror=alert(1)>", Fpr: "<b>",
				Last4: strings.Repeat("A", 80),
				Probe: &hostproto.Probe{Name: "Bot", AppID: "1100000000000000009&permissions=8",
					Invite:  "https://discord.com/oauth2/authorize?client_id=1100000000000000009&permissions=8&scope=bot+applications.commands",
					Servers: []hostproto.Server{{ID: "1300000000000000001", Name: "Benzene", Icon: "a_hash"}, {ID: "../x", Name: "bad"}}},
				Rooms: []hostproto.Room{{ID: "1400000000000000001", Name: "general", Kind: "text"}, {ID: "javascript:1", Name: "x", Kind: "text"},
					{ID: "1400000000000000002", Name: "odd", Kind: "<script>"}}})
		}
		os.Exit(0)
	case "die":
		time.Sleep(20 * time.Millisecond)
		os.Exit(1)
	case "refused":
		os.Exit(hostproto.ExitTokenRefused)
	case "ended":
		// It read the owner's end and erased its token (14.1); it stays
		// until the app closes its stdin.
		send(hostproto.Event{T: "run", State: "stopped", Error: "ended"})
	}
	for sc.Scan() {
		var req hostproto.Request
		_ = json.Unmarshal(sc.Bytes(), &req)
		if mode == "careless" {
			// What a crash could print past the child's own redactor.
			fmt.Fprintf(os.Stderr, "panic: something held %s\n", req.Token)
		}
		send(hostproto.Event{T: "reply", ID: req.ID, OK: true, Last4: "…ABCD"})
	}
	os.Exit(0)
}

func testHost(t *testing.T, mode string) (*discordHost, string) {
	t.Helper()
	dir := t.TempDir()
	starts := filepath.Join(dir, "starts")
	h := newDiscordHost()
	h.backoffMin = 20 * time.Millisecond
	h.cmd = func(home string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(childEnv(os.Environ(), home), "CONCORD_TEST_BRIDGE_CHILD="+mode, "CONCORD_TEST_BRIDGE_STARTS="+starts)
		return cmd, nil
	}
	t.Cleanup(h.stopAll)
	return h, starts
}

func startsIn(path string) int {
	b, _ := os.ReadFile(path)
	return strings.Count(string(b), "start")
}

func waitUntil(t *testing.T, d time.Duration, f func() bool, what string) {
	t.Helper()
	end := time.Now().Add(d)
	for !f() {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A child that dies is started again, each time after a longer pause.
func TestHostRestartsDeadChild(t *testing.T) {
	h, starts := testHost(t, "die")
	k := h.start("g1", t.TempDir(), "pass", nil)
	waitUntil(t, 20*time.Second, func() bool { return startsIn(starts) >= 4 }, "four starts")
	v := k.view()
	if v.Restarts < 3 || !v.Hosted {
		t.Fatalf("after deaths: %+v", v)
	}
	// The pause grows: 20, 40, 80 ms ... so four starts took at least 140ms
	// of waiting, and a fifth comes no sooner than 160ms after the fourth.
	k.stop()
	<-k.done
	n := startsIn(starts)
	time.Sleep(300 * time.Millisecond)
	if startsIn(starts) != n {
		t.Fatal("a stopped bridge was started again")
	}
	if k.view().State != "stopped" {
		t.Fatalf("state after stop: %+v", k.view())
	}
}

// A token Discord refused is not retried: the child waits for a new one.
func TestHostTokenRefusedStops(t *testing.T) {
	h, starts := testHost(t, "refused")
	k := h.start("g1", t.TempDir(), "pass", nil)
	<-k.done
	time.Sleep(100 * time.Millisecond)
	if v := k.view(); v.State != "stopped" || v.Problem != "token-invalid" || startsIn(starts) != 1 {
		t.Fatalf("a refused token: %+v, %d starts", v, startsIn(starts))
	}
	// The wizard's new token starts it afresh.
	if k2 := h.start("g1", t.TempDir(), "pass", nil); k2 == k {
		t.Fatal("a stopped bridge was not replaced")
	}
}

// Requests reach the child and answers come back; closing stdin ends it.
func TestHostAskAndStop(t *testing.T) {
	h, _ := testHost(t, "serve")
	k := h.start("g1", t.TempDir(), "pass", nil)
	ev, err := k.ask(context.Background(), hostproto.Request{Op: "servers"})
	if err != nil || !ev.OK {
		t.Fatalf("ask: %+v %v", ev, err)
	}
	if v := k.view(); v.Fpr == "" || v.Last4 != "…ABCD" || v.Since == 0 {
		t.Fatalf("view: %+v", v)
	}
	k.stop()
	select {
	case <-k.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the child outlived its stdin")
	}
}

// The token passes to the child and nowhere else: not into this process's
// log, even when the child prints it, and not into the answer.
func TestHostTokenNeverLogged(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	h, _ := testHost(t, "careless")
	k := h.start("g1", t.TempDir(), "pass", nil)
	ev, err := k.ask(context.Background(), hostproto.Request{Op: "check", Token: hostTestToken})
	if err != nil || !ev.OK {
		t.Fatalf("check: %+v %v", ev, err)
	}
	b, _ := json.Marshal(HostReply{OK: ev.OK, Last4: ev.Last4})
	k.stop()
	<-k.done
	mu.Lock()
	logged := buf.String()
	mu.Unlock()
	if !strings.Contains(logged, "bridge child: panic") {
		t.Fatalf("the child's stderr was not logged: %q", logged)
	}
	for name, s := range map[string]string{"log": logged, "answer": string(b)} {
		if strings.Contains(s, hostTestToken) || strings.Contains(s, "abcdefghijklmnopqrstuvwxyz0123456789") {
			t.Fatalf("the token reached the %s: %q", name, s)
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The child gets its own profile and never the app's passphrase.
func TestChildEnvIsolated(t *testing.T) {
	env := childEnv([]string{"PATH=/bin", "CONCORD_HOME=/owner", "CONCORD_PASSPHRASE=secret", "CONCORD_PASSPHRASE_FILE=/owner/pass.txt"}, "/owner/bridges/g")
	got := strings.Join(env, "\n")
	if strings.Contains(got, "secret") || strings.Contains(got, "pass.txt") || strings.Contains(got, "CONCORD_HOME=/owner\n") || !strings.HasSuffix(got, "CONCORD_HOME=/owner/bridges/g") {
		t.Fatalf("child env: %q", env)
	}
}

// Nobody but the guild's owner reaches the wizard's methods.
func TestDiscordHostOwnerOnly(t *testing.T) {
	b := New(context.Background())
	if _, err := b.DiscordHostBegin("g1"); err == nil {
		t.Fatal("a locked app started a bridge")
	}
	svc, err := appsvc.Start(context.Background(), appsvc.Config{DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	b = Attach(context.Background(), svc)
	other, err := svc.CreateGuild("Mine")
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"begin":   func() error { _, err := b.DiscordHostBegin("someone-elses"); return err },
		"check":   func() error { _, err := b.DiscordHostCheck("someone-elses", hostTestToken); return err },
		"connect": func() error { _, err := b.DiscordHostConnect("someone-elses", "{}"); return err },
		"remote":  func() error { _, err := b.DiscordConnectRemote("someone-elses", "x", "{}"); return err },
		"path":    func() error { _, err := b.DiscordHostBegin("../" + other.ID); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "owner") {
			t.Errorf("%s on a guild this account does not own: %v", name, err)
		}
	}
}

// What the child answers is taken by its shape: the invite link is made on
// this side with exactly the two reading permissions, whatever link and
// application id the child sent, and codes, ids and kinds outside their
// shape do not reach the page.
func TestHostTakesChildByShape(t *testing.T) {
	h, _ := testHost(t, "hostile")
	k := h.start("g1", t.TempDir(), "pass", nil)
	ev, err := k.ask(context.Background(), hostproto.Request{Op: "check", Token: hostTestToken})
	if err != nil {
		t.Fatal(err)
	}
	if ev.Probe == nil || ev.Probe.AppID != "" || ev.Probe.Invite != "" {
		t.Fatalf("a bad application id made a link: %+v", ev.Probe)
	}
	if len(ev.Probe.Servers) != 1 || ev.Probe.Servers[0].ID != "1300000000000000001" || ev.Probe.Servers[0].Icon != "" {
		t.Fatalf("servers: %+v", ev.Probe.Servers)
	}
	if ev.Error != "unexpected" || ev.Fpr != "" || len(ev.Last4) > 8 {
		t.Fatalf("free text passed: error %q fpr %q last4 %q", ev.Error, ev.Fpr, ev.Last4)
	}
	if len(ev.Rooms) != 2 || ev.Rooms[0].Kind != "text" || ev.Rooms[1].Kind != "" {
		t.Fatalf("rooms: %+v", ev.Rooms)
	}
	// A good application id gets this side's link, not the child's.
	got, _ := cleanEvent(hostproto.Event{T: "reply", Probe: &hostproto.Probe{AppID: "1100000000000000009",
		Invite: "https://discord.com/oauth2/authorize?client_id=1100000000000000009&permissions=8&scope=bot"}})
	if want := "https://discord.com/oauth2/authorize?client_id=1100000000000000009&permissions=66560&scope=bot"; got.Probe.Invite != want {
		t.Fatalf("invite link %q, want %q", got.Probe.Invite, want)
	}
	if _, ok := cleanEvent(hostproto.Event{T: "run", State: "<b>"}); ok {
		t.Fatal("an unknown state was taken")
	}
}

// A line past the bound on either pipe is passed over: the child is not
// left blocked on a full pipe, and what it says next is heard.
func TestHostSurvivesLongLine(t *testing.T) {
	h, _ := testHost(t, "long")
	k := h.start("g1", t.TempDir(), "pass", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ev, err := k.ask(ctx, hostproto.Request{Op: "servers"})
	if err != nil || !ev.OK {
		t.Fatalf("after a long line: %+v %v", ev, err)
	}
}

// A child that does not end when its stdin closes is killed after the
// grace: none outlives a stop.
func TestHostKillsDeafChild(t *testing.T) {
	h, _ := testHost(t, "deaf")
	h.grace = 200 * time.Millisecond
	k := h.start("g1", t.TempDir(), "pass", nil)
	select {
	case <-k.readyChan():
	case <-time.After(20 * time.Second):
		t.Fatal("the child never said ready")
	}
	k.stop()
	select {
	case <-k.done:
	case <-time.After(10 * time.Second):
		t.Fatal("a child that ignored its stdin outlived the stop")
	}
}

// Once the session ended nothing starts until the next one: a start on its
// way when the app locked runs no child behind the lock.
func TestHostStartsNothingAfterSessionEnd(t *testing.T) {
	h, starts := testHost(t, "serve")
	h.stopAll()
	if k := h.start("g1", t.TempDir(), "pass", nil); k != nil {
		t.Fatal("a bridge started after the session ended")
	}
	time.Sleep(100 * time.Millisecond)
	if n := startsIn(starts); n != 0 {
		t.Fatalf("%d children ran behind the lock", n)
	}
	h.open()
	if k := h.start("g1", t.TempDir(), "pass", nil); k == nil {
		t.Fatal("no bridge at the next session")
	}
}

// An erase does not wait out the grace: the children are dead when killAll
// returns, so none writes into a directory being removed.
func TestHostKillAllForErase(t *testing.T) {
	h, _ := testHost(t, "deaf")
	k := h.start("g1", t.TempDir(), "pass", nil)
	select {
	case <-k.readyChan():
	case <-time.After(20 * time.Second):
		t.Fatal("the child never said ready")
	}
	h.killAll()
	select {
	case <-k.done:
	default:
		t.Fatal("a child was alive after killAll")
	}
	if h.start("g1", t.TempDir(), "pass", nil) != nil {
		t.Fatal("a bridge started after the erase")
	}
}

// Replace token: a bot that is not in the mirrored server is not kept.
func TestReplaceTokenNeedsTheMirroredServer(t *testing.T) {
	p := &hostproto.Probe{Servers: []hostproto.Server{{ID: "1300000000000000001", Name: "Benzene"}}}
	if !botInServer(p, "1300000000000000001") {
		t.Fatal("the bot in the mirrored server was refused")
	}
	if botInServer(p, "1300000000000000002") || botInServer(nil, "1300000000000000001") || botInServer(p, "") {
		t.Fatal("a bot outside the mirrored server was kept")
	}
}

// The child still starts after the updater parked this image as .bak and
// deleted it: the installed copy at the original path is run.
func TestChildExeAfterUpdate(t *testing.T) {
	have := map[string]bool{"/opt/concord/concord": true}
	exists := func(p string) bool { return have[p] }
	if got := existingExe("/opt/concord/concord.bak", exists); got != "/opt/concord/concord" {
		t.Fatalf("a deleted .bak: %s", got)
	}
	have["/opt/concord/concord.bak"] = true
	if got := existingExe("/opt/concord/concord.bak", exists); got != "/opt/concord/concord.bak" {
		t.Fatalf("the running image, still there: %s", got)
	}
	if exe, err := childExe(); err != nil || exe == "" {
		t.Fatalf("childExe: %q %v", exe, err)
	}
}

// A child that says the owner ended its mirror is stopped, not started
// again, and its hosted marker goes, so no unlock starts it; its directory
// stays.
func TestHostStopsEndedChild(t *testing.T) {
	h, starts := testHost(t, "ended")
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, hostedMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	k := h.start("g1", home, "pass", nil)
	select {
	case <-k.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the ended child was not stopped")
	}
	if !k.endedHere() {
		t.Fatalf("view: %+v", k.view())
	}
	if _, err := os.Stat(filepath.Join(home, hostedMarker)); !os.IsNotExist(err) {
		t.Fatalf("the hosted marker outlived the end: %v", err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("the bridge's directory went with the end: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if startsIn(starts) != 1 {
		t.Fatalf("an ended bridge was started again: %d starts", startsIn(starts))
	}
}
