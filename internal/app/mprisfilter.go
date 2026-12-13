package app

import (
	"net/url"
	"strings"
)

// browserPlayers are MPRIS bus-name prefixes of web browsers. A browser
// announces every tab that plays sound: Concord's own page (call audio, a
// video someone sent), and any website. Its "title" is then just the tab's
// title, which is neither music nor something to broadcast to contacts.
var browserPlayers = []string{
	"org.mpris.MediaPlayer2.brave",
	"org.mpris.MediaPlayer2.chromium",
	"org.mpris.MediaPlayer2.chrome",
	"org.mpris.MediaPlayer2.google-chrome",
	"org.mpris.MediaPlayer2.firefox",
	"org.mpris.MediaPlayer2.vivaldi",
	"org.mpris.MediaPlayer2.opera",
	"org.mpris.MediaPlayer2.edge",
	"org.mpris.MediaPlayer2.microsoft-edge",
	"org.mpris.MediaPlayer2.epiphany",
	"org.mpris.MediaPlayer2.plasma-browser-integration",
}

// worthBroadcasting decides whether a playing MPRIS player's track may become
// the "listening to" status. Concord's own page is served from a loopback
// address, so a loopback xesam:url is always Concord itself and never shown.
// A browser counts only when the page published real track metadata (an
// artist), as music sites do; a bare tab title is not a song.
func worthBroadcasting(busName, rawURL, artist string) bool {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		h := strings.ToLower(u.Hostname())
		if h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost") {
			return false
		}
	}
	for _, p := range browserPlayers {
		if strings.HasPrefix(busName, p) {
			return artist != ""
		}
	}
	return true
}
