import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { parsePeek, peekServeLetIn, peekLetIn, PeekServer, liveFlag } from "./peekdoor.js";

// ---- parsePeek: the blob has to agree with the kind and channel the core gave it ----
assert.ok(parsePeek('{"peek":"r","t":"want","n":"x"}', "r"));
assert.equal(parsePeek('{"peek":"r","t":"want","n":"x"}', "other"), null, "another channel");
assert.equal(parsePeek('{"peek":"r","channelId":"r","t":"want","n":"x"}', "r"), null, "a mesh key too");
assert.equal(parsePeek('{"peek":"r","decline":"r","t":"want","n":"x"}', "r"), null);
assert.equal(parsePeek('{"peek":"r","t":"want"}', "r"), null, "no nonce");
assert.equal(parsePeek('{"peek":"r","t":7,"n":"x"}', "r"), null);
assert.equal(parsePeek("not json", "r"), null);
assert.equal(parsePeek("[1]", "r"), null);

// ---- 19. the sharer's door ----
const ok = {
  inRoom: true, ordinary: true, locked: false, settled: true, eye: true, inRoster: false,
  blocked: false, publishing: true, allowed: true, rate: "", capacity: "",
};
assert.equal(peekServeLetIn(ok), "");
for (const [patch, want] of [
  [{ locked: true }, "locked"],
  [{ inRoom: false }, "nope"],
  [{ eye: false }, "nope"],
  [{ inRoster: true }, "nope"],
  [{ blocked: true }, "nope"],
  [{ ordinary: false }, "nope"],
  [{ settled: false }, "busy"],
  [{ publishing: false }, "nothing"],
  [{ allowed: false }, "off"],
  [{ capacity: "full" }, "full"],
  [{ rate: "busy" }, "busy"],
  [{ rate: "silent" }, "silent"],
]) {
  assert.equal(peekServeLetIn({ ...ok, ...patch }), want, JSON.stringify(patch));
}
// A locked room is refused even to a watcher with every other thing right.
assert.equal(peekServeLetIn({ ...ok, locked: true, eye: true }), "locked");

// ---- 20. the watcher's door ----
const peek = { channelId: "r", target: "alice", nonce: "n1" };
const msg = { peek: "r", t: "offer", n: "n1" };
assert.ok(peekLetIn(peek, "alice", msg, true));
assert.ok(!peekLetIn(peek, "bashir", msg, true), "an offer from somebody not asked");
assert.ok(!peekLetIn(peek, "alice", { ...msg, n: "n2" }, true), "a wrong nonce");
assert.ok(!peekLetIn(null, "alice", msg, true), "no peek in progress");
assert.ok(!peekLetIn(peek, "alice", { ...msg, peek: "other" }, true), "another room");
assert.ok(!peekLetIn(peek, "alice", msg, false), "the member left the roster");
assert.ok(!peekLetIn({ ...peek, nonce: "" }, "alice", { ...msg, n: "" }, true), "a peek that has ended");

