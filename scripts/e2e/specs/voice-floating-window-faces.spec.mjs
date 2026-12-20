// The floating call window names the people in the call with another chat
// open, one they are not members of. It used to read their face from the open
// guild's roster only, so twenty minutes into a call it showed the person you
// were talking to as two letters of their fingerprint and no picture.
import { test } from "../harness.mjs";

test("the floating call window names the people in a call with another chat open", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir, chen] = await world.peers(3, { names: ["Alice", "Bashir", "Chen"] });
  await world.guild({ name: "Studio", members: [alice, bashir] });
  await world.guild({ name: "Annex", members: [alice, chen] });
  await world.dm(alice, bashir);
  await world.dm(alice, chen);
  const a = await alice.open({ viewport: "desktop", watchMedia: true });
  const b = await bashir.open({ viewport: "desktop", watchMedia: true });

  step("Alice and Bashir in a DM call");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  const ring = b.page.locator(".ring-card:not(.invite)");
  await ring.waitFor({ timeout: 45000 });
  await ring.getByRole("button", { name: "Answer" }).click();
  await a.waitForMedia("audio");

  step("Alice opens her DM with Chen: the window still says Bashir");
  await a.openDM("Chen");
  const dock = a.page.locator(".dock");
  await waitFor(async () => await dock.isVisible(), { timeout: 15000, message: "the floating window" });
  let titles = [];
  await waitFor(
    async () => {
      titles = await dock.locator(".face").evaluateAll((els) => els.map((e) => e.getAttribute("title")));
      return titles.includes("Bashir");
    },
    { timeout: 10000, message: `Bashir by name in the window (faces: ${JSON.stringify(titles)})` },
  ).catch((err) => {
    throw new Error(`${err.message}; faces were ${JSON.stringify(titles)}`);
  });
  assert.ok(!titles.some((t) => /^[A-Z0-9]{4} /.test(t || "")), `no fingerprint in place of a name: ${JSON.stringify(titles)}`);
});
