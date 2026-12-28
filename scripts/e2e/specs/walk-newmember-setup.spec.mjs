// Not a test: the stage for the real-data walkthrough (docs/RELEASING.md).
// With E2E_BIG_EXPORT set and --keep, it leaves an owner holding the imported
// export and a fresh, unjoined peer running, and writes the invite code and
// both URLs to <run dir>/walk.json, for a person (or an agent) to join as a new
// member through the UI. Skipped without E2E_BIG_EXPORT.
import fs from "node:fs";
import { test } from "../harness.mjs";

const EXPORT = process.env.E2E_BIG_EXPORT || "";

test("walkthrough stage", async ({ world, step, waitFor }) => {
  if (!EXPORT || !fs.existsSync(EXPORT)) {
    step("skipped: E2E_BIG_EXPORT not set");
    return;
  }
  const [owner, fresh] = await world.peers(2, { names: ["Owner", "Newcomer"] });
  const g = await owner.rpc("CreateGuild", "Benzene");
  const job = await owner.rpc("ImportChatExport", g.id, EXPORT, { includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await owner.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 3600000, interval: 2000, message: "the import to finish" });
  const general = (await owner.guilds()).find((x) => x.id === g.id).channels.find((c) => c.name === "general");
  for (let i = 1; i <= 15; i++) await owner.sendRaw(general.id, `Live message ${i} from the owner, sent after the import.`);
  const code = await owner.rpc("InviteCode", g.id);
  const out = { invite: code, owner: { url: owner.url, passphrase: owner.passphrase }, newcomer: { url: fresh.url, open: `${fresh.url}/?t=${fresh.token}`, passphrase: fresh.passphrase, home: fresh.home } };
  fs.writeFileSync(`${world.dir}/walk.json`, JSON.stringify(out, null, 2));
  console.log(`[walk] ${JSON.stringify(out)}`);
  // Hold the stage until the runner is stopped.
  await new Promise(() => {});
}, { timeout: 12 * 3600000 });
