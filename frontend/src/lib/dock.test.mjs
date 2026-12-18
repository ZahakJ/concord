// The phone composer's dock (lib/dock.js): the state machine of the design's
// section 3.3, the panel height of 3.1, the keyboard-settle rule of 3.2, and
// the grid's column count.
import {
  next,
  isPanel,
  isSearch,
  expressTab,
  wantsKeyboard,
  panelHeight,
  readKb,
  noteKb,
  KB_KEYS,
  kbSettled,
  SETTLE_MS,
  QUIET_MS,
  stripHeight,
  gridColumns,
} from "./dock.js";

let failures = 0;
const eq = (got, want, msg) => {
  if (got !== want) {
    console.error(`FAIL: ${msg}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    failures++;
  }
};

// ---- the table, row by row ----
const rows = [
  ["none", "tapField", "keyboard"],
  ["none", "tapPlus", "attach"],
  ["keyboard", "tapPlus", "attach"],
  ["none", "tapEmoji", "emoji"],
  ["keyboard", "tapEmoji", "emoji"],
  ["attach", "tapPlus", "none"],
  ["attach.more", "tapPlus", "none"],
  ["attach", "tapMore", "attach.more"],
  ["attach.more", "tapPhotosBack", "attach"],
  ["attach", "tapEmoji", "emoji"],
  ["attach.more", "tapEmoji", "emoji"],
  ["emoji", "tapPlus", "attach"],
  ["gif", "tapPlus", "attach"],
  ["emoji", "tapEmoji", "keyboard"],
  ["gif", "tapEmoji", "keyboard"],
  ["emoji", "tabGif", "gif"],
  ["gif", "tabEmoji", "emoji"],
  ["emoji", "tapSearch", "emoji.search"],
  ["gif", "tapSearch", "gif.search"],
  ["emoji.search", "searchBack", "emoji"],
  ["gif.search", "searchBack", "gif"],
  ["emoji.search", "pick", "emoji.search"],
  ["gif.search", "pick", "gif.search"],
  ["attach", "tapField", "keyboard"],
  ["gif.search", "tapField", "keyboard"],
  ["attach", "systemBack", "none"],
  ["emoji", "systemBack", "none"],
  ["keyboard", "systemBack", "none"],
  ["emoji.search", "systemBack", "emoji"],
  ["attach", "openModal", "none"],
  ["attach.more", "openModal", "none"],
  ["keyboard", "openModal", "keyboard"],
  ["gif", "reset", "none"],
  ["keyboard", "reset", "none"],
  ["attach", "send", "attach"],
  ["emoji", "send", "emoji"],
  ["keyboard", "send", "keyboard"],
  ["keyboard", "kbHidden", "none"],
  ["attach", "kbHidden", "attach"],
  ["gif.search", "kbHidden", "gif"],
  // Events that do not apply leave the state alone.
  ["none", "tapMore", "none"],
  ["attach", "tabGif", "attach"],
  ["gif", "tabGif", "gif"],
  ["attach.more", "openGif", "gif"],
  ["none", "openGif", "gif"],
  ["keyboard", "openGif", "gif"],
  ["emoji.search", "openGif", "gif"],
  ["attach", "tapSearch", "attach"],
  ["none", "nonsense", "none"],
];
for (const [from, ev, to] of rows) eq(next(from, ev), to, `${from} --${ev}-->`);

// The emoji button reopens the Express tab used last.
eq(next("none", "tapEmoji", { lastExpress: "gif" }), "gif", "last tab gif");
eq(next("attach", "tapEmoji", { lastExpress: "gif" }), "gif", "last tab gif from attach");
eq(next("keyboard", "tapEmoji", { lastExpress: "bogus" }), "emoji", "unknown last tab is emoji");
// "sticker" is reserved and behaves as gif.
eq(next("sticker", "tabEmoji"), "emoji", "sticker behaves as gif");
eq(expressTab("sticker"), "gif", "sticker tab reads as gif");
// An unknown state is treated as none.
eq(next("garbage", "tapPlus"), "attach", "unknown state is none");

eq(isPanel("keyboard"), false, "keyboard is not a panel");
eq(isPanel("attach.more"), true, "attach.more is a panel");
eq(isSearch("gif.search"), true, "gif.search is a search");
eq(wantsKeyboard("emoji.search"), true, "search wants the keyboard");
eq(wantsKeyboard("emoji"), false, "emoji does not");

// At most one of keyboard and panel owns the dock, except search: no event
// from any state leads anywhere but a known state.
const states = ["none", "keyboard", "attach", "attach.more", "emoji", "gif", "emoji.search", "gif.search"];
const events = ["tapField", "kbHidden", "tapPlus", "tapEmoji", "tapMore", "tapPhotosBack", "tabEmoji", "tabGif", "tapSearch", "searchBack", "systemBack", "openModal", "reset", "send", "pick"];
for (const s of states) for (const e of events) {
  const n = next(s, e);
  if (!states.includes(n)) {
    console.error(`FAIL: ${s} --${e}--> ${n} is not a state`);
    failures++;
  }
}
// Send never changes the state.
for (const s of states) eq(next(s, "send"), s, `send from ${s}`);

// ---- panel height ----
// Pixel 7 portrait, keyboard seen at 336.
eq(panelHeight({ vw: 411, vh: 914, lastKb: { portrait: 336 } }), 336, "Pixel 7 with a known keyboard");
// No keyboard seen yet: min(320, 0.42 x 914 = 383.9) = 320.
eq(panelHeight({ vw: 411, vh: 914 }), 320, "Pixel 7 default");
// A tall keyboard is capped at half the screen.
eq(panelHeight({ vw: 411, vh: 914, lastKb: { portrait: 600 } }), 457, "capped at 0.5 vh");
// Never under 240.
eq(panelHeight({ vw: 411, vh: 914, lastKb: { portrait: 150 } }), 240, "floor 240");
// A short phone caps at 0.46.
eq(panelHeight({ vw: 360, vh: 600, lastKb: { portrait: 400 } }), 276, "short phone cap 0.46");
// Compact landscape.
eq(panelHeight({ vw: 914, vh: 411 }), 200, "compact landscape default");
eq(panelHeight({ vw: 914, vh: 411, lastKb: { landscape: 190 } }), 190, "compact landscape keyboard");
eq(panelHeight({ vw: 914, vh: 411, lastKb: { landscape: 300 } }), 206, "compact landscape cap");
eq(panelHeight({ vw: 914, vh: 300, lastKb: { landscape: 100 } }), 160, "compact landscape floor");
// The portrait keyboard does not leak into landscape.
eq(panelHeight({ vw: 914, vh: 411, lastKb: { portrait: 336 } }), 200, "portrait value not used in landscape");
// Tablet cap.
eq(panelHeight({ vw: 800, vh: 1280, lastKb: { portrait: 420 } }), 360, "tablet capped at 360");

// ---- storage ----
const mem = () => {
  const m = new Map();
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), m };
};
const st = mem();
eq(noteKb(st, 100, "portrait"), false, "a short keyboard is not noted");
eq(noteKb(st, 336.4, "portrait"), true, "a keyboard is noted");
eq(noteKb(st, 300, "sideways"), false, "an unknown orientation is not noted");
eq(st.getItem(KB_KEYS.portrait), "336", "rounded into storage");
eq(readKb(st).portrait, 336, "read back");
eq(readKb(st).landscape, undefined, "landscape unset");
st.setItem(KB_KEYS.landscape, "junk");
eq(readKb(st).landscape, undefined, "junk ignored");
eq(Object.keys(readKb(null)).length, 0, "no storage, no values");
const throwing = { getItem() { throw new Error("blocked"); }, setItem() { throw new Error("blocked"); } };
eq(Object.keys(readKb(throwing)).length, 0, "blocked storage reads as empty");
eq(noteKb(throwing, 300, "portrait"), false, "blocked storage does not throw");

// ---- keyboard settling ----
eq(kbSettled([], 1000, 1100), false, "nothing pushed yet");
eq(kbSettled([{ t: 1010, kb: 200 }], 1000, 1050), false, "one fresh push is not settled");
eq(kbSettled([{ t: 1010, kb: 200 }, { t: 1050, kb: 336 }], 1000, 1100), false, "still moving");
eq(kbSettled([{ t: 1010, kb: 200 }, { t: 1050, kb: 336 }], 1000, 1150 + QUIET_MS), true, "quiet for QUIET_MS");
eq(kbSettled([{ t: 1010, kb: 336 }, { t: 1050, kb: 336 }], 1000, 1100), true, "two equal pushes");
eq(kbSettled([{ t: 900, kb: 336 }, { t: 1050, kb: 336 }], 1000, 1100), false, "a push before the request does not count");
eq(kbSettled([{ t: 1010, kb: 0 }, { t: 1050, kb: 0 }], 1000, 1100), false, "zero is not an arrived keyboard");
eq(kbSettled([], 1000, 1000 + SETTLE_MS), true, "the timeout settles it");

// ---- strip and grid ----
eq(stripHeight("emoji"), 104, "emoji strip");
eq(stripHeight("gif"), 144, "gif strip");
eq(stripHeight("emoji", true), 56, "cramped emoji strip");
eq(stripHeight("gif", true), 96, "cramped gif strip");
eq(gridColumns(411), 4, "4 columns on a Pixel 7");
eq(gridColumns(389), 3, "3 below 390");
eq(gridColumns(360), 3, "3 at 360");
eq(gridColumns(200), 3, "never under 3");
eq(gridColumns(866), 8, "8 in landscape with insets");
eq(gridColumns(700), 7, "7 at 700");
eq(gridColumns(600), 6, "6 at 600");

if (failures) {
  console.error(`dock: ${failures} failure(s)`);
  process.exit(1);
}
console.log("dock: ok");
