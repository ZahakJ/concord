package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	goimage "image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/imgmeta"
	"github.com/ZahakJ/concord/internal/imgscale"
)

// The clone half of an import: what an export's guild sidecar (guild.json)
// describes besides its messages. Guild art, the role list, the emoji and
// sticker packs, and the forum tags. The archive half is chronimport.go.
//
// Every picture here comes out of an untrusted export and goes the same way:
// chronimport.ReadImageAsset (no links, no escape from the export, a byte cap,
// a type read from the bytes, a pixel cap read from the header before any
// decode), then imgmeta.Strip, then the very gate the guild's own settings
// screen uses (validImageDataURI, validEmojiImage, AddGuildGif). Nothing is
// fetched. Every failure is counted, never fatal: decoration is not worth a
// lost archive.

// cloneState is what the clone steps learn that the reading pass needs.
type cloneState struct {
	sc *chronimport.Sidecar
	// roleIDs maps a source role id to the role made for it here.
	roleIDs map[string]string
	// memberRoles maps a source user id to this guild's role ids, highest first.
	memberRoles map[string][]string
	// emojiNames are the guild emoji names the sidecar pack created, which the
	// reaction-led emoji pass must not overwrite with another server's emoji of
	// the same name.
	emojiNames map[string]bool
	// tagIDs maps a source forum tag id to this guild's tag id.
	tagIDs map[string]string

	art, roles, emojis, emojiSkipped, stickers, stickerSkipped, slowmode, tags int
	notes                                                                      []string
}

// CloneReport is what the clone half made, for the import's result.
type CloneReport struct {
	Art            int      `json:"art"`
	Roles          int      `json:"roles"`
	Emojis         int      `json:"emojis"`
	EmojisSkipped  int      `json:"emojisSkipped"`
	Stickers       int      `json:"stickers"`
	StickerSkipped int      `json:"stickersSkipped"`
	SlowMode       int      `json:"slowMode"`
	ForumTags      int      `json:"forumTags"`
	Notes          []string `json:"notes,omitempty"`
}

func (c *cloneState) report() *CloneReport {
	if c == nil {
		return nil
	}
	return &CloneReport{
		Art: c.art, Roles: c.roles, Emojis: c.emojis, EmojisSkipped: c.emojiSkipped,
		Stickers: c.stickers, StickerSkipped: c.stickerSkipped, SlowMode: c.slowmode,
		ForumTags: c.tags, Notes: c.notes,
	}
}

func (c *cloneState) note(format string, a ...any) {
	if len(c.notes) < 50 {
		c.notes = append(c.notes, fmt.Sprintf(format, a...))
	}
}

// ---- guild art ----

// importGuildArt sets the guild's icon, banner and description from the
// sidecar, keeping the guild's own name and anything the sidecar lacks.
func (s *Service) importGuildArt(guildID, dir string, c *cloneState) {
	sc := c.sc
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var name, icon, banner, desc string
	if ok {
		name, icon, banner, desc = g.Name, g.Icon, g.Banner, g.Description
	}
	s.mu.RUnlock()
	if !ok {
		return
	}
	changed := false
	if uri, ok := s.cloneArt(dir, sc.Guild.Icon, 512, c, "icon"); ok {
		icon, changed = uri, true
	}
	if uri, ok := s.cloneArt(dir, sc.Guild.Banner, 1600, c, "banner"); ok {
		banner, changed = uri, true
	}
	if d := chronimport.SanitizeContent(sc.Guild.Description); strings.TrimSpace(d) != "" {
		desc, changed = chronimport.Defuse(d), true
	}
	if strings.TrimSpace(sc.Guild.Splash) != "" {
		c.note("The invite splash was not carried: Concord has no invite splash.")
	}
	if !changed {
		return
	}
	if err := s.SetGuildProfile(guildID, name, icon, banner, desc); err != nil {
		c.note("The guild's icon and banner were not set: %v", err)
		return
	}
	c.art++
}

// cloneArt reads one picture of guild art and fits it under the guild image cap.
func (s *Service) cloneArt(dir, rel string, side int, c *cloneState, what string) (string, bool) {
	if strings.TrimSpace(rel) == "" {
		return "", false
	}
	a, err := chronimport.ReadImageAsset(dir, rel, chronimport.MaxArtBytes, chronimport.MaxArtSide)
	if err != nil {
		c.note("The guild %s was not carried: %v", what, err)
		return "", false
	}
	uri, err := fitImageURI(a, side, maxGuildImageBytes)
	if err != nil {
		c.note("The guild %s was not carried: %v", what, err)
		return "", false
	}
	return uri, true
}

