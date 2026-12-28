package app

import (
	"strings"
	"testing"
)

// A guild invite opened as a link: the code comes out of either link form
// only when it decodes whole; a cut, padded or foreign one gives nothing.
func TestGuildCodeIn(t *testing.T) {
	code := encodeInviteCode(inviteCode{
		GuildID:   "0a1b2c3d4e5f60718293a4b5c6d7e8f9",
		GuildName: "Benzene",
		OwnerID:   "12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q",
	})
	for _, in := range []string{
		code,
		"concord://join?c=" + code,
		"concord:join?c=" + code,
		"https://zahakj.github.io/concord/j#c=" + code,
		"  concord://join?c=" + code + "  ",
	} {
		if got := GuildCodeIn(in); got != code {
			t.Errorf("%.40q…: got %q", in, got)
		}
	}
	for _, in := range []string{
		"",
		code[:len(code)-12],
		"concord://join?c=" + code[:20],
		"concord://join?c=" + code + "%3Cb%3E",
		"concord://channel?id=" + code,
		"http://example.com/#c=" + code,
		"javascript:alert(1)//#c=" + code,
		"concord://join?c=CI1" + strings.Repeat("A", 5000),
		"concord://join?c=CP1" + strings.Repeat("A", 60),
	} {
		if got := GuildCodeIn(in); got != "" {
			t.Errorf("%.50q…: held %.40q", in, got)
		}
	}
}
