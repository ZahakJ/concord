// A member who newly joins a guild that holds a large imported archive gets the
// whole channel list (categories included) at once and readable recent history
// in every channel within seconds. Driven against a real export when
// E2E_BIG_EXPORT names one (the Benzene export, text only); otherwise skipped.
//
// E2E_OLD_BIN, when set, also joins a second member on that older build, to see
// what a member who has not updated is shown.
import fs from "node:fs";
import { test, sleep } from "../harness.mjs";

const EXPORT = process.env.E2E_BIG_EXPORT || "";

test("a new member of a big imported guild sees every channel and recent text promptly", async ({ world, assert, step, waitFor }) => {
  if (!EXPORT || !fs.existsSync(EXPORT)) {
    step("skipped: E2E_BIG_EXPORT not set");
    return;
  }
  const report = (line) => {
    console.log(`[measure] ${line}`);
    fs.appendFileSync(`${world.dir}/measure.txt`, `${line}\n`);
  };
  const [owner] = await world.peers(1, { names: ["Owner"] });
  const g = await owner.rpc("CreateGuild", "Benzene");

  step("the owner imports the export (text only)");
  let t0 = Date.now();
  const job = await owner.rpc("ImportChatExport", g.id, EXPORT, { includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await owner.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 3600000, interval: 2000, message: "the import to finish" });
  report(`import took ${((Date.now() - t0) / 1000).toFixed(1)}s`);

  const ov = (await owner.guilds()).find((x) => x.id === g.id);
  const ownerTop = ov.channels.filter((c) => !c.parent);
  report(`owner: ${ov.channels.length} channels (${ownerTop.length} top level), ${(ov.categories || []).length} categories`);
  const general = ownerTop.find((c) => c.name === "general");
  const live = [];
  for (let i = 1; i <= 20; i++) {
    const t = `live line ${i}`;
    await owner.sendRaw(general.id, t);
    live.push(t);
  }

  const members = [["Fresh", null]];
  if (process.env.E2E_OLD_BIN && fs.existsSync(process.env.E2E_OLD_BIN)) members.push(["Old", process.env.E2E_OLD_BIN]);
  const code = await owner.rpc("InviteCode", g.id);
  const results = [];
  for (const [name, bin] of members) {
    step(`${name} joins by invite`);
    const [m] = await world.peers(1, { names: [name], start: false });
    if (bin) m.bin = bin;
    await m.start();
    await m.unlock();
    t0 = Date.now();
    const at = () => ((Date.now() - t0) / 1000).toFixed(1);
    await waitFor(async () => {
      await m.rpc("JoinViaInvite", code);
      return true;
    }, { timeout: 90000, interval: 2000, message: `${name} to join` });
    report(`${name}: join returned at ${at()}s`);
    let seenAll = null, seenCats = null, seenLive = null, seenArchive = null, seenSettled = null;
    const archiveChans = ((await owner.rpc("ChronicleInfo", g.id))?.channels || []).filter((c) => (c.type || "text") === "text").slice(0, 8);
    const deadline = Date.now() + 300000;
    while (Date.now() < deadline && !(seenAll && seenCats && seenLive && seenArchive && (bin || seenSettled))) {
      const v = (await m.guilds().catch(() => [])).find((x) => x.id === g.id);
      if (v) {
        if (!bin && !seenSettled && !v.historyPending) seenSettled = at();
        const top = v.channels.filter((c) => !c.parent).length;
        const cats = (v.categories || []).length;
        if (!seenAll && top >= ownerTop.length) seenAll = at();
        if (!seenCats && cats >= (ov.categories || []).length) seenCats = at();
        if (!seenLive) {
          const have = new Set(((await m.messages(general.id).catch(() => [])) || []).map((x) => x.content));
          if (live.every((t) => have.has(t))) seenLive = at();
        }
        if (!seenArchive && v.channels.length) {
          let ok = 0;
          for (const c of archiveChans) {
            const rows = await m.rpc("ChronicleMessages", g.id, c.id, 0, 50, true).catch(() => null);
            if (rows && (rows.messages || rows).length) ok++;
          }
          if (ok === archiveChans.length) seenArchive = at();
        }
        if (Math.round((Date.now() - t0) / 1000) % 15 === 0) report(`${name} @${at()}s: ${top}/${ownerTop.length} top channels, ${cats} categories`);
      }
      await sleep(1000);
    }
    report(`${name}: all channels ${seenAll ?? "never"}s, categories ${seenCats ?? "never"}s, live text ${seenLive ?? "never"}s, archive text in ${archiveChans.length} channels ${seenArchive ?? "never"}s${bin ? "" : `, loading line gone ${seenSettled ?? "never"}s`}`);
    if (!bin) results.push({ seenAll, seenCats, seenLive, seenArchive, seenSettled });
  }
  for (const r of results) {
    assert.ok(r.seenAll && r.seenCats, "the fresh member sees every channel and category");
    assert.ok(r.seenLive && Number(r.seenLive) < 30, `recent live text within 30s (${r.seenLive})`);
    assert.ok(r.seenArchive && Number(r.seenArchive) < 60, `recent archive text within 60s (${r.seenArchive})`);
    assert.ok(r.seenSettled && Number(r.seenSettled) < 60, `the loading line gone within 60s (${r.seenSettled})`);
  }
}, { timeout: 4 * 3600000 });
