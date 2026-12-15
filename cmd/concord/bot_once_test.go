package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// drainMessages empties the bot's output and counts the `message` events
// for one message id.
func drainMessages(b *bot, id string) int {
	n := 0
	for {
		select {
		case v := <-b.out:
			if ev, ok := v.(botMessageEvent); ok && ev.Type == "message" && ev.MessageID == id {
				n++
			}
		default:
			return n
		}
	}
}

// Review §40 N3. A script bot is told of a message once. The feed re-emits a
// stored row on every reaction, and the bot's memory of what it had reported
// held 8,192 ids: after that many others, a reaction on an old command
// reported the command as new, to a script that runs commands.
func TestBotReportsAMessageOnce(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	b := newBot(h.svc)
	req := domain.Message{ID: "req", ChannelID: "c1", Sender: []byte("OWNER"), Content: "!deploy", Sent: time.Now()}
	b.onMessage(req)
	if n := drainMessages(b, "req"); n != 1 {
		t.Fatalf("setup: the command was reported %d times", n)
	}
	say := func(from, count int) {
		for i := from; i < from+count; i++ {
			b.onMessage(domain.Message{ID: fmt.Sprintf("noise%d", i), ChannelID: "c2", Sender: []byte("MALLORY"), Content: "x", Sent: time.Now()})
			drainMessages(b, "")
		}
	}
	react := func() int {
		again := req
		again.Reactions = map[string][]string{"👍": {"MALLORY"}}
		b.onMessage(again)
		again.Reactions = nil
		b.onMessage(again)
		return drainMessages(b, "req")
	}
	say(0, seenCap+1) // anyone can say this much
	if n := react(); n != 0 {
		t.Fatalf("a reaction after %d other messages reported the old command as new, %d times", seenCap+1, n)
	}

	// Past the larger memory too: the id is let go, and the time before
	// which nothing is news has moved past the command.
	say(seenCap+1, takenCap)
	b.mu.Lock()
	held := b.taken["req"]
	size := len(b.taken)
	b.mu.Unlock()
	if held || size > takenCap {
		t.Fatalf("the id memory is not bounded: %d ids, the first still held: %v", size, held)
	}
	if !b.newsSince().After(req.Sent) {
		t.Fatal("an id was let go and the news floor did not move past its message")
	}
	if n := react(); n != 0 {
		t.Fatalf("a reaction after the id left the memory reported the old command as new, %d times", n)
	}

	// A message written after all that is still news.
	b.onMessage(domain.Message{ID: "later", ChannelID: "c1", Sender: []byte("OWNER"), Content: "!status", Sent: time.Now()})
	if n := drainMessages(b, "later"); n != 1 {
		t.Fatalf("a new message after the memory turned over was reported %d times", n)
	}
}

// Nothing dated ahead of now is news, and a message dated far ahead does not
// carry the news floor into the future when its id is let go.
func TestBotTakesNothingFromTheFuture(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	b := newBot(h.svc)
	b.onMessage(domain.Message{ID: "ahead", ChannelID: "c1", Sender: []byte("MALLORY"), Content: "!deploy", Sent: time.Now().Add(time.Hour)})
	if n := drainMessages(b, "ahead"); n != 0 {
		t.Fatalf("a message dated an hour ahead was reported %d times", n)
	}
	for i := 0; i < takenCap; i++ {
		b.onMessage(domain.Message{ID: fmt.Sprintf("n%d", i), ChannelID: "c2", Sender: []byte("MALLORY"), Content: "x", Sent: time.Now()})
		drainMessages(b, "")
	}
	b.onMessage(domain.Message{ID: "now", ChannelID: "c1", Sender: []byte("OWNER"), Content: "!status", Sent: time.Now()})
	if n := drainMessages(b, "now"); n != 1 {
		t.Fatalf("after a future-dated id was let go, a message written now was reported %d times: the bot went deaf", n)
	}
}
