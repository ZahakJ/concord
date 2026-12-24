package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
	"github.com/ZahakJ/concord/internal/domain"
)

// The standing question every feature that names a channel must answer: is
// what it carries sealed under the channel key, filtered to those allowed, or
// deliberately public? These two tests enumerate every guild-meta type the
// receiver handles and every stream protocol, from the source, and fail on
// one nobody has classified. Adding a lane means adding a line here, with the
// answer in it.

type laneClass string

const (
	laneSealed   laneClass = "sealed"   // carried under the channel key
	laneFiltered laneClass = "filtered" // served or accepted only for allowed accounts
	lanePublic   laneClass = "public"   // names no channel's content; deliberately visible
	laneOwn      laneClass = "own"      // the account's own devices only (Notes group)
	laneNone     laneClass = "n/a"      // not a guild channel (DMs, meetings, tests)
)

var metaLanes = map[string]laneClass{
	"member_left":      lanePublic,
	"delivered":        laneSealed, // sealMetaFor; unsealed ones for a restricted channel dropped
	"read_receipt":     laneSealed,
	"sealed":           laneSealed,
	"receipts_pref":    laneOwn,
	"chat_prefs":       laneOwn,
	"read_marker":      laneOwn,
	"hide_marker":      laneOwn,
	"typing_pref":      laneOwn,
	"call_take":        laneOwn,
	"page_record":      laneOwn,    // Notes only, own devices only (page.go)
	"channel_added":    lanePublic, // the channel's existence, name and topic are not secret (design 4)
	"channel_updated":  lanePublic,
	"category_added":   lanePublic,
	"channel_removed":  lanePublic,
	"category_renamed": lanePublic,
	"category_removed": lanePublic,
	"emoji_added":      lanePublic,
	"emoji_removed":    lanePublic,
	"forum_tags":       lanePublic, // forums cannot be restricted before stage 7
	"channel_renamed":  lanePublic,
	"event_upserted":   lanePublic, // the start notice goes through sendCore, sealed
	"event_removed":    lanePublic,
	"event_rsvp":       lanePublic,
	"forum_banner":     lanePublic,
	"channel_view":     lanePublic, // a channel's layout, like its type and topic (design 4)
	"post_meta":        lanePublic,
	"gif_added":        lanePublic,
	"gif_removed":      lanePublic,
	"guild_renamed":    lanePublic,
	"meeting_life":     laneNone,
	"agent_seal":       laneNone, // pairing DMs only
	"guild_icon":       lanePublic,
	"guild_profile":    lanePublic,
	"profile":          lanePublic,
	"activity":         lanePublic,
	"story":            lanePublic,
	"story_del":        lanePublic,
	"chronicle":        lanePublic, // owner-signed imported archives; never mapped onto a restricted channel
	// Archive links (MIGRATION-DISCORD 2): name an archive author index and a
	// member, never a Concord channel or its content; the archive itself is
	// already public to members.
	"link_table":  lanePublic,
	"link_claim":  lanePublic,
	"link_unlink": lanePublic,
	"link_look":   lanePublic,
	"link_fork":   lanePublic,
	// Sealed to the owner's account; every other device drops it unread.
	"link_offer_decline": lanePublic,
	"nickname":           lanePublic,
	"gov_op":             lanePublic, // the ACL itself is visible to the guild (design 4)
	"chan_key":           lanePublic, // grants: only the wraps are secret
	"chan_key_bad":       lanePublic, // names a key id, nothing it opens
	"bot_asks":           lanePublic, // an account asking to join as a bot, and its name; no channel
	"bridge_policy":      lanePublic, // owner-signed; names rooms by id, carries no content (mirrored rows go through sendCore, sealed)
	"persona":            lanePublic, // a Discord author's display name and portrait, as seen by the whole Discord server
	"bridge_status":      lanePublic, // the mirror's health, rooms by id and counts, no content
	"persona_map":        lanePublic, // which persona each archive author is: pids and author indexes, no Discord ids
	"link_check":         lanePublic, // the mirror saw a claim's code posted: a claim id, a key, a pid, a Discord message ref
}

