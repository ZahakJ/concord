// Every face opens its person's profile, not only the ones in the chat feed.
// The owner clicked avatars in the DM list, in a voice channel's member list
// and in a call, and nothing happened. Each surface here: a click (or a tap)
// opens the card, Enter does the same from the keyboard, a mouse resting on
// the face opens it after the @mention's intent delay, and the rest of a DM
// row still opens the conversation.
import { test, sleep, waitFor } from "../harness.mjs";
import { answer, expectBar, hangUp, joinRoom, open, startDMCall, teardown } from "../callkit.mjs";

const card = (app, name) => app.page.locator(`[role="dialog"][aria-label="${name} profile"]`);

async function expectCard(app, name, why) {
  await card(app, name).waitFor({ state: "visible", timeout: 8000 }).catch(() => {
    throw new Error(`${why}: ${name}'s profile did not open`);
  });
  await app.page.keyboard.press("Escape");
  await card(app, name).waitFor({ state: "detached", timeout: 5000 }).catch(() => {});
  await sleep(150);
}

test("the DM list, the DM header, a voice channel and a call: every face opens the profile", async ({ world, assert, step, shot }) => {
  const peers = await world.peers(2);
  const [alice, bashir] = peers;
  await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const dm = await world.dm(alice, bashir);
  await bashir.send(dm.channelId, "hello from Bashir");
  const a = await open(alice);
  const b = await open(bashir);
  const { page } = a;

  step("DM list: the face opens the profile; the rest of the row opens the DM");
  await page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: /^Messages/ }).click();
  const row = page.locator(".dm-item").filter({ has: page.locator(".dm-name", { hasText: "Bashir" }) }).first();
  const face = row.locator('[data-profile][role="button"]');
  await face.click();
  await expectCard(a, "Bashir", "a click on the DM row's face");
  assert.doesNotMatch(await page.locator(".chat-head").first().innerText(), /Bashir/, "the face's click did not also open the DM");

  step("Keyboard: the face is focusable and Enter opens the profile");
  await face.focus();
  await page.keyboard.press("Enter");
  await expectCard(a, "Bashir", "Enter on the DM row's face");

  step("Hover: resting the mouse on the face opens the card after a delay");
  await page.mouse.move(600, 400); // off the face first: the click left the pointer on it
  await face.hover();
  await card(a, "Bashir").waitFor({ state: "visible", timeout: 3000 });
  await page.mouse.move(5, 5);
  await card(a, "Bashir").waitFor({ state: "detached", timeout: 3000 });

  step("The rest of the row opens the conversation");
  await row.locator(".dm-name").click();
  await a.waitForMessage("hello from Bashir");

  step("DM header: the name opens the profile");
  await page.locator(".chat-head [data-profile]").first().click();
  await expectCard(a, "Bashir", "the DM header's name");

  step("A call: the tile's face and the call bar's faces open the profile");
  await startDMCall(a, "Bashir");
  await answer(b);
  await expectBar(a, /Voice connected/);
  const barFace = page.locator(`.vb-faces [data-profile="${bashir.fingerprint}"]`).first();
  await barFace.waitFor({ timeout: 20000 });
  await barFace.click();
  await expectCard(a, "Bashir", "the call bar's face");
  // The bar's name opens the call itself; there, the tile's face.
  await page.locator(".voice-bar button, .voice-line button").filter({ hasText: "Bashir" }).first().click();
  const tileFace = page.locator(`.voice-panel [data-profile="${bashir.fingerprint}"]`).first();
  await tileFace.waitFor({ timeout: 20000 });
  await tileFace.click();
  await expectCard(a, "Bashir", "the call tile's face");
  await shot(a, "call");
  await page.keyboard.press("Escape");
  await hangUp(a);
  if (await b.page.locator(".voice-bar, .voice-line").count()) await hangUp(b);

  step("A voice channel: a member's face in the channel list opens the profile");
  await joinRoom(b, "Studio", "Lounge");
  await a.openGuild("Studio");
  const vcFace = page.locator(`.vc-member [data-profile="${bashir.fingerprint}"]`).first();
  await vcFace.waitFor({ timeout: 30000 });
  await vcFace.click();
  await expectCard(a, "Bashir", "a voice channel member's face");
  assert.equal(await a.page.locator(".voice-bar, .voice-line").count(), 0, "clicking the face did not join the channel");
  await hangUp(b);
});

test("phone: the person you are calling, on the call screen, opens their profile", async ({ world, step }) => {
  const peers = await world.peers(2);
  const [alice, bashir] = peers;
  await world.guild({ name: "Studio", members: peers });
  await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "phone", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Alice calls Bashir from her phone; his face on the call screen opens his profile");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: /^(Start a call|Call)/ }).first().click();
  const hero = a.page.locator(`.call-hero [data-profile="${bashir.fingerprint}"]`);
  await hero.waitFor({ timeout: 20000 });
  await hero.click();
  await card(a, "Bashir").waitFor({ state: "visible", timeout: 8000 });
  await a.page.keyboard.press("Escape");
  await teardown([a, b], peers);
});
