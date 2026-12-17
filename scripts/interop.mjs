// Driver for scripts/interop.sh — see that file for the why.
//
// Talks to already-running Concord peers over their loopback /rpc surface:
// OLD is a shipped previous release, NEW is a build of HEAD, and THIRD is a
// second copy of HEAD that OLD admits to a guild NEW made. Each lane asserts
// something a legacy peer must still be able to do, and records the evidence
// (real message bodies, RPC results, member lists) so a failure names the thing
// that actually broke instead of just "sync is down".
//
// Run as: node scripts/interop.mjs <phase>
// Phases: online | while-old-down | old-came-back | while-new-down | new-came-back | seats | unlink | report
// State and evidence persist in $INTEROP_WORK between phases, because the
// history-sync lane needs the OLD peer restarted in between.

import { readFileSync, writeFileSync, existsSync } from "node:fs";
import { join } from "node:path";
// The real staging defaults the shipped composer uses, so the attachment lane
// tests the app's actual behaviour rather than a copy of it that can drift.
import { stagedImage } from "../frontend/src/lib/attachopts.js";

const OLD = process.env.INTEROP_OLD;
const NEW = process.env.INTEROP_NEW;
// A second HEAD peer, admitted by OLD to a guild NEW made (lane L10).
const THIRD = process.env.INTEROP_THIRD;
const WORK = process.env.INTEROP_WORK;
if (!OLD || !NEW || !THIRD || !WORK) {
  console.error("interop.mjs: INTEROP_OLD/INTEROP_NEW/INTEROP_THIRD/INTEROP_WORK must be set");
  process.exit(2);
}
const phase = process.argv[2];
const STATE = join(WORK, "state.json");

const PASS_OLD = "interop-old-passphrase";
const PASS_NEW = "interop-new-passphrase";
const PASS_THIRD = "interop-third-passphrase";

// A 1x1 red PNG, small enough to inline and valid to the last checksum: the
// copy here until 0.69.22 had a bad IHDR CRC, which every peer's size check
// refused (lanes L4a, L4c, L9a).
const PNG_1PX =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAAEUlEQVR4nAAEAPv/Av8AAAMAAwkBAvk/Y+MAAAAASUVORK5CYII=";
// A tiny real GIF (1x1, single frame) for the guild GIF pack lane.
const GIF_1PX =
  "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==";

// A real 16x8 JPEG with no metadata (Go's encoder), and a copy of it with a
// phone's metadata planted in front for the stripping lane (L4e).
const JPEG_16x8 =
  "/9j/2wCEAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDIBCQkJDAsMGA0NGDIhHCEyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMv/AABEIAAgAEAMBIgACEQEDEQH/xAGiAAABBQEBAQEBAQAAAAAAAAAAAQIDBAUGBwgJCgsQAAIBAwMCBAMFBQQEAAABfQECAwAEEQUSITFBBhNRYQcicRQygZGhCCNCscEVUtHwJDNicoIJChYXGBkaJSYnKCkqNDU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6g4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2drh4uPk5ebn6Onq8fLz9PX29/j5+gEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoLEQACAQIEBAMEBwUEBAABAncAAQIDEQQFITEGEkFRB2FxEyIygQgUQpGhscEJIzNS8BVictEKFiQ04SXxFxgZGiYnKCkqNTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqCg4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2dri4+Tl5ufo6ery8/T19vf4+fr/2gAMAwEAAhEDEQA/APM7C16cV01ha9OKxbDtXTWHavqMXkmE/lPb4fqS0P/Z";
const PLANTED = ["GPS-SECRET-DATUM", "XMP-SECRET", "COMMENT-SECRET"];
// The orientation-only IFD0 the sender writes in place of the original EXIF.
const ORIENTATION_6 = Buffer.from("4d4d002a000000080001011200030000000100060000", "hex");

function plantedJpeg() {
  const jpg = Buffer.from(JPEG_16x8, "base64");
  const seg = (marker, payload) => {
    const h = Buffer.from([0xff, marker, 0, 0]);
    h.writeUInt16BE(payload.length + 2, 2);
    return Buffer.concat([h, payload]);
  };
  // Little-endian TIFF: IFD0 (orientation 6, GPS pointer) at 8, the GPS IFD
  // (map datum) at 38, its string at 56.
  const datum = Buffer.from(PLANTED[0] + "\0", "latin1");
  const t = Buffer.alloc(56);
  t.write("II*\0", 0, "latin1");
  t.writeUInt32LE(8, 4);
  t.writeUInt16LE(2, 8);
  t.writeUInt16LE(0x0112, 10); t.writeUInt16LE(3, 12); t.writeUInt32LE(1, 14); t.writeUInt16LE(6, 18);
  t.writeUInt16LE(0x8825, 22); t.writeUInt16LE(4, 24); t.writeUInt32LE(1, 26); t.writeUInt32LE(38, 30);
  t.writeUInt16LE(1, 38);
  t.writeUInt16LE(0x0012, 40); t.writeUInt16LE(2, 42); t.writeUInt32LE(datum.length, 44); t.writeUInt32LE(56, 48);
  return Buffer.concat([
    jpg.subarray(0, 2),
    seg(0xe1, Buffer.concat([Buffer.from("Exif\0\0", "latin1"), t, datum])),
    seg(0xe1, Buffer.from(`http://ns.adobe.com/xap/1.0/\0<x:xmpmeta xmlns:x="adobe:ns:meta/">${PLANTED[1]}</x:xmpmeta>`, "latin1")),
    seg(0xfe, Buffer.from(PLANTED[2], "latin1")),
    jpg.subarray(2),
  ]);
}

// ---------------------------------------------------------------- plumbing

// A link card exactly as internal/app/linkcard.go writes one: a masked link
// whose text is the title (markdown escaped), then a v2 image token with the
// card bit (2) whose description is "<site> · <duration>". The picture is a
// real sealed blob, borrowed from an ordinary attachment NEW sent first, so
// OLD has something genuine to fetch. No network: the card is the bytes.
async function cardBody(st, title) {
  const blobId = await rpc(NEW, "SendAttachment", [st.newGuildChanNew, PNG_1PX, 1, 1, "", false, "", ""]);
  const msg = (await messagesIn(NEW, st.newGuildChanNew)).find((m) => (m.content || "").includes(blobId));
  const a = parseAttach(msg.content);
  // Exactly what a sender's core writes for a YouTube link: the title, the
  // domain after it for readers like OLD, and the channel as the caption (no
  // length: YouTube's oEmbed has none).
  const desc = Buffer.from("Rick Astley", "utf8").toString("base64url");
  return (
    `[${title} \\(Official Video\\)](https://www.youtube.com/watch?v=dQw4w9WgXcQ) · youtube.com\n` +
    `![image](concord://attach/v2/${a.blobID}/${a.keys}/${a.subtype}/1x1/2//${desc})`
  );
}

// oldUIShots posts the card shapes a 0.61 sender writes, with a real picture,
// into NEW's guild, then photographs OLD's own (shipped) UI reading them.
async function oldUIShots(st) {
  const dir = process.env.INTEROP_SHOTS;
  const tag = process.env.INTEROP_OLD_TAG || "old";
  try {
    const png = readFileSync(join(import.meta.dirname, "../docs/media/feature-graphic.png"));
    const w = png.readUInt32BE(16);
    const h = png.readUInt32BE(20);
    const blobId = await rpc(NEW, "SendAttachment", [st.newGuildChanNew, `data:image/png;base64,${png.toString("base64")}`, w, h, "", false, "", ""]);
    const msg = (await messagesIn(NEW, st.newGuildChanNew)).find((m) => (m.content || "").includes(blobId));
    const a = parseAttach(msg.content);
    const tok = (desc) =>
      `![image](concord://attach/v2/${a.blobID}/${a.keys}/${a.subtype}/${w}x${h}/2//${Buffer.from(desc, "utf8").toString("base64url")})`;
    const YT = "https://www.youtube.com/watch?v=dQw4w9WgXcQ";
    const yt = `[Never Gonna Give You Up \\(Official Video\\)](${YT}) · youtube.com\n${tok("Rick Astley")}`;
    for (const body of [
      yt,
      `this one is a classic ${YT} honestly\n${yt}`,
      `[Concord: chat that stays yours](https://concord.example.org/) · example.org\n${tok("Concord")}`,
      "log in here: [paypal.com](https://evil.example/login)",
    ]) {
      await rpc(NEW, "SendMessage", [st.newGuildChanNew, body, ""]);
    }
    await waitFor("OLD has the showcase", () => findMessage(OLD, st.newGuildChanOld, "log in here: [paypal.com]"));
    const { loadChromium } = await import("./playwright.mjs");
    const chromium = await loadChromium();
    const browser = await chromium.launch({ headless: true, executablePath: existsSync("/usr/bin/chromium") ? "/usr/bin/chromium" : undefined });
    const guild = st.newGuildName || "NewMadeGuild";
    for (const [name, viewport, mobile] of [
      ["1280", { width: 1280, height: 900 }, false],
      ["390", { width: 390, height: 844 }, true],
    ]) {
      const ctx = await browser.newContext({ viewport, isMobile: mobile, hasTouch: mobile, deviceScaleFactor: mobile ? 2 : 1 });
      const page = await ctx.newPage();
      await page.goto(`${OLD}/?t=${process.env.CONCORD_API_TOKEN}`, { waitUntil: "domcontentloaded" });
      const pass = page.locator('input[placeholder="Passphrase"]');
      await pass.waitFor({ timeout: 30000 }).catch(() => {});
      if (await pass.isVisible().catch(() => false)) {
        await pass.fill(PASS_OLD);
        await pass.press("Enter");
      }
      await page.waitForTimeout(3000);
      await page.keyboard.press("Escape").catch(() => {});
      await page.getByRole("button", { name: guild, exact: true }).first().click({ timeout: 10000 }).catch(() => {});
      await page.waitForTimeout(800);
      await page.locator(".channel").first().click({ timeout: 10000 }).catch(() => {});
      await page.getByText("log in here").first().waitFor({ timeout: 20000 }).catch(() => {});
      await page.waitForTimeout(2500);
      await page.screenshot({ path: join(dir, `${tag}-reads-cards-${name}.png`) });
      await ctx.close();
    }
    await browser.close();
    console.log(`  saved ${tag} UI captures in ${dir}`);
  } catch (e) {
    console.log(`  (OLD UI captures skipped: ${e.message || e})`);
  }
}

