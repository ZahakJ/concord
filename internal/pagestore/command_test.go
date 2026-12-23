package pagestore

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// TestNodeRefusesWithoutSocial: the store role, and every operator command,
// refuses to start unless Social is switched on; it is off by default.
// Every case names the test listener and runs under a short deadline, so a
// regression of the switch fails here, at once, on 127.0.0.1 with a port
// the kernel picks (and TestMain's listenCheck refuses any other address).
func TestNodeRefusesWithoutSocial(t *testing.T) {
	dir := t.TempDir()
	var out, errb bytes.Buffer
	for _, args := range [][]string{
		{"--listen", testListen},
		{"--listen", testListen, "store", "code"},
		{"--listen", testListen, "--role", "store"},
	} {
		for _, v := range []string{"", "0", "true", "yes"} {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := Command(c, args, dir, env(map[string]string{"CONCORD_SOCIAL": v}), &out, &errb)
			cancel()
			if !errors.Is(err, ErrSocialOff) {
				t.Fatalf("CONCORD_SOCIAL=%q %v: %v", v, args, err)
			}
		}
	}
	if out.Len() != 0 {
		t.Fatalf("printed %q with Social off", out.String())
	}
}

// TestDefaultListenIsLoopback: with no --listen, the node listens on
// loopback; a public listener is the operator's explicit choice (§3.5:
// devices reach a store through a relay). Read from the flag set, without
// starting anything.
func TestDefaultListenIsLoopback(t *testing.T) {
	fs, _, _, listen, relays, _ := nodeFlags("x", io.Discard)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	// No relay unless the operator names one (slice 3b).
	if *relays != "" {
		t.Fatalf("default --relay %q, want none", *relays)
	}
	a, err := ma.NewMultiaddr(*listen)
	if err != nil {
		t.Fatal(err)
	}
	ip, err := manet.ToIP(a)
	if err != nil || !ip.IsLoopback() {
		t.Fatalf("default listen %s is not loopback", *listen)
	}
	if !strings.Contains(NodeUsage, *listen) {
		t.Fatalf("usage does not name the default %s", *listen)
	}
}

