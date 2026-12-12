package bridge

// MediaMissing is set by the Linux desktop shell to a check that names the
// system media elements the webview needs and cannot find. It stays nil in
// every other build, where the engine plays media on its own.
//
// It exists for one element. WebKitGTK plays every <audio> and <video> through
// GStreamer's autoaudiosink, and on WebKitGTK 2.54.2 a system without it
// (gst-plugins-good not installed) does not fail the element: the web process
// dereferences the sink it could not build and dies. A video scrolling into
// view, a voice message pressed, a call's audio arriving: each one crashed the
// window, and WebKit then reloaded the page into the same channel to crash it
// again. The page cannot ask the engine without making the element that kills
// it, so the shell asks GStreamer before the page loads and tells it.
var MediaMissing func() []string

// MediaWebRTCPlugins is set by the Linux desktop shell to a check that reports
// whether GStreamer has the elements a peer connection is built from
// (webrtcbin, with dtls and srtp beside it in gst-plugins-bad): 1 yes, 0 no,
// -1 could not ask.
//
// It exists to tell two different machines apart that look the same from the
// page, where RTCPeerConnection is simply undefined on both. On one the
// plugins are missing and installing them fixes calls. On the other they are
// installed and the distribution's WebKitGTK was built without WebRTC (Arch's
// webkit2gtk-4.1 is): nothing the user installs changes that, and telling
// them to install gst-plugins-bad sent them to do it for nothing.
var MediaWebRTCPlugins func() int

// MediaSupportView tells the page whether it may make <audio>/<video>
// elements. Inline is false only when the shell found an element missing;
// Missing names them so the page can say what to install.
type MediaSupportView struct {
	Inline  bool     `json:"inline"`
	Missing []string `json:"missing,omitempty"`
	// WebRTCPlugins is whether GStreamer's WebRTC elements are installed;
	// nil when the shell did not or could not ask.
	WebRTCPlugins *bool `json:"webrtcPlugins,omitempty"`
}

// MediaSupport answers once per call; the check is cheap after the first one
// (the shell caches it).
func (b *Bridge) MediaSupport() MediaSupportView {
	v := MediaSupportView{Inline: true}
	if MediaMissing != nil {
		v.Missing = MediaMissing()
		v.Inline = len(v.Missing) == 0
	}
	if MediaWebRTCPlugins != nil {
		if has := MediaWebRTCPlugins(); has >= 0 {
			yes := has == 1
			v.WebRTCPlugins = &yes
		}
	}
	return v
}
