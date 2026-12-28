// One write per frame, only of what changed: a keyboard slide reported many
// times is one re-pad of the page.
import assert from "node:assert/strict";
import { makeInsetWriter } from "./kbinset.js";

function fakeStyle() {
  const vals = new Map();
  const log = [];
  return {
    log,
    getPropertyValue: (n) => vals.get(n) || "",
    setProperty: (n, v) => {
      vals.set(n, v);
      log.push([n, v]);
    },
  };
}
function fakeRaf() {
  const q = [];
  const raf = (f) => q.push(f);
  raf.frame = () => q.splice(0).forEach((f) => f());
  raf.waiting = () => q.length;
  return raf;
}

// A keyboard open as the old bridge reported it: a run of samples of the
// slide inside a frame or two. One write of the final height per frame.
{
  const style = fakeStyle();
  const raf = fakeRaf();
  const w = makeInsetWriter({ style, raf });
  for (const kb of [0, 120, 0, 480, 48, 860, 300]) w.set({ "--kb": `${kb}px`, "--sa-bottom": kb >= 48 ? "0px" : "48px" });
  assert.equal(style.log.length, 0, "nothing is written before the frame");
  assert.equal(raf.waiting(), 1, "one frame is asked for, not one per report");
  assert.equal(w.read("--kb"), 300, "readers see the pending value");
  raf.frame();
  assert.deepEqual(style.log, [
    ["--kb", "300px"],
    ["--sa-bottom", "0px"],
  ]);
  assert.equal(w.writes(), 2);
}

// The same value again is no write at all, and asks for no frame.
{
  const style = fakeStyle();
  const raf = fakeRaf();
  const w = makeInsetWriter({ style, raf });
  w.set({ "--kb": "300px" });
  raf.frame();
  w.set({ "--kb": "300px" });
  assert.equal(raf.waiting(), 0);
  raf.frame();
  assert.equal(style.log.length, 1);
}

// A value that goes and comes back inside one frame writes nothing.
{
  const style = fakeStyle();
  const raf = fakeRaf();
  const w = makeInsetWriter({ style, raf });
  w.set({ "--kb": "300px" });
  raf.frame();
  w.set({ "--kb": "0px" });
  w.set({ "--kb": "300px" });
  raf.frame();
  assert.equal(style.log.length, 1, "a flicker inside a frame never reaches the page");
}


// THE UI SCALE: values come in screen px and are written in layout px, the
// value divided by the zoom, so a padding under html { zoom: 0.85 } still
// paints the keyboard's whole height. A zoom change rewrites what is held.
{
  const style = fakeStyle();
  const raf = fakeRaf();
  const w = makeInsetWriter({ style, raf, zoom: 0.85 });
  w.set({ "--kb": "340px", "--sa-top": "34px", "--dock-h": "200px" });
  raf.frame();
  assert.equal(style.getPropertyValue("--kb"), "400px", "340 screen px at 85% is 400 layout px");
  assert.equal(style.getPropertyValue("--sa-top"), "40px");
  assert.equal(style.getPropertyValue("--dock-h"), "200px", "a layout value of the page's own is left alone");
  assert.equal(w.read("--kb"), 340, "readers get screen px back");
  w.setZoom(1);
  assert.equal(style.getPropertyValue("--kb"), "340px", "back to 100%: the raw value");
  w.setZoom(1.25);
  assert.equal(style.getPropertyValue("--kb"), "272px");
  // The same screen value again is no write.
  const n = w.writes();
  w.set({ "--kb": "340px" });
  raf.frame();
  assert.equal(w.writes(), n);
}

// A value the bridge wrote before the writer existed is taken as screen px.
{
  const style = fakeStyle();
  style.setProperty("--kb", "300px");
  const raf = fakeRaf();
  const w = makeInsetWriter({ style, raf });
  w.setZoom(1.5);
  assert.equal(style.getPropertyValue("--kb"), "200px");
  assert.equal(w.read("--kb"), 300);
}

console.log("kbinset: ok");
