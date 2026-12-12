import { callBlocker, BROWSER_BUILD_NOTE } from "./nocall.js";

let failures = 0;
const check = (name, ok) => {
  if (!ok) {
    failures++;
    console.log("  FAIL", name);
  }
};

// Arch: webkit2gtk-4.1 built without WebRTC, every GStreamer plugin installed.
let m = callBlocker({ rtc: false, inline: true, linuxDesktop: true, webrtcPlugins: true });
check("plugins present, no peer connection: do not say to install plugins", !/[Ii]nstall(ing)? gst-plugins/.test(m));
check("…say the engine is built without call support", /built here without call support/.test(m));
check("…and point at the browser build", m.includes(BROWSER_BUILD_NOTE));

m = callBlocker({ rtc: false, inline: true, linuxDesktop: true, webrtcPlugins: false });
check("plugins missing: say which packages", /gst-plugins-bad/.test(m) && /restart/.test(m));
check("…without promising it for every system", /most systems/.test(m));

m = callBlocker({ rtc: false, inline: true, linuxDesktop: true, webrtcPlugins: null });
check("shell could not ask: name both causes", /gst-plugins-bad/.test(m) && m.includes(BROWSER_BUILD_NOTE));

m = callBlocker({ rtc: true, inline: false, linuxDesktop: true, webrtcPlugins: true });
check("no audio output only: gst-plugins-good, nothing about WebRTC", /gst-plugins-good/.test(m) && !/gst-plugins-bad/.test(m));
m = callBlocker({ rtc: false, inline: false, linuxDesktop: true, webrtcPlugins: false });
check("no audio output and no plugins: both packages", /gst-plugins-good and gst-plugins-bad/.test(m));
m = callBlocker({ rtc: false, inline: false, linuxDesktop: true, webrtcPlugins: true });
check("no audio output, engine without WebRTC: browser build", m.includes(BROWSER_BUILD_NOTE));

m = callBlocker({ rtc: false, inline: true, linuxDesktop: false, webrtcPlugins: null });
check("not the Linux desktop: no GStreamer advice", !/gst-plugins/.test(m) && /no WebRTC support/.test(m));

console.log(failures ? `nocall.test.mjs: ${failures} failure(s)` : "nocall.test.mjs: OK");
process.exit(failures ? 1 : 0);
