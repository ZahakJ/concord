// The settings inventory: a screenshot of every settings page, panel, sheet,
// modal and search surface, on a Pixel-width phone and a 1440 desktop, light
// and dark. It asserts nothing but that each surface opens; misses are
// logged. Shots land in the run's artifacts; INVENTORY_OUT copies them out.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

const USER = ["Account", "Your profile", "Appearance", "Notifications & sounds", "Voice & video", "Privacy & safety", "Bookings", "Connection", "Your devices"];
const GUILD = ["Overview", "Channels", "Members", "Roles", "Banned members", "Invite people", "Who can come in", "Moderation log", "Guild emoji", "Events & calendar", "Insights", "Discord history", "Migration", "Message history", "Export history", "Ownership & heir"];
const slug = (s) => s.toLowerCase().replace(/&/g, "and").replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");

test("settings inventory", async ({ world, step, log }) => {
  const [alice, bashir, cora] = await world.peers(3, { names: ["Alice", "Bashir", "Cora"] });
  const g = await world.guild({ name: "Pottery", members: [alice, bashir, cora], channels: ["kiln", "glaze"] });
  const crew = await alice.rpc("UpsertRole", g.id, "", "Kiln crew", "#e0803a", 0, 1);
  await alice.rpc("AssignRole", g.id, bashir.fingerprint, crew, true);
  const general = g.allChannels.find((c) => c.name === "general");
  await bashir.send(general.id, "Kiln is warm, first batch at ten.");
  const out = process.env.INVENTORY_OUT || "";
  const missed = [];
  for (const theme of ["light", "dark"]) {
    for (const vp of ["phone", "desktop"]) {
      const a = await alice.open({ viewport: vp === "phone" ? "phone" : { width: 1440, height: 900 }, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      const { page } = a;
      const snap = async (group, name) => {
        await sleep(600);
        const f = `${group}--${slug(name)}--${vp}-${theme}.png`;
        if (out) {
          fs.mkdirSync(out, { recursive: true });
          await page.screenshot({ path: path.join(out, f) });
          // RTL is a gate on every slice: one mirrored frame per phone surface.
          if (vp === "phone" && theme === "light") {
            await page.evaluate(() => (document.documentElement.dir = "rtl"));
            await sleep(200);
            await page.screenshot({ path: path.join(out, `${group}--${slug(name)}--phone-rtl.png`) });
            await page.evaluate(() => (document.documentElement.dir = ""));
          }
        }
      };
      const tryIt = async (group, name, fn) => {
        try {
          await fn();
          await snap(group, name);
        } catch (e) {
          missed.push(`${group}/${name} ${vp} ${theme}: ${String(e.message).split("\n")[0]}`);
        }
        await page.keyboard.press("Escape").catch(() => {});
        await a.closeModals().catch(() => {});
      };
      step(`${vp} ${theme}`);
      await tryIt("app", "Settings overview", () => a.openSettings());
      for (const t of USER) await tryIt("app", t, () => a.openSettings(t));
      const toGuild = async () => {
        await a.phoneHome();
        if ((vp === "phone")) await a.openGuild("Pottery");
        else await a.openChannel("general", "Pottery");
      };
      const hub = async () => {
        await toGuild();
        await page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
        await a.dialog().waitFor();
      };
      await tryIt("guild", "Settings hub", hub);
      for (const t of GUILD)
        await tryIt("guild", t, async () => {
          await hub();
          await a.dialog().getByRole("button", { name: new RegExp("^" + t.replace(/[&]/g, ".")) }).first().click({ timeout: 5000 });
        });
      await tryIt("guild", "Channel settings", async () => {
        await hub();
        await a.dialog().getByRole("button", { name: /^Channels/ }).first().click();
        await a.dialog().getByRole("button", { name: "Edit #general" }).click();
      });
      await tryIt("guild", "Role editor", async () => {
        await hub();
        await a.dialog().getByRole("button", { name: /^Roles/ }).first().click();
        await a.dialog().getByText("Kiln crew").first().click();
      });
      await tryIt("panel", "Channel members", async () => {
        await a.openChannel("general", "Pottery");
        if ((vp === "phone")) await page.getByRole("button", { name: "Members", exact: true }).click();
        else if (!(await page.locator('aside[aria-label="Inspector"]').count())) await page.getByRole("button", { name: "Members, pins and files" }).click();
        await page.getByRole("tab", { name: "Members" }).first().waitFor();
      });
      await tryIt("panel", "Pins", async () => {
        await page.getByRole("tab", { name: "Pins" }).first().click();
      });
      await tryIt("search", "Message search", async () => {
        await a.openChannel("general", "Pottery");
        await page.getByRole("button", { name: /^Search/ }).first().click();
        await sleep(300);
      });
      await tryIt("search", "Jump to", async () => {
        await a.phoneHome();
        await page.getByRole("button", { name: /^Jump to/ }).first().click();
      });
      await tryIt("modal", "Create a guild", () => a.switcherAction("Create a guild"));
      await tryIt("modal", "Join a guild", () => a.switcherAction("Join with an invite code"));
      await tryIt("modal", "Profile card", async () => {
        await a.openChannel("general", "Pottery");
        await page.locator(".msg").filter({ hasText: "Kiln is warm" }).locator(".author, .name, [data-author]").first().click();
      });
      await a.close();
    }
  }
  log(`missed ${missed.length}:\n  ${missed.join("\n  ")}`);
}, { timeout: 40 * 60 * 1000 });
