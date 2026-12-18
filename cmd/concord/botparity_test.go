package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// parityFake adds the parity calls to fakeService, recording each as a line.
type parityFake struct {
	*fakeService
	pmu     sync.Mutex
	calls   []string
	stored  map[string]domain.Message
	history []domain.Message // one channel's, oldest first
}

func (p *parityFake) rec(format string, a ...any) error {
	p.pmu.Lock()
	p.calls = append(p.calls, fmt.Sprintf(format, a...))
	p.pmu.Unlock()
	return nil
}
func (p *parityFake) EditMessage(ch, id, text, dir string, _ ...string) error {
	return p.rec("edit %s %s %s", ch, id, text)
}
func (p *parityFake) DeleteMessage(ch, id string) error { return p.rec("delete %s %s", ch, id) }
func (p *parityFake) PinMessage(ch, id string, _ ...string) error {
	return p.rec("pin %s %s", ch, id)
}
func (p *parityFake) MessageByID(id string) (domain.Message, bool, error) {
	m, ok := p.stored[id]
	return m, ok, nil
}
func (p *parityFake) Messages(ch string, limit int) ([]domain.Message, error) { return nil, nil }
func (p *parityFake) MessagesBefore(ch string, before int64, limit int) ([]domain.Message, error) {
	var older []domain.Message
	for _, m := range p.history {
		if m.Sent.UnixNano() < before {
			older = append(older, m)
		}
	}
	if len(older) > limit {
		older = older[len(older)-limit:]
	}
	return older, nil
}
func (p *parityFake) SearchMessages(q string, limit int, _ ...store.SearchFilter) ([]domain.Message, error) {
	var out []domain.Message
	for _, m := range p.history {
		if strings.Contains(m.Content, q) {
			out = append(out, m)
		}
	}
	return out, nil
}
func (p *parityFake) ForumBoard(g, f string) (app.ForumBoard, error) {
	return app.ForumBoard{ForumID: f, Posts: []app.ForumPost{{ID: "t1", Title: "Bug: crash", Solved: true}}}, nil
}
func (p *parityFake) CreateThread(g, f, title, first string, tags []string) (domain.Channel, error) {
	p.rec("thread %s %s %s %s", g, f, title, first)
	return domain.Channel{ID: "t2", Name: title}, nil
}
func (p *parityFake) SendTyping(ch string) error { return p.rec("typing %s", ch) }
func (p *parityFake) StopTyping(ch string) error { return p.rec("stoptyping %s", ch) }
func (p *parityFake) MarkReadLatest(chs []string) (map[string]int64, error) {
	return nil, p.rec("read %v", chs)
}
func (p *parityFake) LeaveGuild(g string) error                    { return p.rec("leave %s", g) }
func (p *parityFake) SetNickname(g, nick string) error             { return p.rec("nick %s %s", g, nick) }
func (p *parityFake) BlockUser(f string) error                     { return p.rec("block %s", f) }
func (p *parityFake) UnblockUser(f string) error                   { return p.rec("unblock %s", f) }
func (p *parityFake) GuildHasMember(g, f string) bool              { return f == "ALIC E" }
func (p *parityFake) KickMember(g, f, r string) error              { return p.rec("kick %s %s %s", g, f, r) }
func (p *parityFake) BanMember(g, f, r string) error               { return p.rec("ban %s %s %s", g, f, r) }
func (p *parityFake) UnbanMember(g, f string) error                { return p.rec("unban %s %s", g, f) }
func (p *parityFake) UnmuteMember(g, f string) error               { return p.rec("unmute %s %s", g, f) }
func (p *parityFake) ShareableInviteCode(g string) (string, error) { return "CODE-" + g, nil }
func (p *parityFake) MuteMember(g, f string, min int, r string) error {
	return p.rec("mute %s %s %d %s", g, f, min, r)
}

