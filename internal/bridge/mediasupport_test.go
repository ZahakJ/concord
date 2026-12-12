package bridge

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestMediaSupportDefaultsToInline(t *testing.T) {
	saved := MediaMissing
	t.Cleanup(func() { MediaMissing = saved })
	MediaMissing = nil
	var b Bridge
	if got := b.MediaSupport(); !got.Inline || got.Missing != nil {
		t.Fatalf("no shell check: got %+v, want inline", got)
	}
}

func TestMediaSupportReportsMissingSink(t *testing.T) {
	saved := MediaMissing
	t.Cleanup(func() { MediaMissing = saved })
	MediaMissing = func() []string { return []string{"autoaudiosink"} }
	var b Bridge
	got, err := b.Dispatch("MediaSupport", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	var v MediaSupportView
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.Inline || !reflect.DeepEqual(v.Missing, []string{"autoaudiosink"}) {
		t.Fatalf("sink missing: got %s", raw)
	}
	MediaMissing = func() []string { return nil }
	if got := b.MediaSupport(); !got.Inline {
		t.Fatalf("sink present: got %+v, want inline", got)
	}
}

// Two machines look the same from the page, where RTCPeerConnection is simply
// undefined: one is missing GStreamer's WebRTC plugins, the other has them and
// a WebKitGTK built without WebRTC. The shell's answer is what lets the page
// say which, instead of telling both to install a package.
func TestMediaSupportReportsWebRTCPlugins(t *testing.T) {
	saved := MediaWebRTCPlugins
	t.Cleanup(func() { MediaWebRTCPlugins = saved })
	var b Bridge
	MediaWebRTCPlugins = nil
	if got := b.MediaSupport(); got.WebRTCPlugins != nil {
		t.Fatalf("no shell check: got %+v, want no answer", got)
	}
	for _, tc := range []struct {
		has  int
		want string
	}{{1, `"webrtcPlugins":true`}, {0, `"webrtcPlugins":false`}, {-1, ""}} {
		MediaWebRTCPlugins = func() int { return tc.has }
		raw, _ := json.Marshal(b.MediaSupport())
		has := strings.Contains(string(raw), "webrtcPlugins")
		if tc.want == "" && has || tc.want != "" && !strings.Contains(string(raw), tc.want) {
			t.Errorf("plugins=%d: got %s", tc.has, raw)
		}
		if !b.MediaSupport().Inline {
			t.Errorf("plugins=%d: the WebRTC answer must not stop inline media", tc.has)
		}
	}
}
