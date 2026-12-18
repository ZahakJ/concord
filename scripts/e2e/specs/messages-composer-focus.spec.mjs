// On a desktop, switching channels puts the caret in the composer. Reading the
// guild list again is not a switch: a channel made by someone else used to
// take the caret back into the composer from wherever the person had put it
// (the composer's focus effect read the channel object, which every refresh
// replaces), and a Ctrl+B meant for the sidebar became Bold.
import { test } from "../harness.mjs";

test("desktop: a channel switch focuses the composer, a guild refresh does not", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Studio", members: [alice, bashir], channels: ["random"] });
  const a = await alice.open({ viewport: "desktop" });
  const { page } = a;
  const inComposer = () => page.evaluate(() => !!document.activeElement?.matches("textarea.draft"));

  step("a switch puts the caret in the composer");
  await a.openChannel("general", "Studio");
  await a.openChannel("random", "Studio");
  await waitFor(inComposer, { message: "the composer to take the caret on a switch" });

  step("the caret put elsewhere stays there while the guild list is read again");
  await page.evaluate(() => document.activeElement?.blur());
  await alice.rpc("CreateChannel", g.id, "later", "", "");
  await page.locator(".channel", { hasText: "later" }).first().waitFor();
  // Two frames and some: the effect focuses on the frame after it runs.
  await page.waitForTimeout(300);
  assert.equal(await inComposer(), false, "a refreshed guild list took the caret into the composer");

  step("and a switch still does");
  await a.openChannel("general", "Studio");
  await waitFor(inComposer, { message: "the composer to take the caret on the next switch" });
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