func TestBotParityCommands(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var hist []domain.Message
	for i := 0; i < 5; i++ {
		m := domain.Message{ID: fmt.Sprintf("h%d", i), ChannelID: "c1", Sender: []byte("ALICE"), Content: fmt.Sprintf("line %d", i), Sent: t0.Add(time.Duration(i) * time.Minute)}
		if i >= 3 {
			m.ReplyTo = "h1"
		}
		hist = append(hist, m)
	}
	hist = append(hist, domain.Message{ID: "hb", ChannelID: "c1", Sender: []byte("BLOCKED"), Content: "line from a blocked sender", ReplyTo: "h1", Sent: t0.Add(10 * time.Minute)})
	f := &parityFake{
		fakeService: &fakeService{guilds: testGuilds()[:2], members: map[string][]string{"g1": {"SELF"}}, name: "bot"},
		stored: map[string]domain.Message{
			"pinned": {ID: "pinned", ChannelID: "c1", Pinned: true},
			"plain":  {ID: "plain", ChannelID: "c1"},
			"other":  {ID: "other", ChannelID: "c3"},
		},
		history: hist,
	}
	h := startBot(t, ctx, f)
	h.expect("ready")

	h.send(`{"cmd":"edit","channel":"c1","message":"m1","text":"fixed"}`)
	h.expect("ok")
	h.send(`{"cmd":"delete","channel":"Tavern/#general","message":"m1"}`)
	h.expect("ok")
	// pin and unpin ask for a state: only a change toggles.
	for _, line := range []string{
		`{"cmd":"pin","channel":"c1","message":"pinned"}`, `{"cmd":"pin","channel":"c1","message":"plain"}`,
		`{"cmd":"unpin","channel":"c1","message":"plain"}`, `{"cmd":"unpin","channel":"c1","message":"pinned"}`,
	} {
		h.send(line)
		h.expect("ok")
	}
	h.send(`{"cmd":"pin","channel":"c1","message":"other"}`)
	if e := h.expect("error"); !strings.Contains(e["error"].(string), "no message") {
		t.Fatalf("pin across channels: %v", e)
	}

	h.send(`{"cmd":"poll","channel":"c1","text":"Lunch?","options":["soup","bread"],"multi":true}`)
	sent := h.expect("sent")
	tok := strings.TrimSuffix(strings.TrimPrefix(sent["messageId"].(string), "own-[poll](concord://poll/v1/"), ")")
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	var poll struct {
		Q     string   `json:"q"`
		Opts  []string `json:"opts"`
		Multi bool     `json:"multi"`
	}
	if err != nil || json.Unmarshal(raw, &poll) != nil || poll.Q != "Lunch?" || len(poll.Opts) != 2 || !poll.Multi {
		t.Fatalf("poll token %q: %+v %v", tok, poll, err)
	}
	h.send(`{"cmd":"vote","channel":"c1","message":"p1","option":2}`)
	h.expect("ok")
	if got := f.reacts[len(f.reacts)-1]; got != "c1/p1/2️⃣" {
		t.Fatalf("vote reacted %q", got)
	}

	// history: a page, oldest first, with a cursor back; since stops it.
	h.send(`{"cmd":"history","channel":"c1","limit":2}`)
	page := h.expect("history")
	msgs := page["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["messageId"] != "h4" || page["before"] == nil {
		// The newest two are h4 and the blocked hb; hb is dropped.
		t.Fatalf("history page = %v", page)
	}
	h.send(fmt.Sprintf(`{"cmd":"history","channel":"c1","limit":2,"before":%q}`, page["before"]))
	page = h.expect("history")
	if msgs = page["messages"].([]any); len(msgs) != 2 || msgs[0].(map[string]any)["messageId"] != "h2" || msgs[1].(map[string]any)["messageId"] != "h3" {
		t.Fatalf("second page = %v", page)
	}
	h.send(fmt.Sprintf(`{"cmd":"history","channel":"c1","limit":50,"since":%q}`, t0.Add(2*time.Minute).Format(time.RFC3339)))
	page = h.expect("history")
	if msgs = page["messages"].([]any); len(msgs) != 3 || page["before"] != nil {
		t.Fatalf("since page = %v", page)
	}
	h.send(`{"cmd":"history","channel":"c1","before":"yesterday"}`)
	h.expect("error")

	h.send(`{"cmd":"replies","channel":"c1","message":"h1"}`)
	rep := h.expect("replies")
	if msgs = rep["messages"].([]any); len(msgs) != 2 || msgs[0].(map[string]any)["messageId"] != "h3" {
		t.Fatalf("replies = %v", rep)
	}
	h.send(`{"cmd":"threads","channel":"c2"}`)
	if th := h.expect("threads")["threads"].([]any); len(th) != 1 || th[0].(map[string]any)["solved"] != true {
		t.Fatalf("threads = %v", th)
	}
	h.send(`{"cmd":"thread","channel":"c2","text":"Idea","body":"what if"}`)
	if v := h.expect("thread"); v["channelId"] != "t2" {
		t.Fatalf("thread = %v", v)
	}
	h.send(`{"cmd":"search","text":"line 2"}`)
	if v := h.expect("search")["messages"].([]any); len(v) != 1 || v[0].(map[string]any)["guild"] != "Tavern" {
		t.Fatalf("search = %v", v)
	}
	h.send(`{"cmd":"invite","guild":"Tavern"}`)
	if v := h.expect("invite"); v["invite"] != "CODE-g1" {
		t.Fatalf("invite = %v", v)
	}
	for _, line := range []string{
		`{"cmd":"typing","channel":"c1"}`, `{"cmd":"typing","channel":"c1","stop":true}`, `{"cmd":"read","channel":"c1"}`,
		`{"cmd":"nick","guild":"Tavern","text":"Bot"}`, `{"cmd":"block","fingerprint":"alice"}`, `{"cmd":"unblock","fingerprint":"alice"}`,
		`{"cmd":"kick","guild":"g1","fingerprint":"alice","text":"spam"}`, `{"cmd":"ban","guild":"g1","fingerprint":"alice","text":"spam"}`,
		`{"cmd":"unban","guild":"g1","fingerprint":"alice"}`, `{"cmd":"mute","guild":"g1","fingerprint":"alice","minutes":10}`,
		`{"cmd":"unmute","guild":"g1","fingerprint":"alice"}`, `{"cmd":"leave","guild":"Works"}`,
	} {
		h.send(line)
		if v := h.next(5 * time.Second); v["type"] != "ok" {
			t.Fatalf("%s: %v", line, v)
		}
	}
	h.send(`{"cmd":"kick","guild":"g1","fingerprint":"bob"}`)
	h.expect("error")

	want := []string{
		"edit c1 m1 fixed", "delete c1 m1", "pin c1 plain", "pin c1 pinned",
		"thread g1 c2 Idea what if", "typing c1", "stoptyping c1", "read [c1]", "nick g1 Bot",
		"block ALIC E", "unblock ALIC E", "kick g1 ALIC E spam", "ban g1 ALIC E spam", "unban g1 ALIC E",
		"mute g1 ALIC E 10 ", "unmute g1 ALIC E", "leave g2",
	}
	if got := strings.Join(f.calls, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

func TestParseParityCommands(t *testing.T) {
	for line, wantErr := range map[string]string{
		`{"cmd":"edit","channel":"c","message":"m"}`:                  `missing "text"`,
		`{"cmd":"poll","channel":"c","text":"q","options":["one"]}`:   "2 to 10",
		`{"cmd":"vote","channel":"c","message":"m","option":0}`:       "option number",
		`{"cmd":"vote","channel":"c","message":"m"}`:                  "option number",
		`{"cmd":"mute","guild":"g","fingerprint":"f"}`:                "minutes",
		`{"cmd":"kick","guild":"g"}`:                                  `missing "fingerprint"`,
		`{"cmd":"history"}`:                                           `missing "channel"`,
		`{"cmd":"history","channel":"c","limit":5,"since":"0","x":1}`: "unknown field",
		`{"cmd":"search"}`:                                            `missing "text"`,
	} {
		if _, err := parseBotCommand([]byte(line)); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%s: err = %v, want %q", line, err, wantErr)
		}
	}
	// Without the parity calls (an older service), each says so, not "unknown".
	b := newBot(&fakeService{guilds: testGuilds()})
	go func() {
		for range b.out {
		}
	}()
	c, err := parseBotCommand([]byte(`{"cmd":"typing","channel":"c1"}`))
	if err != nil || !b.handleMore(c) {
		t.Fatalf("typing not handled: %v", err)
	}
}
