package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// accountHome is a profile directory holding an account; bot says whether it
// has run as `concord --bot`.
func accountHome(t *testing.T, bot bool) string {
	t.Helper()
	home := privateTestDir(t)
	if _, _, err := identity.LoadOrCreate(filepath.Join(home, "keystore.json"), "pass"); err != nil {
		t.Fatal(err)
	}
	if bot {
		if err := markBotHome(home); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// A bot's account is adopted only when asked, keeps its keystore, and is
// marked as adopted.
func TestAdoptBotHome(t *testing.T) {
	home := accountHome(t, true)
	key, _ := os.ReadFile(filepath.Join(home, "keystore.json"))
	if _, err := claimAgentHome(home, false); err == nil || !strings.Contains(err.Error(), "--adopt") {
		t.Fatalf("a bot's account was taken without --adopt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, agentConfigFile)); err == nil {
		t.Fatal("a refused adoption wrote a config")
	}
	c, err := claimAgentHome(home, true)
	if err != nil || !c.Adopted || c.Owner != "" || c.Granted {
		t.Fatalf("adopt = %+v, %v", c, err)
	}
	if saved, have, err := loadAgentConfig(home); err != nil || !have || !saved.Adopted {
		t.Fatalf("the adoption was not recorded: %+v %v %v", saved, have, err)
	}
	if after, _ := os.ReadFile(filepath.Join(home, "keystore.json")); string(after) != string(key) {
		t.Fatal("adopting changed the bot's key")
	}
	// Not approved yet: it may be paired again, with or without the flag.
	if _, err := claimAgentHome(home, false); err != nil {
		t.Fatalf("an adopted, unapproved agent could not be paired again: %v", err)
	}
}

// A person's account is never adopted, however it is asked.
func TestAdoptRefusesAPersonsAccount(t *testing.T) {
	home := accountHome(t, false)
	for _, adopt := range []bool{false, true} {
		if _, err := claimAgentHome(home, adopt); err == nil {
			t.Fatalf("a person's account was taken (adopt=%v)", adopt)
		}
	}
	if _, err := os.Stat(filepath.Join(home, agentConfigFile)); err == nil {
		t.Fatal("pairing wrote into a person's profile directory")
	}
	// A marker that is a symlink is no marker: it could name anything.
	if err := os.Symlink(filepath.Join(t.TempDir(), "x"), filepath.Join(home, botMarkerFile)); err != nil {
		t.Fatal(err)
	}
	if isBotHome(home) {
		t.Fatal("a symlinked marker made a person's account a bot's")
	}
	if _, err := claimAgentHome(home, true); err == nil {
		t.Fatal("a symlinked marker let a person's account be adopted")
	}
	// --adopt with nothing to adopt is an error, not a fresh agent.
	if _, err := claimAgentHome(privateTestDir(t), true); err == nil || !strings.Contains(err.Error(), "no bot's account") {
		t.Fatalf("--adopt on an empty directory = %v", err)
	}
}

// An agent its owner approved is never paired again: not to another owner,
// whose code it does not even join, and not to the same one.
func TestAdoptRefusesAHomePairedToAnother(t *testing.T) {
	home := accountHome(t, true)
	if err := saveAgentConfig(home, agentConfig{Owner: "FIRST", Guild: "pair", Channel: "pairc", Granted: true, Adopted: true}); err != nil {
		t.Fatal(err)
	}
	for _, adopt := range []bool{false, true} {
		if _, err := claimAgentHome(home, adopt); err == nil || !strings.Contains(err.Error(), "already paired") {
			t.Fatalf("an approved agent was claimed again (adopt=%v): %v", adopt, err)
		}
	}
	second, _, err := identity.LoadOrCreate(filepath.Join(t.TempDir(), "keystore.json"), "pass")
	if err != nil {
		t.Fatal(err)
	}
	svc := &pairingService{fakeAgentService: &fakeAgentService{fakeService: &fakeService{members: map[string][]string{}}},
		guild: domain.Guild{ID: "pair2", Kind: "dm", OwnerID: second.PublicKey(), Channels: []domain.Channel{{ID: "pairc2"}}}}
	c := agentConfig{Owner: "FIRST", Guild: "pair", Channel: "pairc", Granted: true, Adopted: true}
	got, err := pairWith(svc, "code", c)
	if err == nil || got.Owner != "FIRST" {
		t.Fatalf("an approved agent was rebound: %+v, %v", got, err)
	}
	if len(svc.verified) != 0 || len(svc.left) != 0 {
		t.Fatalf("a refused rebind went on to verify %v or left %v", svc.verified, svc.left)
	}
}

// Until its owner approves it, an agent leaves nothing: an adopted bot whose
// pairing is turned down keeps the guilds it had.
func TestAgentLeavesNothingBeforeApproval(t *testing.T) {
	h := startAgent(t, agentConfig{Adopted: true})
	h.svc.mu.Lock()
	h.svc.members["g1"] = []string{"SELF", "ALICE"}
	h.svc.mu.Unlock()
	h.a.onEvent(agentEvent{Type: "member"})
	h.svc.amu.Lock()
	left := strings.Join(h.svc.left, ",")
	h.svc.amu.Unlock()
	if left != "" {
		t.Fatalf("an unapproved agent left %q", left)
	}
	if h.a.wants(agentEvent{Type: "message", GuildID: "g1", ChannelID: "c1", MessageID: "x", Sender: "ALICE", Content: "@Scout hi", MentionReasons: []string{"user"}}) {
		t.Fatal("an unapproved agent would answer")
	}
}

func TestTakeFlag(t *testing.T) {
	got, rest := takeFlag([]string{"--name", "S", "--adopt", "--", "cmd", "--adopt"}, "--adopt")
	if !got || strings.Join(rest, " ") != "--name S -- cmd --adopt" {
		t.Fatalf("takeFlag = %v %q", got, rest)
	}
}