// ---- 21. the cap, the rate, shedding ----
let now = 0;
const sends = [];
const srv = new PeekServer({
  now: () => now,
  makeSend: (o) => {
    const s = { ...o, closed: "", tiers: [], setTier(t) { this.tiers.push(t); }, close(r) { this.closed = r; o.onClose(r); } };
    sends.push(s);
    return s;
  },
});
const closed = [];
srv.onClosed = (s, r) => closed.push([s.peerId, r]);
for (let i = 1; i <= 4; i++) {
  assert.equal(srv.rate(`w${i}`), "");
  assert.equal(srv.capacity(`w${i}`, "screen"), "");
  srv.open({ peerId: `w${i}`, fpr: `F${i}`, kind: "screen", tier: "view", nonce: `n${i}` });
  now += 10;
}
assert.equal(srv.capacity("w5", "screen"), "full", "a fifth watcher is denied full");
assert.equal(srv.capacity("w5", "camera"), "", "the cap is per source");
assert.equal(srv.capacity("w1", "screen"), "", "the same watcher replaces its session");
const tiers = [...srv.sessions.values()].map((s) => s.tier);
assert.deepEqual(tiers, ["view", "view", "thumb", "thumb"], "a third view stays thumb");
const third = srv.find("w3", "n3");
assert.equal(srv.setTier(third, "view"), "thumb", "a third tier view is refused");
assert.deepEqual(srv.eyes().sort(), ["F1", "F2", "F3", "F4"]);
// A new want from the same watcher replaces its old session.
now += 5000;
srv.open({ peerId: "w1", fpr: "F1", kind: "screen", tier: "thumb", nonce: "n1b" });
assert.equal(sends[0].closed, "replaced");
assert.equal(srv.sessions.size, 4);
// Rate: one new session per watcher every 2 s, then "busy" once, then silence.
assert.equal(srv.rate("w1"), "busy");
assert.equal(srv.rate("w1"), "silent");
now += 2500;
assert.equal(srv.rate("w1"), "");
// Ten a minute.
const r = new PeekServer({ now: () => now, makeSend: (o) => ({ close: () => o.onClose("x") }) });
for (let i = 0; i < 10; i++) {
  assert.equal(r.rate("x"), "", `start ${i}`);
  r.open({ peerId: "x", fpr: "X", kind: "screen", tier: "thumb", nonce: `${i}` });
  now += 2100;
}
assert.equal(r.rate("x"), "busy", "an eleventh in a minute");
now += 60000;
assert.equal(r.rate("x"), "");
// Shedding: 5 s limited -> views drop to thumb; 10 s -> the newest closes.
srv.setTier(srv.find("w3", "n3"), "view");
assert.equal([...srv.sessions.values()].filter((s) => s.tier === "view").length, 2);
srv.shed(true);
now += 5000;
srv.shed(true);
assert.equal([...srv.sessions.values()].filter((s) => s.tier === "view").length, 0, "views shed to thumb");
now += 5000;
const shed = srv.shed(true);
assert.equal(shed.length, 1);
assert.equal(shed[0].peerId, "w1", "the newest goes first");
assert.equal(srv.sessions.size, 3);
srv.shed(false);
// closeKind / closeAll, which the lock, the source stopping and the setting use.
srv.closeKind("camera", "ended");
assert.equal(srv.sessions.size, 3);
srv.closeAll("locked");
assert.equal(srv.sessions.size, 0, "a lock closes every session");
assert.ok(closed.filter(([, why]) => why === "locked").length === 3);
assert.deepEqual(srv.eyes(), []);

// liveFlag: only what is shared AND allowed.
assert.equal(liveFlag({ sharing: true, cameraOn: true, allowScreen: true, allowCamera: false }), "s");
assert.equal(liveFlag({ sharing: true, cameraOn: true, allowScreen: true, allowCamera: true }), "sc");
assert.equal(liveFlag({ sharing: false, cameraOn: true, allowScreen: true, allowCamera: false }), "");

// ---- 23. the lock hooks close every peek ----
// state.svelte.js is a runes module and does not load under node; what
// matters is that each way a room locks reaches peekOnLock, which closes the
// server's every session (closeAll, above) and stops a watcher.
const state = readFileSync(new URL("./state.svelte.js", import.meta.url), "utf8");
const fn = (name) => {
  const i = state.indexOf(`function ${name}(`);
  assert.ok(i >= 0, name);
  return state.slice(i, state.indexOf("\n}\n", i));
};
assert.match(fn("applyLockSignal"), /if \(v\.action === "lock"\) peekOnLock\(v\.channelId\)/);
assert.match(fn("toggleCallLock"), /if \(locking\) peekOnLock\(ch\)/);
const door = state.slice(state.indexOf('if (v.action === "door")'), state.indexOf('if (v.action === "knock")'));
assert.match(door, /peekOnLock\(v\.channelId\)/);
const room = readFileSync(new URL("./peekroom.js", import.meta.url), "utf8");
const onLock = room.slice(room.indexOf("export function peekOnLock"), room.indexOf("export function peekSourceChanged"));
assert.match(onLock, /server\?\.closeAll\("locked"\)/);
assert.match(onLock, /stopWatching\("locked"\)/);
// …and the signal handler routes a peek before the mesh's door, which is
// otherwise exactly as it was.
const sig = state.slice(state.indexOf('on("voice-signal"'), state.indexOf("loadVoiceRosters();"));
assert.ok(sig.indexOf('v.kind === "peek"') < sig.indexOf("signalLetIn"), "peeks are routed first");
// The mesh's door knows nothing of peeks: it reads only the voice roster and
// the mesh's own peers, never S.voicePeekers or S.peek.
const letIn = state.slice(state.indexOf("function signalLetIn("), state.indexOf("\n}\n", state.indexOf("function signalLetIn(")));
assert.ok(letIn.length > 0, "signalLetIn found");
assert.doesNotMatch(letIn, /peek/i, "signalLetIn mentions peeks");
console.log("peekdoor: ok");
