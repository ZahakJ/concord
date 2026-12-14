// The speaking ring's prefs: only a #rrggbb or a known style gets through, and
// both land on the root as the stylesheets expect.
import assert from "node:assert/strict";
import {
  SPEAK_COLORS,
  SPEAK_STYLES,
  applySpeakRing,
  speakColorOf,
  speakStyleOf,
} from "./speakring.js";

assert.equal(speakColorOf("#38B2E8"), "#38b2e8");
assert.equal(speakColorOf(" #38b2e8 "), "#38b2e8");
for (const bad of [
  "",
  "red",
  "#fff",
  "#38b2e8;color:red",
  "url(x)",
  null,
  5,
  {},
])
  assert.equal(speakColorOf(bad), "", String(bad));
assert.equal(speakStyleOf("pulse"), "pulse");
for (const bad of ["", "Pulse", "flash", null, undefined])
  assert.equal(speakStyleOf(bad), "glow");
assert.equal(
  SPEAK_COLORS[0].color,
  "",
  "the first swatch is the default green",
);
assert.ok(
  SPEAK_COLORS.slice(1).every((c) => speakColorOf(c.color) === c.color),
);
assert.deepEqual(
  SPEAK_STYLES.map((s) => s.id),
  ["glow", "solid", "pulse"],
);

function fakeEl() {
  const props = new Map();
  return {
    dataset: {},
    props,
    style: {
      setProperty: (k, v) => props.set(k, v),
      removeProperty: (k) => props.delete(k),
    },
  };
}
const el = fakeEl();
applySpeakRing(el, { speakColor: "#E5566F", speakStyle: "solid" });
assert.equal(el.props.get("--speak-pick"), "#e5566f");
assert.equal(el.dataset.speakStyle, "solid");
applySpeakRing(el, { speakColor: "javascript:", speakStyle: "x" });
assert.equal(el.props.has("--speak-pick"), false);
assert.equal(el.dataset.speakStyle, "glow");
applySpeakRing(el, undefined);
assert.equal(el.dataset.speakStyle, "glow");
console.log("speakring: ok");
