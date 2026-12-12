// Why this window cannot carry a call, in a sentence somebody can act on.
//
// Kept apart from lib/devices.js so it can be checked without a browser: the
// answer depends on four facts and the wrong sentence costs somebody an
// evening. On the Linux desktop build the webview is WebKitGTK, which exposes
// no RTCPeerConnection in two different situations that look identical from
// the page: GStreamer's WebRTC plugins are not installed (installing them
// fixes it), or they are installed and the distribution built WebKitGTK
// without WebRTC (Arch's webkit2gtk-4.1 is built that way), where nothing the
// user installs helps. The shell asks GStreamer which it is
// (bridge.MediaWebRTCPlugins) and this says the one that is true.
//
//   rtc            RTCPeerConnection exists in this page
//   inline         false when the system has no GStreamer audio output
//   linuxDesktop   this is the Linux desktop (WebKitGTK) build
//   webrtcPlugins  true/false when the shell could ask GStreamer, else null
export const BROWSER_BUILD_NOTE =
  "Calls work in the browser build of Concord (the Linux download that opens in your browser), which uses your browser's own call support and opens this same account.";

export function callBlocker({ rtc, inline, linuxDesktop, webrtcPlugins }) {
  if (inline === false) {
    if (rtc) {
      return "This machine can't play call audio: the desktop app plays sound through GStreamer, and its audio output (gst-plugins-good) is missing. Install gst-plugins-good, then restart Concord.";
    }
    // The audio output is missing either way. Whether WebRTC would then work
    // depends on the same question as below.
    return webrtcPlugins === true
      ? `This machine can't play call audio in the desktop app (GStreamer's audio output, gst-plugins-good, is missing), and this system's WebKitGTK is built without call support, so installing it will not bring calls here. ${BROWSER_BUILD_NOTE}`
      : "This machine can't make calls: the desktop app carries sound through GStreamer, and its audio output and WebRTC plugins are missing. Install gst-plugins-good and gst-plugins-bad, then restart Concord.";
  }
  if (!linuxDesktop) return "This build can't make calls: its web engine has no WebRTC support.";
  if (webrtcPlugins === true) {
    return `The desktop app can't make calls on this system: its web engine (WebKitGTK) is built here without call support. The GStreamer plugins are installed, so there is nothing more to install. ${BROWSER_BUILD_NOTE}`;
  }
  if (webrtcPlugins === false) {
    return "This machine can't make calls: the desktop app carries audio through GStreamer, and the WebRTC plugins are missing. Installing gst-plugins-good and gst-plugins-bad, then restarting Concord, fixes it on most systems. Everything else in Concord works without them.";
  }
  return `The desktop app can't make calls on this system: its web engine has no call support here. If gst-plugins-good and gst-plugins-bad are not installed, install them and restart Concord. If they are, this system's WebKitGTK is built without call support. ${BROWSER_BUILD_NOTE}`;
}
