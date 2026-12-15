package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// asyncHarness is an agent with later answers on, and one request of
// ALICE's in #open to answer.
func asyncHarness(t *testing.T) (*agentHarness, string, agentEvent) {
	t.Helper()
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := h.a.serveAsync(ctx); err != nil {
		t.Fatal(err)
	}
	ev := agentEvent{Type: "message", GuildID: "g1", ChannelID: "c2", Channel: "open", MessageID: "ask1", Sender: "ALICE", Content: "@Scout look into it", MentionReasons: []string{"user"}}
	tk := h.a.issueTicket(ev)
	if tk == "" {
		t.Fatal("no ticket")
	}
	return h, tk, ev
}

// posted lists what the agent sent, by text.
func (h *agentHarness) posted() []string {
	var out []string
	for _, m := range h.replies() {
		out = append(out, m.ChannelID+"/"+m.ReplyTo+"/"+m.Content)
	}
	return out
}

func (h *agentHarness) waitPosted(want string) {
	h.t.Helper()
	h.until("a post of "+want, func() bool {
		for _, p := range h.posted() {
			if p == want {
				return true
			}
		}
		return false
	})
}

// A later answer goes where the request came from, as a reply to it, through
// the socket, defused like any reply.
func TestAgentAsyncPost(t *testing.T) {
	h, tk, _ := asyncHarness(t)
	h.a.async.mu.Lock()
	sock := h.a.async.sock
	h.a.async.mu.Unlock()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	send := func(line string) map[string]string {
		if _, err := conn.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		raw, err := r.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]string
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if got := send(`{"cmd":"send","ticket":"` + tk + `","text":"done, @everyone"}`); got["type"] != "sent" {
		t.Fatalf("post = %v", got)
	}
	h.waitPosted("c2/ask1/done, @​everyone")
	if got := send(`{"cmd":"send","ticket":"forged","text":"x"}`); got["type"] != "error" {
		t.Fatalf("a forged ticket posted: %v", got)
	}
	if got := send(`{"cmd":"kick","ticket":"` + tk + `"}`); got["type"] != "error" {
		t.Fatalf("a command other than send was taken: %v", got)
	}
	// The ticket names the channel and the message; a line cannot pick others.
	if got := send(`{"cmd":"send","ticket":"` + tk + `","channel":"c1","replyTo":"zzz","text":"moved?"}`); got["type"] != "sent" {
		t.Fatalf("post = %v", got)
	}
	h.waitPosted("c2/ask1/moved?")
}

// Nothing posts once the agent is revoked, and its socket goes with it.
func TestAgentAsyncPostAfterRevoke(t *testing.T) {
	h, tk, _ := asyncHarness(t)
	h.say("pairc", "OWNER", "!agent revoke")
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("not revoked")
	}
	before := len(h.replies())
	if err := h.a.asyncPost(tk, "too late"); err == nil {
		t.Fatal("a later answer was taken after a revoke")
	}
	time.Sleep(100 * time.Millisecond)
	if len(h.replies()) != before {
		t.Fatalf("posted after a revoke: %v", h.posted())
	}
}

// An Off, or Answers me for a member who is not the owner, ends a ticket's
// right to post; turning the channel back on restores it, since the check
// is made at each post.
func TestAgentAsyncPostAfterOff(t *testing.T) {
	h, tk, _ := asyncHarness(t)
	h.say("pairc", "OWNER", "!agent deny g1 c2")
	h.settleControl()
	if err := h.a.asyncPost(tk, "after off"); err != errNotNow {
		t.Fatalf("a post after Off = %v", err)
	}
	h.say("pairc", "OWNER", "!agent allow g1 c2 owner")
	h.settleControl()
	if err := h.a.asyncPost(tk, "owner only"); err != errNotNow {
		t.Fatalf("a post for a non-owner in an Answers me channel = %v", err)
	}
	for _, p := range h.posted() {
		if strings.HasPrefix(p, "c2/ask1/") {
			t.Fatalf("posted %q", p)
		}
	}
}

// The owner gone from the chat ends it too, as keepToOwner would.
func TestAgentAsyncPostNeedsTheOwner(t *testing.T) {
	h, tk, _ := asyncHarness(t)
	h.svc.mu.Lock()
	h.svc.members["g1"] = []string{"SELF", "ALICE"}
	h.svc.mu.Unlock()
	if err := h.a.asyncPost(tk, "x"); err != errNotNow {
		t.Fatalf("a post with the owner gone = %v", err)
	}
}

// A ticket posts a few times, a channel takes a bounded number, a ticket
// expires, and a non-owner's caps count each post.
func TestAgentAsyncPostLimits(t *testing.T) {
	h, tk, ev := asyncHarness(t)
	for i := 0; i < agentTicketPosts; i++ {
		if err := h.a.asyncPost(tk, "part"); err != nil {
			t.Fatalf("post %d: %v", i+1, err)
		}
	}
	if err := h.a.asyncPost(tk, "one more"); err != errTooMany {
		t.Fatalf("a ticket posted past its limit: %v", err)
	}

	// The channel: many tickets, one channel.
	h.a.mu.Lock()
	h.a.recent, h.a.others = map[string][]time.Time{}, nil
	h.a.mu.Unlock()
	n := agentTicketPosts
	for i := 0; i < agentChannelPosts; i++ {
		if h.a.asyncPost(h.a.issueTicket(ev), "flood") == nil {
			n++
		}
	}
	if n != agentChannelPosts {
		t.Fatalf("the channel took %d posts, want %d", n, agentChannelPosts)
	}

	// Expiry.
	now := time.Now()
	h.a.mu.Lock()
	h.a.now = func() time.Time { return now.Add(agentTicketTTL) }
	h.a.mu.Unlock()
	if err := h.a.asyncPost(h.a.issueTicket(ev), "x"); err != nil && err != errTooMany {
		t.Fatalf("a fresh ticket = %v", err)
	}
	old := tk
	if err := h.a.asyncPost(old, "x"); err != errTicket {
		t.Fatalf("an expired ticket = %v", err)
	}
}

// A non-owner's posts count against their cap.
func TestAgentAsyncPostCountsTheSendersCap(t *testing.T) {
	h, tk, _ := asyncHarness(t)
	h.a.mu.Lock()
	full := make([]time.Time, agentSenderCap)
	for i := range full {
		full[i] = time.Now()
	}
	h.a.recent["ALICE"] = full
	h.a.mu.Unlock()
	if err := h.a.asyncPost(tk, "x"); err != errTooMany {
		t.Fatalf("a capped member's later answer = %v", err)
	}
}

// A real command runtime, given only its environment, answers later through
// the socket; its empty standard output posts nothing.
func TestAgentAsyncFromARealCommand(t *testing.T) {
	rt, err := newRuntime(runtimeConfig{Kind: "command", Argv: []string{os.Args[0], agentTestArg + "later"}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := startAgentWith(t, agentConfig{Granted: true, Default: agentDefaultOn}, rt)
	id := h.say("c2", "ALICE", "@Scout take your time")
	h.waitPosted("c2/" + id + "/answered later")
}
