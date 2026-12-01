// Zero-dependency test for dmoptin.js (`npm test` runs it).
import { shape, countsLine, dmState, setDm } from "./dmoptin.js";

let failures = 0;
const eq = (a, b, msg) => {
  if (JSON.stringify(a) !== JSON.stringify(b)) {
    console.error("FAIL:", msg, JSON.stringify(a), "!==", JSON.stringify(b));
    failures++;
  }
};

eq(shape(null).supported, false, "nothing is unsupported");
eq(shape({ on: "true" }).on, false, "only a real true is on");
eq(shape({ on: true, reads: "3", sends: -2, images: 1.7, refused: NaN }), { supported: true, on: true, available: false, reads: 3, sends: 0, images: 1, refused: 0 }, "numbers are cleaned");
eq(countsLine(shape({ reads: 1, sends: 2, images: 0 })), "So far: 1 read, 2 sends, 0 pictures.", "the counts line");
eq(countsLine(shape({ refused: 1 })), "So far: 0 reads, 0 sends, 0 pictures. 1 second client refused.", "refused clients are named");
eq(countsLine(shape(null)), "", "no line off the phone");

// Off the phone there is no plugin: nothing turns on.
eq((await dmState()).supported, false, "no plugin, no switch");
eq((await setDm(true)).code, "unavailable", "no plugin cannot turn it on");

// The page cannot turn it on by itself: it only calls enable, and the native side answers.
globalThis.window = { Capacitor: { Plugins: { ConcordDm: { enable: async () => ({ code: "cancelled", on: false }), disable: async () => ({ code: "ok", on: false }), state: async () => ({ on: false }) } } } };
eq((await setDm(true)).state.on, false, "a cancelled prompt leaves it off");
eq((await setDm(false)).code, "ok", "off needs no prompt");

if (failures) process.exit(1);
console.log("dmoptin: ok");
