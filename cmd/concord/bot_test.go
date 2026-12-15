package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
)

func TestParseBotCommand(t *testing.T) {
	cases := []struct {
		line    string
		cmd     string
		id      string // raw id expected back, even on error
		wantErr string
	}{
		{line: "", cmd: ""},
		{line: "   \r", cmd: ""},
		{line: `{"cmd":"list"}`, cmd: "list"},
		{line: `{"cmd":" LIST ","id":7}`, cmd: "list", id: "7"},
		{line: `{"cmd":"send","channel":"g/#general","text":"hi","replyTo":"m1","id":"a"}`, cmd: "send", id: `"a"`},
		{line: `{"cmd":"send","channel":"g/#general","id":"a"}`, id: `"a"`, wantErr: `missing "text"`},
		{line: `{"cmd":"send","text":"hi"}`, wantErr: `missing "channel"`},
		{line: `{"cmd":"send","channel":"c","text":"   "}`, wantErr: `missing "text"`},
		{line: `{"cmd":"react","channel":"c","message":"m"}`, wantErr: `missing "emoji"`},
		{line: `{"cmd":"react","channel":"c","message":"m","emoji":"👍"}`, cmd: "react"},
		{line: `{"cmd":"join"}`, wantErr: `missing "invite"`},
		{line: `{"cmd":"join","invite":"concord:abc"}`, cmd: "join"},
		{line: `{"cmd":"members","guild":"g"}`, cmd: "members"},
		{line: `{"cmd":"name","text":"dicebot"}`, cmd: "name"},
		{line: `{"cmd":"quit"}`, cmd: "quit"},
		{line: `{"cmd":"explode","id":3}`, id: "3", wantErr: "unknown cmd"},
		{line: `{"id":4}`, id: "4", wantErr: `missing "cmd"`},
		{line: `{"cmd":"send","chanel":"x","text":"t","id":5}`, id: "5", wantErr: "unknown field"},
		{line: `not json`, wantErr: "bad command line"},
		{line: `{"cmd":"list"} {"cmd":"list"}`, wantErr: "one JSON object per line"},
		{line: `["cmd","list"]`, wantErr: "bad command line"},
		{line: `{"cmd":"send","channel":"c","text":"t","id":{"n":1}}`, cmd: "send", id: `{"n":1}`},
	}
	for _, tc := range cases {
		c, err := parseBotCommand([]byte(tc.line))
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want containing %q", tc.line, err, tc.wantErr)
			}
		} else if err != nil {
			t.Errorf("%s: unexpected error %v", tc.line, err)
		} else if c.Cmd != tc.cmd {
			t.Errorf("%s: cmd = %q, want %q", tc.line, c.Cmd, tc.cmd)
		}
		if string(c.ID) != tc.id {
			t.Errorf("%s: id = %s, want %s", tc.line, c.ID, tc.id)
		}
	}
}

func TestEncodeLineOrdersTypeAndID(t *testing.T) {
	got, err := encodeLine(map[string]any{"z": 1, "error": "a<b", "id": json.RawMessage(`"q"`), "type": "error"})
	if err != nil || string(got) != `{"type":"error","id":"q","error":"a<b","z":1}`+"\n" {
		t.Fatalf("got %s, %v", got, err)
	}
	got, _ = encodeLine(botMessageEvent{Type: "message", Content: "x"})
	if !strings.HasPrefix(string(got), `{"type":"message",`) || !strings.HasSuffix(string(got), "}\n") {
		t.Fatalf("struct line = %s", got)
	}
}

func testGuilds() []domain.Guild {
	return []domain.Guild{
		{ID: "g1", Name: "Tavern", Channels: []domain.Channel{{ID: "c1", Name: "general"}, {ID: "c2", Name: "dice"}}},
		{ID: "g2", Name: "Works", Channels: []domain.Channel{{ID: "c3", Name: "general"}, {ID: "c4", Name: "CI"}}},
		{ID: "g3", Name: "a/b", Channels: []domain.Channel{{ID: "c5", Name: "x"}}},
	}
}

func TestResolveChannel(t *testing.T) {
	gs := testGuilds()
	ok := map[string]string{
		"c3":               "c3",
		"Tavern/#general":  "c1",
		"Tavern/general":   "c1",
		"tavern/#GENERAL":  "c1",
		"g2/#general":      "c3",
		"#dice":            "c2",
		"#ci":              "c4",
		"Works/#CI":        "c4",
		" Tavern / #dice ": "c2",
		"a/b/#x":           "c5",
	}
	for ref, want := range ok {
		_, c, err := resolveChannel(gs, ref)
		if err != nil || c.ID != want {
			t.Errorf("resolve %q = %q, %v; want %q", ref, c.ID, err, want)
		}
	}
	for ref, wantErr := range map[string]string{
		"#general":     "ambiguous",
		"general":      "no channel",
		"Nope/#dice":   "no channel",
		"Tavern/#nope": "no channel",
		"":             "no channel",
	} {
		if _, _, err := resolveChannel(gs, ref); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("resolve %q: err = %v, want %q", ref, err, wantErr)
		}
	}
}

