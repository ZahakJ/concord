package app

import (
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// syncgate.go holds the posting gates of the live lane (guild.go, the
// announcement, mute, slow-mode, send-right and closed-post checks) to rows
// that arrive by history sync (review 37, A3). The live lane judges a row
// when it is written; sync judges it later, after the rules may have changed,
// so each rule is taken as it stood at the row's place in the guild's
// converged governance: the ops dated at or before the row, folded as every
// peer folds them. A row the sender could not have posted then is refused. A
// row this device already holds keeps its place, as with a mirror-only room
// (A1).
//
// What governance does not record is judged as it stands now: whether a
// channel is an announcement channel is channel metadata with no history, so
// a member's row in one is refused even if the channel was converted after it
// was written. A closed post records when it was closed (Channel.LockedAt);
// one closed by a build that did not record it is not judged by its lock.
//
// The row's date is its author's to choose, so a member can still date a row
// to a time the rule did not hold and have it filed there, as history. What
// the gate closes is the present: nobody gets a row into an announcement
// channel, a closed post, a channel they may not write in, or past a mute or
// slow mode, dated when they could not have written it.

// syncGate is built once per payload and guild; states folds the op log once
// per distinct cut.
type syncGate struct {
	s       *Service
	guildID string
	ops     []govOp
	access  bool
	anchor  []byte
	noOwner bool
	dispute bool
	verify  func(govOp) bool
	states  map[int]GuildState
	// posted is what this payload has accepted so far, for slow mode:
	// channel|sender|kind -> the Sent (nanos) of each row.
	posted map[string][]int64
}

func (s *Service) newSyncGate(guildID string) *syncGate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g := &syncGate{s: s, guildID: guildID, states: map[int]GuildState{}, posted: map[string][]int64{}, verify: s.govSigs.verify}
	if gd, ok := s.guilds[guildID]; ok {
		g.access = accessFoldable(gd)
		g.anchor = s.foldAnchorLocked(gd)
	}
	g.ops = append(g.ops, s.govOps[guildID]...)
	g.noOwner = s.ownerUnverified[guildID]
	g.dispute = s.ownerConflicts[guildID] != 0
	return g
}

// stateAt is the governance state folded from the ops dated at or before t.
func (g *syncGate) stateAt(t time.Time) GuildState {
	cut := t.UnixNano()
	var in []govOp
	for _, o := range g.ops {
		if o.Time <= cut {
			in = append(in, o)
		}
	}
	if st, ok := g.states[len(in)]; ok {
		return st
	}
	st, _ := replayGuildFold(g.guildID, g.access, g.anchor, in, false, g.verify)
	if g.noOwner {
		st.owner = ""
	} else if g.dispute {
		st.disputeAccess(in, g.verify)
	}
	g.states[len(in)] = st
	return st
}

// refuses reports whether m, a posted row that is not held here, could not
// have been posted by its sender at its date.
func (g *syncGate) refuses(m domain.Message, fpr string) bool {
	s := g.s
	st := g.stateAt(m.Sent)
	owner := st.owner
	moderator := fpr != "" && (fpr == owner || st.Can(owner, fpr, PermManageMessages) || st.Can(owner, fpr, PermManageChannels))
	if s.channelIsAnnouncement(m.ChannelID) && !moderator {
		return true
	}
	if !st.CanSendIn(m.ChannelID, s.channelParent(g.guildID, m.ChannelID), fpr) {
		return true
	}
	if until := st.Muted[fpr]; until > m.Sent.Unix() {
		return true
	}
	if at := s.postLockedAt(m.ChannelID); at > 0 && m.Sent.Unix() >= at {
		return true
	}
	if iv := st.SlowMode[m.ChannelID]; iv > 0 && !moderator {
		sent := m.Sent.UnixNano()
		from := sent - iv*int64(time.Second)
		key := m.ChannelID + "|" + fpr + "|" + m.Kind
		for _, p := range g.posted[key] {
			if p >= from && p < sent {
				return true
			}
		}
		if near, err := s.store.SenderPostedWithin(m.ChannelID, m.Sender, m.Kind, from, sent); err != nil || near {
			return true
		}
	}
	return false
}

// took records a row the gate let through, for slow mode within the payload.
func (g *syncGate) took(m domain.Message, fpr string) {
	key := m.ChannelID + "|" + fpr + "|" + m.Kind
	g.posted[key] = append(g.posted[key], m.Sent.UnixNano())
}

// postLockedAt is when a closed post was closed, or 0 when it is open or the
// time is not known.
func (s *Service) postLockedAt(channelID string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range s.guilds {
		for _, c := range g.Channels {
			if c.ID == channelID {
				if c.Locked {
					return c.LockedAt
				}
				return 0
			}
		}
	}
	return 0
}