// fitImageURI cleans a picture and returns it as a data URI no longer than
// maxURI. A picture that already fits goes as it is (an animated GIF keeps its
// frames); one that does not is shrunk to at most side pixels on its long edge
// and re-encoded, as PNG where it has transparency and JPEG where it has not.
func fitImageURI(a chronimport.ImageAsset, side, maxURI int) (string, error) {
	raw, err := imgmeta.Strip(a.Raw)
	if err != nil {
		return "", err
	}
	uri := "data:image/" + a.Subtype + ";base64," + base64.StdEncoding.EncodeToString(raw)
	if len(uri) <= maxURI && a.W <= side && a.H <= side {
		return uri, nil
	}
	if a.Subtype == "webp" {
		return "", fmt.Errorf("a %dx%d WebP is over the cap and this build cannot shrink WebP", a.W, a.H)
	}
	// Through imgscale's gate: one decode at a time in the process, and the
	// decode's memory judged from the header first. A 4096x4096 progressive
	// JPEG costs some 370 MiB to decode, which the gate refuses.
	img, err := imgscale.Decode(context.Background(), raw)
	if err != nil {
		return "", err
	}
	for s := side; s >= 64; s = s * 3 / 4 {
		small := shrinkNRGBA(img, s)
		var buf bytes.Buffer
		sub := "png"
		if opaque(small) {
			sub = "jpeg"
			err = jpeg.Encode(&buf, small, &jpeg.Options{Quality: 85})
		} else {
			err = png.Encode(&buf, small)
		}
		if err != nil {
			return "", err
		}
		uri = "data:image/" + sub + ";base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		if len(uri) <= maxURI {
			return uri, nil
		}
	}
	return "", fmt.Errorf("could not fit a %dx%d picture under %d KB", a.W, a.H, maxURI>>10)
}

// shrinkNRGBA box-filters img so its long edge is at most side, keeping alpha.
func shrinkNRGBA(img goimage.Image, side int) *goimage.NRGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w, h := sw, sh
	if w > side || h > side {
		if w >= h {
			w, h = side, max(1, sh*side/sw)
		} else {
			w, h = max(1, sw*side/sh), side
		}
	}
	out := goimage.NewNRGBA(goimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0, y1 := y*sh/h, max((y+1)*sh/h, y*sh/h+1)
		for x := 0; x < w; x++ {
			x0, x1 := x*sw/w, max((x+1)*sw/w, x*sw/w+1)
			var r, g, bl, a, n uint64
			for yy := b.Min.Y + y0; yy < b.Min.Y+y1; yy++ {
				for xx := b.Min.X + x0; xx < b.Min.X+x1; xx++ {
					c := color.NRGBAModel.Convert(img.At(xx, yy)).(color.NRGBA)
					// weight colour by alpha so transparent pixels do not darken edges
					r += uint64(c.R) * uint64(c.A)
					g += uint64(c.G) * uint64(c.A)
					bl += uint64(c.B) * uint64(c.A)
					a += uint64(c.A)
					n++
				}
			}
			px := color.NRGBA{}
			if a > 0 {
				px = color.NRGBA{R: uint8(r / a), G: uint8(g / a), B: uint8(bl / a), A: uint8(a / n)}
			}
			out.SetNRGBA(x, y, px)
		}
	}
	return out
}

func opaque(img *goimage.NRGBA) bool {
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0xff {
			return false
		}
	}
	return true
}

// ---- roles ----