func TestReadLineBoundsAndFinalLine(t *testing.T) {
	long := strings.Repeat("x", 100)
	r := bufio.NewReaderSize(strings.NewReader("a\n"+long+"\nb\nlast"), 16)
	want := []struct {
		s   string
		err error
	}{{"a\n", nil}, {"", errLineTooLong}, {"b\n", nil}, {"last", nil}, {"", io.EOF}}
	for i, w := range want {
		got, err := readLine(r, 50)
		if string(got) != w.s || !errors.Is(err, w.err) {
			t.Fatalf("line %d: %q, %v; want %q, %v", i, got, err, w.s, w.err)
		}
	}
}

// fakeService is a botService with no network: sends are recorded and echoed
// back through the message feed, as the real Service does.
type fakeService struct {
	mu       sync.Mutex
	profile  app.Profile
	timers   map[string]int64
	verified []string
	renamed  string
	icons    map[string]string
	guilds   []domain.Guild
	members  map[string][]string
	onMsg    []func(domain.Message)
	onUpdate []func()
	sent     []domain.Message
	reacts   []string
	name     string
	joinErr  error
	files    []fileCall
	ingested []string
	mentions func(domain.Message) []string
}

func (f *fakeService) Fingerprint() string { return "SELF" }
func (f *fakeService) PeerID() string      { return "12D3KooSelf" }
func (f *fakeService) DisplayName() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.name
}
func (f *fakeService) SetDisplayName(n string) error {
	f.mu.Lock()
	f.name = n
	f.mu.Unlock()
	return nil
}
func (f *fakeService) Guilds() []domain.Guild {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.Guild(nil), f.guilds...)
}
func (f *fakeService) SendMessage(ch, content, replyTo, dir string) (domain.Message, error) {
	m := domain.Message{ID: "own-" + content, ChannelID: ch, Sender: []byte("SELF"), Content: content, ReplyTo: replyTo, Sent: time.Now()}
	f.mu.Lock()
	f.sent = append(f.sent, m)
	f.mu.Unlock()
	f.deliver(m)
	return m, nil
}
func (f *fakeService) ToggleReaction(ch, target, emoji string, _ ...string) error {
	f.mu.Lock()
	f.reacts = append(f.reacts, ch+"/"+target+"/"+emoji)
	f.mu.Unlock()
	return nil
}
func (f *fakeService) JoinViaInvite(code string) (domain.Guild, error) {
	if f.joinErr != nil {
		return domain.Guild{}, f.joinErr
	}
	g := domain.Guild{ID: "g9", Name: "Joined", Channels: []domain.Channel{{ID: "c9", Name: "general"}}}
	f.mu.Lock()
	f.guilds = append(f.guilds, g)
	f.members["g9"] = []string{"SELF", "OWNER"}
	f.mu.Unlock()
	f.fireUpdate()
	return g, nil
}
func (f *fakeService) GuildMembers(gid string) ([][]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]byte
	for _, m := range f.members[gid] {
		out = append(out, []byte(m))
	}
	return out, nil
}
func (f *fakeService) AccountFingerprintOf(cred []byte) string { return string(cred) }
func (f *fakeService) ProfileName(fpr string) string           { return strings.ToLower(fpr) }
func (f *fakeService) NickOf(gid, fpr string) string           { return "" }
func (f *fakeService) SenderBlocked(s []byte) bool             { return string(s) == "BLOCKED" }
func (f *fakeService) FetchAttachment(channelID, blobID, keys, subtype string) (string, error) {
	return "data:image/" + subtype + ";base64,aGVsbG8=", nil
}
func (f *fakeService) SelfProfile() app.Profile { return f.profile }

