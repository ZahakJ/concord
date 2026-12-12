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
//   - The command is started bare: in an empty directory of the agent's own,
//     and with every CONCORD_ variable (the agent's passphrase among them)
//     taken out of its environment.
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
		return &commandRuntime{argv: claudeArgv(rc.Model), dir: scratch, systemInArgv: true}, nil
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
// saved session. The system prompt is the one argument that is not a flag,
// and it is fixed text: the chat message arrives on standard input.
func claudeArgv(model string) []string {
	argv := []string{
		"claude", "--print",
		"--restricted", "--tools", "", "--strict-mcp-config", "--disable-slash-commands",
		"--no-session-persistence",
		"--system-prompt", agentSystemPrompt,
	}
	if model != "" {
		argv = append(argv, "--model", model)
	}
	return argv
}

// commandRuntime runs a command per message. Its standard input is the
// system text and the message (the message alone when the command takes the
// system text as an argument), and its standard output is the reply.
type commandRuntime struct {
	argv         []string
	dir          string
	systemInArgv bool
}

func (r *commandRuntime) answer(ctx context.Context, system, message string) (string, error) {
	in := message
	if !r.systemInArgv {
		in = system + "\n\n" + message
	}
	cmd := exec.CommandContext(ctx, r.argv[0], r.argv[1:]...)
	cmd.Dir = r.dir
	cmd.Env = runtimeEnv(os.Environ())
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

// runtimeEnv is the environment a runtime command gets: ours, without
// anything of Concord's. The agent's passphrase lives there.
func runtimeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(strings.ToUpper(kv), "CONCORD_") {
			out = append(out, kv)
		}
	}
	return out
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
