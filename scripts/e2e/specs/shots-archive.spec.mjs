// Before/after shots of archiving guilds and chats: the rail with Archived, the
// Archived view, the guild menu, guild settings, and on a phone the strip, the
// switcher's Archived section, the long-press sheet and the DM list. Desktop
// and phone, light and dark. SHOTS_OUT copies them out; SHOTS_TAG=before runs
// the same scene on a build without guild archive. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: archive guilds and chats", async ({ world, shot }) => {
  const [alice, bashir, chen] = await world.peers(3, { names: ["Amina", "Bashir", "Chen"] });
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };

  const axioms = await world.guild({ name: "Axioms", members: [alice, bashir, chen] });
  const raid = await world.guild({ name: "Old Raid Night", members: [alice, bashir] });
  const lab = await world.guild({ name: "Lab Notes", members: [alice] });
  const choir = await world.guild({ name: "Choir", members: [alice, chen] });
  const study = await world.guild({ name: "Study Hall", members: [alice] });
  await world.dm(alice, bashir);
  const dmChen = await world.dm(alice, chen);
  await bashir.send(axioms.allChannels[0].id, "The proof is two lines once you have the supremum.");
  await bashir.send(raid.allChannels[0].id, "anyone up for tonight?");
  await chen.send(dmChen.channelId, "see you Thursday");

  const layout = (navModel) =>
    alice.rpc(
      "WritePageValues",
      {
        "concord.rail": JSON.stringify([
          { t: "g", id: axioms.id },
          { t: "g", id: lab.id },
          { t: "f", id: "fld_later", name: "Later", color: "var(--accent)", open: true, ids: [raid.id, choir.id] },
          { t: "g", id: study.id },
        ]),
      },
      [],
    ).then(() => alice.patchPrefs({ navModel }));

  // The archived state the after shots show: one guild, one chat.
  if (tag === "after") {
    await alice.rpc("SetGuildArchived", raid.id, true);
    await alice.rpc("SetChatArchived", dmChen.channelId, true);
  }

  for (const theme of ["light", "dark"]) {
    // ---- desktop: the classic rail ----
    await layout("rail");
    let a = await alice.open({ viewport: { width: 1440, height: 900 }, colorScheme: theme });
    await a.prefs({ theme });
    await a.reload();
    await a.openChannel("general", "Axioms");
    await a.waitForMessage("supremum");
    await sleep(700);
    await save(a, `rail-${tag}-desktop-${theme}`);

    const rail = a.page.locator('nav.rail[aria-label="Guilds"]');
    if (tag === "after") {
      // A click while the page is still settling can be lost: press until open.
      for (let i = 0; i < 5 && !(await rail.locator(".arch-body").count()); i++) {
        await rail.getByRole("button", { name: "Archived guilds" }).click();
        await sleep(400);
      }
      await save(a, `archived-view-${tag}-desktop-${theme}`);
      await rail.locator('.arch-body button.pill[aria-label="Old Raid Night"]').click({ button: "right" });
    } else {
      await rail.locator('button.pill[aria-label="Old Raid Night"]').click({ button: "right" });
    }
    await sleep(400);
    await save(a, `guild-menu-${tag}-desktop-${theme}`);
    await a.page.keyboard.press("Escape");

    await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
    await sleep(500);
    await save(a, `dm-list-${tag}-desktop-${theme}`);
    const archivedRow = a.page.locator(".dm-item").filter({ has: a.page.locator(".dm-name", { hasText: /^Archived$/ }) });
    if (await archivedRow.count()) {
      await archivedRow.first().click();
      await sleep(400);
      await save(a, `dm-archived-${tag}-desktop-${theme}`);
    }

    await a.openChannel("general", "Axioms");
    // Guild settings: the hub's header.
    await rail.locator('button.pill[aria-label="Axioms"]').click({ button: "right" });
    await a.page.getByRole("menuitem", { name: "Guild settings", exact: true }).click();
    await sleep(700);
    await save(a, `guild-settings-${tag}-desktop-${theme}`);
    await a.close();

    // ---- phone: the strip, the switcher, the long-press sheet, the DM list ----
    await layout("sidebar");
    a = await alice.open({ viewport: "phone", colorScheme: theme });
    await a.prefs({ theme });
    await a.reload();
    await a.openChannel("general", "Axioms");
    await a.back();
    await sleep(900);
    await save(a, `strip-${tag}-phone-${theme}`);

    const strip = a.page.locator('nav.strip[aria-label="Guilds"]');
    if (tag === "after") {
      await strip.getByRole("button", { name: "Archived guilds" }).click();
    } else {
      await a.longPress(a.page.locator(".tabbar .tab").first());
    }
    await sleep(700);
    await save(a, `switcher-${tag}-phone-${theme}`);
    const row = a.page.locator(".gsw-row").filter({ hasText: "Old Raid Night" }).first();
    await a.longPress(row);
    await sleep(500);
    await save(a, `guild-sheet-${tag}-phone-${theme}`);
    await a.page.keyboard.press("Escape");
    await a.page.keyboard.press("Escape");
    await sleep(300);

    await a.page.locator(".tabbar").getByRole("button", { name: /Messages/ }).click();
    await sleep(800);
    await save(a, `dm-list-${tag}-phone-${theme}`);
    await a.close();
  }
});