// MentionReasons stands in for the core's rule (app/mentions.go, tested
// there): a plain @name of the bot is "user", and mentions, when set, answers
// instead.
func (f *fakeService) MentionReasons(m domain.Message) []string {
	f.mu.Lock()
	name, fn := f.name, f.mentions
	f.mu.Unlock()
	if fn != nil {
		return fn(m)
	}
	if mentionsName(m.Content, name) {
		return []string{"user"}
	}
	return nil
}
func (f *fakeService) StartDM(fpr string) (domain.Guild, error) {
	return domain.Guild{ID: "dm-" + fpr, Kind: "dm", Channels: []domain.Channel{{ID: "dmc-" + fpr, Name: "dm"}}}, nil
}
func (f *fakeService) VerifyFingerprint(fpr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verified = append(f.verified, fpr)
	return nil
}
func (f *fakeService) CreateGroupDM(fprs []string) (domain.Guild, error) {
	return domain.Guild{ID: "grp", Kind: "dm", Channels: []domain.Channel{{ID: "grpc", Name: "dm"}}}, nil
}
func (f *fakeService) RenameDM(id, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renamed = id + "=" + name
	return nil
}
func (f *fakeService) SetDMIcon(id, uri string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.icons == nil {
		f.icons = map[string]string{}
	}
	f.icons[id] = uri
	return nil
}
func (f *fakeService) SetChatTimer(chatID string, secs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.timers == nil {
		f.timers = map[string]int64{}
	}
	f.timers[chatID] = secs
	return nil
}
func (f *fakeService) SetProfile(p app.Profile) error {
	f.profile = p
	return nil
}
func (f *fakeService) FetchFile(channelID, blobID, keys, mime string) (string, error) {
	return "data:" + mime + ";base64,aGVsbG8=", nil
}
func (f *fakeService) OnMessage(fn func(domain.Message)) {
	f.mu.Lock()
	f.onMsg = append(f.onMsg, fn)
	f.mu.Unlock()
}
func (f *fakeService) OnGuildUpdate(fn func()) {
	f.mu.Lock()
	f.onUpdate = append(f.onUpdate, fn)
	f.mu.Unlock()
}
func (f *fakeService) deliver(m domain.Message) {
	f.mu.Lock()
	cbs := append([]func(domain.Message){}, f.onMsg...)
	f.mu.Unlock()
	for _, cb := range cbs {
		cb(m)
	}
}
func (f *fakeService) fireUpdate() {
	f.mu.Lock()
	cbs := append([]func(){}, f.onUpdate...)
	f.mu.Unlock()
	for _, cb := range cbs {
		cb()
	}
}

// botHarness runs a bot over pipes and reads its stdout line by line.
type botHarness struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan map[string]any
	done  chan error
}

func startBot(t *testing.T, ctx context.Context, svc botService, setup ...func(*bot)) *botHarness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	h := &botHarness{t: t, in: inW, lines: make(chan map[string]any, 256), done: make(chan error, 1)}
	go func() {
		b := newBot(svc)
		for _, f := range setup {
			f(b)
		}
		err := b.run(ctx, inR, outW)
		_ = outW.Close()
		h.done <- err
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var v map[string]any
			if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
				t.Errorf("stdout line is not JSON: %q", sc.Text())
				continue
			}
			h.lines <- v
		}
		close(h.lines)
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return h
}

func (h *botHarness) send(line string) {
	h.t.Helper()
	if _, err := io.WriteString(h.in, line+"\n"); err != nil {
		h.t.Fatalf("write %q: %v", line, err)
	}
}

// next returns the next line, failing the test after a timeout.
func (h *botHarness) next(timeout time.Duration) map[string]any {
	h.t.Helper()
	select {
	case v, ok := <-h.lines:
		if !ok {
			h.t.Fatal("bot stdout closed")
		}
		return v
	case <-time.After(timeout):
		h.t.Fatal("timed out waiting for a bot line")
	}
	return nil
}

// expect returns the next line, failing unless it has the given type.
func (h *botHarness) expect(typ string) map[string]any {
	h.t.Helper()
	v := h.next(5 * time.Second)
	if v["type"] != typ {
		h.t.Fatalf("got %v, want type %q", v, typ)
	}
	return v
}