var streamLanes = map[string]laneClass{
	"/concord/attach/1.0.0":             laneFiltered, // inBlobScope
	"/concord/file/1.0.0":               laneFiltered, // fileFor -> inBlobScope
	"/concord/sync/2.0.0":               laneFiltered, // restricted rows only to the allowed, sealed
	"/concord/mailbox/1.0.0":            laneFiltered, // deposits only for allowed devices
	"/concord/signal/1.0.0":             laneFiltered, // callMember
	"/concord/guest/1.0.0":              laneNone,     // meetings only; guilds cannot host guests
	"/concord/booking/1.0.0":            laneNone,
	"/concord/dm-invite/1.0.0":          laneNone,
	"/concord/chronicle/1.0.0":          lanePublic,
	"/concord/gifsearch/1.0.0":          lanePublic,
	"/concord/hello/1.0.0":              lanePublic,
	"/concord/invite/1.0.0":             lanePublic,
	"/concord/link/1.0.0":               laneOwn,
	"/concord/link/2.0.0":               laneOwn,
	"/concord/profile/1.0.0":            lanePublic,
	"/concord/release/1.0.0":            lanePublic,
	"/concord/page-pair/1.0.0":          laneNone, // Social: two accounts' keys and grants for their pages; no guild, no channel
	"/concord/nobody-speaks-this/1.0.0": laneNone,
	"/concord/rawbench/1":               laneNone,
	"/concord/test-echo/1.0.0":          laneNone,
	"/concord/test/relayed/1.0.0":       laneNone,
}

func TestEveryMetaTypeIsClassified(t *testing.T) {
	src, err := os.ReadFile("guild.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	start := strings.Index(body, "func (s *Service) receiveGuildMeta(")
	if start < 0 {
		t.Fatal("receiveGuildMeta not found")
	}
	end := strings.Index(body[start:], "\n}\n")
	fn := body[start : start+end]
	re := regexp.MustCompile(`case ("[a-z_]+"(?:, "[a-z_]+")*):`)
	n := 0
	for _, m := range re.FindAllStringSubmatch(fn, -1) {
		for _, q := range strings.Split(m[1], ",") {
			typ := strings.Trim(strings.TrimSpace(q), `"`)
			n++
			if _, ok := metaLanes[typ]; !ok {
				t.Errorf("guild-meta type %q is not classified: is it sealed for a restricted channel, filtered, or deliberately public? (chanaccess_lanes_test.go)", typ)
			}
		}
	}
	if n < 30 {
		t.Fatalf("found only %d meta types; the parser is broken", n)
	}
}

func TestEveryStreamProtocolIsClassified(t *testing.T) {
	re := regexp.MustCompile(`"(/concord/[a-z0-9/._-]+)"`)
	found := 0
	for _, dir := range []string{"../net", "../mailbox"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, _ := os.ReadFile(f)
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				found++
				if _, ok := streamLanes[m[1]]; !ok {
					t.Errorf("stream protocol %s (%s) is not classified for channel access (chanaccess_lanes_test.go)", m[1], f)
				}
			}
		}
	}
	if found < 10 {
		t.Fatalf("found only %d protocols; the scan is broken", found)
	}
}

// Typing, voice presence and receipts on a restricted channel: sealed out,
// opened only by the allowed, and an unsealed one refused.
func TestSideLanesSealed(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)

	// Typing / voice: one helper pair.
	out, ok := owner.sealSide(ch, []byte{typingStart})
	if !ok || !chanseal.IsSealed(out) {
		t.Fatal("a restricted channel's side payload went out unsealed")
	}
	waitUntil(t, 10*time.Second, func() bool {
		pt, ok := member.openSide(ch, out)
		return ok && len(pt) == 1 && pt[0] == typingStart
	}, "the member could not open the side payload")
	if _, ok := bot.openSide(ch, out); ok {
		t.Fatal("the bot opened a sealed side payload")
	}
	if _, ok := member.openSide(ch, []byte{typingStart}); ok {
		t.Fatal("an unsealed side payload was taken on a restricted channel")
	}
	if _, ok := bot.sealSide(ch, []byte{typingStart}); ok {
		t.Fatal("the bot's node would signal in a channel it may not see")
	}
	if bot.sideTopicWanted(guildID, ch) || !member.sideTopicWanted(guildID, ch) {
		t.Fatal("wrong side-topic subscription")
	}

	// Receipts.
	rc := guildMeta{Type: "read_receipt", ChannelID: ch, Since: 1, At: 2}
	sealed, ok := owner.sealMetaFor(guildID, rc)
	if !ok || sealed.Type != "sealed" || bytesContains(sealed.Sealed, []byte(ch)) == false {
		t.Fatalf("receipt not sealed: %+v", sealed.Type)
	}
	if inner, ok := member.openSealedMeta(guildID, sealed.Sealed); !ok || inner.Type != "read_receipt" || inner.ChannelID != ch {
		t.Fatal("the member could not open the sealed receipt")
	}
	if _, ok := bot.openSealedMeta(guildID, sealed.Sealed); ok {
		t.Fatal("the bot opened a sealed receipt")
	}
	// A sealed frame carrying a type that is not sealable is refused.
	_, k, _ := owner.channelSeal(guildID, ch)
	inner, _ := json.Marshal(guildMeta{Type: "nickname", ChannelID: ch, Name: "x"})
	frame, _ := chanseal.Seal(k, guildID, ch, inner)
	if _, ok := member.openSealedMeta(guildID, frame); ok {
		t.Fatal("a sealed frame smuggled a non-receipt meta type")
	}

	// Voice: no media to the bot, and its node refuses to join.
	if owner.callMember(ch, bot.id.Fingerprint()) {
		t.Fatal("owner would open media to the excluded bot")
	}
	if !owner.callMember(ch, member.id.Fingerprint()) {
		t.Fatal("owner would not call the allowed member")
	}
	if err := bot.JoinVoice(ch); err == nil {
		t.Fatal("the bot joined the restricted room")
	}
}

