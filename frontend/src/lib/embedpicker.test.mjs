// embedpicker.test.mjs — the transport to Android's embedded photo picker,
// against a fake plugin: ordering of show and cover, the session's states,
// and the events.
import { embedPlugin, rectOf, sameRect, parsePicked, EmbedPicker, COVER_WAIT_MS } from "./embedpicker.js";

let failures = 0;
const eq = (a, b, msg) => {
  const ja = JSON.stringify(a);
  const jb = JSON.stringify(b);
  if (ja !== jb) {
    failures++;
    console.error(`FAIL ${msg}: got ${ja}, want ${jb}`);
  }
};

function fake({ openFails = "", slow = 0 } = {}) {
  const log = [];
  const listeners = {};
  const wait = () => new Promise((r) => setTimeout(r, slow));
  return {
    log,
    emit: (name, ev) => listeners[name]?.(ev),
    addListener: (name, fn) => {
      listeners[name] = fn;
      return Promise.resolve({ remove: () => delete listeners[name] });
    },
    open: async (o) => {
      log.push(["open", o.w, o.h, o.night, o.keep]);
      await wait();
      if (openFails) throw new Error(openFails);
      return { state: "open" };
    },
    show: async (r) => {
      log.push(r.expanded ? ["show", r.x, r.y, true] : ["show", r.x, r.y]);
      await wait();
      return { shown: true };
    },
    cover: async (o) => {
      log.push(typeof o?.expanded === "boolean" ? ["cover", !!o?.idle, o.expanded] : ["cover", !!o?.idle]);
      await wait();
    },
    prime: async (o) => {
      log.push(o && o.y !== undefined ? ["prime", o.y] : ["prime"]);
      await wait();
      return { state: "open", placed: o?.y !== undefined };
    },
    deselect: async (o) => log.push(["deselect", o.keys]),
    reset: async () => log.push(["reset"]),
    close: async () => log.push(["close"]),
  };
}

const R = (y) => ({ x: 0, y, w: 411, h: 280 });

// Only the Android app with the plugin.
eq(embedPlugin(null), null, "no Capacitor");
eq(embedPlugin({ Plugins: { ConcordPicker: { show() {} } }, getPlatform: () => "web" }), null, "web");
eq(!!embedPlugin({ Plugins: { ConcordPicker: { show() {} } }, getPlatform: () => "android" }), true, "android");
eq(embedPlugin({ Plugins: {}, getPlatform: () => "android" }), null, "older APK");

eq(rectOf({ left: 1, top: 2, width: 3, height: 4 }), { x: 1, y: 2, w: 3, h: 4 }, "rect");
eq(rectOf({ left: 0, top: 0, width: 0, height: 4 }), null, "no area");
eq(sameRect(R(1), R(1.001)), true, "same within rounding");
eq(sameRect(R(1), R(2)), false, "moved");

// Events are parsed; a forged key is dropped.
const ok = parsePicked({ key: "AbCdEfGhIjKlMnOpQrStUv", files: [{ path: "/x/y", name: "photo-1.jpg", type: "image/jpeg", size: 9 }] });
eq([ok.key, ok.share.files.length], ["AbCdEfGhIjKlMnOpQrStUv", 1], "picked");
eq(parsePicked({ key: "../../etc" }).key, "", "bad key");
eq(parsePicked({ key: "AbCdEfGhIjKlMnOpQrStUv", thumb: "javascript:x" }).thumb, "", "only a JPEG data URL is a still");
eq(parsePicked({ key: "AbCdEfGhIjKlMnOpQrStUv", durMs: 4200 }).durMs, 4200, "length");

