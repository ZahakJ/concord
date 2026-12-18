package app

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// mentionWorld is a Service named "ada" in one guild owned by someone else,
// whose governance fold is refolded after every op, as the committer does.
type mentionWorld struct {
	t     *testing.T
	s     *Service
	me    *identity.Identity
	owner *identity.Identity
	other *identity.Identity
	ops   []govOp
	seq   uint64
}

func newMentionWorld(t *testing.T) *mentionWorld {
	t.Helper()
	s, me := inboxService(t)
	w := &mentionWorld{t: t, s: s, me: me, owner: mustID(t), other: mustID(t)}
	s.guilds = map[string]*domain.Guild{testGuild: {ID: testGuild, Name: "Tavern", OwnerID: w.owner.PublicKey(),
		Channels: []domain.Channel{{ID: "c1", Name: "general"}, {ID: "staff", Name: "staff"}}}}
	s.channelToGuild = map[string]string{"c1": testGuild, "staff": testGuild}
	s.govState = map[string]GuildState{}
	w.fold()
	return w
}

func (w *mentionWorld) op(o govOp) {
	w.seq++
	o.Seq, o.Time, o.Color = w.seq, int64(w.seq), guildBinding(testGuild)
	w.ops = append(w.ops, signOp(w.owner, o))
	w.fold()
}

func (w *mentionWorld) fold() {
	st := replayIn(w.owner, w.ops)
	w.s.mu.Lock()
	w.s.govState[testGuild] = st
	w.s.mu.Unlock()
}

func (w *mentionWorld) role(id, name string) {
	w.op(govOp{Type: "role_upsert", RoleID: id, Name: name, Position: 1})
}

func (w *mentionWorld) grant(id string, add bool) {
	w.op(govOp{Type: "role_assign", RoleID: id, Target: w.me.Fingerprint(), Add: add})
}

// why asks the core about a message from someone else in channel ch.
func (w *mentionWorld) why(ch, kind, body string) []string {
	return w.s.MentionReasons(domain.Message{ID: "m", ChannelID: ch, Sender: w.other.PublicKey(),
		Kind: kind, Content: body, Sent: time.Now()})
}

func (w *mentionWorld) want(got []string, want ...string) {
	w.t.Helper()
	if len(want) == 0 {
		want = nil
	}
	if !reflect.DeepEqual(got, want) {
		w.t.Fatalf("reasons %q, want %q", got, want)
	}
}

func TestMentionReasonsUser(t *testing.T) {
	w := newMentionWorld(t)
	w.want(w.why("c1", "", "hey @ada, a question"), MentionUser)
	w.want(w.why("c1", "", "hey @Ada"), MentionUser)
	w.want(w.why("c1", "", "@adamant is someone else"))
	w.want(w.why("c1", "", "no at sign for ada"))
	// A guest may greet you by name: one ping to one person.
	w.want(w.why("c1", "guest", "hi @ada"), MentionUser)
	// A notice is not a ping.
	w.want(w.why("c1", "system", "@ada joined"))
}

// A role is reached by its id: the name that matches is whatever the role is
// called when the message arrives, and the reason names the id either way.
func TestMentionReasonsRoleFollowsRename(t *testing.T) {
	w := newMentionWorld(t)
	w.role("r1", "crew")
	w.want(w.why("c1", "", "@crew who is on?")) // not held yet
	w.grant("r1", true)
	w.want(w.why("c1", "", "@crew who is on?"), "role:r1")
	w.role("r1", "night-shift")
	w.want(w.why("c1", "", "@crew who is on?"))
	w.want(w.why("c1", "", "@night-shift who is on?"), "role:r1")
	// A new role works the moment it is granted, no code anywhere names it.
	w.role("r2", "Movie Night")
	w.grant("r2", true)
	w.want(w.why("c1", "", "@ada @Movie Night and @night-shift"), MentionUser, "role:r1", "role:r2")
	// A guest cannot reach a role, nor can a mirrored row.
	w.want(w.why("c1", "guest", "@night-shift"))
	mirrored := domain.Message{ID: "x", ChannelID: "c1", Sender: w.other.PublicKey(), Content: "@night-shift @ada",
		Origin: json.RawMessage(`{"net":"discord"}`), Sent: time.Now()}
	w.want(w.s.MentionReasons(mirrored))
}

func TestMentionReasonsRoleGrantedThenRevoked(t *testing.T) {
	w := newMentionWorld(t)
	w.role("r1", "crew")
	w.grant("r1", true)
	w.want(w.why("c1", "", "@crew"), "role:r1")
	w.grant("r1", false)
	w.want(w.why("c1", "", "@crew"))
	w.grant("r1", true)
	w.op(govOp{Type: "role_delete", RoleID: "r1"})
	w.want(w.why("c1", "", "@crew"))
}

func TestMentionReasonsEveryoneAndHere(t *testing.T) {
	w := newMentionWorld(t)
	w.want(w.why("c1", "", "@everyone release is out"), MentionEveryone)
	w.want(w.why("c1", "", "@here standup"), MentionHere)
	w.want(w.why("c1", "", "@here and @everyone"), MentionEveryone, MentionHere)
	w.want(w.why("c1", "", "@everyoneelse"))
	// Only a real member may broadcast; a guest's line is relayed under its
	// host's key.
	w.want(w.why("c1", "guest", "@everyone"))
	// Your own broadcast is not a call to you.
	own := domain.Message{ID: "o", ChannelID: "c1", Sender: w.me.PublicKey(), Content: "@everyone", Sent: time.Now()}
	w.want(w.s.MentionReasons(own))
}

// An email address is not a mention, of a person or of a role.
func TestMentionReasonsIgnoreEmailAddresses(t *testing.T) {
	w := newMentionWorld(t)
	w.role("r1", "crew")
	w.grant("r1", true)
	w.want(w.why("c1", "", "write to x@ada.com"))
	w.want(w.why("c1", "", "jobs@crew.org is the list"))
	w.want(w.why("c1", "", "x@everyone.net"))
	w.want(w.why("c1", "", "hi@ada"))
	w.want(w.why("c1", "", "write to x@ada.com, or ask @ada"), MentionUser)
}

// A ping in a channel this account may not read is not addressed to it.
func TestMentionReasonsUnreadableChannel(t *testing.T) {
	w := newMentionWorld(t)
	w.role("r1", "crew")
	w.grant("r1", true)
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{w.owner.Fingerprint()}}, Send: AccessRule{Mode: accessOpen}}
	w.op(govOp{Type: "channel_access", ChannelID: "staff", Name: only.normalize().encode()})
	if w.s.canSeeChannel(testGuild, "staff", w.me.Fingerprint()) {
		t.Fatal("the test channel is not closed to this account")
	}
	w.want(w.why("staff", "", "@ada @crew @everyone"))
	w.want(w.why("c1", "", "@ada @crew @everyone"), MentionUser, "role:r1", MentionEveryone)
}

// The scan of the body is skipped outright when it has no "@", and the
// answer is nil, not an empty list.
func TestMentionReasonsCheapWithoutAt(t *testing.T) {
	w := newMentionWorld(t)
	if got := w.why("c1", "", "plain words"); got != nil {
		t.Fatalf("got %#v", got)
	}
}
