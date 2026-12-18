package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/domain"
)

// fakeRPC records the methods that reached it; each succeeds, as a call the
// guild's permissions allow would.
type fakeRPC struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeRPC) DispatchBot(method string, args json.RawMessage) (any, error) {
	if ok, why := bridge.BotRPC(method); !ok {
		return nil, fmt.Errorf("%s is not open to bots: %s", method, why)
	}
	f.mu.Lock()
	f.calls = append(f.calls, method)
	f.mu.Unlock()
	return "ok", nil
}

func (f *fakeRPC) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// runLine sends one command through parse and handle and returns the reply.
func runLine(t *testing.T, b *bot, line string) map[string]any {
	t.Helper()
	c, err := parseBotCommand([]byte(line))
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	b.handle(c)
	select {
	case v := <-b.out:
		raw, _ := json.Marshal(v)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return m
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: no reply", line)
		return nil
	}
}

// The operator's list is checked before anything reaches the Service: a call
// it leaves out is refused even though the fake would allow it, as the guild
// would.
func TestBotAllowlistRefusesBeforeTheCall(t *testing.T) {
	f := &fakeRPC{}
	b := newBot(&fakeService{})
	b.rpc = f

	// The default: the typed commands, no call.
	r := runLine(t, b, `{"cmd":"call","method":"CreateChannel","args":["g","x"],"id":1}`)
	if r["type"] != "error" || !strings.Contains(r["error"].(string), "allowlist") {
		t.Fatalf("default list let a call through: %v", r)
	}
	if len(f.seen()) != 0 {
		t.Fatalf("the call reached the service: %v", f.seen())
	}

	// A list naming one method opens that method only, and no typed command
	// it leaves out.
	var err error
	if b.allow, err = parseAllow("send, CreateChannel"); err != nil {
		t.Fatal(err)
	}
	if r := runLine(t, b, `{"cmd":"call","method":"CreateChannel","args":{"guildID":"g","name":"x"}}`); r["type"] != "result" {
		t.Fatalf("an allowed call: %v", r)
	}
	if r := runLine(t, b, `{"cmd":"call","method":"DeleteChannel","args":["g","c"]}`); r["type"] != "error" || !strings.Contains(r["error"].(string), "allowlist") {
		t.Fatalf("DeleteChannel is not on the list: %v", r)
	}
	if r := runLine(t, b, `{"cmd":"react","channel":"c","message":"m","emoji":"x"}`); r["type"] != "error" || !strings.Contains(r["error"].(string), "allowlist") {
		t.Fatalf("react is not on the list: %v", r)
	}
	if got := f.seen(); len(got) != 1 || got[0] != "CreateChannel" {
		t.Fatalf("calls that reached the service: %v", got)
	}
	// "rpcs" lists what the list opens.
	r = runLine(t, b, `{"cmd":"rpcs"}`)
	if rs, _ := r["rpcs"].([]any); len(rs) != 1 || rs[0].(map[string]any)["name"] != "CreateChannel" {
		t.Fatalf("rpcs: %v", r)
	}

	// "all" opens every method open to bots, and still none that is not.
	if b.allow, err = parseAllow("all"); err != nil {
		t.Fatal(err)
	}
	if r := runLine(t, b, `{"cmd":"call","method":"DeleteChannel","args":["g","c"]}`); r["type"] != "result" {
		t.Fatalf("all: %v", r)
	}
	if r := runLine(t, b, `{"cmd":"call","method":"RevealMnemonic","args":["pw"]}`); r["type"] != "error" || !strings.Contains(r["error"].(string), "not open to bots") {
		t.Fatalf("all opened a human-only method: %v", r)
	}
	if r := runLine(t, b, `{"cmd":"rpcs"}`); len(r["rpcs"].([]any)) != len(bridge.BotRPCs()) {
		t.Fatalf("rpcs under all lists %d", len(r["rpcs"].([]any)))
	}
}

