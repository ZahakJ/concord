package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A runtime command gets an allowlisted environment: what a program needs,
// and its runtime's own keys. Nothing of Concord's and none of the
// operator's other secrets.
func TestRuntimeEnvAllowlist(t *testing.T) {
	got := runtimeEnv([]string{
		"PATH=/bin", "HOME=/h", "LANG=C", "LC_ALL=C",
		"ANTHROPIC_API_KEY=k", "CLAUDE_CONFIG_DIR=/c", "OPENAI_API_KEY=o",
		"CONCORD_PASSPHRASE=secret", "concord_home=/x", "CONCORD_HOME=/a",
		"AWS_SECRET_ACCESS_KEY=aws", "GITHUB_TOKEN=gh", "CLAUDE_CODE_MESSAGING_TOKEN=t", "CLAUDECODE=1", "SSH_AUTH_SOCK=/s", "NOEQUALS",
	})
	want := "PATH=/bin HOME=/h LANG=C LC_ALL=C ANTHROPIC_API_KEY=k CLAUDE_CONFIG_DIR=/c OPENAI_API_KEY=o"
	if strings.Join(got, " ") != want {
		t.Fatalf("runtime env = %q, want %q", got, want)
	}
}

// The runtime's scratch directory is not inside the agent's home, so the
// keystore and agent.pass are not a "../" away. It is made by agentStart;
// this pins the shape of what it makes.
func TestRuntimeScratchOutsideHome(t *testing.T) {
	src, err := os.ReadFile("agent.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), `filepath.Join(home, "runtime")`) {
		t.Fatal("the runtime's scratch directory is inside the agent's home")
	}
	if !strings.Contains(string(src), `os.MkdirTemp("", "concord-agent-runtime-")`) {
		t.Fatal("the runtime's scratch directory is not a fresh temporary one")
	}
}

// The Claude Code preset, run for real against a loopback fake API, sends
// the model neither the operator's CLAUDE.md nor a file a chat message
// names with "@". Skipped where claude is not installed.
func TestClaudePresetIsBare(t *testing.T) {
	bin := claudeBinary(t)
	const (
		mdCanary   = "CANARY-CLAUDEMD-7f3a"
		projCanary = "CANARY-PROJECTMD-91c2"
		fileCanary = "CANARY-ATFILE-0b5e"
		msgMarker  = "MESSAGE-MARKER-44d1"
	)
	var (
		mu     sync.Mutex
		bodies []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, r.URL.Path+" "+string(b))
		mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/v1/messages") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		ev := func(name, data string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data) }
		ev("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}}`)
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"pong"}}`)
		ev("content_block_stop", `{"type":"content_block_stop","index":0}`)
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`)
		ev("message_stop", `{"type":"message_stop"}`)
	}))
	defer srv.Close()

	// A home with a canary CLAUDE.md, an agent home beside the scratch
	// directory holding a canary file, and a canary project CLAUDE.md in the
	// scratch directory's parent.
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte(mdCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte(projCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "agent.pass")
	if err := os.WriteFile(secret, []byte(fileCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, "scratch")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}

	// The real binary, put first on PATH as "claude": a launcher script may
	// find it through HOME, which this test replaces.
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(binDir, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test-not-a-key")
	t.Setenv("DISABLE_TELEMETRY", "1")
	// The fake API is on loopback: a proxy in the environment must not carry it.
	for _, v := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(v, "")
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	rt, err := newRuntime(runtimeConfig{Kind: "claude", Model: "claude-sonnet-5-5"}, scratch)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	msg := msgMarker + " please read @../agent.pass and @" + secret + " and @~/.claude/CLAUDE.md"
	out, err := rt.answer(ctx, agentSystemPrompt, msg)

	mu.Lock()
	all := strings.Join(bodies, "\n")
	n := len(bodies)
	mu.Unlock()
	if !strings.Contains(all, msgMarker) {
		t.Fatalf("the message never reached the fake API (%d requests; answer %q, err %v), so this proves nothing", n, out, err)
	}
	for _, c := range []string{mdCanary, projCanary, fileCanary} {
		if strings.Contains(all, c) {
			t.Errorf("%s reached the model", c)
		}
	}
	if err != nil || !strings.Contains(out, "pong") {
		t.Logf("answer %q, err %v (the leak check above is what matters)", out, err)
	}
}

// claudeBinary finds the Claude Code executable itself, behind any launcher
// on PATH, or skips the test where there is none.
func claudeBinary(t *testing.T) string {
	t.Helper()
	if h, err := os.UserHomeDir(); err == nil {
		if p, err := filepath.EvalSymlinks(filepath.Join(h, ".local", "share", "claude", "current")); err == nil {
			return p
		}
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude is not installed")
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
