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
	send(hostproto.Event{T: "ready", Fpr: "ABCD EFGH IJKL MNOP", HasToken: true, Last4: "…ABCD"})
	switch mode {
	case "die":
		time.Sleep(20 * time.Millisecond)
		os.Exit(1)
	case "refused":
		os.Exit(hostproto.ExitTokenRefused)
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
	env := childEnv([]string{"PATH=/bin", "CONCORD_HOME=/owner", "CONCORD_PASSPHRASE=secret"}, "/owner/bridges/g")
	got := strings.Join(env, "\n")
	if strings.Contains(got, "secret") || strings.Contains(got, "CONCORD_HOME=/owner\n") || !strings.HasSuffix(got, "CONCORD_HOME=/owner/bridges/g") {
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
