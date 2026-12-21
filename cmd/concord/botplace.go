package main

import (
	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
)

// The real service answers the group question; a fake need not.
var _ interface{ IsGroupDM(guildID string) bool } = (*app.Service)(nil)

// botPlace is where a message lives, said the same way on every event about
// it: a message, its reactions, its edit and its deletion. Before it, only the
// message line named the guild, and "dm" was true for a group DM as for a
// private one, so a named group of five people read as a private conversation
// and an edit in it read as an edit from nowhere.
type botPlace struct {
	guildID string
	guild   string
	// dm: a direct conversation, one-to-one or a group DM. It has no
	// moderators and no channels beyond its one.
	dm bool
	// group: a direct conversation with more than two people (counting
	// those invited and not yet in). Never true without dm.
	group bool
}

// place reads a guild's kind. Whether a DM is a group is a question about its
// membership, which only the app can answer; a service that cannot answer it
// leaves group false.
func (b *bot) place(g domain.Guild) botPlace {
	p := botPlace{guildID: g.ID, guild: g.Name, dm: g.Kind == "dm" || g.Kind == "group"}
	if p.dm {
		if gs, ok := b.svc.(interface{ IsGroupDM(guildID string) bool }); ok {
			p.group = gs.IsGroupDM(g.ID)
		}
	}
	return p
}

// on writes the place into an event, overwriting whatever the caller put
// under the same keys so no event can say it twice and differently.
func (p botPlace) on(ev map[string]any) map[string]any {
	ev["guildId"], ev["guild"], ev["dm"], ev["group"] = p.guildID, p.guild, p.dm, p.group
	return ev
}

// at is on for the typed message line.
func (e botMessageEvent) at(p botPlace) botMessageEvent {
	e.GuildID, e.Guild, e.DM, e.Group = p.guildID, p.guild, p.dm, p.group
	return e
}
