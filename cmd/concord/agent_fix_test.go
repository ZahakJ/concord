package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// REVIEW-1849 F8: an allow names its guild, so a channel with the same id in
// another guild is not allowed with it.
func TestAgentPolicyIsPerGuild(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Channels: map[string]string{"g1/c2": "anyone"}})
	here := agentEvent{Type: "message", GuildID: "g1", ChannelID: "c2", MessageID: "a", Sender: "ALICE", Content: "@Scout hi", MentionReasons: []string{"user"}}
	if !h.a.wants(here) {
		t.Fatal("an allowed channel is not answered")
	}
	there := here
	there.GuildID = "elsewhere"
	if h.a.wants(there) {
		t.Fatal("an allow carried over to a channel of the same id in another guild")
	}
	id := h.say("pairc", "OWNER", "!agent allow c3 anyone") // the old form, no guild
	h.until("the old form to be refused", func() bool { return h.reacted(id, "❌") })
}

// A reply cannot read as another bot's command.
func TestAgentReplyIsNoCommand(t *testing.T) {
	for _, in := range []string{"!ban alice", "/kick bob", "  !x"} {
		if out := agentReply(in); strings.HasPrefix(out, "!") || strings.HasPrefix(out, "/") {
			t.Errorf("agentReply(%q) = %q starts like a command", in, out)
		}
	}
	if agentReply("fine!") != "fine!" {
		t.Error("a plain reply was changed")
	}
}

// REVIEW-1849 F9: an agent directory others may write is refused before
// anything in it is trusted, and writePrivate never writes through a symlink.
func TestAgentHomeMustBePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are not permissions here")
	}
	home := filepath.Join(t.TempDir(), "agent")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := saveAgentConfig(home, agentConfig{Owner: "OWNER"}); err != nil {
		t.Fatal(err)
	}
	if _, have, err := loadAgentConfig(home); err != nil || !have {
		t.Fatalf("a private home was refused: %v", err)
	}
	if err := os.Chmod(home, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadAgentConfig(home); err == nil {
		t.Fatal("a group-writable agent home was trusted")
	}
	if _, err := claimAgentHome(home, false); err == nil {
		t.Fatal("pairing claimed a group-writable agent home")
	}
	_ = os.Chmod(home, 0o700)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadAgentConfig(link); err == nil {
		t.Fatal("an agent home reached through a symlink was trusted")
	}

	// A symlink planted at the passphrase's name is replaced, not written
	// through.
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	pass := filepath.Join(home, agentPassFile)
	if err := os.Symlink(victim, pass); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(pass, []byte("secret\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("writePrivate wrote through a symlink: victim = %q", got)
	}
	fi, err := os.Lstat(pass)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("passphrase file = %v %v", fi.Mode(), err)
	}
}
