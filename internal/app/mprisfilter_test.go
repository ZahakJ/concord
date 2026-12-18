package app

import "testing"

func TestWorthBroadcasting(t *testing.T) {
	cases := []struct {
		bus, url, artist string
		want             bool
		why              string
	}{
		{"org.mpris.MediaPlayer2.brave.instance19117", "", "", false, "Concord's own call or video in the browser tab (title only)"},
		{"org.mpris.MediaPlayer2.brave.instance1", "http://127.0.0.1:43117/#/g/abc", "Someone", false, "loopback page is Concord itself"},
		{"org.mpris.MediaPlayer2.chromium.instance2", "http://localhost:8080/", "", false, "loopback"},
		{"org.mpris.MediaPlayer2.firefox.instance_1_2", "https://example.com/watch", "", false, "a website's tab title is not a song"},
		{"org.mpris.MediaPlayer2.brave.instance3", "https://music.youtube.com/watch?v=x", "Fairuz", true, "a music site with track metadata"},
		{"org.mpris.MediaPlayer2.spotify", "", "Fairuz", true, "a native player"},
		{"org.mpris.MediaPlayer2.mpv", "", "", true, "a native player without artist"},
	}
	for _, c := range cases {
		if got := worthBroadcasting(c.bus, c.url, c.artist); got != c.want {
			t.Errorf("%s (%s %q %q): got %v want %v", c.why, c.bus, c.url, c.artist, got, c.want)
		}
	}
}
