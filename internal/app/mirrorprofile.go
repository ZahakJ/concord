package app

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// The bridge's own profile (DISCORD-BRIDGE 15.8): the bridge account took
// its bot's name and nothing else, so it looked half-made. At setup and
// whenever they change on Discord, the bot's picture and its About me become
// the bridge account's, through the ordinary profile path: the picture
// redrawn from its pixels within the profile's caps, the text plain and cut
// to fit. Receivers apply the profile caps as for anyone.

// MirrorProfileInput is the bot as the bridge read it.
type MirrorProfileInput struct {
	Name   string
	Avatar []byte // the picture file, from the network's file hosts; nil for none
	About  string
}

// SetMirrorProfile makes the bridge account's profile the bot's. Fields the
// bot does not have (colour, banner, frame, birthday) stay as they are.
func (s *Service) SetMirrorProfile(in MirrorProfileInput) error {
	p := s.selfStoredProfile()
	if name := chronimport.SanitizeName(in.Name); name != "" {
		p.Name = name
	}
	if len(in.Avatar) > 0 {
		pic, err := redrawLinkPicture(in.Avatar)
		if err != nil {
			return err
		}
		p.Avatar = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(pic)
	}
	p.Bio = mirrorAbout(in.About)
	p.Presence = "" // online while it runs
	return s.SetProfile(p)
}

// mirrorAbout is a bot's About me as a bio: plain text, line breaks kept,
// control and format characters dropped, cut on a rune boundary within the
// bio's cap.
func mirrorAbout(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || (r >= 0x20 && r != 0x7f && !(r >= 0x80 && r < 0xa0) && !isBidiControl(r)) {
			if b.Len()+utf8.RuneLen(r) > maxBioBytes {
				break
			}
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func isBidiControl(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x2028 || r == 0x2029
}
