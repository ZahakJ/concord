package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ZahakJ/concord/internal/domain"
)

// channelname.go settles what a channel is called, its topic, its category
// and its view from the governance log.
//
// All three travel on the guild-meta lane, and that lane is applied in arrival
// order and only by whoever is online. Two admins renaming the same channel at
// the same moment therefore left each peer with whichever frame reached it
// last, and a member who was offline for a rename, a topic or a move never
// heard of it at all: catch-up serves the channel list, but only channels the
// member did not have yet were adopted from it. Every one of those changes is
// also a signed op in the log (channel_rename, channel_topic, channel_move,
// channel_type),
// the log reaches everyone through catch-up, and it has one order on every
// device, so once it holds such an op the newest authorized one decides,
// exactly as loggedGuildName settles the guild's own name.

// loggedChannel is what the log says about one channel. Each part counts only
// when its has-flag is set: a channel the log never touched in that respect
// keeps whatever it has.
type loggedChannel struct {
	name, topic, category, view, ctype               string
	hasName, hasTopic, hasCategory, hasView, hasType bool

	// The order within a category: position counts only while the channel
	// is still in posCategory, the category it was placed in.
	position    int
	posCategory string
	hasPosition bool
	// Where an announcement channel publishes.
	links    []string
	hasLinks bool
	// A forum's tag palette, and its banner as forumBannerRef gives it.
	forumTags               []domain.ForumTag
	banner                  string
	hasForumTags, hasBanner bool
	// A forum post's board state (post_meta). lockedBy is who signed the
	// newest lock that settles.
	postTags                                     []string
	pinned, solved, locked                       bool
	lockedBy                                     string
	hasPostTags, hasPinned, hasSolved, hasLocked bool
}

// isChannelLayoutOp reports an op type settleChannelLayout reads.
func isChannelLayoutOp(t string) bool {
	switch t {
	case "channel_rename", "channel_topic", "channel_move", "channel_view", "channel_type", "category_delete",
		"channel_position", "channel_links", "forum_tags", "forum_banner", "post_meta":
		return true
	}
	return false
}

// The op payloads of the fields that used to travel only on meta frames. Each
// fits fields govOp already has, since a new field would be stripped by an
// older relay and break the signature (see govOp.Type).

// encodeChannelLinks is a channel_links op's Name: the ids, comma-joined.
func encodeChannelLinks(links []string) string { return strings.Join(links, ",") }

