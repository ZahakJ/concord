// A reaction pill names itself. Hover it (or reach it with the keyboard) and a
// card says which emoji it is — drawn large, by shortcode and by Unicode's
// name — and who put it there, "You, Bashir and 2 others", where "2 others"
// opens the full list. On a phone, a long-press opens the same list as a
// sheet that leads with the emoji. A guild emoji is named by its own name.
// The picker's preview names what it is pointing at too.
import { test } from "../harness.mjs";

// A 1x1 PNG: the smallest image the guild-emoji whitelist takes.
const PNG =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

test("reaction pills: the emoji's name and who reacted, on hover, keyboard and long-press", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir, chen, dana] = await world.peers(4);
  const g = await world.guild({ name: "Names", members: [alice, bashir, chen, dana] });
  const ch = g.allChannels[0];
  await alice.rpc("AddCustomEmoji", g.id, "tiny_star", PNG);

  const target = await bashir.send(ch.id, "name that emoji");
  for (const peer of [alice, chen, dana]) await peer.waitForMessage(ch.id, "name that emoji");
  const on = async (peer, emoji, n) => {
    await peer.rpc("ToggleReaction", ch.id, target.id, emoji, `${peer.name}-${emoji}`);
    await waitFor(async () => (await alice.messages(ch.id)).find((m) => m.id === target.id)?.reactions?.[emoji]?.length === n, {
      timeout: 20000,
      message: `${peer.name}'s ${emoji} to reach Alice`,
    });
  };
  await on(alice, "👍", 1);
  await on(bashir, "👍", 2);
  await on(chen, "👍", 3);
  await on(dana, "👍", 4);
  await on(bashir, ":tiny_star:", 1);

  const a = await alice.open();
  await a.openChannel(ch.name, "Names");
  await a.waitForMessage("name that emoji");
  await a.settled();
  const p = a.page;

  step("the pill's accessible name says what it is and who");
  // "thumbs up" is Unicode's name, from the lazily loaded table; before it
  // lands the pill says "thumbsup", so wait for the better one.
  const thumbs = p.getByRole("button", { name: "thumbs up, reacted by You, Bashir and 2 others", exact: true });
  await thumbs.waitFor({ timeout: 15000 });
  assert.equal(await thumbs.getAttribute("aria-pressed"), "true", "Alice's own reaction reads as pressed");

  step("hover: the emoji large, its code, and the sentence");
  await thumbs.hover();
  const card = thumbs.locator("xpath=following-sibling::*[contains(@class,'react-who')]");
  await waitFor(async () => (await card.evaluate((el) => getComputedStyle(el).opacity)) === "1", { message: "the card to show on hover" });
  assert.equal((await card.locator(".rw-code").textContent()).trim(), ":thumbsup:");
  assert.equal((await card.locator(".rw-by").textContent()).replace(/\s+/g, " ").trim(), "You, Bashir and 2 others");
  // ":thumbsup:" over "Thumbs up" is the same words twice; the card says it once.
  assert.equal(await card.locator(".rw-label").count(), 0, "no echo of the code");
  await shot(a, "hover-dark");
  await p.evaluate(() => {
    document.documentElement.dataset.theme = "light";
    document.documentElement.dataset.ground = "light";
  });
  await shot(a, "hover-light");
  await p.evaluate(() => {
    document.documentElement.dataset.theme = "dark";
    document.documentElement.dataset.ground = "dark";
  });

  step("\"2 others\" opens everyone, led by the emoji");
  // The card is reachable by the pointer: moving onto it keeps it open.
  await card.getByRole("button", { name: "Everyone who reacted with thumbs up" }).click();
  const menu = p.locator(".cm");
  await menu.waitFor();
  assert.equal((await menu.locator(".cm-hero-code").textContent()).trim(), ":thumbsup:");
  assert.equal((await menu.locator(".cm-hero-count").textContent()).trim(), "4");
  const rows = (await menu.locator("[role=menuitem] .cm-text").allTextContents()).map((t) => t.trim());
  assert.deepEqual(rows, ["Alice (you)", "Bashir", "Chen", "Dana"]);
  await p.waitForTimeout(400); // the menu's rise-in
  await shot(a, "full-list");
  await p.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });

  step("right-click on the pill opens the same list");
  await thumbs.click({ button: "right" });
  await menu.waitFor();
  assert.equal((await menu.locator(".cm-hero-code").textContent()).trim(), ":thumbsup:");
  await p.keyboard.press("Escape");
  await menu.waitFor({ state: "detached" });

  step("a guild emoji is named by its own name");
  const star = p.getByRole("button", { name: "tiny star, reacted by Bashir", exact: true });
  await star.hover();
  const scard = star.locator("xpath=following-sibling::*[contains(@class,'react-who')]");
  await waitFor(async () => (await scard.evaluate((el) => getComputedStyle(el).opacity)) === "1", { message: "the custom emoji's card" });
  assert.equal((await scard.locator(".rw-code").textContent()).trim(), ":tiny_star:");
  assert.equal((await scard.locator(".rw-label").textContent()).trim(), "Custom emoji");
  assert.equal((await scard.locator(".rw-by").textContent()).trim(), "Bashir");

  step("keyboard focus shows the card at once");
  await p.mouse.move(0, 0);
  await waitFor(async () => (await scard.evaluate((el) => getComputedStyle(el).opacity)) === "0", { message: "the card to close" });
  await p.keyboard.press("Shift"); // the last input is the keyboard: focus is :focus-visible
  await thumbs.focus();
  await waitFor(async () => (await card.evaluate((el) => getComputedStyle(el).visibility)) === "visible", { message: "the card on focus" });
  await thumbs.blur();

  step("the picker's preview names the emoji under the pointer");
  await a.messageAction("name that emoji", "Add reaction");
  await p.getByPlaceholder("Search emoji…").fill("joy");
  await p.locator(".picker .grid .cell", { hasText: "😂" }).first().hover();
  await waitFor(async () => (await p.locator(".picker .preview .pname").textContent())?.trim() === ":joy:", { message: "the preview's code" });
  assert.equal((await p.locator(".picker .preview .plabel").textContent()).trim(), "Face with tears of joy");
  await p.keyboard.press("Escape");

  step("phone: long-press opens the list as a sheet, led by the emoji");
  const c = await chen.open({ viewport: "phone" });
  await c.openChannel(ch.name, "Names");
  await c.waitForMessage("name that emoji");
  await c.settled();
  const cthumbs = c.page.getByRole("button", { name: /^thumbs ?up, reacted by You, Alice and 2 others$/ });
  await cthumbs.waitFor({ timeout: 15000 });
  await c.longPress(cthumbs);
  const sheet = c.page.getByRole("dialog", { name: "Reactions" });
  await sheet.waitFor();
  assert.equal((await sheet.locator(".cm-hero-code").textContent()).trim(), ":thumbsup:");
  const srows = (await sheet.locator("[role=menuitem] .cm-text").allTextContents()).map((t) => t.trim());
  assert.deepEqual(srows, ["Chen (you)", "Alice", "Bashir", "Dana"]);
  await shot(c, "phone-sheet");

  assert.deepEqual(a.errors, [], a.errors.join("\n"));
  assert.deepEqual(c.errors, [], c.errors.join("\n"));
});
