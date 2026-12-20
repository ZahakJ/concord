// The phone attach row's Camera and Record video (lib/capture.js).
import fs from "node:fs";
import { CAPTURE, captureRefusal } from "./capture.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};

// A still camera for Camera, the video camera for Record video, both drawn
// by Icon.svelte (no emoji standing in for chrome).
const icon = fs.readFileSync(new URL("../Icon.svelte", import.meta.url), "utf8");
const has = (name) => new RegExp(`^\\s*${name}:\\s*"`, "m").test(icon);
assert(has(CAPTURE.camera.icon), `Icon.svelte has no "${CAPTURE.camera.icon}"`);
assert(has(CAPTURE.video.icon), `Icon.svelte has no "${CAPTURE.video.icon}"`);
assert(CAPTURE.camera.icon !== CAPTURE.video.icon, "Camera and Record video wear the same glyph");
assert(CAPTURE.camera.icon !== "camera", "Camera wears the video camera (the call's video toggle)");
assert(CAPTURE.video.icon === "camera", "Record video keeps the video camera");
// Composer.svelte builds the row from these, not from literals of its own.
const composer = fs.readFileSync(new URL("../Composer.svelte", import.meta.url), "utf8");
assert(/CAPTURE\.camera/.test(composer) && /CAPTURE\.video/.test(composer), "the attach row does not use CAPTURE");
assert(!/id: "camera",[^\n]*icon: "camera"/.test(composer), "the attach row still names the video glyph for Camera");

// A capture that came back empty says why only when the camera permission
// is the reason.
assert(captureRefusal("camera", { granted: true }) === null, "backed out of the camera app: nothing said");
assert(captureRefusal("camera", undefined) === null, "no native side: nothing said");
const r = captureRefusal("camera", { granted: false });
assert(r && /take photos/.test(r.text) && /Permissions/.test(r.text) && r.action === "Open settings", "a refused camera says so, with the way to Settings");
const v = captureRefusal("video", { granted: false });
assert(v && /record video/.test(v.text), "a refused video says video");

// Composer wires the inputs' cancel to the check.
assert((composer.match(/oncancel=\{\(\) => captureCancelled\("(camera|video)"\)\}/g) || []).length === 2, "both capture inputs check a cancel");

if (failures) {
  console.error(`capture: ${failures} failure(s)`);
  process.exit(1);
}
console.log("capture: ok");
