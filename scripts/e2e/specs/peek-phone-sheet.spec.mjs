// On a phone there is no hover: the LIVE mark is its own button. Tapping it
// opens the room's sheet, which goes live without a microphone; tapping the
// row still joins, as it always did.
import { test } from "../harness.mjs";
import { withPeek, joinRoom, pcReport, trips } from "../peekkit.mjs";

const SHOTS = process.env.PEEK_SHOTS || "";

test("a phone peeks from the LIVE button, in a sheet", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice, carol] = await world.peers(2, { names: ["Alice", "Carol"] });
  await world.guild({ name: "Studio", members: [alice, carol], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const c = await carol.open({ viewport: "phone", watchMedia: true });
  await withPeek(a);
  await withPeek(c);

  step("Alice shares her screen in Lounge");
  await joinRoom(a, "Studio", "Lounge");
  await a.page.getByRole("button", { name: "Share screen" }).first().click();
  await sleep(4500);

  step("Carol taps the LIVE button: a sheet, live, and no microphone");
  // The reload left the phone on #general: back to the channel list.
  await c.settled();
  await c.back();
  const btn = c.page.getByRole("button", { name: "Peek at Lounge" });
  await btn.waitFor({ timeout: 20000 });
  await btn.tap();
  const card = c.page.getByRole("dialog", { name: "Preview of Lounge" });
  await card.waitFor({ timeout: 5000 });
  await waitFor(() => c.page.evaluate(() => window.__concordPeek.state()?.state === "live"), { timeout: 20000, message: "the sheet's peek to go live" });
  await card.locator(".pic.live").waitFor({ timeout: 10000 });
  if (SHOTS) await c.screenshot(`${SHOTS}/phone-sheet.png`);
  assert.equal(await c.page.evaluate(() => window.__gum), 0, "Carol's phone asked for a microphone");
  assert.ok((await pcReport(c)).every((p) => p.audioSenders === 0 && p.audioReceivers === 0), "the sheet's connection carries audio");
  assert.equal(await trips(c), 0);
  await a.page.locator(".vc-eyes", { hasText: "Carol is watching" }).waitFor({ timeout: 8000 });

  step("closing the sheet (a tap above it) ends the peek");
  await c.page.getByRole("button", { name: "Close", exact: true }).first().tap({ position: { x: 20, y: 20 } });
  await card.waitFor({ state: "detached", timeout: 5000 });
  await waitFor(() => c.page.evaluate(() => !window.__concordPeek.state()), { timeout: 5000, message: "the peek to end" });
  await a.page.locator(".vc-eyes").waitFor({ state: "detached", timeout: 10000 });
});
