// An imported forum's posts render at once from the archive on the device
// that holds it: opener, author and time on every card, never "Syncing this
// post…" (which once stayed for good on every imported post). Shots on a
// phone and a desktop, light and dark, into FORUM_SHOTS when set; with
// FORUM_BEFORE=1 the spec only takes the shots, for the build before the fix.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const before = process.env.FORUM_BEFORE === "1";
const label = before ? "before" : "after";

test("an imported forum's posts render from the archive", async ({ world, assert, step, shot }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Benzene", members: [alice] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("import the server");
  let app = await alice.open({ viewport: "desktop" });
  await app.openChannel(g.allChannels[0].name || "general", "Benzene");
  await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).click();
  // Import is the history page's own action (guild settings › Imported history).
  await app.dialog().getByText("Imported history", { exact: true }).first().click();
  await app.dialog().getByRole("button", { name: "Import a chat archive" }).click();
  await app.dialog().getByRole("button", { name: "Enter a path" }).click();
  await app.page.locator("#chron-dir").fill(dir);
  await app.page.getByRole("button", { name: "Read", exact: true }).click();
  await app.page.locator('[data-testid="clone-plan"]').waitFor({ timeout: 30000 });
  await app.page.getByRole("button", { name: "Choose what to keep" }).click();
  await app.page.getByRole("button", { name: /^Import/ }).last().click();
  await app.page.getByText(/messages? imported/).first().waitFor({ timeout: 60000 });
  await app.closeModals();
  await app.close();

  const out = process.env.FORUM_SHOTS;
  if (out) fs.mkdirSync(out, { recursive: true });
  for (const viewport of ["desktop", "phone"]) {
    for (const scheme of ["light", "dark"]) {
      step(`the forum on a ${viewport}, ${scheme}`);
      app = await alice.open({ viewport, colorScheme: scheme });
      // A forum has no composer to wait for: open a channel of the guild,
      // then the forum from the sidebar.
      await app.openChannel("general", "Benzene");
      if (viewport === "phone") await app.back();
      const t0 = Date.now();
      await app.page.getByText("help", { exact: true }).first().click();
      const card = app.page.getByText("Crash on start").first();
      await card.waitFor({ timeout: 30000 });
      if (!before) {
        await app.page.getByText(/It crashes when I open it/).first().waitFor({ timeout: 5000 });
        const firstCard = Date.now() - t0;
        console.log(`  time to the first full card (${viewport}, ${scheme}): ${firstCard} ms`);
        assert.equal(await app.page.getByText("Syncing this post…").count(), 0, "no imported post is pending");
      } else {
        await app.page.waitForTimeout(1500);
      }
      await app.page.waitForTimeout(400);
      if (out) await app.page.screenshot({ path: path.join(out, `forum-imported-${label}-${viewport}-${scheme}.png`) });
      else await shot(app, `forum ${viewport} ${scheme}`);
      await app.close();
    }
  }
});
