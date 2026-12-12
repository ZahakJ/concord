package app

import (
	"bytes"
	"context"
	"encoding/base64"
	stdimage "image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

// pngURI is a small, real PNG as a data URI, tinted so two calls differ.
func pngURI(t *testing.T, tint uint8) string {
	t.Helper()
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{tint, 0x40, 0x90, 0xff})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func guildIcon(s *Service, id string) string {
	for _, g := range s.Guilds() {
		if g.ID == id {
			return g.Icon
		}
	}
	return ""
}

func guildName(s *Service, id string) string {
	for _, g := range s.Guilds() {
		if g.ID == id {
			return g.Name
		}
	}
	return ""
}

// SetDMIcon takes only a group DM and only a picture an avatar could be.
func TestSetDMIconRefusals(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetDMIcon(g.ID, pngURI(t, 1)); err == nil {
		t.Fatal("SetDMIcon accepted a guild that is not a DM")
	}
	if err := a.SetDMIcon("no-such-guild", pngURI(t, 1)); err == nil {
		t.Fatal("SetDMIcon accepted an unknown guild")
	}
	if _, err := a.NewDMInvite(); err != nil {
		t.Fatal(err)
	}
	var dmID string
	for _, x := range a.Guilds() {
		if x.Kind == "dm" {
			dmID = x.ID
		}
	}
	if dmID == "" {
		t.Fatal("no DM to test on")
	}
	bad := []string{
		"https://example.com/a.png",
		"data:image/svg+xml;base64,PHN2Zy8+",
		`data:image/png;base64,AAAA");background:url(//x)`,
		"data:image/png;base64," + strings.Repeat("A", maxAvatarBytes),
	}
	for _, u := range bad {
		if err := a.SetDMIcon(dmID, u); err == nil {
			t.Fatalf("SetDMIcon accepted %.40q", u)
		}
	}
	if got := guildIcon(a, dmID); got != "" {
		t.Fatalf("a refused picture was stored: %.40q", got)
	}
	ok := pngURI(t, 7)
	if err := a.SetDMIcon(dmID, ok); err != nil {
		t.Fatalf("SetDMIcon: %v", err)
	}
	if got := guildIcon(a, dmID); got != ok {
		t.Fatalf("icon = %.40q, want the picture", got)
	}
	if err := a.SetDMIcon(dmID, ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got := guildIcon(a, dmID); got != "" {
		t.Fatalf("clear left %.40q", got)
	}
}

// A member who did not create the group sets its photo and renames it, and
// both reach everyone; clearing the photo reaches everyone too; and someone
// added later receives the photo through sync.
func TestGroupDMIconSyncsToMembers(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	b := startService(t, ctx)
	c := startService(t, ctx)
	d := startService(t, ctx)
	g, err := a.CreateGuild("hub")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	code, _ := a.InviteCode(g.ID)
	for _, s := range []*Service{b, c, d} {
		if _, err := s.JoinViaInvite(code); err != nil {
			t.Fatalf("join: %v", err)
		}
	}
	waitMembers(t, 40*time.Second, 4, a, b, c, d)
	for _, s := range []*Service{b, c, d} {
		if err := a.VerifyFingerprint(s.Fingerprint()); err != nil {
			t.Fatalf("verify: %v", err)
		}
	}
	dm, err := a.CreateGroupDM([]string{b.Fingerprint(), c.Fingerprint()})
	if err != nil {
		t.Fatalf("CreateGroupDM: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		for _, s := range []*Service{a, b, c} {
			if n, _ := s.MemberCount(dm.ID); n != 3 {
				return false
			}
		}
		return true
	}, "group DM never gathered its three")

	pic := pngURI(t, 42)
	// B is not the creator: in a DM that must not matter.
	waitUntil(t, 30*time.Second, func() bool {
		_ = b.SetDMIcon(dm.ID, pic)
		return guildIcon(a, dm.ID) == pic && guildIcon(c, dm.ID) == pic
	}, "B's group photo never reached A and C")

	waitUntil(t, 30*time.Second, func() bool {
		_ = c.RenameDM(dm.ID, "House of Wisdom")
		return guildName(a, dm.ID) == "House of Wisdom" && guildName(b, dm.ID) == "House of Wisdom"
	}, "C's rename never reached A and B")

	// Someone added later gets the photo from sync, not from the gossip they
	// were not there for.
	if err := a.AddMember(dm.ID, d.Fingerprint()); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	waitUntil(t, 45*time.Second, func() bool {
		return guildIcon(d, dm.ID) == pic
	}, "the member added later never received the group photo")

	waitUntil(t, 30*time.Second, func() bool {
		_ = c.SetDMIcon(dm.ID, "")
		return guildIcon(a, dm.ID) == "" && guildIcon(b, dm.ID) == ""
	}, "clearing the group photo never reached A and B")
}

// A peer's guild_icon is refused outside a DM, from a non-member, and when the
// picture is not one an avatar could be.
func TestApplyDMIconGates(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	pic := pngURI(t, 3)
	a.applyDMIcon(g.ID, a.Fingerprint(), pic)
	if guildIcon(a, g.ID) != "" {
		t.Fatal("guild_icon applied to a guild that is not a DM")
	}
	if _, err := a.NewDMInvite(); err != nil {
		t.Fatal(err)
	}
	var dmID string
	for _, x := range a.Guilds() {
		if x.Kind == "dm" {
			dmID = x.ID
		}
	}
	a.applyDMIcon(dmID, "STRANGER", pic)
	if guildIcon(a, dmID) != "" {
		t.Fatal("guild_icon applied from someone outside the group")
	}
	a.applyDMIcon(dmID, a.Fingerprint(), "data:image/svg+xml;base64,PHN2Zy8+")
	if guildIcon(a, dmID) != "" {
		t.Fatal("guild_icon applied a picture SetDMIcon refuses")
	}
	a.applyDMIcon(dmID, a.Fingerprint(), pic)
	if guildIcon(a, dmID) != pic {
		t.Fatal("guild_icon from a member was not applied")
	}
}
