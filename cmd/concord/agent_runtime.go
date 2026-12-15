package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// A runtime is what an agent thinks with: it is given one chat message and
// returns one reply. Whatever it is, the same three things hold.
//
//   - The message is data. It goes to a command on standard input and to a
//     server in a request body. It is never an argument and never passes
//     through a shell, so nothing in it can become a flag or a command.
//   - The command is started bare: in an empty directory of its own outside
//     the agent's directory (so the agent's keystore and passphrase are not
//     a "../" away), and with an environment built from a short allowlist
//     (runtimeEnv): nothing of Concord's, and none of the operator's other
//     secrets.
//   - The presets turn the runtime's own tools off. An agent here answers in
//     text. It has nothing to run a command or read a file with, so a chat
//     message that asks for either asks in vain.
//
// A preset is only for a runtime whose tools are proven off. Another agent
// program can be run as a command (after "--"), and then what that program
// can do with a message is its operator's to know.

// agentRuntime answers one message. system is fixed text (agentSystemPrompt).
type agentRuntime interface {
	answer(ctx context.Context, system, message string) (string, error)
}

// requestMeta is what a runtime is told about a request beside its text:
// whether its sender is the agent's owner, who sent it and in which channel.
// It travels in the context and reaches a command as environment variables,
// never as text beside a stranger's message, where the stranger could write
// a line that looks the same. A runtime that can act must act only on
// Owner; the presets cannot act at all.
type requestMeta struct {
	Owner   bool
	Sender  string
	Channel string
	// Ticket and Socket let a command answer later (agent_async.go); both
	// are "" when it cannot.
	Ticket string
	Socket string
}

type requestMetaKey struct{}

func withRequestMeta(ctx context.Context, m requestMeta) context.Context {
	return context.WithValue(ctx, requestMetaKey{}, m)
}

// metaEnv is requestMeta as a command's environment. The values are ids,
// held to an id's alphabet whatever the event said.
func metaEnv(ctx context.Context) []string {
	m, ok := ctx.Value(requestMetaKey{}).(requestMeta)
	if !ok {
		return nil
	}
	owner := "no"
	if m.Owner {
		owner = "yes"
	}
	env := []string{
		"CONCORD_AGENT_SENDER_IS_OWNER=" + owner,
		"CONCORD_AGENT_SENDER=" + envID(m.Sender),
		"CONCORD_AGENT_CHANNEL=" + envID(m.Channel),
	}
	if m.Ticket != "" && m.Socket != "" {
		env = append(env, "CONCORD_AGENT_TICKET="+envID(m.Ticket), "CONCORD_AGENT_POST_SOCKET="+m.Socket)
	}
	return env
}

func envID(s string) string {
	if len(s) > 128 {
		s = s[:128]
	}
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return -1
	}, s)
}

// runtimeConfig is the operator's choice, made at pairing and kept in the
// agent's config.
type runtimeConfig struct {
	Kind  string   `json:"kind"`            // claude | local | command
	Model string   `json:"model,omitempty"` // the model to ask for
	URL   string   `json:"url,omitempty"`   // local: the server's base URL
	Argv  []string `json:"argv,omitempty"`  // command: what to run
}

const (
	localDefaultURL  = "http://127.0.0.1:11434/v1" // Ollama's OpenAI-compatible API
	runtimeOutputMax = 256 << 10                   // bytes of a runtime's output that are read
)

// check reports whether the choice is one that can run.
func (rc runtimeConfig) check() error {
	switch rc.Kind {
	case "claude":
		return nil
	case "command":
		if len(rc.Argv) == 0 || rc.Argv[0] == "" {
			return errors.New("runtime: no command given")
		}
		return nil
	case "local":
		if rc.Model == "" {
			return errors.New("runtime: local needs --model (for Ollama, a model you have pulled)")
		}
		_, err := localEndpoint(rc.URL)
		return err
	}
	return fmt.Errorf("runtime: unknown runtime %q (claude, local, or a command after --)", rc.Kind)
}

// newRuntime builds the runtime. scratch is an empty directory of the
// agent's own that commands are started in.
func newRuntime(rc runtimeConfig, scratch string) (agentRuntime, error) {
	if err := rc.check(); err != nil {
		return nil, err
	}
	switch rc.Kind {
	case "claude":
		return &commandRuntime{argv: claudeArgv(rc.Model), dir: scratch, systemInArgv: true, env: claudeEnv}, nil
	case "command":
		return &commandRuntime{argv: rc.Argv, dir: scratch}, nil
	default: // "local"
		endpoint, _ := localEndpoint(rc.URL)
		// No redirects: one would send the message wherever the server said,
		// and "local" is a promise that it stays on this machine.
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		return &localRuntime{endpoint: endpoint, model: rc.Model, client: client}, nil
	}
}