func TestBotProtocolAgainstFakeService(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeService{guilds: testGuilds()[:2], members: map[string][]string{"g1": {"SELF", "ALICE"}, "g2": {"SELF"}}, name: "bot"}
	h := startBot(t, ctx, f)

	ready := h.expect("ready")
	if ready["fingerprint"] != "SELF" || ready["peerId"] != "12D3KooSelf" || len(ready["guilds"].([]any)) != 2 {
		t.Fatalf("ready = %v", ready)
	}

	// Malformed and unknown input: an error each, id echoed, still alive.
	h.send(`this is not json`)
	if e := h.expect("error"); e["id"] != nil {
		t.Fatalf("error for an unparseable line carries an id: %v", e)
	}
	h.send(`{"cmd":"frobnicate","id":"q1"}`)
	if e := h.expect("error"); e["id"] != "q1" {
		t.Fatalf("error id = %v, want q1", e["id"])
	}
	h.send(`{"cmd":"send","channel":"#general","text":"hi","id":2}`)
	if e := h.expect("error"); e["id"] != float64(2) || !strings.Contains(e["error"].(string), "ambiguous") {
		t.Fatalf("ambiguous send = %v", e)
	}
	h.send(strings.Repeat("y", maxBotLine+10))
	if e := h.expect("error"); !strings.Contains(e["error"].(string), "too long") {
		t.Fatalf("long line = %v", e)
	}

	// A send by name resolves, replies, and the bot's own message (echoed by
	// the feed) is NOT reported back as incoming.
	h.send(`{"cmd":"send","channel":"Tavern/#dice","text":"rolled 7","replyTo":"m0","id":"s"}`)
	sent := h.expect("sent")
	if sent["id"] != "s" || sent["channelId"] != "c2" || sent["messageId"] != "own-rolled 7" {
		t.Fatalf("sent = %v", sent)
	}
	if f.sent[0].ReplyTo != "m0" {
		t.Fatalf("replyTo not passed through: %+v", f.sent[0])
	}

	// An incoming message is reported once, with its context.
	// A reaction to a message older than the bot (the feed re-emits the
	// stored row) is not news, even though this process never saw it.
	yesterday := time.Now().Add(-24 * time.Hour)
	f.deliver(domain.Message{ID: "m-old", ChannelID: "c1", Sender: []byte("ALICE"), Content: "!ping",
		Sent: yesterday, Reactions: map[string][]string{"👍": {"ALICE"}}})

	at := time.Now().UTC().Truncate(time.Millisecond)
	in := domain.Message{ID: "m1", ChannelID: "c1", Sender: []byte("ALICE"), Name: "Alice", Content: "!roll", ReplyTo: "m0", Sent: at}
	f.deliver(in)
	msg := h.expect("message")
	want := map[string]any{"guildId": "g1", "guild": "Tavern", "channelId": "c1", "channel": "general",
		"messageId": "m1", "sender": "ALICE", "senderName": "Alice", "content": "!roll", "replyTo": "m0",
		"sent": at.Format(time.RFC3339Nano)}
	for k, v := range want {
		if msg[k] != v {
			t.Errorf("message[%s] = %v, want %v", k, msg[k], v)
		}
	}
	// Re-emits: a reaction (same content) is silent, an edit is an edit,
	// a deletion is reported once. Backfill and blocked senders are silent.
	f.deliver(in)
	edited := in
	edited.Content, edited.Edited = "!roll 2d6", true
	f.deliver(edited)
	if e := h.expect("edit"); e["content"] != "!roll 2d6" || e["messageId"] != "m1" {
		t.Fatalf("edit = %v", e)
	}
	gone := edited
	gone.Deleted, gone.Content = true, ""
	f.deliver(gone)
	f.deliver(gone)
	h.expect("delete")
	f.deliver(domain.Message{ID: "old", ChannelID: "c1", Sender: []byte("ALICE"), Content: "old news", Backfill: true, Sent: at})
	f.deliver(domain.Message{ID: "b1", ChannelID: "c1", Sender: []byte("BLOCKED"), Content: "spam", Sent: at})
	f.deliver(domain.Message{ID: "nowhere", ChannelID: "c-unknown", Sender: []byte("ALICE"), Content: "?", Sent: at})

	// react, members, name, list.
	h.send(`{"cmd":"react","channel":"c1","message":"m1","emoji":"🎲","id":"r"}`)
	if r := h.expect("ok"); r["id"] != "r" || f.reacts[0] != "c1/m1/🎲" {
		t.Fatalf("react = %v %v", r, f.reacts)
	}
	h.send(`{"cmd":"members","guild":"Tavern"}`)
	mem := h.expect("members")
	if ms := mem["members"].([]any); len(ms) != 2 || ms[1].(map[string]any)["name"] != "alice" {
		t.Fatalf("members = %v", mem)
	}
	h.send(`{"cmd":"name","text":"dicebot"}`)
	h.expect("ok")
	if f.DisplayName() != "dicebot" {
		t.Fatalf("name not set")
	}

	// Membership changes: someone joins g1, and the bot joins a guild.
	f.mu.Lock()
	f.members["g1"] = []string{"SELF", "ALICE", "BOB"}
	f.mu.Unlock()
	f.fireUpdate()
	if m := h.expect("member"); m["action"] != "join" || m["fingerprint"] != "BOB" || m["name"] != "bob" {
		t.Fatalf("member = %v", m)
	}
	h.send(`{"cmd":"join","invite":"code","id":"j"}`)
	if j := h.expect("joined"); j["id"] != "j" || j["guild"].(map[string]any)["name"] != "Joined" {
		t.Fatalf("joined = %v", j)
	}
	if g := h.expect("guild"); g["action"] != "join" || g["guildId"] != "g9" {
		t.Fatalf("guild = %v", g)
	}
	h.send(`{"cmd":"list","id":"l"}`)
	if l := h.expect("guilds"); len(l["guilds"].([]any)) != 3 {
		t.Fatalf("list = %v", l)
	}

	// quit replies and ends the session cleanly.
	h.send(`{"cmd":"quit"}`)
	h.expect("ok")
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bot did not stop on quit")
	}
	// Nothing after the quit reply — in particular none of the silent
	// deliveries above leaked out late.
	if v, ok := <-h.lines; ok {
		t.Fatalf("unexpected line after quit: %v", v)
	}
}