// importRoles makes the source's roles, keeping their names, colours and
// order, with NO permissions: a role here is a label until the owner gives it
// powers. A role of the same name that the guild already has is reused and
// keeps its powers and colour.
//
// It also builds the source user id -> roles map the reading pass writes onto
// each archived message, which is display only (chronicleMessage.Roles).
func (s *Service) importRoles(guildID string, c *cloneState) {
	roles := chronimport.SortedRoles(c.sc) // highest first
	if len(roles) == 0 {
		return
	}
	existing := map[string]string{}
	for id, r := range s.guildRolesSnapshot(guildID) {
		existing[foldName(r.Name)] = id
	}
	// Positions keep the source's order. In a guild that already has roles
	// they all go BELOW the lowest of them: rank is position alone, so a
	// powerless label like "Member" placed on top would, once the owner hands
	// it out, outrank the guild's own moderators and put its holders beyond
	// their kick, ban and re-role. A fresh guild takes 1..n.
	have := s.guildRolesSnapshot(guildID)
	top := len(roles) // position of the highest imported role
	if len(have) > 0 {
		lowest := 0
		first := true
		for _, r := range have {
			if first || r.Position < lowest {
				lowest, first = r.Position, false
			}
		}
		top = lowest - 1
	}
	c.roleIDs = map[string]string{}
	for i, r := range roles {
		name := chronimport.SanitizeName(r.Name)
		if name == "" {
			continue
		}
		name = clampBytes(name, 100)
		if id, ok := existing[foldName(name)]; ok {
			c.roleIDs[r.ID] = id
			continue
		}
		pos := top - i
		id, err := s.UpsertRole(guildID, "", name, chronimport.NormalizeColor(r.Color), 0, pos)
		if err != nil {
			c.note("The role %q was not made: %v", name, err)
			continue
		}
		c.roleIDs[r.ID] = id
		existing[foldName(name)] = id
		c.roles++
	}
	icons := 0
	for _, r := range roles {
		if strings.TrimSpace(r.Icon) != "" || strings.TrimSpace(r.UnicodeEmoji) != "" {
			icons++
		}
	}
	if icons > 0 {
		c.note("%d role icons were not carried: Concord roles have a name and a colour.", icons)
	}
	// Ranked by the source's order, which is the order the ids came out of
	// SortedRoles.
	rank := map[string]int{}
	for i, r := range roles {
		rank[r.ID] = i
	}
	c.memberRoles = map[string][]string{}
	for _, m := range c.sc.Members {
		var ids []string
		held := append([]string(nil), m.Roles...)
		sortStableStrings(held, func(a, b string) bool { return rankOf(rank, a) < rankOf(rank, b) })
		seen := map[string]bool{}
		for _, src := range held {
			if id, ok := c.roleIDs[src]; ok && !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
			if len(ids) == maxArchiveRolesShown {
				break
			}
		}
		if len(ids) > 0 {
			c.memberRoles[m.ID] = ids
		}
	}
}

func rankOf(rank map[string]int, id string) int {
	if r, ok := rank[id]; ok {
		return r
	}
	return 1 << 30
}