// claudeArgv is Claude Code as a plain question-answerer: print mode, no
// tools at all, no MCP servers, no skills or commands, no settings files, no
// CLAUDE.md or other customization (--safe-mode), no saved session. The
// system prompt is the one argument that is not a flag, and it is fixed
// text: the chat message arrives on standard input.
//
// That no CLAUDE.md and no "@file" in a message reaches the model is proven
// against the real binary, not read off its help (TestClaudePresetIsBare).
func claudeArgv(model string) []string {
	argv := []string{
		"claude", "--print",
		"--restricted", "--safe-mode", "--tools", "", "--strict-mcp-config", "--disable-slash-commands",
		"--no-session-persistence",
		"--system-prompt", agentSystemPrompt,
	}
	if model != "" {
		argv = append(argv, "--model", model)
	}
	return argv
}

// claudeEnv is set for the Claude Code preset on top of runtimeEnv: the
// switches that turn off CLAUDE.md loading and "@path" attachments, and the
// traffic a question-answerer has no need of.
var claudeEnv = []string{
	"CLAUDE_CODE_DISABLE_CLAUDE_MDS=1",
	"CLAUDE_CODE_DISABLE_ATTACHMENTS=1",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
}

// commandRuntime runs a command per message. Its standard input is the
// system text and the message (the message alone when the command takes the
// system text as an argument), and its standard output is the reply.
type commandRuntime struct {
	argv         []string
	dir          string
	systemInArgv bool
	env          []string // set on top of runtimeEnv
}

func (r *commandRuntime) answer(ctx context.Context, system, message string) (string, error) {
	in := message
	if !r.systemInArgv {
		in = system + "\n\n" + message
	}
	cmd := exec.CommandContext(ctx, r.argv[0], r.argv[1:]...)
	cmd.Dir = r.dir
	cmd.Env = append(append(runtimeEnv(os.Environ()), r.env...), metaEnv(ctx)...)
	cmd.Stdin = strings.NewReader(in)
	var out, errOut capped
	out.max, errOut.max = runtimeOutputMax, 2048
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%s: gave no answer in time", r.argv[0])
		}
		return "", fmt.Errorf("%s: %v: %s", r.argv[0], err, oneLine(errOut.String(), 300))
	}
	return out.String(), nil
}

// runtimeEnv is the environment a runtime command gets: an allowlist, not
// ours less Concord's. The operator's shell may hold any secret (cloud keys,
// tokens), and a runtime that hands a chat message to a model needs none of
// them. What passes: what a program needs to run at all, the network
// settings a proxied machine needs to reach a model, and the credentials of
// the runtimes this file knows: ANTHROPIC_* and OPENAI_* and OLLAMA_*, and
// Claude Code's config directory and login token by name. Not CLAUDE_* at
// large: an agent started from inside a Claude Code session would hand on
// that session's own tokens. CONCORD_* never passes. A
// command that needs another variable reads it itself, from a file its
// operator keeps.
func runtimeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if ok && runtimeEnvAllowed(name) {
			out = append(out, kv)
		}
	}
	return out
}

var runtimeEnvNames = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "LANGUAGE": true, "TZ": true, "TMPDIR": true, "TERM": true,
	"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "XDG_DATA_HOME": true, "XDG_RUNTIME_DIR": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
	"SYSTEMROOT": true, "APPDATA": true, "LOCALAPPDATA": true, "USERPROFILE": true, // Windows
	"CLAUDE_CONFIG_DIR": true, "CLAUDE_CODE_OAUTH_TOKEN": true,
}

var runtimeEnvPrefixes = []string{"LC_", "ANTHROPIC_", "OPENAI_", "OLLAMA_"}

func runtimeEnvAllowed(name string) bool {
	if strings.HasPrefix(strings.ToUpper(name), "CONCORD_") {
		return false
	}
	if runtimeEnvNames[name] {
		return true
	}
	for _, p := range runtimeEnvPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// capped keeps the first max bytes written to it and counts the rest as
// written, so a runtime that floods its output is neither buffered without
// limit nor blocked.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// localEndpoint is the chat completions URL of a model server on this
// machine. Only a loopback address is taken: "local" means the messages do
// not leave the computer. A server elsewhere is a command's business.
func localEndpoint(base string) (string, error) {
	if base == "" {
		base = localDefaultURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("runtime: %q is not a server URL", base)
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("runtime: local means this machine, and %q is not a loopback address", host)
	}
	return strings.TrimRight(u.String(), "/") + "/chat/completions", nil
}

// localRuntime asks an OpenAI-compatible chat completions server.
type localRuntime struct {
	endpoint string
	model    string
	client   *http.Client
}

func (r *localRuntime) answer(ctx context.Context, system, message string) (string, error) {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body, _ := json.Marshal(map[string]any{
		"model":    r.model,
		"stream":   false,
		"messages": []msg{{"system", system}, {"user", message}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("local model: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, runtimeOutputMax))
	if err != nil {
		return "", fmt.Errorf("local model: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("local model: %s: %s", resp.Status, oneLine(string(raw), 300))
	}
	var got struct {
		Choices []struct {
			Message msg `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Choices) == 0 {
		return "", errors.New("local model: an answer that is not a chat completion")
	}
	return got.Choices[0].Message.Content, nil
}
