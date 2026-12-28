// A member of a mirrored guild with an imported archive gets the archive, the
// mirror policy and the history from before they arrived, in both orders:
// Early joined before the import and was away while it and the mirror were
// set up (nothing re-announces them), Late joined after the mirror had
// filled the channels. 28 Dec: the owner's catch-up answer to a member
// missing the mirror's rows was ~2 MB, over the 1 MiB frame, and was dropped
// unsent on every beat; Brahma got no archive, no policy and no history.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";
import { PEOPLE, writePeopleExport } from "../fixtures/people-export.mjs";

const SPACE = "1101234567890123456";
const ROWS = 160; // per room: enough that a whole answer was far over 1 MiB

test("members joined before the import and after the mirror filled both get archive, policy and history", async ({ world, assert, step, waitFor }) => {
  const [owner, bridge, early] = await world.peers(3, { names: ["Owner", "Bridge", "Early"] });
  const g = await world.guild({ name: "Benzene", members: [owner, bridge, early], channels: ["lounge", "notes", "trips", "memes", "news", "books", "music"] });
  const rooms = g.allChannels.filter((c) => (c.type || "text") === "text");
  assert.ok(rooms.length >= 8, `only ${rooms.length} rooms`);

  step("Early goes away; the owner imports, mirrors every room, and the bridge fills them");
  await early.stop();
  const dir = path.join(owner.home, "..", "hist-export");
  fs.mkdirSync(dir, { recursive: true });
  writePeopleExport(dir, PEOPLE);
  const job = await owner.rpc("ImportChatExport", g.id, dir, { includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await owner.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 180000, message: "the import to finish" });
  const archive = (await owner.rpc("ChronicleInfo", g.id))?.id;
  assert.ok(archive, "the owner holds no archive");
  const now = Math.floor(Date.now() / 1000);
  await owner.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: rooms.map((c, i) => ({ channel: c.id, remote: `11012345678909${String(i).padStart(5, "0")}`, mode: "mirror", local: false, since: now - 3600 })),
  }));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "the bridge to hold the policy" });
  for (const [ri, c] of rooms.entries()) {
    for (let i = 0; i < ROWS; i++) {
      const mid = `12${String(ri).padStart(2, "0")}${String(i).padStart(15, "0")}`;
      await bridge.rpc("E2ESendMirrored", c.id, `room ${ri} line ${i} from discord`, JSON.stringify({ net: "discord", mid, pid: "b2".repeat(16), name: "Sara Haddad", t: Date.now() - 1000 }), `h-${mid}`);
    }
  }
  const last = rooms[rooms.length - 1];
  const lastLine = `room ${rooms.length - 1} line ${ROWS - 1} from discord`;

  step("Early comes back on this build and catches up with nobody's help");
  await early.start();
  await early.unlock();
  await waitFor(async () => (await early.rpc("ChronicleInfo", g.id))?.id === archive, { timeout: 120000, message: "Early to hold the archive index" });
  await waitFor(async () => (await early.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "Early to hold the mirror policy" });
  await waitFor(async () => (await early.messages(last.id)).some((m) => m.content === lastLine), { timeout: 120000, message: "Early to hold the mirrored rows" });

  step("Late joins now, after the mirror filled the rooms");
  const [late] = await world.peers(1, { names: ["Late"] });
  const code = await owner.rpc("InviteCode", g.id);
  await waitFor(async () => {
    await late.rpc("JoinViaInvite", code);
    return true;
  }, { timeout: 90000, message: "Late to join" });
  await waitFor(async () => (await late.rpc("ChronicleInfo", g.id))?.id === archive, { timeout: 120000, message: "Late to hold the archive index" });
  await waitFor(async () => (await late.rpc("BridgePolicy", g.id, "discord"))?.seq >= 1, { timeout: 60000, message: "Late to hold the mirror policy" });
  await waitFor(async () => (await late.messages(last.id)).some((m) => m.content === lastLine), { timeout: 120000, message: "Late to hold the mirrored rows from before the join" });
  const row = (await late.messages(last.id)).find((m) => m.content === lastLine);
  assert.equal(row?.mirror?.name, "Sara Haddad", "a mirrored row shows the bridge's name, not its author's");
  await waitFor(async () => !(await late.guilds()).find((x) => x.id === g.id)?.historyPending, { timeout: 120000, message: "Late's history to stop loading" });

  step("Late's screen: the author's name and the read-only composer in a mirrored room");
  const app = await late.open();
  await app.openChannel(last.name, "Benzene", { readOnly: true });
  await app.waitForMessage(lastLine);
  assert.ok((await app.page.locator(".locked-strip").count()) > 0, "the composer is not the read-only note");
  assert.ok((await app.page.getByText("Sara Haddad").count()) > 0, "the author's name is not on screen");

  step("the diagnostics say nothing failed for good");
  const d = await late.rpc("HistoryDiagnostics");
  const line = (d.guilds || []).find((x) => x.guild === g.id);
  assert.ok(line?.archive && line?.policy && !line?.pending, `Late's history line: ${JSON.stringify(line)}`);
}, { timeout: 30 * 60000 });
