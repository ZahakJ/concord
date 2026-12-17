// Spike S6 (docs/MIGRATION-DISCORD.md 2.18): what scrolling a large archive
// costs, so a change to how archived rows are drawn can be held to "no slower
// than before". Not an assertion: it prints numbers, and PERF_OUT appends
// them as one JSON line per run. Run the same spec against two binaries
// (E2E_BIN) and compare.
//
// The fixture is generated here: PERF_MESSAGES messages (default 40,000) in
// #general from 63 authors, three of them linked to members so linked rows are
// drawn too. The reader is a phone-sized page with the CPU throttled
// (PERF_THROTTLE, default 4), a stand-in for a slow phone. It scrolls up from
// the seam in fixed steps, one per frame, until it has passed PERF_ROWS
// archived rows (default 1,500), and reports the frame times and long tasks
// on the way.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const N = Number(process.env.PERF_MESSAGES || 40000);
const ROWS = Number(process.env.PERF_ROWS || 1500);
const THROTTLE = Number(process.env.PERF_THROTTLE || 4);
const RUNS = Number(process.env.PERF_RUNS || 3);

const WORDS = "the ketone goes first because it is more electrophilic so protect it if you want the ester to react instead and check the answer key for problem set seven".split(" ");

function writeExport(dir) {
  fs.mkdirSync(dir, { recursive: true });
  const authors = Array.from({ length: 63 }, (_, i) => ({
    id: String(80351110224678912n + BigInt(i)),
    name: `member_${i}`,
    nickname: i % 4 === 0 ? `Member ${i} the ${["Chemist", "Reader", "Quiet", "Lab Rat"][i % 4]}` : "",
    avatarUrl: "",
    isBot: i === 62,
  }));
  const t0 = Date.UTC(2021, 2, 1, 9);
  const messages = [];
  let seed = 7;
  const rnd = (n) => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) % n);
  let t = t0;
  for (let i = 0; i < N; i++) {
    // Runs of one author, as conversation has.
    const a = authors[Math.floor(i / (1 + rnd(4))) % authors.length];
    t += (rnd(10) < 7 ? 20 + rnd(200) : 600 + rnd(7200)) * 1000;
    const len = 4 + rnd(30);
    const text = Array.from({ length: len }, () => WORDS[rnd(WORDS.length)]).join(" ");
    messages.push({
      id: String(900000000000000000n + BigInt(i)),
      type: "Default",
      timestamp: new Date(t).toISOString(),
      timestampEdited: null,
      content: rnd(20) === 0 ? `${text}\n\n**${WORDS[rnd(WORDS.length)]}** and \`code\` and https://example.com/${i}` : text,
      author: a,
      attachments: [],
      reactions: rnd(15) === 0 ? [{ emoji: { id: "", name: "👍" }, count: 1 + rnd(5) }] : [],
      embeds: [],
    });
  }
  fs.writeFileSync(
    path.join(dir, "general.json"),
    JSON.stringify({
      guild: { id: "g-perf", name: "Benzene", iconUrl: "" },
      channel: { id: "c-general", type: "GuildTextChat", categoryId: "cat", category: "Text", name: "general", topic: "" },
      messages,
      exportedAt: new Date().toISOString(),
    }),
  );
  return authors;
}

test("perf: scrolling a large archive", async ({ world, assert, step, waitFor, log }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  const dir = path.join(alice.home, "..", "perf-export");
  writeExport(dir);

  step(`Alice imports ${N} messages`);
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 0, includeImages: false, includeReactions: true, includeEmoji: false });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 300000, message: "the import to finish" });
  const chron = await alice.rpc("ChronicleInfo", g.id);
  assert.ok(chron.channels.some((c) => c.mapped), "the archive sits above a channel");

  step("three old names are linked, so linked rows are drawn too");
  const authors = await alice.rpc("ChronicleAuthors", g.id, "", 100);
  const own = await alice.rpc("ChronicleLinkClaim", g.id, chron.id, authors[0].index, "");
  await alice.rpc("ChronicleLinkConfirm", g.id, alice.fingerprint, own.claimId, "self", "", "");
  for (const a of authors.slice(1, 3)) {
    const c = await bashir.rpc("ChronicleLinkClaim", g.id, chron.id, a.index, "");
    await waitFor(async () => ((await alice.rpc("ChronicleLinkQueue", g.id)) || []).some((q) => q.claimId === c.claimId), { message: "the request" });
    await alice.rpc("ChronicleLinkConfirm", g.id, bashir.fingerprint, c.claimId, "word", "", "");
  }
  await waitFor(async () => ((await bashir.rpc("ChronicleLinks", g.id)) || []).length === 3, { timeout: 60000, message: "Bashir to hold the links" });

  const results = [];
  for (let run = 0; run < RUNS; run++) {
    const b = await alice.open({ viewport: "phone" });
    await b.openChannel("general", "Benzene");
    await b.settled();
    const cdp = await b.page.context().newCDPSession(b.page);
    await cdp.send("Emulation.setCPUThrottlingRate", { rate: THROTTLE });
    const r = await b.page.evaluate(async ({ rows }) => {
      const feed = document.querySelector(".feed");
      const seen = new Set();
      const frames = [];
      let longMs = 0;
      let longN = 0;
      const po = new PerformanceObserver((l) => {
        for (const e of l.getEntries()) {
          longMs += e.duration;
          longN++;
        }
      });
      po.observe({ type: "longtask", buffered: false });
      const t0 = performance.now();
      let last = t0;
      while (seen.size < rows && performance.now() - t0 < 120000) {
        feed.scrollTop = Math.max(0, feed.scrollTop - 300);
        await new Promise((r) => requestAnimationFrame(r));
        const now = performance.now();
        frames.push(now - last);
        last = now;
        for (const el of feed.querySelectorAll("[data-arc-id]")) seen.add(el.getAttribute("data-arc-id"));
      }
      po.disconnect();
      const s = frames.slice().sort((a, b) => a - b);
      const q = (p) => s[Math.min(s.length - 1, Math.floor(p * s.length))];
      return {
        ms: Math.round(performance.now() - t0),
        rows: seen.size,
        frames: frames.length,
        p50: +q(0.5).toFixed(1),
        p95: +q(0.95).toFixed(1),
        max: +s[s.length - 1].toFixed(1),
        over50: frames.filter((f) => f > 50).length,
        longMs: Math.round(longMs),
        longN,
      };
    }, { rows: ROWS });
    await cdp.send("Emulation.setCPUThrottlingRate", { rate: 1 });
    r.run = run;
    r.throttle = THROTTLE;
    r.messages = N;
    results.push(r);
    log(JSON.stringify(r));
    if (process.env.PERF_OUT) fs.appendFileSync(process.env.PERF_OUT, JSON.stringify({ tag: process.env.PERF_TAG || "", ...r }) + "\n");
    await b.close();
  }
  assert.ok(results.every((r) => r.rows >= ROWS), `every run passed ${ROWS} archived rows: ${JSON.stringify(results)}`);
}, { timeout: 15 * 60 * 1000 });