func TestBotStopsOnEOFAndCancel(t *testing.T) {
	f := &fakeService{members: map[string][]string{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := startBot(t, ctx, f)
	h.expect("ready")
	_ = h.in.Close()
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatalf("EOF: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bot did not stop at EOF")
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	h2 := startBot(t, ctx2, &fakeService{members: map[string][]string{}})
	h2.expect("ready")
	cancel2()
	select {
	case err := <-h2.done:
		if err != nil {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bot did not stop on cancel")
	}
}

func TestBotFetchWritesAttachment(t *testing.T) {
	b := newBot(&fakeService{})
	b.fetchDir = filepath.Join(t.TempDir(), "fetched")
	blob := strings.Repeat("ab", 32)
	keys := strings.Repeat("A", 75)
	path, mime, n, err := b.fetch("ch", "concord://attach/v1/"+blob+"/"+keys+"/jpeg/10x10")
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/jpeg" || n != 5 || filepath.Base(path) != blob+".jpeg" {
		t.Fatalf("got %q %q %d", path, mime, n)
	}
	if got, _ := os.ReadFile(path); string(got) != "hello" {
		t.Fatalf("content %q", got)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if _, _, _, err := b.fetch("ch", "no token here"); err == nil {
		t.Fatal("want error for text without a token")
	}
	if _, err := parseBotCommand([]byte(`{"cmd":"fetch","channel":"x"}`)); err == nil {
		t.Fatal("fetch without text should be rejected")
	}
}

func TestPruneFetched(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := filepath.Join(dir, "old.jpeg")
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(old, now.Add(-2*fetchTTL), now.Add(-2*fetchTTL))
	for i := 0; i < fetchMaxFiles+3; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.jpeg", i))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := now.Add(time.Duration(i) * time.Second)
		_ = os.Chtimes(p, at, at)
	}
	pruneFetched(dir, now.Add(time.Minute))
	ents, _ := os.ReadDir(dir)
	if len(ents) != fetchMaxFiles-1 {
		t.Fatalf("kept %d files, want %d", len(ents), fetchMaxFiles-1)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("expired file kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "f00.jpeg")); !os.IsNotExist(err) {
		t.Fatal("oldest file kept past the cap")
	}
}

func TestBotBioAndStatus(t *testing.T) {
	f := &fakeService{}
	f.profile.Name = "Jabir"
	b := newBot(f)
	go func() {
		for range b.out {
		}
	}()
	for _, line := range []string{`{"cmd":"bio","text":"less is more"}`, `{"cmd":"status","text":"reading"}`, `{"cmd":"avatar","text":"data:image/png;base64,iVBORw0KGgo="}`, `{"cmd":"presence","text":" Idle "}`} {
		c, err := parseBotCommand([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		b.handle(c)
	}
	if f.profile.Bio != "less is more" || f.profile.Status != "reading" || f.profile.Name != "Jabir" || f.profile.Avatar != "data:image/png;base64,iVBORw0KGgo=" || f.profile.Presence != "idle" {
		t.Fatalf("profile %+v", f.profile)
	}
	if _, err := parseBotCommand([]byte(`{"cmd":"presence","text":"away"}`)); err == nil {
		t.Fatal("presence accepted a value the app does not know")
	}
}

func TestBotReportsReactionsOnItsOwnMessages(t *testing.T) {
	f := &fakeService{guilds: testGuilds()[:1], members: map[string][]string{}}
	b := newBot(f)
	now := time.Now()
	q := domain.Message{ID: "m1", ChannelID: "c1", Sender: []byte("SELF"), Content: "merge it?", Sent: now}
	b.onMessage(q) // the bot's own question: recorded, not reported
	q.Reactions = map[string][]string{"👍": {"ALICE"}}
	b.onMessage(q)
	q.Reactions = map[string][]string{"👍": {"ALICE", "SELF"}}
	b.onMessage(q) // its own reaction is not news
	q.Reactions = nil
	b.onMessage(q) // both removed: only Alice's removal is reported
	var got []map[string]any
	for len(b.out) > 0 {
		if ev, ok := (<-b.out).(map[string]any); ok && ev["type"] == "reaction" {
			got = append(got, ev)
		}
	}
	if len(got) != 2 {
		t.Fatalf("got %d reaction events, want 2: %v", len(got), got)
	}
	if got[0]["action"] != "add" || got[0]["emoji"] != "👍" || got[0]["sender"] != "ALICE" || got[0]["onOwnMessage"] != true {
		t.Fatalf("add event %v", got[0])
	}
	if got[1]["action"] != "remove" || got[1]["sender"] != "ALICE" {
		t.Fatalf("remove event %v", got[1])
	}

	// A message first seen with reactions already on it is history.
	old := domain.Message{ID: "m2", ChannelID: "c1", Sender: []byte("ALICE"), Content: "hi", Sent: now,
		Reactions: map[string][]string{"🎉": {"BOB"}}}
	b.onMessage(old)
	for len(b.out) > 0 {
		if ev, ok := (<-b.out).(map[string]any); ok && ev["type"] == "reaction" {
			t.Fatalf("reported a reaction that predates the bot: %v", ev)
		}
	}
}

func TestBotDMAndTimer(t *testing.T) {
	f := &fakeService{guilds: testGuilds()[:1], members: map[string][]string{}}
	b := newBot(f)
	run := func(line string) map[string]any {
		c, err := parseBotCommand([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		b.handle(c)
		return (<-b.out).(map[string]any)
	}
	r := run(`{"cmd":"dm","fingerprint":"abcdefgh ij"}`)
	if r["type"] != "dm" || r["channelId"] != "dmc-ABCD EFGH IJ" {
		t.Fatalf("dm reply %v", r)
	}
	r = run(`{"cmd":"timer","channel":"c1","secs":300}`)
	if r["type"] != "ok" || f.timers["c1"] != 300 {
		t.Fatalf("timer reply %v, timers %v", r, f.timers)
	}
	if _, err := parseBotCommand([]byte(`{"cmd":"timer","channel":"c1"}`)); err == nil {
		t.Fatal("timer without secs accepted")
	}
	r = run(`{"cmd":"verify","fingerprint":"pY7y3gys"}`)
	if r["type"] != "ok" || len(f.verified) != 1 || f.verified[0] != "PY7Y 3GYS" {
		t.Fatalf("verify %v %v", r, f.verified)
	}
	r = run(`{"cmd":"group","fingerprints":["a","b"],"text":"House of Wisdom"}`)
	if r["type"] != "group" || r["channelId"] != "grpc" || f.renamed != "grp=House of Wisdom" {
		t.Fatalf("group %v %q", r, f.renamed)
	}
	if _, err := parseBotCommand([]byte(`{"cmd":"dm"}`)); err == nil {
		t.Fatal("dm without fingerprint accepted")
	}
}

// "icon" sets the photo of the group DM the channel belongs to; an empty text
// clears it, and a missing channel is refused before anything runs.
func TestBotGroupIcon(t *testing.T) {
	grp := domain.Guild{ID: "grp", Kind: "dm", Name: "House of Wisdom", Channels: []domain.Channel{{ID: "grpc", Name: "dm"}}}
	f := &fakeService{guilds: append(testGuilds()[:1], grp), members: map[string][]string{}}
	b := newBot(f)
	run := func(line string) map[string]any {
		c, err := parseBotCommand([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		b.handle(c)
		return (<-b.out).(map[string]any)
	}
	const uri = "data:image/png;base64,iVBORw0KGgo="
	r := run(`{"id":7,"cmd":"icon","channel":"grpc","text":"` + uri + `"}`)
	if r["type"] != "ok" || r["cmd"] != "icon" || r["guildId"] != "grp" || f.icons["grp"] != uri {
		t.Fatalf("icon reply %v, icons %v", r, f.icons)
	}
	r = run(`{"cmd":"icon","channel":"grpc"}`)
	if r["type"] != "ok" || f.icons["grp"] != "" {
		t.Fatalf("clear reply %v, icons %v", r, f.icons)
	}
	r = run(`{"cmd":"icon","channel":"nope","text":"` + uri + `"}`)
	if r["type"] != "error" {
		t.Fatalf("unknown channel accepted: %v", r)
	}
	if _, err := parseBotCommand([]byte(`{"cmd":"icon","text":"` + uri + `"}`)); err == nil {
		t.Fatal("icon without channel accepted")
	}
}

// fileCall is one file the fake was asked to send.
type fileCall struct {
	via, channel, uri, name, replyTo, text, mode string
	w, h                                         int
	size                                         int64
}

func (f *fakeService) recordFile(c fileCall) (domain.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files = append(f.files, c)
	return domain.Message{ID: fmt.Sprintf("file-%d", len(f.files)), ChannelID: c.channel}, nil
}
func (f *fakeService) SendAttachment(ch, uri string, w, h int, replyTo string, spoiler bool, name, desc, text, dir string, _ ...string) (domain.Message, error) {
	return f.recordFile(fileCall{via: "attachment", channel: ch, uri: uri, w: w, h: h, replyTo: replyTo, text: text})
}
func (f *fakeService) SendFile(ch, uri, name, replyTo, text, dir string, _ ...string) (domain.Message, error) {
	return f.recordFile(fileCall{via: "file", channel: ch, uri: uri, name: name, replyTo: replyTo, text: text})
}
func (f *fakeService) SendFileAsIs(ch, uri, name, replyTo, text, dir string, _ ...string) (domain.Message, error) {
	return f.recordFile(fileCall{via: "asis", channel: ch, uri: uri, name: name, replyTo: replyTo, text: text})
}
func (f *fakeService) SendFileWithoutText(ch, uri, name, replyTo, text, dir string, _ ...string) (domain.Message, error) {
	return f.recordFile(fileCall{via: "droptext", channel: ch, uri: uri, name: name, replyTo: replyTo, text: text})
}
func (f *fakeService) BeginFileIngest(size int64, mime, name string) (string, error) {
	return fmt.Sprintf("ticket|%d|%s|%s", size, mime, name), nil
}
func (f *fakeService) IngestFile(ticket string, body io.Reader) (app.StagedFile, error) {
	n, err := io.Copy(io.Discard, body)
	if err != nil {
		return app.StagedFile{}, err
	}
	f.mu.Lock()
	f.ingested = append(f.ingested, fmt.Sprintf("%s|%d", ticket, n))
	f.mu.Unlock()
	return app.StagedFile{ID: "staged", Size: n}, nil
}
func (f *fakeService) SendStagedFile(ch, staged, mode, text, replyTo, dir, sendID string) (domain.Message, error) {
	return f.recordFile(fileCall{via: "staged:" + staged, channel: ch, mode: mode, replyTo: replyTo, text: text})
}
func (f *fakeService) DiscardStagedFile(id string) {}
func (f *fakeService) PrepareAttachment(it app.AttachmentItem) (string, error) {
	c := fileCall{via: "prepare:" + it.Kind, uri: it.DataURL, name: it.Filename, mode: it.Mode, w: it.W, h: it.H}
	m, err := f.recordFile(c)
	return "p-" + m.ID, err
}
func (f *fakeService) DiscardPreparedAttachment(id string) {}
func (f *fakeService) SendAlbum(ch string, parts []app.AlbumPart, text, replyTo, dir, sendID string) (domain.Message, error) {
	var names []string
	for _, p := range parts {
		if p.Staged != "" {
			names = append(names, "staged:"+p.Staged+":"+p.Mode)
		} else {
			names = append(names, p.Prepared)
		}
	}
	return f.recordFile(fileCall{via: "album", channel: ch, name: strings.Join(names, ","), replyTo: replyTo, text: text})
}

// tinyPNG is a 2x1 PNG with a tEXt chunk, as a camera or editor leaves one.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBotAttachRoutesLikeTheComposer(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pic := write("cat.png", tinyPNG(t))
	doc := write("notes.txt", []byte("hello"))
	big := filepath.Join(dir, "big.mp4")
	if f, err := os.Create(big); err != nil {
		t.Fatal(err)
	} else {
		_ = f.Truncate(botOnePieceMax + 1)
		_ = f.Close()
	}

	f := &fakeService{guilds: testGuilds()[:1], members: map[string][]string{}}
	b := newBot(f)
	b.home = filepath.Join(dir, "home")
	b.filesRoot = dir

	ids, err := b.attach("c1", botCommand{Files: []string{pic, doc, big}, Text: "look", ReplyTo: "m0"})
	if err != nil {
		t.Fatal(err)
	}
	// Several files and a caption are ONE message: each file is readied
	// (prepared, or staged when large) and then the album goes once.
	if len(ids) != 1 || ids[0] != "file-3" {
		t.Fatalf("ids = %v", ids)
	}
	got := f.files
	if len(got) != 3 {
		t.Fatalf("calls %+v", got)
	}
	if got[0].via != "prepare:image" || !strings.HasPrefix(got[0].uri, "data:image/png;base64,") || got[0].w != 2 || got[0].h != 1 {
		t.Fatalf("picture went %+v", got[0])
	}
	if got[1].via != "prepare:file" || got[1].uri != "data:text/plain;base64,aGVsbG8=" || got[1].name != "notes.txt" {
		t.Fatalf("document went %+v", got[1])
	}
	if want := fmt.Sprintf("ticket|%d|video/mp4|big.mp4|%d", botOnePieceMax+1, botOnePieceMax+1); len(f.ingested) != 1 || f.ingested[0] != want {
		t.Fatalf("ingested %v, want %s", f.ingested, want)
	}
	// The album names them in order, with the reply and the caption.
	if a := got[2]; a.via != "album" || a.name != "p-file-1,p-file-2,staged:staged:" || a.replyTo != "m0" || a.text != "look" {
		t.Fatalf("album %+v", a)
	}

	// One file is a message of its own, as it always was.
	f.files = nil
	if ids, err := b.attach("c1", botCommand{Files: []string{pic}, Text: "one", ReplyTo: "m1"}); err != nil || len(ids) != 1 ||
		f.files[0].via != "attachment" || f.files[0].text != "one" || f.files[0].replyTo != "m1" {
		t.Fatalf("one file: %v %v %+v", ids, err, f.files)
	}

	// A held file goes only on the command's word, as on a person's.
	f.files = nil
	if _, err := b.attach("c1", botCommand{Files: []string{doc}, Mode: "asis"}); err != nil || f.files[0].via != "asis" {
		t.Fatalf("asis: %v %+v", err, f.files)
	}
	if _, err := b.attach("c1", botCommand{Files: []string{doc}, Mode: "droptext"}); err != nil || f.files[1].via != "droptext" {
		t.Fatalf("droptext: %v %+v", err, f.files)
	}
	if _, err := b.attach("c1", botCommand{Files: []string{doc}, Mode: "yolo"}); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestBotAttachRefusesBadPaths(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	for _, d := range []string{home, filepath.Join(home, "mls"), filepath.Join(home, "art"), filepath.Join(dir, "out")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string, b []byte) string {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := write(filepath.Join(dir, "ok.txt"), []byte("x"))
	art := write(filepath.Join(home, "art", "a.txt"), []byte("x"))
	keystore := write(filepath.Join(home, "keystore.json"), []byte("secret"))
	mls := write(filepath.Join(home, "mls", "state"), []byte("secret"))
	empty := write(filepath.Join(dir, "empty"), nil)
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(keystore, link); err != nil {
		t.Fatal(err)
	}
	// A directory symlink that leads into the identity.
	if err := os.Symlink(home, filepath.Join(dir, "h")); err != nil {
		t.Fatal(err)
	}
	// Where FIFOs exist, one stands in for any path that is not a file.
	fifo := filepath.Join(dir, "fifo")
	if mkfifo(fifo) != nil {
		fifo = dir
	}

	f := &fakeService{}
	b := newBot(f)
	b.home = home
	if _, err := b.attach("c1", botCommand{Files: []string{ok}}); err == nil || !strings.Contains(err.Error(), "CONCORD_BOT_FILES") {
		t.Fatalf("with no CONCORD_BOT_FILES, attach must be off: %v", err)
	}
	b.filesRoot = dir
	for p, want := range map[string]string{
		"ok.txt":                                 "absolute",
		link:                                     "symlink",
		dir:                                      "not a regular file",
		fifo:                                     "not a regular file",
		empty:                                    "empty",
		keystore:                                 "identity",
		mls:                                      "identity",
		filepath.Join(dir, "h", "keystore.json"): "identity",
		filepath.Join(dir, "missing"):            "no such file",
	} {
		// A bad path anywhere in the list sends nothing at all.
		_, err := b.attach("c1", botCommand{Files: []string{ok, p}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", p, err, want)
		}
	}
	if len(f.files) != 0 {
		t.Fatalf("sent %d files on refused commands", len(f.files))
	}
	if _, err := b.attach("c1", botCommand{Files: []string{art}}); err != nil {
		t.Fatalf("a file in a subdirectory of the bot's home: %v", err)
	}
	b.filesRoot = filepath.Join(dir, "out")
	if _, err := b.attach("c1", botCommand{Files: []string{ok}}); err == nil || !strings.Contains(err.Error(), "CONCORD_BOT_FILES") {
		t.Fatalf("outside the root: %v", err)
	}
	for _, line := range []string{`{"cmd":"attach","channel":"c"}`, `{"cmd":"attach","files":["/x"]}`,
		`{"cmd":"attach","channel":"c","files":["1","2","3","4","5","6","7","8","9","10","11"]}`} {
		if _, err := parseBotCommand([]byte(line)); err == nil {
			t.Errorf("%s accepted", line)
		}
	}
}

// The message event carries the core's answer to "is this to me?": the bot
// reads mentionsMe and mentionReasons, and never re-derives them from text.
func TestBotMessageSaysWhetherItIsAddressed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeService{guilds: testGuilds()[:2], members: map[string][]string{"g1": {"SELF", "ALICE"}}, name: "bot",
		mentions: func(m domain.Message) []string {
			if strings.Contains(m.Content, "@mods") {
				return []string{"role:r-mods", "everyone"}
			}
			return nil
		}}
	h := startBot(t, ctx, f)
	h.expect("ready")
	now := time.Now()
	f.deliver(domain.Message{ID: "a1", ChannelID: "c1", Sender: []byte("ALICE"), Content: "@mods @everyone look", Sent: now})
	msg := h.expect("message")
	why, _ := msg["mentionReasons"].([]any)
	if msg["mentionsMe"] != true || len(why) != 2 || why[0] != "role:r-mods" || why[1] != "everyone" {
		t.Fatalf("addressed message = %v", msg)
	}
	f.deliver(domain.Message{ID: "a2", ChannelID: "c1", Sender: []byte("ALICE"), Content: "nothing for the bot", Sent: now})
	msg = h.expect("message")
	if v, ok := msg["mentionsMe"]; !ok || v != false {
		t.Fatalf("mentionsMe must be present and false: %v", msg)
	}
	if _, ok := msg["mentionReasons"]; ok {
		t.Fatalf("no reasons expected: %v", msg)
	}
}
