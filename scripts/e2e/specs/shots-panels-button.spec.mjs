// Panels button shots: a text channel holding three panels, its header with
// the panels icon and count, and the grid it opens (side sheet on a 1440
// desktop, sheet on a phone), light and dark. SHOTS_TAG=before takes the
// header on a build without the button. SHOTS_OUT copies them out.
// Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const day = (offset) => (offset ? new Date(Date.now() + offset * 86400000).toISOString().slice(0, 10) : "");
const PANELS = {
  Projects: [
    ["Channel panels", "building", "0.70", 3],
    ["Dashboard channels", "building", "0.70", 2],
    ["Voice rejoin after sleep", "review", "0.70", -1],
    ["Game shelf on phones", "asked", "0.71", 12],
  ],
  "Release 0.70": [
    ["Signed Android builds", "review", "0.70", 1],
    ["Release notes", "asked", "0.70", 4],
    ["Call sounds, second pass", "shipped", "0.70", -3],
  ],
  Incidents: [
    ["Voice drops after 40 min on a flaky link", "building", "", 1],
    ["Push late on a dozing phone", "review", "", 0],
  ],
};

test("panels button: shots", async ({ world, shot, waitFor }) => {
  const tag = process.env.SHOTS_TAG || "after";
  const before = tag === "before";
  const out = process.env.SHOTS_OUT || "";
  const peers = await world.peers(3, { names: ["Maya", "Atlas", "Brook"] });
  const [maya, atlas, brook] = peers;
  const g = await world.guild({ name: "Workshop", members: peers, channels: ["requests"] });
  const ch = g.channels.requests;
  await brook.send(ch, "Is the release list anywhere?");
  const owners = [brook.fingerprint, atlas.fingerprint, "Maya"];
  for (const [title, items] of Object.entries(PANELS)) {
    const pid = await maya.rpc("PanelCreate", ch, title);
    for (const [i, [t, st, rel, eta]] of items.entries()) {
      await maya.rpc("PanelAddItem", ch, pid, JSON.stringify({ t, st, rel, eta: day(eta), o: owners[i % 3], ord: i * 10 }));
    }
  }
  await atlas.send(ch, "Three panels up there now, open them from the header.");
  await waitFor(async () => (await brook.rpc("ChannelPanels", ch)).length === 3, { message: "the panels never landed" });

  const save = async (a, name) => {
    await sleep(500);
    await shot(a, `${tag}-${name}`);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, `${tag}-${name}.png`) });
    }
  };
  for (const theme of ["light", "dark"])
    for (const vp of ["desktop", "phone"]) {
      const id = `${vp}-${theme}`;
      const a = await maya.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      await a.phoneHome();
      await a.openChannel("requests", "Workshop");
      await sleep(900);
      await save(a, `button-header-${id}`);
      if (!before) {
        await a.page.getByRole("button", { name: /panels in this channel$/ }).click();
        await a.page.getByRole("dialog", { name: "Panels in #requests" }).waitFor();
        await save(a, `button-open-${id}`);
      }
      await a.close();
    }
}, { timeout: 15 * 60 * 1000 });
