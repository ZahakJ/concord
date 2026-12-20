import assert from "node:assert/strict";
import {
  LARGE_MIN,
  LARGE_MAX,
  isLargeFile,
  limitLabel,
  limitsLine,
  fetchCall,
  fmtRate,
  fmtEta,
  rateMeter,
  cardView,
  saveName,
  FALLBACK_LINE,
  stripFallback,
  needsMeteredAsk,
} from "./largefile.js";

const MiB = 1024 * 1024;
const GiB = 1024 * MiB;

// The composer's split: the one-piece path up to 25 MiB, the large path to 8 GiB.
assert.equal(isLargeFile(25 * MiB), false);
assert.equal(isLargeFile(LARGE_MIN), true);
assert.equal(LARGE_MIN, 25 * MiB + 1);
assert.equal(isLargeFile(LARGE_MAX), true);
assert.equal(isLargeFile(LARGE_MAX + 1), false);

assert.equal(fmtRate(12.4 * MiB), "12 MB/s");
assert.equal(fmtRate(800 * 1024), "800 KB/s");
assert.equal(fmtRate(1.5 * GiB), "1.5 GB/s");
assert.equal(fmtRate(0), "");
assert.equal(fmtEta(42), "42 s left");
assert.equal(fmtEta(125), "2 min left");
assert.equal(fmtEta(3 * 3600 + 5 * 60), "3 h 5 min left");
assert.equal(fmtEta(Infinity), "");
assert.equal(fmtEta(0.4), "");

// The meter smooths and never reports a rate from one sample.
{
  const m = rateMeter();
  m.push(0, 0);
  assert.equal(m.rate(), 0);
  m.push(10 * MiB, 1000);
  assert.ok(Math.abs(m.rate() - 10 * MiB) < 1, `first rate ${m.rate()}`);
  m.push(30 * MiB, 2000);
  const r = m.rate();
  assert.ok(r > 10 * MiB && r < 20 * MiB, `smoothed ${r}`);
  // A resume that reports fewer bytes (a fresh status) restarts the meter.
  m.push(5 * MiB, 3000);
  assert.equal(m.rate(), 0);
}

const base = { size: 1.8 * GiB, chunks: 1844, name: "film.mp4", senderName: "Sam" };
const st = (o) => ({ held: false, complete: false, downloading: false, have: 0, chunks: 1844, size: base.size, ...o });

// Receiver states.
{
  let v = cardView({ ...base, st: st({}) });
  assert.equal(v.phase, "idle");
  assert.equal(v.line, "1.8 GB");
  assert.deepEqual(v.actions, ["download"]);
  assert.equal(v.cta, "Download 1.8 GB");

  v = cardView({ ...base, st: st({ held: true, downloading: true, have: 756 }), rate: 12 * MiB });
  assert.equal(v.phase, "downloading");
  assert.equal(v.pct, 41);
  assert.match(v.line, /^41% · 12 MB\/s · \d+ min left$/);
  assert.deepEqual(v.actions, ["pause", "cancel"]);

  // Started, nothing in yet: connecting, not 0% with a dash.
  v = cardView({ ...base, st: st({ downloading: true }) });
  assert.equal(v.phase, "connecting");
  assert.equal(v.line, "Finding Sam's copy…");

  v = cardView({ ...base, st: st({ held: true, have: 756 }) });
  assert.equal(v.phase, "paused");
  assert.equal(v.line, "Paused at 41%");
  assert.deepEqual(v.actions, ["resume", "cancel"]);

  // The card never falls back: a status behind what was shown keeps the higher.
  v = cardView({ ...base, st: st({ held: true, downloading: true, have: 10 }), shownPct: 41 });
  assert.equal(v.pct, 41);

  v = cardView({ ...base, st: st({ held: true, have: 756 }), err: "unavailable", senderOnline: false });
  assert.equal(v.phase, "waiting");
  assert.equal(v.line, "Sam's device is offline. This will download when it is back");
  assert.deepEqual(v.actions, ["cancel"]);

  v = cardView({ ...base, st: st({}), err: "unavailable", senderOnline: true });
  assert.equal(v.phase, "unavailable");
  assert.equal(v.line, "No one online has it right now");
  assert.deepEqual(v.actions, ["download"]);

  v = cardView({ ...base, st: st({ held: true, complete: true, have: 1844 }) });
  assert.equal(v.phase, "ready");
  assert.equal(v.pct, 100);
  assert.deepEqual(v.actions, ["save", "remove"]);

  v = cardView({ ...base, st: st({}), err: "app: this file needs a newer Concord" });
  assert.equal(v.phase, "newer");
  assert.equal(v.line, "Needs a newer Concord");
  assert.deepEqual(v.actions, []);

  v = cardView({ ...base, st: st({}), err: "app: not enough room for this file: 1.8 GB needed, 900 MB free on this device" });
  assert.equal(v.phase, "noroom");
  assert.equal(v.line, "1.8 GB needed, 900 MB free on this device");
}

