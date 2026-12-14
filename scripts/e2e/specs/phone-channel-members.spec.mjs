// On a phone, the Members button in a conversation opens THAT channel's
// people: everyone in the guild for an open channel, and only who may read it
// for a restricted one. It is not the guild-wide Members settings sheet,
// which lives under Guild settings.
import { test, sleep } from "../harness.mjs";

test("phone: a channel's Members button lists who can read that channel", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir, cora, dan] = await world.peers(4, { names: ["Alice", "Bashir", "Cora", "Dan"] });
  const g = await world.guild({ name: "Pottery", members: [alice, bashir, cora, dan], channels: ["kiln"] });
  const kiln = g.allChannels.find((c) => c.name === "kiln");
  await alice.rpc("SetChannelAccess", g.id, kiln.id, JSON.stringify({ v: { m: "deny", dp: [cora.fingerprint, dan.fingerprint] }, s: { m: "open" } }));
  await waitFor(async () => (await alice.rpc("ChannelMembers", g.id, kiln.id)).length === 2, { message: "the access record never took" });

  const a = await alice.open({ viewport: "phone" });
  const { page } = a;
  const names = async () => {
    const panel = page.locator(".member-panel, [aria-label='Members']").last();
    await panel.waitFor();
    await sleep(400);
    return panel.locator(".member .name, .m-name, [data-member]").allInnerTexts();
  };

  step("an open channel: everyone");
  await a.openChannel("general", "Pottery");
  await a.settled();
  await page.getByRole("button", { name: "Members", exact: true }).click();
  await sleep(600);
  await shot(a, "general members");
  // The channel's own panel (tabs Members/Pins/Media), not the settings
  // sheet with its search box and role filter.
  await page.getByRole("tab", { name: "Members" }).first().waitFor();
  assert.equal(await page.getByRole("searchbox", { name: "Search members" }).count(), 0, "the guild-wide settings sheet opened");
  const open = await page.locator("body").innerText();
  for (const n of ["Alice", "Bashir", "Cora", "Dan"]) assert.match(open, new RegExp(n), `${n} missing from #general`);
  await page.getByRole("button", { name: "Back to the conversation" }).first().click();

  step("a restricted channel: only who can read it");
  await a.openChannel("kiln", "Pottery");
  await a.settled();
  await page.getByRole("button", { name: "Members", exact: true }).click();
  await sleep(600);
  await shot(a, "kiln members");
  await page.getByRole("tab", { name: "Members" }).first().waitFor();
  const txt = await page.locator("aside[aria-label='Inspector'], .inspector").last().innerText();
  assert.match(txt, /Alice/);
  assert.match(txt, /Bashir/);
  assert.doesNotMatch(txt, /Cora|Dan/, "someone who cannot read #kiln is listed");
});
