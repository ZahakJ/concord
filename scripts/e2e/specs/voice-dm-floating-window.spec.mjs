// A DM call put away on a desktop keeps a floating call window, as a guild
// call does: the DM is the call's own conversation, and before this the
// window stayed hidden there, so minimizing left nothing on screen but the
// sidebar's line. Leaving the full call view is one obvious control, labelled
// Minimize, and Escape does the same.
import { test } from "../harness.mjs";

const dock = (app) => app.page.locator(".dock");
const stage = (app) => app.page.locator(".voice-panel");
const minimize = (app) => app.page.locator(".stage-head").getByRole("button", { name: "Minimize the call" });

test("a DM call put away keeps its floating window, and Minimize and Escape leave the full view", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "T", members: [alice, bashir] });
  await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "desktop", watchMedia: true });
  const b = await bashir.open({ viewport: "desktop", watchMedia: true });

  step("Alice calls Bashir from the DM, Bashir answers");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  const ring = b.page.locator(".ring-card:not(.invite)");
  await ring.waitFor({ timeout: 45000 });
  await ring.getByRole("button", { name: "Answer" }).click();
  await a.waitForMedia("audio");

  step("the full call view, with Minimize in plain sight");
  if (!(await stage(a).isVisible())) await a.page.getByRole("button", { name: /Open the call|Return to the call/ }).first().click();
  await stage(a).waitFor({ timeout: 15000 });
  const min = minimize(a);
  await min.waitFor({ timeout: 5000 });
  assert.match(await min.innerText(), /Minimize/, "the control says what it does");
  const mb = await min.boundingBox();
  assert.ok(mb.width >= 60 && mb.height >= 28, `the control is a real target: ${JSON.stringify(mb)}`);
  await shot(a, "dm stage");

  step("Minimize: the DM's chat, and the floating window over it");
  await min.click();
  await waitFor(async () => !(await stage(a).isVisible()), { timeout: 5000, message: "the full view to close" });
  await waitFor(async () => await dock(a).isVisible(), { timeout: 5000, message: "the floating window in the DM" });
  assert.equal(await a.page.locator(".voice-bar").count(), 0, "the sidebar bar is folded to its line");
  await shot(a, "dm minimized");

  step("Return, then Escape: the same way out");
  await dock(a).getByRole("button", { name: "Return to call" }).click();
  await stage(a).waitFor({ timeout: 5000 });
  await waitFor(async () => !(await dock(a).isVisible()), { timeout: 5000, message: "no window over the full view" });
  await a.page.keyboard.press("Escape");
  await waitFor(async () => !(await stage(a).isVisible()), { timeout: 5000, message: "Escape to close the full view" });
  await waitFor(async () => await dock(a).isVisible(), { timeout: 5000, message: "the floating window after Escape" });
});