// Sender states.
{
  let v = cardView({ ...base, own: true, st: st({ held: true, complete: true, have: 1844 }) });
  assert.equal(v.phase, "shared");
  assert.equal(v.line, "1.8 GB · Shared");
  assert.deepEqual(v.actions, ["save"]);

  v = cardView({ ...base, own: true, st: st({ held: true, complete: true, have: 1844 }), upload: { pct: 41, rate: 12 * MiB, to: "Sam" } });
  assert.equal(v.phase, "sending");
  assert.match(v.line, /^Sending to Sam, 41%, 12 MB\/s, \d+ min left$/);

  v = cardView({ ...base, own: true, upload: { pct: 100, to: "Sam" }, st: st({ held: true, complete: true, have: 1844 }) });
  assert.equal(v.phase, "delivered");
  assert.equal(v.line, "Delivered to Sam");

  v = cardView({ ...base, own: true, st: null, preparing: 34 });
  assert.equal(v.phase, "preparing");
  assert.equal(v.line, "Preparing 34%");
  assert.equal(v.pct, 34);
}

// The save path takes a base name with no separators or control characters
// (G1 S6: the token's name is the sender's choice).
assert.equal(saveName("../../etc/passwd"), "passwd");
assert.equal(saveName("C:\\Users\\x\\evil.exe"), "evil.exe");
assert.equal(saveName("a\u0000b\u001fc\u202ed.txt"), "abcd.txt");
assert.equal(saveName(""), "file");
assert.equal(saveName(".."), "file");
assert.equal(saveName("   .hidden "), "hidden");
assert.equal(saveName("x".repeat(300) + ".mp4").length, 200);
assert.ok(saveName("x".repeat(300) + ".mp4").endsWith(".mp4"));

// The old-peer line rides after the token and is dropped on render.
assert.equal(FALLBACK_LINE, "Large file. Update Concord to open it.");
const tok = "[file](concord://file/v2/" + "a".repeat(64) + "/" + "k".repeat(43) + "/5/" + "b".repeat(64) + "/dGV4dC9wbGFpbg/YQ/)";
assert.equal(stripFallback(`${tok}\n${FALLBACK_LINE}\nhello`), `${tok}\nhello`);
assert.equal(stripFallback(`${tok}\n${FALLBACK_LINE}`), tok);
// Typed by a person, not after a token: kept.
assert.equal(stripFallback(`hi\n${FALLBACK_LINE}`), `hi\n${FALLBACK_LINE}`);

// Metered: asked once a session, and only over the threshold.
{
  const asked = new Set();
  assert.equal(needsMeteredAsk({ metered: true, size: 1 * GiB, asked }), true);
  asked.add("session");
  assert.equal(needsMeteredAsk({ metered: true, size: 1 * GiB, asked }), false);
  assert.equal(needsMeteredAsk({ metered: false, size: 1 * GiB, asked: new Set() }), false);
}
{
  // The size the app promises is what this device can take now, never more.
  const MiB = 1024 * 1024;
  assert.equal(limitLabel(LARGE_MAX), "8 GB");
  assert.equal(limitLabel(undefined), "", "unknown: no number promised");
  assert.equal(limitLabel(3 * 1024 ** 3 + 500 * MiB), "3.4 GB");
  assert.equal(limitLabel(700 * MiB), "700 MB");
  assert.equal(limitLabel(0), "25 MB", "a file that small never needs the store");
  assert.equal(limitLabel(9 * 1024 ** 3), "8 GB", "never past the protocol's limit");
}
{
  // A file stored once is not held to a video's halved figure; the video
  // case is said only where it is lower.
  assert.equal(limitsLine({ any: 3 * 1024 ** 3, video: 1.5 * 1024 ** 3 }), "Any file up to 3.0 GB, videos and audio up to 1.5 GB");
  assert.equal(limitsLine({ any: LARGE_MAX, video: LARGE_MAX }, "Files"), "Files up to 8 GB", "the same figure is said once");
  assert.equal(limitsLine({ any: 9 * 1024 ** 3, video: 5 * 1024 ** 3 }), "Any file up to 8 GB, videos and audio up to 5.0 GB");
  assert.equal(limitsLine(undefined), "", "unknown: no number promised");
  assert.equal(limitsLine({ any: 700 * MiB }), "Any file up to 700 MB", "no video figure: none said");
}
{
  // Only a tap is the person's ask (the core lets it past the ceiling).
  assert.equal(fetchCall(false), "downloadLargeFile");
  assert.equal(fetchCall(true), "resumeLargeFile");
}
console.log("largefile: ok");