async function run() {
  // show opens a session first, then shows; the second show reuses it.
  {
    const p = fake();
    const states = [];
    const e = new EmbedPicker(p, { onState: (s) => states.push(s) }).listen();
    eq(await e.show(R(578), { night: true, keep: ["k"] }), true, "shown");
    eq(await e.show(R(600), { night: true }), true, "shown again");
    eq(p.log, [["open", 411, 280, true, ["k"]], ["show", 0, 578], ["show", 0, 600]], "one open, two shows");
    eq(states, ["opening", "open"], "states");
    eq(e.showing, true, "on screen");
    // A theme change opens a new session.
    await e.show(R(600), { night: false });
    eq(p.log.filter((x) => x[0] === "open").length, 2, "night change reopens");
  }
  // A cover queued behind a show wins: the show that was overtaken is skipped.
  {
    const p = fake({ slow: 5 });
    const e = new EmbedPicker(p).listen();
    await e.open(R(578));
    const s1 = e.show(R(578));
    const s2 = e.show(R(590));
    const c = e.cover();
    eq([await s1, await s2], [false, false], "superseded shows do nothing");
    await c;
    eq(p.log.map((x) => x[0]), ["open", "cover"], "only the cover reached native");
    eq(e.showing, false, "covered");
  }
  // cover never waits longer than COVER_WAIT_MS for native.
  {
    const p = fake();
    p.cover = () => new Promise(() => {});
    const e = new EmbedPicker(p).listen();
    await e.show(R(578));
    const t0 = Date.now();
    await e.cover();
    const dt = Date.now() - t0;
    eq(dt >= COVER_WAIT_MS - 5 && dt < COVER_WAIT_MS + 100, true, `cover gave up after ${dt} ms`);
  }
  // Nothing to cover: resolves at once without a call.
  {
    const p = fake();
    const e = new EmbedPicker(p).listen();
    await e.cover();
    eq(p.log, [], "no call when nothing is shown");
  }
  // A picker that fails puts the panel on the fallback until retry.
  {
    const p = fake({ openFails: "picker failed" });
    const e = new EmbedPicker(p).listen();
    eq(await e.show(R(578)), false, "not shown");
    eq(e.state, "error", "error");
    await e.show(R(578));
    eq(p.log.filter((x) => x[0] === "open").length, 1, "no retry while in error");
    e.retry();
    eq(e.state, "idle", "retry clears it");
  }
  // A refusal that passes (background, lock) is not an error.
  {
    const p = fake({ openFails: "not in the foreground" });
    const e = new EmbedPicker(p).listen();
    await e.show(R(578));
    eq(e.state, "idle", "refused, not failed");
  }
  // Events reach the composer; "closed" ends the session; "covered" asks the slot again.
  {
    const p = fake();
    const got = [];
    const e = new EmbedPicker(p, {
      onPicking: (k, kind) => got.push(["picking", k, kind]),
      onPicked: (ev) => got.push(["picked", ev.key]),
      onUnpicked: (keys) => got.push(["unpicked", keys]),
    }).listen();
    await new Promise((r) => setTimeout(r, 0));
    await e.show(R(578));
    let again = 0;
    e.onCovered = () => again++;
    p.emit("picking", { key: "AbCdEfGhIjKlMnOpQrStUv", kind: "video" });
    p.emit("picked", { key: "AbCdEfGhIjKlMnOpQrStUv", files: [] });
    p.emit("unpicked", { keys: ["AbCdEfGhIjKlMnOpQrStUv", 7] });
    p.emit("covered", {});
    eq(again, 1, "covered asks again");
    eq(e.showing, false, "not on screen after native covered it");
    eq(got, [["picking", "AbCdEfGhIjKlMnOpQrStUv", "video"], ["picked", "AbCdEfGhIjKlMnOpQrStUv"], ["unpicked", ["AbCdEfGhIjKlMnOpQrStUv"]]], "events");
    e.deselect("K1");
    e.reset();
    eq(p.log.slice(-2), [["deselect", ["K1"]], ["reset"]], "deselect and reset");
    p.emit("closed", { reason: "lock" });
    eq(e.state, "idle", "closed by lock");
    e.deselect("K2");
    eq(p.log.at(-1), ["reset"], "no deselect without a session");
    await e.show(R(578));
    eq(p.log.filter((x) => x[0] === "open").length, 2, "reopens after a close");
    p.emit("closed", { reason: "error" });
    eq(e.state, "error", "closed by an error");
  }
  // The idle cover only hides: the session stays for the panel's return
  // (native closes it after three minutes hidden, and says "closed"). A
  // prime comes before the return; release closes; destroy ends it all.
  {
    const p = fake();
    const timers = [];
    const e = new EmbedPicker(p, { setTimer: (fn, ms) => (timers.push({ fn, ms }), timers.length), clearTimer: () => {} }).listen();
    await e.show(R(578));
    e.cover({ idle: true });
    await e.q;
    eq(timers.some((t) => t.ms > 60_000), false, "no page timer: native owns the idle close");
    eq(e.state, "open", "still open while hidden");
    await e.cover({ expanded: true });
    eq(p.log.at(-1), ["cover", false, true], "told it will grow while hidden");
    await e.prime();
    eq(p.log.at(-1), ["prime", 578], "primed, put back where it was last shown");
    eq(e.showing, true, "put back: a cover is needed before the panel moves");
    await e.cover({ idle: true });
    await e.show(R(578), { expanded: true });
    eq(p.log.at(-1), ["show", 0, 578, true], "shown expanded");
    p.emit("closed", { reason: "idle" });
    eq(e.state, "idle", "closed by native after idling");
    await e.prime();
    eq(p.log.at(-1)[0], "show", "nothing to prime without a session");
    await e.show(R(578));
    e.release();
    await e.q;
    eq(p.log.at(-1), ["close"], "released");
    let done = 0;
    e.onDone = () => done++;
    p.emit("done", {});
    eq(done, 1, "the expanded picker's Done");
    e.destroy();
    eq(await e.show(R(578)), false, "nothing after destroy");
  }

  // The default timers: a browser's setTimeout throws "Illegal invocation"
  // when called with an object as `this`, as this.setTimer(...) would do.
  {
    const real = { set: globalThis.setTimeout, clear: globalThis.clearTimeout };
    const strict = (fn) =>
      function (...a) {
        if (this !== undefined && this !== globalThis) throw new TypeError("Illegal invocation");
        return fn(...a);
      };
    globalThis.setTimeout = strict(real.set);
    globalThis.clearTimeout = strict(real.clear);
    let threw = "";
    try {
      const p = fake();
      const e = new EmbedPicker(p).listen();
      await e.show(R(578));
      await e.cover({ idle: true });
      e.destroy();
    } catch (err) {
      threw = String(err);
    } finally {
      globalThis.setTimeout = real.set;
      globalThis.clearTimeout = real.clear;
    }
    eq(threw, "", "default timers are called unbound");
  }
}

run().then(() => {
  if (failures) {
    console.error(`embedpicker: ${failures} failure(s)`);
    process.exit(1);
  }
  console.log("embedpicker: ok");
});