func sortStableStrings(s []string, less func(a, b string) bool) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && less(s[j], s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// ---- emoji and stickers ----

// importEmojiPack adds the source's whole emoji pack under the names its
// reactions and messages use (SanitizeEmojiName, as reactionLabel does).
func (s *Service) importEmojiPack(guildID, dir string, c *cloneState) {
	c.emojiNames = map[string]bool{}
	// An emoji the guild already has keeps its picture: AddCustomEmoji
	// replaces by name, and the guild's own emoji is the owner's.
	owned := map[string]bool{}
	if rows, err := s.store.CustomEmoji(guildID); err == nil {
		for _, r := range rows {
			owned[r.Name] = true
		}
	}
	for _, e := range c.sc.Emojis {
		name := chronimport.SanitizeEmojiName(e.Name)
		if owned[name] {
			c.emojiNames[name] = true // the reaction pass must not replace it either
			c.emojiSkipped++
			continue
		}
		if name == "" || c.emojiNames[name] {
			c.emojiSkipped++
			continue
		}
		a, err := chronimport.ReadImageAsset(dir, e.File, chronimport.MaxEmojiBytes, chronimport.MaxEmojiSide)
		if err != nil {
			c.emojiSkipped++
			continue
		}
		raw, err := imgmeta.Strip(a.Raw)
		if err != nil {
			c.emojiSkipped++
			continue
		}
		uri := "data:image/" + a.Subtype + ";base64," + base64.StdEncoding.EncodeToString(raw)
		if !validEmojiImage(uri) {
			if uri, err = fitImageURI(a, 128, maxEmojiBytes); err != nil {
				c.emojiSkipped++
				continue
			}
		}
		if err := s.AddCustomEmoji(guildID, name, uri); err != nil {
			c.emojiSkipped++
			continue
		}
		c.emojiNames[name] = true
		c.emojis++
	}
}

// importStickerPack adds the source's raster stickers to the guild's GIF pack,
// which is the picker a member sends a picture from. Lottie stickers have no
// picture to carry and are counted.
func (s *Service) importStickerPack(guildID, dir string, c *cloneState) {
	// A sticker the pack already has by name (an earlier import of the same
	// server) is not added twice.
	have := map[string]bool{}
	if gifs, err := s.GuildGifs(guildID); err == nil {
		for _, g := range gifs {
			have[foldName(g.Name)] = true
		}
	}
	for _, st := range c.sc.Stickers {
		ref := chronimport.StickerRef{Format: st.Format}
		if !ref.Raster() {
			c.stickerSkipped++
			continue
		}
		a, err := chronimport.ReadImageAsset(dir, st.File, chronimport.MaxArtBytes, chronimport.MaxArtSide)
		if err != nil {
			c.stickerSkipped++
			continue
		}
		name := clampBytes(chronimport.SanitizeName(st.Name), maxGifNameRunes)
		if name == "" {
			name = "sticker"
		}
		if have[foldName(name)] {
			c.stickerSkipped++
			continue
		}
		have[foldName(name)] = true
		uri := "data:image/" + a.Subtype + ";base64," + base64.StdEncoding.EncodeToString(a.Raw)
		if _, err := s.AddGuildGif(guildID, name, stickerTags(st.Tags), uri, a.W, a.H); err != nil {
			c.stickerSkipped++
			continue
		}
		c.stickers++
	}
}

// stickerTags turns Discord's comma-separated sticker tags (often an emoji
// name) into the pack's one-lowercase-word tags; cleanGifTags has the last word.
func stickerTags(raw string) []string {
	var out []string
	for _, t := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
		t = chronimport.SanitizeEmojiName(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ---- channels ----

// cloneChannelSettings applies a created channel's slow mode and, for a forum,
// its tag palette.
func (s *Service) cloneChannelSettings(guildID, channelID string, src chronimport.SidecarChannel, c *cloneState) {
	if src.RateLimitPerUser > 0 {
		if err := s.SetSlowMode(guildID, channelID, int64(src.RateLimitPerUser)); err == nil {
			c.slowmode++
		}
	}
	if chronimport.ConcordType(src.Type) != "forum" || len(src.AvailableTags) == 0 {
		return
	}
	var tags []domain.ForumTag
	var srcIDs []string
	for _, t := range src.AvailableTags {
		name := chronimport.SanitizeName(t.Name)
		if name == "" {
			continue
		}
		emoji := ""
		if t.EmojiID == "" {
			emoji = chronimport.SanitizeName(t.EmojiName)
		}
		if r := []rune(name); len(r) > maxTagNameRunes {
			name = strings.TrimSpace(string(r[:maxTagNameRunes]))
		}
		if !validTagText(emoji, maxTagEmojiRunes, true) {
			emoji = ""
		}
		if !validTagText(name, maxTagNameRunes, false) || len(tags) == maxForumTags {
			continue
		}
		tags = append(tags, domain.ForumTag{Name: name, Color: tagColor(len(tags)), Emoji: emoji})
		srcIDs = append(srcIDs, t.ID)
	}
	saved, err := s.SetForumTags(guildID, channelID, tags)
	if err != nil {
		c.note("The tags of a forum were not carried: %v", err)
		return
	}
	if c.tagIDs == nil {
		c.tagIDs = map[string]string{}
	}
	for i := range saved {
		if i < len(srcIDs) {
			c.tagIDs[srcIDs[i]] = saved[i].ID
		}
	}
	c.tags += len(saved)
}

// tagColor gives forum tags distinct colours; Discord tags have none.
func tagColor(i int) string {
	palette := []string{"#5865f2", "#57f287", "#fee75c", "#eb459e", "#ed4245", "#3ba55c", "#faa61a", "#9b59b6"}
	return palette[i%len(palette)]
}

// postTags maps a source post's applied tags onto its forum's palette here.
func (c *cloneState) postTags(src chronimport.SidecarChannel) []string {
	var out []string
	for _, t := range src.AppliedTags {
		if id, ok := c.tagIDs[t]; ok {
			out = append(out, id)
		}
		if len(out) == maxPostTags {
			break
		}
	}
	return out
}
