// A member scrolls into an imported archive while the device that holds its
// pages is away. The feed used to put the backend's raw "no reachable member
// holds that page of the archive" up as a toast over an empty timeline, under
// a "load on Wi-Fi" card on a billed connection. It now says, in place, that it
// is waiting for a member who holds that part, with no card and no toast, and
// fills in by itself when the holder connects. Shots into CHUNK_SHOTS when set;
// with CHUNK_BEFORE=1 the spec only takes the shot, for the build before the fix.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const before = process.env.CHUNK_BEFORE === "1";
const out = process.env.CHUNK_SHOTS;

test("an archive page whose holder is away waits in place and loads when it is back", async ({ world, assert, step, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the archive");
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

  step("Bashir learns the archive exists, then Alice goes away");
  const own = await alice.rpc("ChronicleInfo", g.id);
  const mapped = (own.channels || []).find((c) => c.mapped && c.messages > 0 && c.name === "general");
  assert.ok(mapped, "the import mapped #general onto a channel");
  for (let i = 0; i < 120; i++) {
    const info = await bashir.rpc("ChronicleInfo", g.id);
    if (info?.id === own.id && (info.channels || []).some((c) => c.mapped === mapped.mapped)) break;
    assert.ok(i < 119, "Bashir never learned the archive");
    await new Promise((r) => setTimeout(r, 500));
  }
  await alice.stop();
  // Billed data, as on the phone this was found on.
  await bashir.rpc("SetMetered", true);

  step("Bashir scrolls into the archive on a phone");
  const b = await bashir.open({ viewport: "phone", colorScheme: "dark" });
  await b.openChannel("general", "Benzene");
  const waiting = b.page.locator('[data-testid="archive-waiting"]');
  if (before) {
    const loadAnyway = b.page.getByRole("button", { name: "Load anyway" });
    await loadAnyway.waitFor({ timeout: 30000 });
    await loadAnyway.click();
    await b.page.getByText(/no reachable member holds that page/).first().waitFor({ timeout: 30000 });
  } else {
    await waiting.waitFor({ timeout: 30000 });
    assert.equal(await b.page.getByRole("button", { name: "Load anyway" }).count(), 0, "no Wi-Fi card in the timeline");
    assert.equal(await b.page.getByText(/no reachable member/).count(), 0, "no raw error on screen");
  }
  await b.page.waitForTimeout(400);
  if (out) {
    fs.mkdirSync(out, { recursive: true });
    await b.page.screenshot({ path: path.join(out, `chunkmiss-${before ? "before" : "after"}.png`) });
  } else await shot(b, "waiting for the holder");
  if (before) return;

  step("Alice comes back; the page loads without Bashir touching anything");
  await alice.start();
  await alice.unlock();
  await b.page.getByText("Welcome to the general channel").first().waitFor({ timeout: 90000 });
  assert.equal(await waiting.count(), 0, "the waiting line is gone once the page is in");
  await b.page.waitForTimeout(400);
  if (out) await b.page.screenshot({ path: path.join(out, "chunkmiss-after-loaded.png") });
});
