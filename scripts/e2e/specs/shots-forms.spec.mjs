// Before/after shots of the settings form pages (slice 4): the guild's
// Overview, Channel settings, the role editor and Your profile, on a
// Pixel-width phone and a 1440 desktop, light and dark, plus phone RTL
// frames. SHOTS_OUT copies them out. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: settings form pages", async ({ world, shot }) => {
  const names = ["Alice", "Bashir", "Cora"];
  const peers = await world.peers(3, { names });
  const [alice] = peers;
  const g = await world.guild({ name: "Pottery", members: peers, channels: ["kiln", "glaze"] });
  const crew = await alice.rpc("UpsertRole", g.id, "", "Kiln crew", "#e0803a", 0, 1);
  await alice.rpc("AssignRole", g.id, peers[1].fingerprint, crew, true);
  const out = process.env.SHOTS_OUT || "";
  const missed = [];
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };
  for (const theme of ["light", "dark"])
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      // Each page starts from a fresh load: a drilled page's Escape steps back
      // one level, not out, so unwinding by keys is a guess.
      const shut = async () => {
        await a.reload();
      };
      const hub = async () => {
        await shut();
        await a.phoneHome();
        if (vp === "phone") await a.openGuild("Pottery");
        else await a.openChannel("general", "Pottery");
        await a.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        await a.dialog().waitFor();
      };
      const pages = {
        overview: async () => {
          await hub();
          await a.dialog().getByRole("button", { name: /^Overview/ }).first().click();
          await a.dialog().getByText("Guild name").first().waitFor();
        },
        channel: async () => {
          await hub();
          await a.dialog().getByRole("button", { name: /^Channels/ }).first().click();
          await a.dialog().getByRole("button", { name: "Edit #general" }).click();
          await a.dialog().getByText("Topic").first().waitFor();
        },
        roleeditor: async () => {
          await hub();
          await a.dialog().getByRole("button", { name: /^Roles/ }).first().click({ timeout: 8000 });
          await a.dialog().getByRole("button", { name: "Edit Kiln crew" }).click({ timeout: 8000 });
          await a.dialog().getByText("Permissions").first().waitFor();
        },
        profile: async () => {
          await shut();
          await a.openSettings("Your profile");
        },
      };
      for (const [name, open] of Object.entries(pages)) {
        try {
          await open();
          await sleep(600);
          await save(a, `${name}-${vp}-${theme}`);
          if (vp === "phone" && theme === "light") {
            await a.page.evaluate(() => (document.documentElement.dir = "rtl"));
            await sleep(300);
            await save(a, `${name}-phone-rtl`);
            await a.page.evaluate(() => (document.documentElement.dir = ""));
          }
        } catch (e) {
          missed.push(`${name} ${vp} ${theme}: ${String(e.message).split("\n")[0]}`);
          await save(a, `fail-${name}-${vp}-${theme}`).catch(() => {});
        }
        await a.page.keyboard.press("Escape").catch(() => {});
        await a.closeModals().catch(() => {});
      }
      await a.close();
    }
  if (missed.length) throw new Error("missed:\n" + missed.join("\n"));
}, { timeout: 20 * 60 * 1000 });