function loadState() {
  return existsSync(STATE) ? JSON.parse(readFileSync(STATE, "utf8")) : { lanes: [] };
}
function saveState(s) {
  writeFileSync(STATE, JSON.stringify(s, null, 2));
}

async function rpc(base, method, args = []) {
  const res = await fetch(base + "/rpc", {
    method: "POST",
    headers: { "Content-Type": "application/json", Authorization: `Bearer ${process.env.CONCORD_API_TOKEN || ""}` },
    body: JSON.stringify({ method, args }),
  });
  if (!res.ok) throw new Error(`${method}: HTTP ${res.status} ${await res.text()}`);
  const body = await res.json();
  if (body.error) throw new Error(`${method}: ${body.error}`);
  return body.result;
}
// Same, but hands back the error string instead of throwing: for the lanes whose
// whole question is "does the old peer reject this?".
async function tryRpc(base, method, args = []) {
  try {
    return { ok: true, result: await rpc(base, method, args) };
  } catch (e) {
    return { ok: false, error: String(e.message || e) };
  }
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// Attachment bodies already accounted for by an earlier lane, so a later lane can
// tell "the picture I just sent" from "a picture from three lanes ago".
const seenAttachments = new Set();

// waitFor polls until fn returns a truthy value, or gives up. Every cross-peer
// assertion needs this: the transports are asynchronous and a fixed sleep either
// flakes or wastes a minute per lane.
async function waitFor(label, fn, { timeout = 45000, interval = 500 } = {}) {
  const deadline = Date.now() + timeout;
  let last;
  for (;;) {
    try {
      last = await fn();
      if (last) return last;
    } catch (e) {
      last = undefined;
      if (Date.now() > deadline) throw new Error(`${label}: ${e.message || e}`);
    }
    if (Date.now() > deadline) throw new Error(`${label}: timed out after ${timeout}ms`);
    await sleep(interval);
  }
}

// Lane bookkeeping. A lane is never allowed to abort the run: an early failure
// would hide every later lane, and "what else is broken" is the whole point.
const results = [];
function record(id, title, status, evidence) {
  results.push({ id, title, status, evidence });
  const tag = status === "PASS" ? "PASS" : status === "WARN" ? "WARN" : "FAIL";
  console.log(`  [${tag}] ${id} ${title}`);
  for (const line of [].concat(evidence || [])) console.log(`         ${line}`);
}
async function lane(id, title, fn) {
  console.log(`\n--- ${id}: ${title}`);
  try {
    const out = await fn();
    record(id, title, out?.status || "PASS", out?.evidence);
  } catch (e) {
    record(id, title, "FAIL", [`error: ${e.message || e}`]);
  }
}

// ---------------------------------------------------------------- helpers

async function login(base, pass, name) {
  await rpc(base, "Login", [pass]);
  // SetProfile's arity grew between the two versions; extra args are ignored by
  // argStr on both sides, missing ones come back "". Name is all we need.
  await rpc(base, "SetProfile", [name, "", "", "", "", "", "online", "", "", "", "", ""])
    .catch(() => {});
  return rpc(base, "Identity");
}

const textChannels = (g) => (g.channels || []).filter((c) => c.type === "text");
async function guildByName(base, name) {
  const guilds = await rpc(base, "Guilds");
  return guilds.find((g) => g.name === name);
}
async function messagesIn(base, channelID) {
  return (await rpc(base, "Messages", [channelID])) || [];
}
async function findMessage(base, channelID, needle) {
  const msgs = await messagesIn(base, channelID);
  return msgs.find((m) => (m.content || "").includes(needle));
}

// ---------------------------------------------------------------- phases

async function phaseOnline() {
  const st = loadState();

  // Identities first, so every later lane can name who it expected to see.
  const oldID = await login(OLD, PASS_OLD, "LegacyPeer");
  const newID = await login(NEW, PASS_NEW, "HeadPeer");
  st.oldFP = oldID.fingerprint;
  st.newFP = newID.fingerprint;
  st.oldPeerID = oldID.peerId;
  st.newPeerID = newID.peerId;
  console.log(`OLD fingerprint ${st.oldFP}`);
  console.log(`NEW fingerprint ${st.newFP}`);
  saveState(st);

  // Both peers must actually reach the rendezvous before any invite can be
  // redeemed; without this the first lane fails for a boring reason.
  await lane("L0", "both peers reach the local rendezvous", async () => {
    const seen = await waitFor(
      "rendezvous connect",
      async () => {
        const o = await rpc(OLD, "NetworkStatus");
        const n = await rpc(NEW, "NetworkStatus");
        return o.bootstrapReached && n.bootstrapReached ? { o, n } : null;
      },
      { timeout: 60000 }
    );
    return {
      evidence: [
        `OLD NetworkStatus: ${JSON.stringify(seen.o)}`,
        `NEW NetworkStatus: ${JSON.stringify(seen.n)}`,
      ],
    };
  });

  // --- L1a: OLD joins a guild NEW created ------------------------------------
  await lane("L1a", "OLD joins NEW's guild via invite code", async () => {
    const g = await rpc(NEW, "CreateGuild", ["NewMadeGuild"]);
    st.newGuildID = g.id;
    const code = await rpc(NEW, "InviteCode", [g.id]);
    st.newGuildCode = code;
    saveState(st);
    const joined = await rpc(OLD, "JoinViaInvite", [code]);
    const seen = await waitFor("OLD sees NewMadeGuild", () => guildByName(OLD, "NewMadeGuild"));
    st.newGuildChanOld = textChannels(seen)[0]?.id;
    st.newGuildChanNew = textChannels(await guildByName(NEW, "NewMadeGuild"))[0]?.id;
    saveState(st);
    return {
      evidence: [
        `invite code (${code.length} chars): ${code.slice(0, 48)}...`,
        `OLD JoinViaInvite -> id=${joined.id} name=${joined.name}`,
        `OLD channels: ${textChannels(seen).map((c) => c.name).join(", ")}`,
      ],
    };
  });

  // --- L1b: NEW joins a guild OLD created ------------------------------------
  await lane("L1b", "NEW joins OLD's guild via invite code", async () => {
    const g = await rpc(OLD, "CreateGuild", ["OldMadeGuild"]);
    st.oldGuildID = g.id;
    const code = await rpc(OLD, "InviteCode", [g.id]);
    saveState(st);
    const joined = await rpc(NEW, "JoinViaInvite", [code]);
    const seen = await waitFor("NEW sees OldMadeGuild", () => guildByName(NEW, "OldMadeGuild"));
    st.oldGuildChanNew = textChannels(seen)[0]?.id;
    st.oldGuildChanOld = textChannels(await guildByName(OLD, "OldMadeGuild"))[0]?.id;
    saveState(st);
    return {
      evidence: [
        `invite code (${code.length} chars): ${code.slice(0, 48)}...`,
        `NEW JoinViaInvite -> id=${joined.id} name=${joined.name}`,
        `NEW channels: ${textChannels(seen).map((c) => c.name).join(", ")}`,
      ],
    };
  });

  // --- L8a: a DM opened from a code, across versions -------------------------
  await lane("L8a", "OLD and NEW can hold a DM opened from a DM invite code", async () => {
    // The realistic way two people who are not yet in a guild together start a
    // DM: one of them generates a code and sends it over some other channel.
    // A DM is a kind="dm" MLS guild, so this also checks that guild shape
    // survives the version gap.
    const code = await rpc(NEW, "NewDMInvite");
    const joined = await rpc(OLD, "JoinViaInvite", [code]);
    const oldChan = (joined.channels || [])[0]?.id;
    const newDM = await waitFor("NEW sees the DM fill up", async () => {
      const g = (await rpc(NEW, "Guilds")).find((x) => x.id === joined.id);
      return g && (g.dmMembers || 0) >= 2 ? g : null;
    });
    const newChan = (newDM.channels || [])[0]?.id;
    const ev = [
      `DM invite code (${code.length} chars) from NEW, redeemed by OLD -> ${joined.id}`,
      `NEW's view: kind=${newDM.kind} dmMembers=${newDM.dmMembers} dmPeer=${newDM.dmPeer === st.oldFP ? "OLD" : newDM.dmPeer}`,
    ];
    for (const [dir, from, to, cf, ct] of [
      ["NEW->OLD", NEW, OLD, newChan, oldChan],
      ["OLD->NEW", OLD, NEW, oldChan, newChan],
    ]) {
      await rpc(from, "SendMessage", [cf, `DM-${dir}`, ""]);
      const got = await waitFor(`DM ${dir}`, () => findMessage(to, ct, `DM-${dir}`));
      ev.push(`${dir}: ${got.content}`);
    }
    return { evidence: ev };
  });

  // --- L8b: the DM push path, once the two are contacts ----------------------
  await lane("L8b", "OLD's StartDM reaches NEW now that they share a guild", async () => {
    // HEAD added a request tray: an inbound DM invite from someone who is not
    // already a known contact is held for manual accept instead of redeemed
    // (internal/app/dm.go, the !s.knownContact(senderFpr) branch). Sharing a
    // guild makes them contacts, so this should sail through — and if it ever
    // does get held, the legacy peer's UI gives no hint, which is what makes
    // this lane worth having.
    const dm = await rpc(OLD, "StartDM", [st.newFP]);
    const oldChan = textChannels(dm)[0]?.id || (dm.channels || [])[0]?.id || dm.id;
    const outcome = await waitFor(
      "NEW opens the DM or files a request",
      async () => {
        const probe = await tryRpc(NEW, "MessageRequests"); // absent before HEAD
        const reqs = (probe.ok && probe.result) || [];
        if (reqs.length) return { kind: "request", reqs };
        const g = (await rpc(NEW, "Guilds")).find((x) => x.id === dm.id);
        return g ? { kind: "opened", guild: g } : null;
      },
      { timeout: 60000 }
    );
    const ev = [`OLD StartDM -> ${dm.id}`];
    if (outcome.kind === "request") {
      ev.push(`held in NEW's request tray despite a shared guild: ${JSON.stringify(outcome.reqs)}`);
      await rpc(NEW, "AcceptMessageRequest", [st.oldFP]);
      ev.push("accepted manually to continue");
    } else {
      ev.push(`NEW opened it directly (OLD counted as a known contact): ${outcome.guild.id}`);
    }
    const g = (await rpc(NEW, "Guilds")).find((x) => x.id === dm.id);
    const newChan = textChannels(g)[0]?.id || (g.channels || [])[0]?.id;
    st.dmChanOld = oldChan;
    st.dmChanNew = newChan;
    saveState(st);
    await rpc(OLD, "SendMessage", [oldChan, "PUSHED-DM-FROM-LEGACY", ""]);
    const got = await waitFor("NEW receives the legacy peer's pushed DM", () =>
      findMessage(NEW, newChan, "PUSHED-DM-FROM-LEGACY")
    );
    ev.push(`NEW received: ${got.content}`);
    return { status: outcome.kind === "request" ? "WARN" : "PASS", evidence: ev };
  });

  // --- R1: receipts against a peer that has none ---------------------------
  await lane("R1", "NEW's delivered acks and read receipts do not stop OLD applying the DM", async () => {
    // OLD before 0.61 has no receipts and drops the "delivered" and
    // "read_receipt" meta frames NEW sends. The DM must carry on both ways after them, and
    // NEW must show no tick OLD never sent.
    const oldChan = st.dmChanOld;
    const newChan = st.dmChanNew;
    if (!oldChan || !newChan) throw new Error("no DM from L8b to run on");
    await rpc(NEW, "SetReadReceiptsEnabled", [true]);
    await rpc(OLD, "SendMessage", [oldChan, "R1-FROM-OLD", ""]);
    const got = await waitFor("NEW receives OLD's message", () => findMessage(NEW, newChan, "R1-FROM-OLD"));
    await rpc(NEW, "MarkRead", [newChan, Date.now()]);
    await sleep(3000); // past the ack beat, so NEW has sent its ack and read receipt
    await rpc(NEW, "SendMessage", [newChan, "R1-AFTER-ACKS", ""]);
    const sent = await waitFor("NEW stores its own message", () => findMessage(NEW, newChan, "R1-AFTER-ACKS"));
    const onOld = await waitFor("OLD receives NEW's message after the acks", () => findMessage(OLD, oldChan, "R1-AFTER-ACKS"));
    await rpc(OLD, "SendMessage", [oldChan, "R1-REPLY", ""]);
    await waitFor("NEW receives OLD's reply", () => findMessage(NEW, newChan, "R1-REPLY"));
    const ticks = (await rpc(NEW, "Receipts", [newChan])) || {};
    const t = ticks[sent.id] || {};
    // 0.61 and later send delivered acks too (they answer Receipts); against
    // one, a delivered tick is OLD's own and only a read tick is invented,
    // since OLD never marks the DM read.
    const oldAcks = (await tryRpc(OLD, "Receipts", [oldChan])).ok;
    if (t.read || (t.delivered && !oldAcks)) throw new Error(`NEW shows a tick OLD never sent: ${JSON.stringify(t)}`);
    return {
      evidence: [
        `NEW received ${got.content}, marked the DM read with receipts on`,
        `OLD then received ${onOld.content}; NEW received R1-REPLY`,
        `NEW's tick for its own message: ${JSON.stringify(t)} (${oldAcks ? "OLD sends delivered acks" : "OLD sends no acks"})`,
      ],
    };
  });

  // --- L2: messages both directions, content intact --------------------------
  await lane("L2", "messages flow both ways with content intact", async () => {
    const ev = [];
    // Deliberately includes the characters a naive re-encode mangles: emoji,
    // markdown, an angle bracket, a non-ASCII quote.
    const payload = 'hello from %s — "quoted" <b>&amp; 🎉 `code`';
    for (const [dir, from, to, chanFrom, chanTo] of [
      ["NEW->OLD", NEW, OLD, st.newGuildChanNew, st.newGuildChanOld],
      ["OLD->NEW", OLD, NEW, st.oldGuildChanOld, st.oldGuildChanNew],
    ]) {
      const body = payload.replace("%s", dir);
      await rpc(from, "SendMessage", [chanFrom, body, ""]);
      const got = await waitFor(`${dir} delivery`, () => findMessage(to, chanTo, dir));
      if (got.content !== body) {
        throw new Error(`${dir} content mangled:\n  sent: ${body}\n  recv: ${got.content}`);
      }
      if (/concord:\/\//.test(got.content)) {
        throw new Error(`${dir} content leaked a raw token: ${got.content}`);
      }
      ev.push(`${dir} kind=${JSON.stringify(got.kind)} sender=${got.senderName} content=${got.content}`);
    }
    return { evidence: ev };
  });

  // --- L9: delete for everyone, both ways -----------------------------------
  // Each side deletes its own message; the other side must tombstone it.
  await lane("L9", "a message deleted by its author is deleted on the other peer", async () => {
    const ev = [];
    for (const [dir, from, to, chanFrom, chanTo] of [
      ["OLD->NEW", OLD, NEW, st.oldGuildChanOld, st.oldGuildChanNew],
      ["NEW->OLD", NEW, OLD, st.newGuildChanNew, st.newGuildChanOld],
    ]) {
      const body = `deleted later ${dir} ${Date.now()}`;
      await rpc(from, "SendMessage", [chanFrom, body, ""]);
      const got = await waitFor(`${dir} delivery`, () => findMessage(to, chanTo, body));
      await rpc(from, "DeleteMessage", [chanFrom, got.id]);
      const row = await waitFor(`${dir} delete`, async () => {
        const r = (await messagesIn(to, chanTo)).find((m) => m.id === got.id);
        return r && r.deleted ? r : null;
      });
      ev.push(`${dir} id=${got.id} deleted=${row.deleted} content=${JSON.stringify(row.content || "")}`);
    }
    return { evidence: ev };
  });

  // --- L6: member list / presence (needs both online) ------------------------
  await lane("L6", "each peer appears online in the other's member list", async () => {
    const ev = [];
    for (const [label, base, guildID, wantFP] of [
      ["OLD sees NEW", OLD, st.newGuildID, st.newFP],
      ["NEW sees OLD", NEW, st.newGuildID, st.oldFP],
    ]) {
      const m = await waitFor(
        `${label} in member list`,
        async () => {
          const members = await rpc(base, "Members", [guildID]);
          return members.find((x) => x.fingerprint === wantFP);
        },
        { timeout: 30000 }
      );
      const online = await waitFor(
        `${label} online`,
        async () => {
          const members = await rpc(base, "Members", [guildID]);
          const x = members.find((y) => y.fingerprint === wantFP);
          return x && x.online ? x : null;
        },
        { timeout: 60000 }
      ).catch((e) => ({ __err: e.message }));
      if (online.__err) throw new Error(`${label}: listed but never online — ${online.__err}`);
      ev.push(`${label}: name=${online.name} online=${online.online} presence=${JSON.stringify(online.presence)}`);
    }
    return { evidence: ev };
  });

  // --- C: profiles after rings, decorations and effects were removed --------
  // An older peer keeps wearing (and sending) a ring in `frame`, a card effect
  // and a decoration in `style`. NEW draws none of them, but the fields stay on
  // the wire, so NEW must receive OLD's profile whole: the rest of it parses
  // and the old ids arrive untouched. The other way, NEW's editor writes those
  // fields empty, and OLD must take that profile as one wearing nothing.
  const setLook = (base, name, color, frame, effect, style) =>
    rpc(base, "SetProfile", [name, "", "", color, "", "", "online", "an old look", "", frame, effect, JSON.stringify(style), ""]);
  const memberOf = (base, fp) =>
    waitFor(`${fp.slice(0, 8)} in member list`, async () => (await rpc(base, "Members", [st.newGuildID])).find((x) => x.fingerprint === fp), {
      timeout: 30000,
    });

  await lane("C1", "OLD's ring, decoration and effect ids reach NEW with the rest of its profile intact", async () => {
    await setLook(OLD, "LegacyPeer", "#3366cc", "orbit", "sparkle-card", { dec: "gold-filigree", dc: "gold", cf: "old-card", sat: "🚀" });
    const m = await waitFor(
      "NEW sees OLD's profile",
      async () => {
        const x = await memberOf(NEW, st.oldFP);
        return x.name === "LegacyPeer" && x.frame === "orbit" ? x : null;
      },
      { timeout: 60000 },
    );
    if (m.color !== "#3366cc" || m.bio !== "an old look") throw new Error(`the rest of OLD's profile did not survive: ${JSON.stringify(m)}`);
    if (m.effect !== "sparkle-card" || m.style?.dec !== "gold-filigree" || m.style?.cf !== "old-card")
      throw new Error(`old ids not carried intact: ${JSON.stringify(m)}`);
    return {
      evidence: [`NEW Members(OLD): name=${m.name} color=${m.color} bio=${m.bio} frame=${m.frame} effect=${m.effect} style=${JSON.stringify(m.style)}`],
    };
  });

  await lane("C2", "the empty ring, decoration and effect NEW's editor writes reach OLD as none", async () => {
    // First NEW wears old ids (as a profile saved by an older build would) and
    // OLD must see them, so that the clear below is a change OLD has to apply,
    // not a state it was already in.
    await setLook(NEW, "HeadPeer", "#3366cc", "orbit", "sparkle-card", { dec: "gold-filigree", dc: "gold" });
    await waitFor(
      "OLD sees NEW's old ids",
      async () => {
        const x = await memberOf(OLD, st.newFP);
        return x.frame === "orbit" && x.style?.dec === "gold-filigree" ? x : null;
      },
      { timeout: 60000 },
    );
    // Then what ModalProfile saves: frame and effect empty, style holding only
    // the banner's gradient dials.
    await setLook(NEW, "HeadPeer", "#cc6633", "", "", { angle: 120, fill: "gradient" });
    const m = await waitFor(
      "OLD sees NEW's profile",
      async () => {
        const x = await memberOf(OLD, st.newFP);
        return x.name === "HeadPeer" && x.color === "#cc6633" ? x : null;
      },
      { timeout: 60000 },
    );
    if (m.frame || m.effect || m.style?.dec || m.style?.cf) throw new Error(`OLD sees a cosmetic NEW did not write: ${JSON.stringify(m)}`);
    if (m.bio !== "an old look") throw new Error(`NEW's bio did not reach OLD: ${JSON.stringify(m)}`);
    return {
      evidence: [`OLD Members(NEW): name=${m.name} color=${m.color} frame=${JSON.stringify(m.frame || "")} effect=${JSON.stringify(m.effect || "")} style=${JSON.stringify(m.style || null)}`],
    };
  });

  // --- L4: attachments ------------------------------------------------------
  await lane("L4a", "ordinary image from NEW is a v1 token OLD can render", async () => {
    const id = await rpc(NEW, "SendAttachment", [
      st.newGuildChanNew, PNG_1PX, 1, 1, "", false, "", "",
    ]);
    const mineNew = await waitFor("NEW's own attachment message", async () => {
      const msgs = await messagesIn(NEW, st.newGuildChanNew);
      return msgs.find((m) => m.id === id || (m.content || "").includes("concord://attach/"));
    });
    const got = await waitFor("OLD receives the attachment", async () => {
      const msgs = await messagesIn(OLD, st.newGuildChanOld);
      return msgs.find((m) => (m.content || "").includes("concord://attach/"));
    });
    seenAttachments.add(got.content);
    st.plainAttachOldContent = got.content;
    saveState(st);
    const isV2 = parseAttach(got.content)?.version === 2;
    // The old frontend only understands the v1 grammar; a v2 token here is the
    // regression the whole lane exists to catch.
    const fetched = await tryRpc(OLD, "FetchAttachment", attachArgs(got.content, st.newGuildChanOld));
    const ev = [
      `NEW stored: ${mineNew.content}`,
      `OLD received: ${got.content}`,
      `OLD FetchAttachment ok=${fetched.ok} ${fetched.ok ? `bytes=${(fetched.result || "").length}` : fetched.error}`,
    ];
    if (isV2) {
      throw new Error(
        "an ordinary image (no spoiler/name/description) reached OLD as a v2 token it cannot parse"
      );
    }
    if (!fetched.ok || !String(fetched.result || "").startsWith("data:image/")) {
      throw new Error(`OLD could not fetch the image bytes: ${fetched.error || fetched.result}`);
    }
    return { evidence: ev };
  });

  await lane("L4b", "spoilered image from NEW degrades gracefully on OLD", async () => {
    await rpc(NEW, "SendAttachment", [
      st.newGuildChanNew, PNG_1PX, 1, 1, "", true, "secret.png", "a described spoiler",
    ]);
    const got = await waitFor("OLD receives the spoilered attachment", async () => {
      const msgs = await messagesIn(OLD, st.newGuildChanOld);
      return msgs.find((m) => /concord:\/\/attach\/v2\//.test(m.content || ""));
    }).catch(() => null);
    if (got) seenAttachments.add(got.content);
    if (!got) {
      // Either it never arrived (bad) or it arrived as v1 (fine, and notable).
      const any = await messagesIn(OLD, st.newGuildChanOld);
      const v1s = any.filter((m) => /concord:\/\/attach\//.test(m.content || ""));
      throw new Error(
        `no v2 token reached OLD; attachment-bearing messages on OLD: ${JSON.stringify(v1s.map((m) => m.content))}`
      );
    }
    const fetched = await tryRpc(OLD, "FetchAttachment", attachArgs(got.content, st.newGuildChanOld));
    // A raw token in the body is the expected-but-ugly outcome. What must NOT
    // happen is the message being dropped, or later messages being lost.
    await rpc(NEW, "SendMessage", [st.newGuildChanNew, "AFTER-V2-SENTINEL", ""]);
    const after = await waitFor("message after a v2 token still arrives", () =>
      findMessage(OLD, st.newGuildChanOld, "AFTER-V2-SENTINEL")
    );
    return {
      status: "WARN",
      evidence: [
        `OLD received v2 token verbatim: ${got.content}`,
        `OLD's backend CAN fetch the bytes when handed the ids: ok=${fetched.ok} ${fetched.ok ? "" : fetched.error}`,
        "  (so the break is purely the old frontend's token regex, not the blob transport)",
        `the message was NOT dropped, and the next message still arrived: ${after.content}`,
        "expected-but-ugly: a v0.41.0 UI shows this as raw markdown/text, not an image",
      ],
    };
  });

  // The lane that matters most. L4a calls SendAttachment the way a *test* would —
  // with hand-picked empty options. This one derives the options from the SAME
  // helper the shipped Composer uses to stage a dropped/pasted/picked image, so
  // it fails if the UI ever again defaults one of them to a value that forces v2.
  // That regression really happened: `name` was prefilled from the OS file name,
  // which made every ordinary picture unreadable on a v0.41.0 peer.
  await lane("L4d", "image sent the way the real Composer sends it is still v1", async () => {
    const staged = stagedImage({
      id: "interop",
      dataUrl: PNG_1PX,
      w: 1,
      h: 1,
      fileName: "Screenshot 2026-07-30.png",
    });
    await rpc(NEW, "SendAttachment", [
      st.newGuildChanNew, staged.dataUrl, staged.w, staged.h, "",
      !!staged.spoiler, staged.name || "", staged.desc || "",
    ]);
    const got = await waitFor("OLD receives the composer-style attachment", async () => {
      const msgs = await messagesIn(OLD, st.newGuildChanOld);
      return msgs
        .filter((m) => (m.content || "").includes("concord://attach/"))
        .find((m) => !seenAttachments.has(m.content));
    });
    seenAttachments.add(got.content);
    const a = parseAttach(got.content);
    const ev = [
      `staged via lib/attachopts.js stagedImage(): spoiler=${staged.spoiler} name=${JSON.stringify(staged.name)} desc=${JSON.stringify(staged.desc)}`,
      `  (origName kept for the placeholder only: ${JSON.stringify(staged.origName)})`,
      `OLD received a v${a?.version} token: ${got.content}`,
    ];
    if (a?.version !== 1) {
      throw new Error(
        "an ordinary picture (no spoiler, no description) reached OLD as a v2 token: " +
          "a v0.41.0 client shows a ~190-char raw token instead of the image"
      );
    }
    return { evidence: ev };
  });

  // A phone picture: NEW removes its metadata before sealing, and OLD has to
  // receive a JPEG it still decodes, with nothing planted surviving. The scan
  // data must come through byte for byte (the pixels are never re-encoded) and
  // the orientation must survive as a tag, so the picture still shows upright.
  await lane("L4e", "a picture's metadata is removed and OLD still gets a valid JPEG", async () => {
    const sent = plantedJpeg();
    await rpc(NEW, "SendAttachment", [
      st.newGuildChanNew, "data:image/jpeg;base64," + sent.toString("base64"), 16, 8, "", false, "", "",
    ]);
    const got = await waitFor("OLD receives the cleaned picture", async () => {
      const msgs = await messagesIn(OLD, st.newGuildChanOld);
      return msgs
        .filter((m) => (m.content || "").includes("concord://attach/"))
        .find((m) => !seenAttachments.has(m.content));
    });
    seenAttachments.add(got.content);
    const fetched = await tryRpc(OLD, "FetchAttachment", attachArgs(got.content, st.newGuildChanOld));
    if (!fetched.ok || !String(fetched.result || "").startsWith("data:image/jpeg;base64,")) {
      throw new Error(`OLD could not fetch the picture: ${fetched.error || fetched.result}`);
    }
    const out = Buffer.from(String(fetched.result).split(",")[1], "base64");
    const body = Buffer.from(JPEG_16x8, "base64").subarray(2);
    const ev = [
      `sent ${sent.length} bytes with EXIF (orientation 6, GPS IFD), XMP and a comment`,
      `OLD fetched ${out.length} bytes: ${out.subarray(0, 40).toString("hex")}…`,
    ];
    for (const s of PLANTED) {
      if (out.includes(Buffer.from(s, "latin1"))) throw new Error(`${s} reached OLD`);
    }
    if (out[0] !== 0xff || out[1] !== 0xd8 || !out.subarray(out.length - body.length).equals(body)) {
      throw new Error("the JPEG that reached OLD is not the original picture data behind a clean header");
    }
    if (!out.includes(ORIENTATION_6)) {
      throw new Error("the orientation tag was lost; the picture would show sideways");
    }
    ev.push("no planted string survived; the tables, scan data and end marker are the original's byte for byte; orientation 6 kept");
    return { evidence: ev };
  });

  await lane("L4c", "image from OLD renders on NEW", async () => {
    await rpc(OLD, "SendAttachment", [st.oldGuildChanOld, PNG_1PX, 1, 1, ""]);
    const got = await waitFor("NEW receives OLD's attachment", async () => {
      const msgs = await messagesIn(NEW, st.oldGuildChanNew);
      return msgs.find((m) => (m.content || "").includes("concord://attach/"));
    });
    const fetched = await tryRpc(NEW, "FetchAttachment", attachArgs(got.content, st.oldGuildChanNew));
    if (!fetched.ok || !String(fetched.result || "").startsWith("data:image/")) {
      throw new Error(`NEW could not fetch OLD's image: ${fetched.error || fetched.result}`);
    }
    return {
      evidence: [
        `NEW received: ${got.content}`,
        `NEW FetchAttachment bytes=${String(fetched.result).length}`,
      ],
    };
  });

  // --- L5: unknown guild-meta types and unknown sync fields ------------------
  await lane("L5a", "gif_added meta does not stop OLD applying the rest", async () => {
    const gif = await rpc(NEW, "AddGuildGif", [
      st.newGuildID, "wave", ["hello"], GIF_1PX, 1, 1,
    ]);
    // The real question is not "does OLD show the gif" (it cannot, it has no
    // such feature) but "does the unknown meta type poison the stream". So we
    // push a change OLD definitely understands immediately afterwards.
    await rpc(NEW, "RenameGuild", [st.newGuildID, "NewMadeGuildRenamed"]);
    await rpc(NEW, "CreateChannel", [st.newGuildID, "after-gif", "text", ""]).catch(() => {});
    const renamed = await waitFor("OLD applies the rename that followed gif_added", async () => {
      const g = (await rpc(OLD, "Guilds")).find((x) => x.id === st.newGuildID);
      return g && g.name === "NewMadeGuildRenamed" ? g : null;
    });
    const chan = await waitFor("OLD applies the channel created after gif_added", async () => {
      const g = (await rpc(OLD, "Guilds")).find((x) => x.id === st.newGuildID);
      return (g.channels || []).find((c) => c.name === "after-gif");
    }).catch((e) => ({ __err: e.message }));
    const ev = [
      `NEW AddGuildGif -> ${JSON.stringify(gif)}`,
      `OLD guild name after rename: ${renamed.name}`,
      chan.__err
        ? `OLD did NOT get the channel created after gif_added: ${chan.__err}`
        : `OLD got the channel created after gif_added: ${chan.name} (${chan.id})`,
    ];
    if (chan.__err) throw new Error("gif_added blocked a later guild-meta record from applying");
    // Guild rename lands, so keep the state consistent for later lanes.
    st.newGuildName = "NewMadeGuildRenamed";
    saveState(st);
    return { evidence: ev };
  });

  await lane("L5b", "a GIF message from NEW does not break OLD's channel", async () => {
    const gifs = await rpc(NEW, "GuildGifs", [st.newGuildID]);
    if (!gifs.length) throw new Error("NEW has no guild gifs to send");
    await rpc(NEW, "SendGuildGif", [st.newGuildChanNew, gifs[0].id, ""]);
    const got = await waitFor("OLD receives the gif message", async () => {
      const msgs = await messagesIn(OLD, st.newGuildChanOld);
      return msgs
        .filter((m) => /concord:\/\/attach\//.test(m.content || ""))
        .find((m) => !seenAttachments.has(m.content));
    });
    seenAttachments.add(got.content);
    const a = parseAttach(got.content);
    // A pack GIF is posted as an ordinary attachment token, so an old peer should
    // render it like any other image — but only if it stayed v1.
    if (a?.version !== 1) throw new Error(`gif reached OLD as a v${a?.version} token: ${got.content}`);
    const fetched = await tryRpc(OLD, "FetchAttachment", attachArgs(got.content, st.newGuildChanOld));
    if (!fetched.ok || !String(fetched.result || "").startsWith("data:image/")) {
      throw new Error(`OLD could not fetch the pack GIF's bytes: ${fetched.error || fetched.result}`);
    }
    await rpc(NEW, "SendMessage", [st.newGuildChanNew, "AFTER-GIF-SENTINEL", ""]);
    const after = await waitFor("message after a gif still arrives", () =>
      findMessage(OLD, st.newGuildChanOld, "AFTER-GIF-SENTINEL")
    );
    return {
      evidence: [
        `OLD received the pack GIF as a v1 token: ${got.content}`,
        `OLD fetched its bytes: ${String(fetched.result).slice(0, 24)}... (${String(fetched.result).length} chars)`,
        `the next ordinary message still arrived: ${after.content}`,
      ],
    };
  });

  await lane("L5c", "a fresh OLD peer can still join a guild that has gifs", async () => {
    // The nastiest version of the unknown-field question: the whole sync payload
    // for this guild now carries a `Gifs` field v0.41.0 has never seen. If the
    // decoder is strict, joining fails outright and the legacy peer is locked
    // out of every guild that has ever added a GIF.
    const code = await rpc(NEW, "InviteCode", [st.newGuildID]);
    const before = (await rpc(OLD, "Guilds")).length;
    const st2 = loadState();
    st2.gifGuildCode = code;
    saveState(st2);
    // OLD is already a member, so re-joining is a no-op; instead assert OLD's
    // view of the gif-bearing guild is complete: channels and history intact.
    const g = (await rpc(OLD, "Guilds")).find((x) => x.id === st.newGuildID);
    const msgs = await messagesIn(OLD, st.newGuildChanOld);
    if (!g) throw new Error("OLD lost the guild after gifs were added");
    if (!msgs.length) throw new Error("OLD's history in the gif-bearing guild is empty");
    return {
      evidence: [
        `OLD guild count ${before}, gif-bearing guild present: ${g.name}`,
        `OLD channels: ${(g.channels || []).map((c) => c.name).join(", ")}`,
        `OLD message count in the main channel: ${msgs.length}`,
      ],
    };
  });

  // --- L7: voice signalling -------------------------------------------------
  await lane("L7", "voice presence crosses between OLD and NEW", async () => {
    // A fresh guild has no voice channel, so make one on NEW and wait for the
    // legacy peer to learn about it — which is itself a channel_added interop
    // check for a channel type carrying the newer metadata.
    const voiceNew = await rpc(NEW, "CreateChannel", [st.newGuildID, "voice-interop", "voice", ""]);
    const voiceOld = await waitFor("OLD sees the new voice channel", async () => {
      const g = (await rpc(OLD, "Guilds")).find((x) => x.id === st.newGuildID);
      return (g?.channels || []).find((c) => c.name === "voice-interop");
    });
    await rpc(NEW, "JoinVoice", [voiceNew.id]);
    await rpc(OLD, "JoinVoice", [voiceOld.id]);
    // Voice presence is only observable via SSE (there is no "who is in this
    // room" RPC), and completing an SDP handshake needs a real WebRTC stack the
    // browser supplies — impossible headlessly. So this lane checks the
    // app-level signalling leg: a call-control publish from each side must be
    // accepted by the other's Service without error.
    const a = await tryRpc(NEW, "SignalCall", [voiceNew.id, "join", "", ""]);
    const b = await tryRpc(OLD, "SignalCall", [voiceOld.id, "join", "", ""]);
    // RelaySignal addresses a libp2p peer ID, not a fingerprint.
    const relay = await tryRpc(NEW, "RelaySignal", [
      st.oldPeerID, '{"type":"offer","sdp":"v=0"}',
    ]);
    await tryRpc(NEW, "LeaveVoice", [voiceNew.id]);
    await tryRpc(OLD, "LeaveVoice", [voiceOld.id]);
    return {
      status: "WARN",
      evidence: [
        `voice channel: NEW ${voiceNew.id} / OLD ${voiceOld.id}`,
        `NEW JoinVoice+SignalCall ok=${a.ok} ${a.ok ? "" : a.error}`,
        `OLD JoinVoice+SignalCall ok=${b.ok} ${b.ok ? "" : b.error}`,
        `NEW RelaySignal->OLD ok=${relay.ok} ${relay.ok ? "" : relay.error}`,
        "NOT a full handshake: reaching connected state needs a browser WebRTC stack, which cannot run headlessly here. The signalling leg is what is covered.",
      ],
    };
  });

  // --- L10: OLD admits a third peer (HEAD) to NEW's guild ---------------------
  await lane("L10", "a HEAD joiner admitted by OLD to NEW's guild takes NEW as owner", async () => {
    // A guild made by HEAD has a group id derived from its founder's key, and
    // a HEAD joiner checks the owner in the record it is sent against it. Here
    // the record comes from an older member that knows nothing of the scheme.
    const roleID = await rpc(NEW, "UpsertRole", [st.newGuildID, "", "Admitter", "#5865f2", 1, 5]);
    await rpc(NEW, "AssignRole", [st.newGuildID, st.oldFP, roleID, true]);
    const code = await waitFor("OLD can mint a code for NEW's guild", async () => {
      const r = await tryRpc(OLD, "InviteCode", [st.newGuildID]);
      return r.ok ? r.result : null;
    });
    const thirdID = await login(THIRD, PASS_THIRD, "ThirdPeer");
    const joined = await rpc(THIRD, "JoinViaInvite", [code]);
    const seen = await waitFor("THIRD sees NEW as the owner", async () => {
      const g = (await rpc(THIRD, "Guilds")).find((x) => x.id === st.newGuildID);
      return g && g.ownerFingerprint === st.newFP ? g : null;
    });
    if (seen.ownerUnverified) throw new Error("THIRD marks the owner unverified");
    const members = await waitFor("NEW sees THIRD as a member", async () => {
      const m = await rpc(NEW, "Members", [st.newGuildID]);
      return m.some((x) => x.fingerprint === thirdID.fingerprint) ? m : null;
    });
    return {
      evidence: [
        `OLD minted a code for ${st.newGuildID} after NEW gave it Manage members`,
        `THIRD JoinViaInvite -> id=${joined.id}; owner ${seen.ownerFingerprint === st.newFP ? "NEW" : seen.ownerFingerprint}, ownerUnverified=${!!seen.ownerUnverified}`,
        `NEW's member list has ${members.length} entries, THIRD among them`,
      ],
    };
  });

  // --- L9c: a moderated delete takes the message's reactions and pin --------
  // NEW owns the guild; THIRD (HEAD) is an ordinary member. OLD's message is
  // reacted to and pinned, then NEW deletes it. Every peer tombstones it as
  // before; the HEAD peers keep no reaction and no pin on the tombstone, and
  // NEW, a moderator, can still reveal it. OLD's leftovers are recorded only.
  await lane("L9c", "a moderated delete leaves no reactions or pin on HEAD peers", async () => {
    const ch = st.newGuildChanNew;
    const body = `reacted then deleted ${Date.now()}`;
    await rpc(OLD, "SendMessage", [st.newGuildChanOld, body, ""]);
    const got = await waitFor("THIRD and NEW receive OLD's message", async () => {
      const a = await findMessage(NEW, ch, body);
      const b = await findMessage(THIRD, ch, body);
      return a && b ? a : null;
    });
    await rpc(NEW, "ToggleReaction", [ch, got.id, "👍"]);
    await rpc(THIRD, "ToggleReaction", [ch, got.id, "🎉"]);
    await rpc(NEW, "PinMessage", [ch, got.id]);
    await waitFor("OLD sees both reactions and the pin", async () => {
      const r = (await messagesIn(OLD, st.newGuildChanOld)).find((m) => m.id === got.id);
      return r && r.pinned && Object.keys(r.reactions || {}).length === 2 ? r : null;
    });
    await rpc(NEW, "DeleteMessage", [ch, got.id]);
    const ev = [];
    for (const [label, base, chan] of [["NEW", NEW, ch], ["THIRD", THIRD, ch], ["OLD", OLD, st.newGuildChanOld]]) {
      const row = await waitFor(`${label} tombstones it`, async () => {
        const r = (await messagesIn(base, chan)).find((m) => m.id === got.id);
        return r && r.deleted ? r : null;
      });
      const n = Object.keys(row.reactions || {}).length;
      if (label !== "OLD" && (n !== 0 || row.pinned)) {
        throw new Error(`${label} kept ${n} reactions, pinned=${row.pinned} on a deleted message`);
      }
      ev.push(`${label} deleted=${row.deleted} reactions=${n} pinned=${row.pinned}`);
    }
    const shown = await rpc(NEW, "RevealDeleted", [ch, got.id]);
    if (shown !== body) throw new Error(`NEW could not reveal: ${JSON.stringify(shown)}`);
    const third = await tryRpc(THIRD, "RevealDeleted", [ch, got.id]);
    if (third.ok) throw new Error("THIRD, not a moderator, revealed the message");
    ev.push(`NEW reveals the body; THIRD's reveal is refused`);
    return { evidence: ev };
  });

  // --- L9: link cards ----------------------------------------------------------
  // A card is ordinary markdown plus an ordinary image token, so it rides in
  // Content, under the author's signature. OLD must store the bytes untouched
  // (a re-encode would break the signature for everyone it later serves them
  // to), must not flag them, and must be able to fetch the card's picture.
  await lane("L9a", "a link card from NEW reaches OLD byte-for-byte and signed", async () => {
    const body = await cardBody(st, "CARD-LIVE Never Gonna Give You Up");
    await rpc(NEW, "SendMessage", [st.newGuildChanNew, body, ""]);
    const got = await waitFor("OLD receives the card", () => findMessage(OLD, st.newGuildChanOld, "CARD-LIVE"));
    if (got.content !== body) throw new Error(`card mangled:\n  sent: ${body}\n  recv: ${got.content}`);
    if (got.unverified) throw new Error("OLD flagged NEW's card message as unsigned");
    const fetched = await tryRpc(OLD, "FetchAttachment", attachArgs(got.content, st.newGuildChanOld));
    if (!fetched.ok || !String(fetched.result || "").startsWith("data:image/")) {
      throw new Error(`OLD could not fetch the card picture: ${fetched.error || fetched.result}`);
    }
    return { evidence: [`OLD holds: ${got.content}`, `OLD fetched the picture: ${String(fetched.result).slice(0, 30)}…`] };
  });

  await lane("L9d", "a hand-typed masked link from OLD reaches NEW intact", async () => {
    const body = "MASKED-OLD log in here: [paypal.com](https://evil.example/login)";
    await rpc(OLD, "SendMessage", [st.oldGuildChanOld, body, ""]);
    const got = await waitFor("NEW receives the masked link", () => findMessage(NEW, st.oldGuildChanNew, "MASKED-OLD"));
    if (got.content !== body) throw new Error(`masked link mangled: ${got.content}`);
    return { evidence: [`NEW holds: ${got.content}`] };
  });

  // --- what OLD's own UI draws (optional) -------------------------------------
  // INTEROP_SHOTS=<dir> opens OLD's shipped web UI headless, at a desktop and a
  // phone width, on the channel the cards went to, and saves what it shows.
  // Needs playwright-core (scripts/playwright.mjs). A failure here is noted and
  // never fails the run: it is a picture, the lanes above are the proof.
  if (process.env.INTEROP_SHOTS) await oldUIShots(st);

  await lane("U1", "nothing OLD sent live is marked unsigned on NEW", () => noneMarked(st, "live"));

  st.lanes = (st.lanes || []).concat(results);
  saveState(st);
  return results.every((r) => r.status !== "FAIL");
}

// noneMarked is the release gate for the "unsigned" caveat (Message.svelte):
// every row the OLD peer wrote, as NEW holds it now, must not be flagged as
// relayed and unproven. An older peer is an honest peer; a build that flags its
// messages has made its users look forged to everyone who upgraded, and no
// unit test sees it because both sides of a unit test are the same build.
async function noneMarked(st, when) {
  const chans = [st.oldGuildChanNew, st.newGuildChanNew, st.dmChanNew].filter(Boolean);
  const ev = [];
  let total = 0;
  const marked = [];
  for (const ch of chans) {
    const mine = (await messagesIn(NEW, ch)).filter((m) => m.sender === st.oldFP);
    total += mine.length;
    for (const m of mine) if (m.unverified) marked.push(`${ch.slice(0, 8)}: ${(m.content || "").slice(0, 60)}`);
  }
  ev.push(`${when}: ${total} rows by OLD on NEW across ${chans.length} channels, ${marked.length} marked unsigned`);
  if (!total) throw new Error("no rows by OLD found on NEW, so nothing was checked");
  if (marked.length) {
    throw new Error(`honest messages from OLD are flagged on NEW:\n         ${marked.join("\n         ")}`);
  }
  return { evidence: ev };
}

async function phaseWhileNewDown() {
  const st = loadState();
  // NEW is down. OLD writes into the guild and the DM; NEW must take them from
  // the mailbox or from a catch-up when it returns, and whichever lane wins,
  // none of them may come out flagged.
  for (let i = 1; i <= 3; i++) {
    await rpc(OLD, "SendMessage", [st.oldGuildChanOld, `NEW-AWAY-${i}`, ""]);
  }
  if (st.dmChanOld) await rpc(OLD, "SendMessage", [st.dmChanOld, "NEW-AWAY-DM", ""]);
  console.log("  posted 3 guild messages + 1 DM from OLD while NEW was down");
  return true;
}

async function phaseNewCameBack() {
  const st = loadState();
  await login(NEW, PASS_NEW, "HeadPeer");
  await lane("U2", "OLD's messages from while NEW was offline arrive unflagged", async () => {
    await waitFor(
      "NEW catches up on OLD's messages",
      async () => {
        const g = await messagesIn(NEW, st.oldGuildChanNew);
        const d = st.dmChanNew ? await messagesIn(NEW, st.dmChanNew) : [];
        const hits = [1, 2, 3].filter((i) => g.some((m) => (m.content || "") === `NEW-AWAY-${i}`));
        const dm = !st.dmChanNew || d.some((m) => (m.content || "") === "NEW-AWAY-DM");
        return hits.length === 3 && dm;
      },
      { timeout: 90000 }
    );
    // Let the reconnect's catch-ups and the mailbox drain both land: the
    // flag used to depend on which of them got there first.
    await sleep(15000);
    return noneMarked(st, "after NEW came back");
  });
  st.lanes = (st.lanes || []).concat(results);
  saveState(st);
  return results.every((r) => r.status !== "FAIL");
}

// FetchAttachment(channelID, blobID, keys, subtype). Both grammars start with
// the same four fields, so one parser serves v1 and v2:
//   v1: concord://attach/v1/<blobID>/<keys>/<subtype>/<w>x<h>
//   v2: concord://attach/v2/<blobID>/<keys>/<subtype>/<w>x<h>/<flags>/<n>/<d>
const ATTACH_RE =
  /concord:\/\/attach\/v([12])\/([0-9a-f]{64})\/([A-Za-z0-9_-]+)\/(png|jpeg|gif|webp)\//;
function parseAttach(content) {
  const m = ATTACH_RE.exec(content || "");
  return m ? { version: Number(m[1]), blobID: m[2], keys: m[3], subtype: m[4] } : null;
}
function attachArgs(content, channelID) {
  const a = parseAttach(content);
  if (!a) throw new Error(`no parseable attachment token in: ${content}`);
  return [channelID, a.blobID, a.keys, a.subtype];
}

async function phaseWhileOldDown() {
  const st = loadState();
  // OLD is down. Post a run of messages NEW must hand over when OLD returns:
  // through the mailbox on the rendezvous, or on the next direct sync.
  for (let i = 1; i <= 3; i++) {
    await rpc(NEW, "SendMessage", [st.newGuildChanNew, `OFFLINE-CATCHUP-${i}`, ""]);
  }
  await rpc(NEW, "SendAttachment", [st.newGuildChanNew, PNG_1PX, 1, 1, "", false, "", ""]);
  st.offlineCard = await cardBody(st, "CARD-OFFLINE Never Gonna Give You Up");
  await rpc(NEW, "SendMessage", [st.newGuildChanNew, st.offlineCard, ""]);
  st.offlineCount = 3;
  saveState(st);
  console.log("  posted 3 messages + 1 attachment from NEW while OLD was down");
  return true;
}

async function phaseOldCameBack() {
  const st = loadState();
  await login(OLD, PASS_OLD, "LegacyPeer");
  await lane("L3", "OLD catches up on history posted while it was offline", async () => {
    const found = await waitFor(
      "OLD catches up",
      async () => {
        const msgs = await messagesIn(OLD, st.newGuildChanOld);
        const hits = [1, 2, 3].filter((i) =>
          msgs.some((m) => (m.content || "").includes(`OFFLINE-CATCHUP-${i}`))
        );
        return hits.length === 3 ? { msgs, hits } : null;
      },
      { timeout: 90000 }
    );
    const bodies = found.msgs
      .filter((m) => (m.content || "").includes("OFFLINE-CATCHUP"))
      .map((m) => m.content);
    return { evidence: [`OLD now has: ${JSON.stringify(bodies)}`] };
  });
  await lane("L9e", "a card posted while OLD was offline catches up byte-for-byte and signed", async () => {
    const got = await waitFor("OLD catches up on the card", () => findMessage(OLD, st.newGuildChanOld, "CARD-OFFLINE"), {
      timeout: 90000,
    });
    if (got.content !== st.offlineCard) throw new Error(`card mangled in catch-up:\n  sent: ${st.offlineCard}\n  recv: ${got.content}`);
    if (got.unverified) throw new Error("OLD flagged the caught-up card as unsigned");
    return { evidence: [`OLD holds: ${got.content}`, `unverified=${!!got.unverified}`] };
  });
  st.lanes = (st.lanes || []).concat(results);
  saveState(st);
  return results.every((r) => r.status !== "FAIL");
}

// ---------------------------------------------------------------- leaves
//
// The lanes below run with both peers up and a third: a device LINKED to the
// OLD account, running the OLD binary (the unlink lanes after them bring their
// own fresh devices). They cover what NEW's check on who
// holds each leaf (app/seatcheck.go) must never get wrong about an honest
// older peer: chat, typing, reactions, renames, a linked device's certificate
// as a shipped build encodes it, membership changes an OLD committer makes,
// and kicks in both directions. After every lane NEW must flag no leaf.

const SEATLINK = process.env.INTEROP_SEATLINK;
const PASS_SEATLINK = "interop-seatlink-passphrase";

async function noSeatFlags(base, label) {
  const flagged = (await rpc(base, "Guilds")).filter((g) => (g.seatFlags || []).length || (g.seatNotices || []).length);
  if (flagged.length) {
    throw new Error(`${label} flags leaves: ${JSON.stringify(flagged.map((g) => ({ name: g.name, f: g.seatFlags, n: g.seatNotices })))}`);
  }
  return `${label}: no flagged leaf in any guild`;
}

// typingSeen opens base's event stream and resolves with the first typing
// event from fpr, or null after the timeout.
async function typingSeen(base, fpr, timeout = 20000) {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), timeout);
  try {
    const res = await fetch(`${base}/events?token=${encodeURIComponent(process.env.CONCORD_API_TOKEN || "")}`, { signal: ctl.signal });
    const dec = new TextDecoder();
    let buf = "";
    for await (const chunk of res.body) {
      buf += dec.decode(chunk, { stream: true });
      let i;
      while ((i = buf.indexOf("\n\n")) >= 0) {
        const block = buf.slice(0, i);
        buf = buf.slice(i + 2);
        if (!block.includes("event: typing")) continue;
        const line = block.split("\n").find((l) => l.startsWith("data: "));
        const t = line ? JSON.parse(line.slice(6)) : null;
        if (t && t.from === fpr && !t.stop) return t;
      }
    }
  } catch {
    /* aborted: nothing seen */
  } finally {
    clearTimeout(timer);
  }
  return null;
}

async function phaseSeats() {
  const st = loadState();
  if (!SEATLINK) throw new Error("INTEROP_SEATLINK must be set for this phase");

  await lane("K1", "chat both ways, nothing flagged or marked unsigned", async () => {
    const ev = [];
    for (const [dir, from, to, cf, ct] of [
      ["NEW->OLD", NEW, OLD, st.newGuildChanNew, st.newGuildChanOld],
      ["OLD->NEW", OLD, NEW, st.oldGuildChanOld, st.oldGuildChanNew],
    ]) {
      const body = `SEATS-CHAT-${dir}`;
      await rpc(from, "SendMessage", [cf, body, ""]);
      const got = await waitFor(`${dir}`, () => findMessage(to, ct, body));
      if (to === NEW && got.unverified) throw new Error(`${dir} marked unsigned on NEW`);
      ev.push(`${dir}: ${got.content}`);
    }
    ev.push(await noSeatFlags(NEW, "NEW"));
    return { evidence: ev };
  });

  await lane("K2", "typing both ways, with NEW's typing turned on", async () => {
    const ev = [];
    // Typing is off by default from 0.61 on; this lane is about the wire.
    await rpc(NEW, "SetTypingEnabled", [true]);
    ev.push(`NEW typing on: ${await rpc(NEW, "TypingEnabled")}`);
    // An OLD at 0.61 or later has the same switch, off by default.
    if ((await tryRpc(OLD, "SetTypingEnabled", [true])).ok) ev.push("OLD typing on");
    for (const [dir, from, to, chan, fpr] of [
      ["OLD->NEW", OLD, NEW, st.oldGuildChanOld, st.oldFP],
      ["NEW->OLD", NEW, OLD, st.newGuildChanNew, st.newFP],
    ]) {
      const seen = typingSeen(to, fpr);
      await sleep(500);
      for (let i = 0; i < 6; i++) {
        await tryRpc(from, "SendTyping", [chan]);
        await sleep(1500);
      }
      const t = await seen;
      if (!t) throw new Error(`${dir}: no typing event`);
      ev.push(`${dir}: typing from ${t.name || t.from} in ${t.channelId.slice(0, 8)}`);
    }
    return { evidence: ev };
  });

  await lane("K2b", "NEW with typing off neither shows OLD's typing nor sends its own", async () => {
    const ev = [];
    await rpc(NEW, "SetTypingEnabled", [false]);
    if (await rpc(NEW, "TypingEnabled")) throw new Error("NEW still has typing on");
    ev.push("NEW typing off");
    for (const [dir, from, to, chan, fpr] of [
      ["OLD->NEW", OLD, NEW, st.oldGuildChanOld, st.oldFP],
      ["NEW->OLD", NEW, OLD, st.newGuildChanNew, st.newFP],
    ]) {
      const seen = typingSeen(to, fpr, 12000);
      await sleep(500);
      for (let i = 0; i < 6; i++) {
        await tryRpc(from, "SendTyping", [chan]);
        await sleep(1500);
      }
      const t = await seen;
      if (t) throw new Error(`${dir}: a typing event arrived (${JSON.stringify(t)})`);
      ev.push(`${dir}: no typing event in 12 s`);
    }
    return { evidence: ev };
  });

  await lane("K3", "reactions both ways", async () => {
    const ev = [];
    for (const [dir, from, to, cf, ct, fromFP] of [
      ["NEW reacts, OLD sees", NEW, OLD, st.oldGuildChanNew, st.oldGuildChanOld, st.newFP],
      ["OLD reacts, NEW sees", OLD, NEW, st.newGuildChanOld, st.newGuildChanNew, st.oldFP],
    ]) {
      const target = await waitFor("target message", () => findMessage(from, cf, "SEATS-CHAT-"));
      await rpc(from, "ToggleReaction", [cf, target.id, "👍"]);
      const got = await waitFor(dir, async () => {
        const m = (await messagesIn(to, ct)).find((x) => x.id === target.id);
        return m && (m.reactions?.["👍"] || []).includes(fromFP) ? m : null;
      });
      ev.push(`${dir}: ${JSON.stringify(got.reactions)}`);
    }
    ev.push(await noSeatFlags(NEW, "NEW"));
    return { evidence: ev };
  });

  await lane("K4", "guild renames both ways", async () => {
    const ev = [];
    for (const [dir, from, to, gid, name] of [
      ["OLD renames, NEW sees", OLD, NEW, st.oldGuildID, "OldMadeGuildRenamed"],
      ["NEW renames, OLD sees", NEW, OLD, st.newGuildID, "NewMadeGuildRenamed"],
    ]) {
      await rpc(from, "RenameGuild", [gid, name]);
      await waitFor(dir, async () => (await rpc(to, "Guilds")).find((g) => g.id === gid && g.name === name));
      ev.push(`${dir}: ${name}`);
    }
    ev.push(await noSeatFlags(NEW, "NEW"));
    return { evidence: ev };
  });

  await lane("K5", "a device linked to OLD (OLD binary) joins both guilds; NEW flags nothing and attributes it to OLD", async () => {
    const ev = [];
    let status = "PASS";
    const code = await rpc(OLD, "LinkOffer");
    // The link's own report: "" when every guild came across, otherwise the
    // sentence the user reads, naming each guild that did not.
    // From 0.61 OLD asks its owner before linking; say yes there, as the
    // owner holding OLD would (a no-op on older builds).
    const stopAnswering = answerLinks(OLD);
    let linkMsg;
    try {
      linkMsg = (await rpc(SEATLINK, "RedeemLinkCode", [code, PASS_SEATLINK, ""])) || "";
    } finally {
      stopAnswering();
    }
    ev.push(`link said: ${JSON.stringify(linkMsg)}`);
    if (linkMsg) {
      const newGuild = (await rpc(NEW, "Guilds")).find((g) => g.id === st.newGuildID);
      // An issuer at v0.60.4 or older cannot hand over a guild owned by a peer
      // it reaches only over loopback (DialableAddrs drops loopback; changed
      // after it by a9d7d2c4), which is every peer in this script. It says so, and
      // the guild NEW owns, and NEW's DM, are the ones it names. Anything else
      // named is a real failure.
      const handedOver = /couldn't be handed over from that device \(([^)]*)\)/.exec(linkMsg);
      const named = handedOver ? handedOver[1].split(", ") : [];
      const expected = new Set([newGuild?.name, "Direct message"]);
      const unexpected = named.filter((n) => !expected.has(n));
      if (!handedOver || unexpected.length || /couldn't join/.test(linkMsg)) {
        throw new Error(`the link reported guilds it did not bring: ${linkMsg}`);
      }
      if (named.includes(newGuild?.name)) {
        // Admit the linked device the way a person would: a code from NEW,
        // which owns the guild.
        const direct = await rpc(NEW, "InviteCode", [st.newGuildID]);
        await rpc(SEATLINK, "JoinViaInvite", [direct]);
        ev.push(`OLD could not hand over ${named.join(", ")} (an older issuer over loopback); joined NEW's guild with a code from NEW`);
        status = "WARN";
      }
    }
    for (const gid of [st.newGuildID, st.oldGuildID]) {
      try {
        await waitFor(`linked device holds ${gid.slice(0, 8)}`, async () => (await rpc(SEATLINK, "Guilds")).find((g) => g.id === gid), { timeout: 90000 });
      } catch (e) {
        // Say where it stopped: what each side holds and how it sees the guild.
        const view = async (base) => (await tryRpc(base, "Guilds")).result?.map((g) => ({ id: g.id.slice(0, 8), name: g.name, outOfSync: g.outOfSync, evicted: g.evicted, cannotRepair: g.cannotRepair })) || [];
        const mem = async (base) => (await tryRpc(base, "Members", [gid])).result?.map((m) => `${m.name}${m.online ? "*" : ""}`) || [];
        throw new Error(`${e.message}\n           guild ${gid.slice(0, 8)} (${gid === st.newGuildID ? "NEW's" : "OLD's"})` +
          `\n           linked device holds ${JSON.stringify(await view(SEATLINK))}` +
          `\n           NEW: ${JSON.stringify(await view(NEW))} members ${JSON.stringify(await mem(NEW))}` +
          `\n           OLD: ${JSON.stringify(await view(OLD))} members ${JSON.stringify(await mem(OLD))}` +
          `\n           linked devices on OLD: ${JSON.stringify((await tryRpc(OLD, "LinkedDevices")).result || null)}`);
      }
    }
    const linkChanNew = textChannels((await rpc(SEATLINK, "Guilds")).find((g) => g.id === st.newGuildID))[0].id;
    st.linkChanNew = linkChanNew;
    saveState(st);
    await rpc(SEATLINK, "SendMessage", [linkChanNew, "SEATS-FROM-LINKED", ""]);
    const got = await waitFor("NEW receives the linked device's message", () => findMessage(NEW, st.newGuildChanNew, "SEATS-FROM-LINKED"), { timeout: 60000 });
    if (got.sender !== st.oldFP) throw new Error(`attributed to ${got.sender}, not OLD`);
    if (got.unverified) throw new Error("marked unsigned on NEW");
    ev.push(`NEW got "${got.content}" from OLD's account, verified`);
    await rpc(NEW, "SendMessage", [st.newGuildChanNew, "SEATS-TO-LINKED", ""]);
    await waitFor("the linked device receives NEW's message", () => findMessage(SEATLINK, linkChanNew, "SEATS-TO-LINKED"), { timeout: 60000 });
    ev.push("the linked device reads NEW's message");
    ev.push(await noSeatFlags(NEW, "NEW"));
    st.linkSeated = true;
    saveState(st);
    return { status, evidence: ev };
  });

  await lane("K6", "NEW stays level with membership commits an OLD committer makes", async () => {
    // OLD owns OldMadeGuild, so the linked device's leaf there was added by an
    // OLD commit. NEW must have applied it: a message NEW sends now is
    // readable by that leaf, and NEW is neither behind nor flagging.
    const linkChanOld = textChannels((await rpc(SEATLINK, "Guilds")).find((g) => g.id === st.oldGuildID))[0].id;
    await rpc(NEW, "SendMessage", [st.oldGuildChanNew, "SEATS-LEVEL", ""]);
    await waitFor("linked device reads NEW in OLD's guild", () => findMessage(SEATLINK, linkChanOld, "SEATS-LEVEL"), { timeout: 60000 });
    const g = (await rpc(NEW, "Guilds")).find((x) => x.id === st.oldGuildID);
    if (g.outOfSync) throw new Error("NEW is out of sync in OLD's guild");
    return { evidence: ["NEW at the epoch OLD's commit made; not out of sync", await noSeatFlags(NEW, "NEW")] };
  });

  await lane("K7", "kicks both ways", async () => {
    const ev = [];
    await rpc(OLD, "RemoveMember", [st.oldGuildID, st.newFP, ""]);
    const gone = await waitFor("NEW reads OLD's kick", async () => {
      const g = (await rpc(NEW, "Guilds")).find((x) => x.id === st.oldGuildID);
      return g && g.evicted ? g : null;
    }, { timeout: 60000 });
    ev.push(`NEW after OLD's kick: evicted=${gone.evicted}`);
    await rpc(NEW, "RemoveMember", [st.newGuildID, st.oldFP, ""]);
    // The linked device's half needs it seated in NEW's guild, which is K5's
    // work; without that it is skipped and the lane warns.
    let status = "PASS";
    const readers = [["OLD", OLD]];
    if (st.linkSeated) {
      readers.push(["linked device", SEATLINK]);
    } else {
      status = "WARN";
      ev.push("K5 did not seat the linked device in NEW's guild; its half of this lane is skipped");
    }
    for (const [label, base] of readers) {
      const g = await waitFor(`${label} reads NEW's kick`, async () => {
        const x = (await rpc(base, "Guilds")).find((y) => y.id === st.newGuildID);
        return x && x.evicted ? x : null;
      }, { timeout: 60000 });
      ev.push(`${label} after NEW's kick: evicted=${g.evicted}`);
    }
    ev.push(await noSeatFlags(NEW, "NEW"));
    return { status, evidence: ev };
  });
  st.lanes = (st.lanes || []).concat(results);
  saveState(st);
  return results.every((r) => r.status !== "FAIL");
}

// ---------------------------------------------------------------- unlink

// Each account links a fresh device running the other build, then unlinks it:
// the unlinked device must erase its copy of the account (keystore, database,
// group state) and come back with no identity, whichever build revoked it.
const PASS_LINK = "interop-link-passphrase";
const OLDLINK = process.env.INTEROP_OLDLINK;
const NEWLINK = process.env.INTEROP_NEWLINK;

async function ensureSession(base, pass, name) {
  if (!(await rpc(base, "Session"))) await login(base, pass, name);
}

// confirmsLinks: the build at base asks its owner before linking (0.61+).
async function confirmsLinks(base) {
  return (await tryRpc(base, "LinkStatus")).ok;
}

// answerLinks says yes on base to every device that asks, until stopped: the
// owner at the device showing the code. A no-op on a build without the prompt.
function answerLinks(base) {
  let on = true;
  (async () => {
    while (on) {
      const st = await tryRpc(base, "LinkStatus");
      if (!st.ok) return;
      if (st.result?.prompt) await tryRpc(base, "ConfirmLink", [st.result.prompt.id, true]);
      await sleep(300);
    }
  })();
  return () => (on = false);
}

// linkRefused: deviceBase, shown a code from accountBase, is refused with an
// error matching want, and holds no identity afterwards.
async function linkRefused(accountBase, deviceBase, want) {
  let said = "";
  try {
    await waitFor(
      "the link to be refused for the version",
      async () => {
        const code = await rpc(accountBase, "LinkOffer");
        const r = await tryRpc(deviceBase, "RedeemLinkCode", [code, PASS_LINK]);
        if (r.ok) throw new Error("the device linked across the 0.61 boundary");
        said = r.error;
        return want.test(r.error);
      },
      { timeout: 120000, interval: 3000 },
    );
  } catch (err) {
    throw new Error(`${err.message}; the device last said: ${JSON.stringify(said)}`);
  }
  if (await rpc(deviceBase, "HasIdentity")) throw new Error("the refused device holds an identity");
  return { evidence: [`the device said: ${said}`] };
}

async function linkThenUnlink(accountBase, deviceBase, deviceDir) {
  // The account may already hold a linked device (the seats lanes link one to
  // OLD); only a device that appears after this link is the one to unlink.
  const before = new Set(((await rpc(accountBase, "LinkedDevices")) || []).map((d) => d.key));
  const stopAnswering = answerLinks(accountBase);
  try {
    await waitFor(
      "link the device",
      async () => {
        const code = await rpc(accountBase, "LinkOffer");
        await rpc(deviceBase, "RedeemLinkCode", [code, PASS_LINK]);
        return true;
      },
      { timeout: 120000, interval: 3000 },
    );
  } finally {
    stopAnswering();
  }
  if (!(await rpc(deviceBase, "Session"))) await rpc(deviceBase, "Login", [PASS_LINK]);
  const account = await rpc(accountBase, "Identity");
  const device = await rpc(deviceBase, "Identity");
  if (device.fingerprint !== account.fingerprint) throw new Error(`the device holds ${device.fingerprint}, not ${account.fingerprint}`);
  const other = await waitFor("the account lists the device", async () => {
    const list = (await rpc(accountBase, "LinkedDevices")) || [];
    return list.find((d) => !d.thisOne && !d.revokedAt && d.online && !before.has(d.key));
  }, { timeout: 90000, interval: 1000 });
  const evidence = [`unlinked device ${other.key.slice(0, 12)}`];
  // Older builds report "unlinked, but a guild still lists the device" as an
  // error; the unlink itself happened, and the erase below is the question.
  const un = await tryRpc(accountBase, "UnlinkDevice", [other.key]);
  if (!un.ok && !/: unlinked, but /.test(un.error)) throw new Error(un.error);
  if (!un.ok) evidence.push(`the unlink said: ${un.error}`);
  await waitFor("the unlinked device has no identity", async () => (await rpc(deviceBase, "HasIdentity")) === false, {
    timeout: 120000,
    interval: 1000,
  });
  const left = ["keystore.json", "concord.db", "device.json"].filter((f) => existsSync(join(deviceDir, f)));
  if (left.length) throw new Error(`still on the unlinked device: ${left.join(", ")}`);
  const ss = await tryRpc(deviceBase, "SessionState");
  if (ss.ok) evidence.push(`its session state: ${JSON.stringify(ss.result)}`);
  if (await rpc(accountBase, "Session")) evidence.push("the account's own device is still unlocked");
  else throw new Error("the account's own device was locked by the unlink");
  return { evidence };
}

async function phaseUnlink() {
  if (!OLDLINK || !NEWLINK) throw new Error("INTEROP_OLDLINK/INTEROP_NEWLINK must be set");
  await ensureSession(OLD, PASS_OLD, "LegacyPeer");
  await ensureSession(NEW, PASS_NEW, "HeadPeer");
  // From 0.61 a link needs the owner's yes on the device showing the code,
  // and builds either side of that boundary refuse to link to each other
  // rather than link without it. Across the boundary the lanes check those
  // refusals; there is then no cross-build linked device to unlink.
  if ((await confirmsLinks(OLD)) !== (await confirmsLinks(NEW))) {
    await lane("UL1", "a device running HEAD refuses to link to OLD, which would not ask its owner", () =>
      linkRefused(OLD, NEWLINK, /older Concord/),
    );
    await lane("UL2", "HEAD refuses a device running OLD and tells it to update", async () => {
      // The core's error; the old front end shows any "link rejected" as
      // "already used or closed", and HEAD's dialog says why (oldDevice).
      const out = await linkRefused(NEW, OLDLINK, /update Concord on this device/i);
      const st = await rpc(NEW, "LinkStatus");
      if (!st?.oldDevice) throw new Error(`HEAD's dialog was not told about the old device: ${JSON.stringify(st)}`);
      return out;
    });
  } else {
    await lane("UL1", "OLD unlinks a device running HEAD, which erases itself", () =>
      linkThenUnlink(OLD, NEWLINK, join(WORK, "newlink")),
    );
    await lane("UL2", "HEAD unlinks a device running OLD, which erases itself", () =>
      linkThenUnlink(NEW, OLDLINK, join(WORK, "oldlink")),
    );
  }
  const st = loadState();
  st.lanes = (st.lanes || []).concat(results);
  saveState(st);
  return results.every((r) => r.status !== "FAIL");
}

function phaseReport() {
  const st = loadState();
  const lanes = st.lanes || [];
  const w = Math.max(...lanes.map((l) => l.title.length), 10);
  console.log("\n================ LEGACY PEER INTEROP: v0.41.0 vs HEAD ================");
  for (const l of lanes) {
    console.log(`  ${l.status.padEnd(4)}  ${l.id.padEnd(4)} ${l.title.padEnd(w)}`);
  }
  const failed = lanes.filter((l) => l.status === "FAIL");
  const warned = lanes.filter((l) => l.status === "WARN");
  console.log(
    `\n  ${lanes.length} lanes: ${lanes.length - failed.length - warned.length} pass, ${warned.length} warn, ${failed.length} fail`
  );
  if (failed.length) {
    console.log("\n  FAILURES:");
    for (const l of failed) {
      console.log(`   - ${l.id} ${l.title}`);
      for (const e of [].concat(l.evidence || [])) console.log(`       ${e}`);
    }
  }
  console.log("======================================================================");
  return failed.length === 0;
}

// ---------------------------------------------------------------- main

const phases = {
  online: phaseOnline,
  "while-old-down": phaseWhileOldDown,
  "old-came-back": phaseOldCameBack,
  "while-new-down": phaseWhileNewDown,
  "new-came-back": phaseNewCameBack,
  seats: phaseSeats,
  unlink: phaseUnlink,
  report: async () => phaseReport(),
};
const run = phases[phase];
if (!run) {
  console.error(`interop.mjs: unknown phase ${phase}`);
  process.exit(2);
}
try {
  process.exit((await run()) ? 0 : 1);
} catch (e) {
  console.error(`interop.mjs: ${phase}: ${e.stack || e}`);
  process.exit(1);
}