func TestParseAllow(t *testing.T) {
	for _, bad := range []string{"", "RevealMnemonic", "send,NoSuchThing", "ExportArchive"} {
		if _, err := parseAllow(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	a, err := parseAllow("# the moderation bot\ndefault\nBanMember  # bans too\n")
	if err != nil {
		t.Fatal(err)
	}
	if !a.names["send"] || !a.names["BanMember"] || a.all || a.names["CreateChannel"] {
		t.Fatalf("parsed %v", a.summary())
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "allow")
	_ = os.WriteFile(file, []byte("send,react"), 0o600)
	if a, err := loadAllow("", file); err != nil || !a.names["react"] || a.names["list"] {
		t.Fatalf("file: %v %v", a.summary(), err)
	}
	if _, err := loadAllow("send", file); err == nil {
		t.Fatal("both --allow and --allow-file were taken")
	}
	if a, _ := loadAllow("", ""); a.all || !a.names["kick"] || len(a.names) != len(typedCommands) {
		t.Fatalf("default: %v", a.summary())
	}
}

// A typed command and a core method can differ only in case ("members" and
// "Members"). Each name grants exactly the one it spells, never the other.
func TestParseAllowCaseIsExact(t *testing.T) {
	a, err := parseAllow("Members")
	if err != nil {
		t.Fatal(err)
	}
	if !a.permits(botCommand{Cmd: "call", Method: "Members"}) {
		t.Error("--allow Members did not permit call Members")
	}
	if a.permits(botCommand{Cmd: "members"}) {
		t.Error("--allow Members permitted the typed members")
	}
	a, err = parseAllow("members")
	if err != nil {
		t.Fatal(err)
	}
	if !a.permits(botCommand{Cmd: "members"}) {
		t.Error("--allow members did not permit the typed members")
	}
	if a.permits(botCommand{Cmd: "call", Method: "Members"}) {
		t.Error("--allow members permitted call Members")
	}
	if _, err := parseAllow("SEND"); err == nil {
		t.Error("SEND was taken as send")
	}
}

// Every typed command is one the line parser knows, so the default list is
// exactly what a bot could do before "call".
func TestTypedCommandsAreKnown(t *testing.T) {
	for _, c := range typedCommands {
		_, err := parseBotCommand([]byte(`{"cmd":"` + c + `"}`))
		if err != nil && strings.Contains(err.Error(), "unknown cmd") {
			t.Errorf("%s is not a command", c)
		}
	}
}

// TestBotCallsChannelAdminEndToEnd drives "call" over the line protocol
// against real peers: refused without the role, done with it and seen by the
// owner, refused again the moment the role is gone, and refused by the
// operator's list whatever the role.
func TestBotCallsChannelAdminEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(bot bool) *app.Service {
		svc, err := app.Start(ctx, app.Config{DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true, Bot: bot})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}
	owner, botSvc := start(false), start(true)
	g, err := owner.CreateGuild("Workshop")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(g.ID)
	if _, err := botSvc.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	wait("the bot joined", func() bool {
		n, _ := owner.MemberCount(g.ID)
		m, _ := botSvc.MemberCount(g.ID)
		return n == 2 && m == 2
	})

	h := startBot(t, ctx, botSvc, func(b *bot) {
		b.allow, _ = parseAllow("all")
		b.rpc = bridge.Attach(ctx, botSvc)
	})
	var seen []map[string]any
	h.await("ready", 10*time.Second, &seen, nil)

	ownerHas := func(name string) (domain.Channel, bool) {
		for _, gg := range owner.Guilds() {
			if gg.ID != g.ID {
				continue
			}
			for _, c := range gg.Channels {
				if c.Name == name {
					return c, true
				}
			}
		}
		return domain.Channel{}, false
	}
	await := func(id string) map[string]any {
		t.Helper()
		deadline := time.After(30 * time.Second)
		for {
			select {
			case v, ok := <-h.lines:
				if !ok {
					t.Fatal("bot stdout closed")
				}
				if v["id"] == id {
					return v
				}
			case <-deadline:
				t.Fatalf("no reply to %s", id)
			}
		}
	}
	do := func(id, method, args string) map[string]any {
		t.Helper()
		h.send(fmt.Sprintf(`{"cmd":"call","id":%q,"method":%q,"args":%s}`, id, method, args))
		return await(id)
	}

	if r := do("c1", "CreateChannel", fmt.Sprintf(`{"guildID":%q,"name":"bot-room","ctype":"","category":""}`, g.ID)); r["type"] != "error" {
		t.Fatalf("without the role: %v", r)
	}
	role, err := owner.UpsertRole(g.ID, "", "Channel keeper", "#3366cc", app.PermManageChannels, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(g.ID, botSvc.Fingerprint(), role, true); err != nil {
		t.Fatal(err)
	}
	wait("the role reached the bot", func() bool { return botSvc.HasPermission(g.ID, app.PermManageChannels) })
	r := do("c2", "CreateChannel", fmt.Sprintf(`{"guildID":%q,"name":"bot-room","ctype":"","category":""}`, g.ID))
	if r["type"] != "result" {
		t.Fatalf("with the role: %v", r)
	}
	wait("the owner sees the bot's channel", func() bool { _, ok := ownerHas("bot-room"); return ok })
	ch, _ := ownerHas("bot-room")
	if r := do("c3", "RenameChannel", fmt.Sprintf(`[%q,%q,"bot-den"]`, g.ID, ch.ID)); r["type"] != "result" {
		t.Fatalf("rename: %v", r)
	}
	wait("the owner sees the rename", func() bool { _, ok := ownerHas("bot-den"); return ok })

	// The operator's list wins over the role: a second front end on the same
	// Service with the default list may not call at all.
	h2 := startBot(t, ctx, botSvc, func(b *bot) { b.rpc = bridge.Attach(ctx, botSvc) })
	var seen2 []map[string]any
	h2.await("ready", 10*time.Second, &seen2, nil)
	h2.send(fmt.Sprintf(`{"cmd":"call","id":"d1","method":"DeleteChannel","args":[%q,%q]}`, g.ID, ch.ID))
	refused := h2.await("error", 30*time.Second, &seen2, func(v map[string]any) bool { return v["id"] == "d1" })
	if !strings.Contains(refused["error"].(string), "allowlist") {
		t.Fatalf("default list: %v", refused)
	}
	time.Sleep(2 * time.Second)
	if _, ok := ownerHas("bot-den"); !ok {
		t.Fatal("a call the operator's list refused deleted the channel")
	}

	if r := do("c4", "DeleteChannel", fmt.Sprintf(`[%q,%q]`, g.ID, ch.ID)); r["type"] != "result" {
		t.Fatalf("delete: %v", r)
	}
	wait("the owner sees the deletion", func() bool { _, ok := ownerHas("bot-den"); return !ok })

	// The role gone: refused at once.
	if err := owner.AssignRole(g.ID, botSvc.Fingerprint(), role, false); err != nil {
		t.Fatal(err)
	}
	wait("the removal reached the bot", func() bool { return !botSvc.HasPermission(g.ID, app.PermManageChannels) })
	if r := do("c5", "CreateChannel", fmt.Sprintf(`{"guildID":%q,"name":"again","ctype":"","category":""}`, g.ID)); r["type"] != "error" {
		t.Fatalf("after the role was removed: %v", r)
	}
	// And a human-only method is refused with its reason.
	if r := do("c6", "RevealMnemonic", `["test-pass"]`); r["type"] != "error" || !strings.Contains(r["error"].(string), "not open to bots") {
		t.Fatalf("RevealMnemonic: %v", r)
	}
}