func bytesContains(b, sub []byte) bool { return strings.Contains(string(b), string(sub)) }

// D4 and D3 end to end: the member is excluded and its node deletes the
// channel's rows and keys; let back in, it syncs the history again.
func TestExclusionPurgesAndReturnRestores(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	if _, err := owner.SendMessage(ch, "kept by the allowed", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "kept by the allowed") }, "member never got the message")
	mfpr := member.id.Fingerprint()
	deny := ChanACL{View: AccessRule{Mode: accessDeny, Bots: true, DenyPeople: []string{mfpr}}, Send: AccessRule{Mode: accessOpen}}
	if err := owner.SetChannelAccess(guildID, ch, deny); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return !holds(t, member, ch, "kept by the allowed") }, "the excluded member's node kept the rows")
	member.chanKeys.mu.Lock()
	nk := len(member.chanKeysLocked().keys[ch])
	member.chanKeys.mu.Unlock()
	if nk != 0 {
		t.Fatalf("the excluded member's node kept %d channel keys", nk)
	}
	if bot := member.ChannelAccess(guildID, ch, nil); bot.CanView {
		t.Fatal("member's view still says it can view")
	}
	// Back in.
	open := ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}
	if err := owner.SetChannelAccess(guildID, ch, open); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return member.canSeeChannel(guildID, ch, mfpr) }, "member never saw itself let back in")
	mustSync(t, member, guildID, owner)
	if !holds(t, member, ch, "kept by the allowed") {
		t.Fatal("the member let back in did not get the history again")
	}
}

// Refusals that keep restricted content out of open places.
func TestChannelAccessRefusals(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 2)
	owner := svcs[0]
	deny := ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}
	forum, err := owner.CreateChannel(guildID, "forum", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelAccess(guildID, forum.ID, deny); err != nil {
		t.Fatalf("a forum could not be restricted: %v", err)
	}
	ann, err := owner.CreateChannel(guildID, "news", "announcement", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelLinks(guildID, ann.ID, []string{ch}); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelAccess(guildID, ann.ID, deny); err == nil {
		t.Fatal("an announcement channel with links was restricted")
	}
	if err := owner.SetChannelLinks(guildID, ann.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelAccess(guildID, ann.ID, deny); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelLinks(guildID, ann.ID, []string{ch}); err == nil {
		t.Fatal("a restricted announcement channel was linked to an open one")
	}
	_ = domain.Channel{}
}

// P4: a restricted voice room has no peeks: nothing about who watches it goes
// out on the guild's plaintext peek topic.
func TestRestrictedVoiceRoomNotPeekable(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 2)
	owner, member := svcs[0], svcs[1]
	room, err := owner.CreateChannel(guildID, "back room", "voice", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return member.peekableRoom(room.ID) }, "the room never became peekable")
	if err := owner.SetChannelAccess(guildID, room.ID, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return !member.peekableRoom(room.ID) && !owner.peekableRoom(room.ID) }, "a restricted room stayed peekable")
}

// P5: one guild's waiting frames cannot push out another's.
func TestSealedStashPerGuildQuota(t *testing.T) {
	var st sealedStash
	now := time.Now()
	st.add(sealedWait{carrier: "quiet", at: now})
	for i := 0; i < sealedStashCap*2; i++ {
		st.add(sealedWait{carrier: "loud", at: now})
	}
	if got := len(st.takeFor("quiet")); got != 1 {
		t.Fatalf("the quiet guild's frame was pushed out (%d left)", got)
	}
	if got := len(st.takeFor("loud")); got != sealedStashPerGuild {
		t.Fatalf("loud guild holds %d frames, want %d", got, sealedStashPerGuild)
	}
}
