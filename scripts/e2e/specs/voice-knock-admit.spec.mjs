// The door still opens. Alice sits in a locked guild voice room; Bashir, a
// member, clicks the room, knocks, and Alice admits him. The call must connect
// both ways: the signal-side door (voice-signal-door.spec.mjs) lets in exactly
// the peers the presence handler admitted, and an admitted knocker is one.
import { test } from "../harness.mjs";

const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const connected = (app) =>
  app.page.evaluate(() => (window.__pcs || []).filter((pc) => pc.connectionState === "connected").length);

test("a knocker admitted into a locked room connects both ways", async ({ world, assert, step, waitFor }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Alice joins Lounge and locks it");
  await a.openGuild("Studio");
  await room(a, "Lounge").click();
  await bar(a).waitFor({ timeout: 45000 });
  if (!(await a.page.getByRole("button", { name: "Lock call" }).count())) {
    await a.page.getByRole("button", { name: /^Return/ }).first().click();
  }
  await a.page.getByRole("button", { name: "Lock call" }).first().click();
  await a.page.getByRole("button", { name: "Unlock call" }).first().waitFor({ timeout: 10000 });

  step("Bashir clicks Lounge and knocks");
  await b.openGuild("Studio");
  await room(b, "Lounge").click();

  step("Alice sees the knock and admits him");
  const admit = a.page.locator("button.knock-admit").first();
  await admit.waitFor({ timeout: 45000 });
  await admit.click();

  step("Both sides connect");
  await bar(b).waitFor({ timeout: 45000 });
  await waitFor(async () => (await connected(a)) >= 1 && (await connected(b)) >= 1, {
    timeout: 60000,
    message: "a connected peer connection on both pages",
  });
  assert.ok((await connected(a)) >= 1, "Alice has a connected call to Bashir");
  assert.ok((await connected(b)) >= 1, "Bashir has a connected call to Alice");
});