// decodeChannelLinks keeps the well-formed ids of a channel_links Name, once
// each, as sanitizeChannelRefs does for a frame's.
func decodeChannelLinks(name string) []string {
	if name == "" {
		return nil
	}
	var out []string
	for _, id := range strings.Split(name, ",") {
		if validEntityID(id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// encodeForumTagsOp is a forum_tags op's Name: the palette as JSON.
func encodeForumTagsOp(tags []domain.ForumTag) string {
	if len(tags) == 0 {
		return ""
	}
	b, _ := json.Marshal(tags)
	return string(b)
}

// decodeForumTagsOp reads a forum_tags Name; ok is false for one that is not
// a palette, which settles nothing.
func decodeForumTagsOp(name string) (tags []domain.ForumTag, ok bool) {
	if name == "" {
		return nil, true
	}
	if json.Unmarshal([]byte(name), &tags) != nil {
		return nil, false
	}
	return sanitizeForumTags(tags), true
}

// forumBannerRef is what a forum_banner op says: "" for none, a preset as it
// is, and an image by its digest. The image itself can be most of 400 KB, and
// the log is kept, replayed and served whole; it is in the channel record
// every sync serves, and a served copy is taken when it matches the digest
// (adoptServedForumBanners).
func forumBannerRef(banner string) string {
	if banner == "" || strings.HasPrefix(banner, presetPrefix) {
		return banner
	}
	sum := sha256.Sum256([]byte(banner))
	return bannerDigestPrefix + hex.EncodeToString(sum[:])
}

const bannerDigestPrefix = "sha256:"

// validForumBannerRef reports a forum_banner Name this build can settle from.
func validForumBannerRef(ref string) bool {
	if strings.HasPrefix(ref, bannerDigestPrefix) {
		h := strings.TrimPrefix(ref, bannerDigestPrefix)
		_, err := hex.DecodeString(h)
		return err == nil && len(h) == 2*sha256.Size
	}
	return ref == "" || (strings.HasPrefix(ref, presetPrefix) && sanitizeForumBanner(ref) == ref)
}

// post_meta's Name: "tags:<id,id>" or one of the marks "pinned", "solved",
// "locked", whose value is Add.
func postMetaTagsName(tags []string) string { return "tags:" + strings.Join(tags, ",") }

// postMetaField splits a post_meta Name into the field it sets and, for tags,
// the list.
func postMetaField(name string) (field, rest string) {
	if t, ok := strings.CutPrefix(name, "tags:"); ok {
		return "tags", t
	}
	return name, ""
}

// loggedChannels maps each channel the log has renamed, given a topic or moved
// to what its newest authorized ops say, in canonical log order.
func (s *Service) loggedChannels(guildID string) map[string]loggedChannel {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	if !ok {
		s.mu.RUnlock()
		return nil
	}
	ops := append([]govOp(nil), s.govOps[guildID]...)
	owner := s.foldAnchorLocked(g)
	s.mu.RUnlock()
	relevant := false
	for _, o := range ops {
		if o.Type != "category_delete" && isChannelLayoutOp(o.Type) {
			relevant = true
			break
		}
	}
	if !relevant {
		return nil
	}
	_, verdicts := replayGuildOpsIn(guildID, owner, ops, true, s.govSigs.verify)
	out := map[string]loggedChannel{}
	authors := s.claimedPostAuthors(ops)
	for _, o := range canonicalOps(ops) {
		if !verdicts[o.hash()].Applied || o.ChannelID == "" {
			continue
		}
		c := out[o.ChannelID]
		switch o.Type {
		case "channel_position":
			c.position, c.posCategory, c.hasPosition = o.Position, o.Target, true
		case "channel_links":
			c.links, c.hasLinks = decodeChannelLinks(o.Name), true
		case "forum_tags":
			tags, ok := decodeForumTagsOp(o.Name)
			if !ok {
				continue
			}
			c.forumTags, c.hasForumTags = tags, true
		case "forum_banner":
			if !validForumBannerRef(o.Name) {
				continue
			}
			c.banner, c.hasBanner = o.Name, true
		case "post_meta":
			// An author's op counts on the post that author opened, as
			// mayCuratePost has it; with the opening message not here yet
			// there is no author to match, and only a moderator's counts.
			if o.Target != "" && (authors[o.ChannelID] == "" || authors[o.ChannelID] != o.Target) {
				continue
			}
			field, rest := postMetaField(o.Name)
			switch field {
			case "tags":
				c.postTags, c.hasPostTags = sanitizePostTags(strings.Split(rest, ",")), true
			case "pinned":
				c.pinned, c.hasPinned = o.Add, true
			case "solved":
				c.solved, c.hasSolved = o.Add, true
			case "locked":
				c.locked, c.hasLocked = o.Add, true
				c.lockedBy = ""
				if o.Add {
					c.lockedBy = o.signerFpr()
				}
			default:
				continue
			}
		case "channel_rename":
			if o.Name == "" {
				continue
			}
			c.name, c.hasName = o.Name, true
		case "channel_topic":
			c.topic, c.hasTopic = o.Name, true
		case "channel_type":
			// A conversion. A type this build does not know settles nothing,
			// as the meta frame refuses one (validChannelType); "" is text.
			if !validChannelType(o.Name) {
				continue
			}
			c.ctype, c.hasType = o.Name, true
		case "channel_view":
			// A value this build does not draw settles nothing, rather than
			// clearing a view it does draw.
			if o.Name != "" && o.Name != domain.ViewDashboard {
				continue
			}
			c.view, c.hasView = o.Name, true
		case "channel_move":
			// Only a move that says where it went: Add marks one whose Target
			// names the category ("" for none). Older builds logged only the
			// fact of a move, and those settle nothing.
			if !o.Add {
				continue
			}
			c.category, c.hasCategory = o.Target, true
		case "category_delete":
			// Deleting a category un-categorizes its channels on every peer
			// (applyCategoryRemoved); a move logged before the delete must not
			// put them back into it.
			// Nor keep a place logged in it: applyCategoryRemoved gives its
			// channels new ones.
			for id, ch := range out {
				if ch.hasCategory && ch.category == o.ChannelID {
					ch.category = ""
				}
				if ch.hasPosition && ch.posCategory == o.ChannelID {
					ch.hasPosition = false
				}
				out[id] = ch
			}
			continue
		default:
			continue
		}
		out[o.ChannelID] = c
	}
	return out
}

// settleChannelLayout puts every channel the log speaks for on the name, topic
// and category the log gives it.
func (s *Service) settleChannelLayout(guildID string) {
	s.settleMu.Lock()
	defer s.settleMu.Unlock()
	s.settleChannelLayoutFrom(guildID, s.loggedChannels(guildID))
}

// settleChannelLayoutFrom is the settle from a reading of the log already
// made. Callers hold settleMu.
func (s *Service) settleChannelLayoutFrom(guildID string, logged map[string]loggedChannel) {
	if len(logged) == 0 {
		return
	}
	known := map[string]bool{"": true}
	if cats, err := s.store.Categories(guildID); err == nil {
		for _, c := range cats {
			known[c.ID] = true
		}
	}
	for chID, want := range logged {
		if !s.channelInGuild(chID, guildID) {
			continue
		}
		// A post's state settles only on a post of a forum in this guild,
		// the check applyPostMeta makes.
		isPost := false
		if want.hasPostTags || want.hasPinned || want.hasSolved || want.hasLocked {
			_, _, isPost = s.postAndForum(guildID, chID)
		}
		renamed, rest, viewed, linked, forum := false, false, false, false, false
		updated, groupID, changed := s.mutateChannel(guildID, chID, func(c *domain.Channel) bool {
			if want.hasName && c.Name != want.name {
				c.Name, renamed = want.name, true
			}
			// The type first: whether a view may stand depends on it. A
			// channel that is not text drops its view, as addChannel would
			// (sanitizeChannelView), whichever path converted it; one turned
			// to text lets the logged view settle below. "" and "text" are the same type and not a change.
			if want.hasType && (domain.Channel{Type: want.ctype}).ChannelType() != c.ChannelType() {
				c.Type, rest = want.ctype, true
			}
			if was := c.View; was != "" {
				sanitizeChannelView(c)
				viewed = c.View != was
			}
			if want.hasTopic && c.Topic != want.topic {
				c.Topic, rest = want.topic, true
			}
			// Only where a view means something: the field is not carried on
			// a channel that is not a text channel (sanitizeChannelView).
			if want.hasView && c.View != want.view && viewable(*c) {
				c.View, viewed = want.view, true
			}
			// A category this device has not heard of yet would put the channel
			// in a section that is not on screen; the settle that runs when the
			// category arrives puts it there.
			if want.hasCategory && c.Category != want.category && known[want.category] {
				c.Category, rest = want.category, true
			}
			// A place within a category, while the channel is still in it.
			if want.hasPosition && c.Category == want.posCategory && c.Position != want.position {
				c.Position, rest = want.position, true
			}
			if want.hasLinks && !slices.Equal(c.Links, want.links) {
				c.Links, linked = want.links, true
			}
			if c.ChannelType() == "forum" {
				if want.hasForumTags && !slices.Equal(c.ForumTags, want.forumTags) {
					c.ForumTags, forum = want.forumTags, true
				}
				// An image settles from the log only when it is the one we
				// hold; a served copy that matches is adopted on catch-up.
				if want.hasBanner && !strings.HasPrefix(want.banner, bannerDigestPrefix) && c.Banner != want.banner {
					c.Banner, forum = want.banner, true
				}
			}
			if isPost && c.ChannelType() == "thread" {
				if want.hasPostTags && !slices.Equal(c.Tags, want.postTags) {
					c.Tags, forum = want.postTags, true
				}
				if want.hasPinned && c.Pinned != want.pinned {
					c.Pinned, forum = want.pinned, true
				}
				if want.hasSolved && c.Solved != want.solved {
					c.Solved, forum = want.solved, true
				}
				if want.hasLocked && (c.Locked != want.locked || c.LockedBy != want.lockedBy) {
					c.Locked, c.LockedBy, forum = want.locked, want.lockedBy, true
				}
			}
			return renamed || rest || viewed || linked || forum
		})
		if !changed {
			continue
		}
		if renamed {
			_ = s.store.UpdateChannelName(chID, updated.Name)
		}
		if rest {
			_ = s.store.UpdateChannelMeta(chID, updated.Type, updated.Category, updated.Position, updated.Topic)
		}
		// Links are stored with the guild's record, not the channel's row.
		if linked {
			s.saveGuildRecord(guildID)
		}
		// A channel converted to voice needs its presence topic watched, as
		// the meta path does (receiveGuildMeta); watchVoice is idempotent.
		if want.hasType && updated.Type == "voice" {
			s.watchVoice(groupID, chID)
		}
	}
}

// saveGuildRecord stores the guild as it now stands in memory.
func (s *Service) saveGuildRecord(guildID string) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var gc domain.Guild
	if ok {
		gc = g.Clone()
	}
	s.mu.RUnlock()
	if ok {
		_ = s.store.SaveGuild(gc)
	}
}

// adoptServedForumBanners takes a forum's banner from the channel records a
// sync served, when the log names an image this device does not hold and the
// served one is that image. Any member may answer a sync; the digest in a
// signed, authorized op is what makes the served bytes the right ones.
func (s *Service) adoptServedForumBanners(guildID string, logged map[string]loggedChannel, served []domain.Channel) {
	for _, ch := range served {
		want, ok := logged[ch.ID]
		if !ok || !want.hasBanner || !strings.HasPrefix(want.banner, bannerDigestPrefix) {
			continue
		}
		if ch.Banner == "" || forumBannerRef(ch.Banner) != want.banner || sanitizeForumBanner(ch.Banner) != ch.Banner {
			continue
		}
		if !s.channelInGuild(ch.ID, guildID) {
			continue
		}
		s.mutateChannel(guildID, ch.ID, func(c *domain.Channel) bool {
			if c.ChannelType() != "forum" || c.Banner == ch.Banner {
				return false
			}
			c.Banner = ch.Banner
			return true
		})
	}
}

// claimedPostAuthors is the author of each post an author's post_meta op
// names, read in one query; a post whose opening message is not here has
// none.
func (s *Service) claimedPostAuthors(ops []govOp) map[string]string {
	var ids []string
	for _, o := range ops {
		if o.Type == "post_meta" && o.Target != "" && o.ChannelID != "" && !slices.Contains(ids, o.ChannelID) {
			ids = append(ids, o.ChannelID)
		}
	}
	out := map[string]string{}
	if len(ids) == 0 {
		return out
	}
	stats, err := s.store.PostStatsFor(ids)
	if err != nil {
		return out
	}
	for id, st := range stats {
		if len(st.AuthorKey) > 0 {
			out[id] = accountFingerprintOf(st.AuthorKey)
		}
	}
	return out
}
