package app

import (
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// lastApplied replays ops and reports whether the last one applied.
func lastApplied(t *testing.T, ownerKey []byte, ops []govOp) bool {
	t.Helper()
	_, v := replayGuildOpsIn(testGuild, ownerKey, ops, true, govOp.verifySig)
	return v[ops[len(ops)-1].hash()].Applied
}

// Each op a device that was away settles a channel field from is authorized
// at its point in the log as the live path is: the owner, a holder of the
// permission, and nobody the log has since kicked or banned. And the two
// audit-only arms that settle state outside the channel arm refuse a kicked
// or banned signer too (category_delete, guild_rename).
func TestCatchupOpsAuthorizedAtTheirLogPoint(t *testing.T) {
	owner, m := mustID(t), mustID(t)
	mf := identity.FingerprintOf(m.PublicKey())
	const ch = "0123456789abcdef0123456789abcdef"
	tags := encodeForumTagsOp([]domain.ForumTag{{ID: "bug", Name: "Bug", Color: "#cc3333"}})
	cases := []struct {
		name string
		perm Permission
		op   govOp
	}{
		{"channel_position", PermManageChannels, govOp{Type: "channel_position", ChannelID: ch, Position: 3}},
		{"channel_links", PermManageChannels, govOp{Type: "channel_links", ChannelID: ch, Name: ch}},
		{"forum_tags", PermManageChannels, govOp{Type: "forum_tags", ChannelID: ch, Name: tags}},
		{"forum_banner", PermManageChannels, govOp{Type: "forum_banner", ChannelID: ch, Name: "preset:dusk"}},
		{"post_meta tags", PermManageMessages, govOp{Type: "post_meta", ChannelID: ch, Name: postMetaTagsName([]string{"bug"})}},
		{"post_meta pinned", PermManageMessages, govOp{Type: "post_meta", ChannelID: ch, Name: "pinned", Add: true}},
		{"post_meta solved", PermManageMessages, govOp{Type: "post_meta", ChannelID: ch, Name: "solved", Add: true}},
		{"post_meta locked", PermManageMessages, govOp{Type: "post_meta", ChannelID: ch, Name: "locked", Add: true}},
		{"category_delete", PermManageChannels, govOp{Type: "category_delete", ChannelID: ch, Name: "Stuff"}},
		{"guild_rename", PermManageGuild, govOp{Type: "guild_rename", Name: "hijacked"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := func(seq uint64) govOp {
				o := tc.op
				o.Seq, o.Time = seq, int64(seq)
				return o
			}
			if !lastApplied(t, owner.PublicKey(), []govOp{signOp(owner, at(1))}) {
				t.Fatal("the owner's op was refused")
			}
			if lastApplied(t, owner.PublicKey(), []govOp{signOp(m, at(10))}) {
				t.Fatal("a member without the permission was obeyed")
			}
			granted := []govOp{
				upsertRole(owner, 1, "r1", "Curator", tc.perm, 1),
				assignRole(owner, 2, mf, "r1", true),
			}
			if !lastApplied(t, owner.PublicKey(), append(append([]govOp(nil), granted...), signOp(m, at(10)))) {
				t.Fatal("a member holding the permission was refused")
			}
			for _, out := range []string{"remove_member", "ban"} {
				ops := append(append([]govOp(nil), granted...), banOp(owner, 3, out, mf), signOp(m, at(10)))
				if lastApplied(t, owner.PublicKey(), ops) {
					t.Fatalf("a member holding the permission was obeyed after %s", out)
				}
			}
		})
	}
}

// A post's author may tag their post and mark it answered without Manage
// Messages, by naming themselves; replay holds them to their own name, and
// pinning and locking stay a moderator's.
func TestPostMetaAuthorArm(t *testing.T) {
	owner, m, other := mustID(t), mustID(t), mustID(t)
	const post = "0123456789abcdef0123456789abcdef"
	ok := func(o govOp) bool {
		o.Seq, o.ChannelID = 1, post
		return lastApplied(t, owner.PublicKey(), []govOp{signOp(m, o)})
	}
	if !ok(govOp{Type: "post_meta", Name: "solved", Add: true, Target: identity.FingerprintOf(m.PublicKey())}) {
		t.Fatal("an author's own answered mark was refused")
	}
	if !ok(govOp{Type: "post_meta", Name: postMetaTagsName([]string{"bug"}), Target: identity.FingerprintOf(m.PublicKey())}) {
		t.Fatal("an author's own tags were refused")
	}
	if ok(govOp{Type: "post_meta", Name: "solved", Add: true, Target: identity.FingerprintOf(other.PublicKey())}) {
		t.Fatal("a claim to be another member was obeyed")
	}
	for _, mark := range []string{"pinned", "locked"} {
		if ok(govOp{Type: "post_meta", Name: mark, Add: true, Target: identity.FingerprintOf(m.PublicKey())}) {
			t.Fatalf("an author %s their own post", mark)
		}
	}
	if ok(govOp{Type: "post_meta", Name: "archived", Add: true}) {
		t.Fatal("a field this build does not know was obeyed")
	}
	// Removed, the author's own claim is refused like anyone's.
	ops := []govOp{banOp(owner, 1, "remove_member", identity.FingerprintOf(m.PublicKey())),
		signOp(m, govOp{Seq: 10, Type: "post_meta", ChannelID: post, Name: "solved", Add: true, Target: identity.FingerprintOf(m.PublicKey())})}
	if lastApplied(t, owner.PublicKey(), ops) {
		t.Fatal("a removed author's mark was obeyed")
	}
}

// The payload codecs: a palette and a link list round-trip, junk is dropped,
// and a banner image is logged by digest, a preset as it is.
func TestCatchupOpPayloads(t *testing.T) {
	a, b := "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	if got := decodeChannelLinks(encodeChannelLinks([]string{a, "nope", b, a})); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("links: %v", got)
	}
	tags := []domain.ForumTag{{ID: "bug", Name: "Bug", Color: "#cc3333"}, {ID: "x", Name: "Bad", Color: "red;"}}
	got, ok := decodeForumTagsOp(encodeForumTagsOp(tags))
	if !ok || len(got) != 1 || got[0].ID != "bug" {
		t.Fatalf("tags: %v %v", got, ok)
	}
	if _, ok := decodeForumTagsOp("not json"); ok {
		t.Fatal("a palette that is not one decoded")
	}
	if ref := forumBannerRef("preset:dusk"); ref != "preset:dusk" || !validForumBannerRef(ref) {
		t.Fatalf("preset ref %q", ref)
	}
	img := "data:image/png;base64,iVBORw0KGgo="
	if ref := forumBannerRef(img); ref == img || !validForumBannerRef(ref) {
		t.Fatalf("image ref %q", ref)
	}
	if validForumBannerRef("data:image/png;base64,x);background:url(http://e)") {
		t.Fatal("an inline image was accepted as a reference")
	}
}