// TestTestsListenOnlyOnLoopbackZero: the guard TestMain installs refuses
// every address but 127.0.0.1 with a kernel-picked port, and NewHost asks
// it before listening. Checked on the guard itself and on a host that
// listens where tests may: nothing here listens anywhere else.
func TestTestsListenOnlyOnLoopbackZero(t *testing.T) {
	for _, bad := range []string{"/ip4/0.0.0.0/tcp/4002", "/ip4/0.0.0.0/tcp/0", "/ip6/::/tcp/0", "/ip4/127.0.0.1/tcp/4002", DefaultListen, "/ip4/192.0.2.1/tcp/0"} {
		if onlyLoopbackZero([]ma.Multiaddr{ma.StringCast(bad)}) == nil {
			t.Fatalf("the guard lets a test listen on %s", bad)
		}
	}
	if onlyLoopbackZero([]ma.Multiaddr{ma.StringCast(testListen)}) != nil {
		t.Fatal("the guard refuses the test listener")
	}
	var seen []string
	prev := listenCheck
	if prev == nil {
		t.Fatal("NewHost did not ask the guard: listenCheck unset")
	}
	listenCheck = func(addrs []ma.Multiaddr) error {
		for _, a := range addrs {
			seen = append(seen, a.String())
		}
		return prev(addrs)
	}
	defer func() { listenCheck = prev }()
	priv, err := NodeKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHost(priv, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	if len(seen) != 1 || seen[0] != testListen {
		t.Fatalf("NewHost did not ask the guard: %v", seen)
	}
	// Every host a test makes listens on testListen or nowhere, and every
	// --listen a test passes is testListen.
	files, _ := filepath.Glob("*_test.go")
	// (Built from pieces, so these lines do not match themselves.)
	hosts := regexp.MustCompile(`New(?:` + `Relayed)?Host\(([^()]*)\)`)
	flags := regexp.MustCompile(`"--` + `listen",\s*([^,}\]]+)`)
	inline := regexp.MustCompile(`"--` + `listen=`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range hosts.FindAllSubmatch(b, -1) {
			arg := string(m[1])
			// The listen argument is the second: nil or testListen.
			args := strings.Split(arg, ",")
			if len(args) < 2 || strings.TrimSpace(args[1]) != "nil" && strings.TrimSpace(args[1]) != "[]string{testListen}" {
				t.Errorf("%s: a host made with (%s)", f, arg)
			}
		}
		for _, m := range flags.FindAllSubmatch(b, -1) {
			if strings.TrimSpace(string(m[1])) != "testListen" {
				t.Errorf("%s: --listen %s", f, m[1])
			}
		}
		if inline.Match(b) {
			t.Errorf("%s: a --listen=address flag; pass testListen as its own argument", f)
		}
	}
}

// TestNodeCommand: with Social on, the operator commands act on the disk,
// the token switch makes a token key once and shows its id, and the node
// runs until stopped.
func TestNodeCommand(t *testing.T) {
	dir := t.TempDir()
	on := map[string]string{"CONCORD_SOCIAL": "1"}
	var out, errb bytes.Buffer
	if err := Command(context.Background(), []string{"store", "code"}, dir, env(on), &out, &errb); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), codePrefix) {
		t.Fatalf("store code printed %q", out.String())
	}
	if err := Command(context.Background(), []string{"--role", "fanout"}, dir, env(on), &out, &errb); err == nil {
		t.Fatal("an unbuilt role started")
	}
	if err := Command(context.Background(), []string{"store", "rm", "nothex"}, dir, env(on), &out, &errb); err == nil {
		t.Fatal("rm of a bad id")
	}
	if err := Command(context.Background(), []string{"store", "key"}, dir, env(on), &out, &errb); err == nil {
		t.Fatal("store key with the token off")
	}
	if _, err := os.Stat(filepath.Join(dir, tokenKeyFile)); !os.IsNotExist(err) {
		t.Fatalf("a token key was made with the token off: %v", err)
	}
	tok := map[string]string{"CONCORD_SOCIAL": "1", "CONCORD_STORE_TOKEN": "1"}
	if err := Command(context.Background(), []string{"store", "list"}, dir, env(tok), &out, &errb); err != nil {
		t.Fatalf("the token switch: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dir, tokenKeyFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token.key: %v", err)
	}
	var ids [2]string
	for i := range ids {
		out.Reset()
		if err := Command(context.Background(), []string{"store", "key"}, dir, env(tok), &out, &errb); err != nil {
			t.Fatal(err)
		}
		ids[i], _, _ = strings.Cut(out.String(), "\n")
	}
	if len(ids[0]) != 64 || ids[0] != ids[1] {
		t.Fatalf("store key printed %q then %q", ids[0], ids[1])
	}
	// With the token on, a code names the key (review 2b F1).
	out.Reset()
	if err := Command(context.Background(), []string{"store", "code"}, dir, env(tok), &out, &errb); err != nil {
		t.Fatal(err)
	}
	code, _, _ := strings.Cut(out.String(), "\n")
	if want, ok := CodeKeyID(code); !ok || hex.EncodeToString(want[:]) != ids[0][:32] {
		t.Fatalf("store code with the token on printed %q", code)
	}
	bad := map[string]string{"CONCORD_SOCIAL": "1", "CONCORD_STORE_DAILY_GB": "0"}
	if err := Command(context.Background(), []string{"store", "list"}, dir, env(bad), &out, &errb); err == nil {
		t.Fatal("a zero egress cap was taken")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	out.Reset()
	go func() {
		done <- Command(ctx, []string{"--listen", testListen}, dir, env(on), &out, &errb)
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "role store") {
		t.Fatalf("node printed %q", out.String())
	}
}
