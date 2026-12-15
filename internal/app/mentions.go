package app

import (
	"strings"

	"github.com/ZahakJ/concord/internal/domain"
)

// mentions.go is the one rule for "does this message address me, and why?".
// The inbox scan applies it to stored rows; MentionReasons applies it to a
// message as it arrives, for the bot protocol and the bridge's live event.
// The client asks the same question in frontend/src/lib/mention.js, and both
// sides are held to internal/app/testdata/mention_cases.json.

// Why a message addresses this account. A role is named by its id, so a
// renamed role keeps its reason and two roles with one name stay apart.
const (
	MentionUser       = "user"
	MentionRolePrefix = "role:"
	MentionEveryone   = "everyone"
	MentionHere       = "here"
)

// heldRole is a role this account holds in one guild.
type heldRole struct{ ID, Name string }

// mentionReasons applies the rule to one message body. kind is the row's
// kind; fromSelf is whether this account wrote it; mirrored whether a bridge
// carried it in from another network.
//
// A mirrored row addresses nobody: its @words were written on Discord, to
// Discord's members, and a name or role that happens to match one here is a
// coincidence a Discord user could aim (DISCORD-BRIDGE 6.1). Only chat counts;
// a guest's row may name you (one ping to one person), but @everyone, @here
// and roles need a real member, because a guest's message is relayed under
// its host's key and a guest must not reach the whole guild by typing a word.
// Your own @everyone is not a call to you.
//
// The reasons come in a fixed order: user, then roles as held, then everyone,
// then here.
func mentionReasons(body, kind string, mirrored, fromSelf bool, selfName string, roles []heldRole) []string {
	if mirrored || (kind != "" && kind != "guest") || !strings.Contains(body, "@") {
		return nil
	}
	var out []string
	if selfName != "" && mentionsWord(body, selfName) {
		out = append(out, MentionUser)
	}
	if kind != "" || fromSelf {
		return out
	}
	for _, r := range roles {
		if r.Name != "" && mentionsWord(body, r.Name) {
			out = append(out, MentionRolePrefix+r.ID)
		}
	}
	if mentionsWord(body, "everyone") {
		out = append(out, MentionEveryone)
	}
	if mentionsWord(body, "here") {
		out = append(out, MentionHere)
	}
	return out
}

// MentionReasons reports why m addresses this account, judged against the
// roles the account holds in m's guild right now; nil when it does not. It
// reads the folded governance state the committer keeps, not the log, so it
// costs a map lookup and a scan of the body, and nothing at all for a body
// without an "@".
//
// A channel this account may not read addresses it with nothing: a ping there
// is meant for the people who can see it.
func (s *Service) MentionReasons(m domain.Message) []string {
	// m.Unverified: a row another member served with nothing proving who
	// wrote it speaks for nobody, so it calls nobody (unsignedrule.go).
	if m.Deleted || m.Expired || m.Unverified || !strings.Contains(m.Content, "@") {
		return nil
	}
	self := s.id.Fingerprint()
	guildID, _ := s.channelGuild(m.ChannelID)
	if guildID != "" && !s.canSeeChannel(guildID, m.ChannelID, self) {
		return nil
	}
	mirrored := len(m.Origin) > 0 || s.MirrorOf(m) != nil
	name := strings.TrimSpace(s.DisplayName())
	return mentionReasons(m.Content, m.Kind, mirrored, accountFingerprintOf(m.Sender) == self, name, s.myRolesIn(guildID))
}

// myRolesIn lists the roles this account holds in one guild.
func (s *Service) myRolesIn(guildID string) []heldRole {
	if guildID == "" {
		return nil
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return heldRolesLocked(s.govState[guildID], self)
}

// myRolesByGuild lists, per guild, the roles this account holds there. Roles
// are per-guild, so the map is too.
func (s *Service) myRolesByGuild() map[string][]heldRole {
	self := s.id.Fingerprint()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]heldRole, len(s.guilds))
	for gid := range s.guilds {
		if rs := heldRolesLocked(s.govState[gid], self); len(rs) > 0 {
			out[gid] = rs
		}
	}
	return out
}

func heldRolesLocked(st GuildState, fpr string) []heldRole {
	var out []heldRole
	for _, rid := range st.MemberRoles[fpr] {
		if r, ok := st.Roles[rid]; ok && r.Name != "" {
			out = append(out, heldRole{ID: rid, Name: r.Name})
		}
	}
	return out
}
