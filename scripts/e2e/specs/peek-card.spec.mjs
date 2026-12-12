// The peek as a person meets it: Alice shares her screen in Lounge; Carol,
// outside the call, rests the pointer on the room, sees its card go live,
// grows it into the viewer and closes it. The room sees her eye the whole
// time, she never touches a microphone, and a locked room's card offers a
// knock and nothing to watch.
import { test } from "../harness.mjs";
import { withPeek, joinRoom, room, pcReport, trips } from "../peekkit.mjs";

const SHOTS = process.env.PEEK_SHOTS || "";

async function hover(app, name) {
  const r = room(app, name);
  const box = await r.boundingBox();
  // Come to rest on the row: a few slow steps, then still.
  await app.page.mouse.move(box.x + 20, box.y + box.height / 2 - 6);
  await app.page.mouse.move(box.x + 40, box.y + box.height / 2, { steps: 6 });
}

test("hover a live room, watch it, close it; locked rooms only knock", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice, carol] = await world.peers(2, { names: ["Alice", "Carol"] });
  await world.guild({ name: "Studio", members: [alice, carol], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const c = await carol.open({ viewport: "laptop", watchMedia: true });
  await withPeek(a);
  await withPeek(c);

  step("Alice shares her screen in Lounge");
  await joinRoom(a, "Studio", "Lounge");
  await a.page.getByRole("button", { name: "Share screen" }).first().click();
  await sleep(4500);

  step("Carol sees the room is live, with no click");
  await c.openGuild("Studio");
  const live = c.page.locator(".channel", { hasText: "Lounge" }).locator(".ch-peek-live");
  await live.waitFor({ timeout: 20000 });

  step("resting on the row opens the card, and it goes live");
  await hover(c, "Lounge");
  const card = c.page.getByRole("dialog", { name: "Preview of Lounge" });
  await card.waitFor({ timeout: 3000 });
  await waitFor(() => c.page.evaluate(() => window.__concordPeek.state()?.state === "live"), { timeout: 20000, message: "the card's peek to go live" });
  await card.locator(".pic.live").waitFor({ timeout: 10000 });
  await card.getByText("They can see you're watching", { exact: true }).waitFor();
  await card.getByRole("button", { name: /Join · mic on/ }).waitFor();
  if (SHOTS) await c.screenshot(`${SHOTS}/card.png`);

  step("Alice's sidebar shows Carol's eye");
  await a.page.locator(".vc-eyes", { hasText: "Carol is watching" }).waitFor({ timeout: 8000 });
  if (SHOTS) await a.screenshot(`${SHOTS}/sharer.png`);

  step("Watch grows the card into the viewer, on the same connection");
  const pcs = (await pcReport(c)).filter((p) => p.state !== "closed").length;
  await card.getByRole("button", { name: "Watch" }).click();
  const viewer = c.page.getByRole("dialog", { name: "Watching Lounge" });
  await viewer.waitFor({ timeout: 5000 });
  await viewer.getByText("You're watching. No sound, and they can't hear you.").waitFor({ timeout: 10000 });
  await c.page.mouse.move(5, 5);
  await sleep(1500);
  assert.ok(await viewer.isVisible(), "the viewer closed when the pointer left the list");
  assert.equal((await pcReport(c)).filter((p) => p.state !== "closed").length, pcs, "Watch made a new connection");
  if (SHOTS) await c.screenshot(`${SHOTS}/viewer.png`);
  const rep = await pcReport(c);
  assert.ok(rep.every((p) => p.audioSenders === 0 && p.audioReceivers === 0), "the watcher's connection carries audio");
  assert.equal(await c.page.evaluate(() => window.__gum), 0, "Carol's page asked for a microphone");
  assert.equal(await trips(c), 0);

  step("Escape closes it, and the eye goes");
  await viewer.focus();
  await c.page.keyboard.press("Escape");
  await viewer.waitFor({ state: "detached", timeout: 3000 });
  await a.page.locator(".vc-eyes").waitFor({ state: "detached", timeout: 10000 });

  step("Alice locks: the card offers a knock and nothing to watch");
  await a.page.getByRole("button", { name: /^Return/ }).first().click().catch(() => {});
  await a.page.getByRole("button", { name: "Lock call" }).first().click();
  await live.waitFor({ state: "detached", timeout: 10000 });
  await c.page.mouse.move(5, 5);
  await sleep(500);
  await hover(c, "Lounge");
  await card.waitFor({ timeout: 3000 });
  await card.getByRole("button", { name: /Knock/ }).waitFor();
  assert.equal(await card.getByRole("button", { name: "Watch" }).count(), 0, "a locked room's card offers Watch");
  if (SHOTS) await c.screenshot(`${SHOTS}/locked.png`);
  await sleep(1500);
  assert.ok(!(await pcReport(c)).some((p) => p.state !== "closed"), "a peek opened on a locked room");
});
