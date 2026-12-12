// One bot badge, the same everywhere a bot's name is drawn: a message's
// header, the member list, the profile card, the @-mention picker and the
// channel access dialog. A small pill (a robot's head and "Bot") that sits on
// the name's line without wrapping or towering over it, in both themes.
import { test } from "../harness.mjs";

// The badge inside `scope`, measured against the name beside it.
function badgeFit(scope) {
  const b = scope.querySelector(".bot-badge");
  if (!b) return null;
  const r = b.getBoundingClientRect();
  const cs = getComputedStyle(b);
  // The text it sits beside: the nearest preceding sibling with text.
  let n = b.previousElementSibling;
  while (n && !n.textContent.trim()) n = n.previousElementSibling;
  const nr = (n || b.parentElement).getBoundingClientRect();
  return {
    w: r.width,
    h: r.height,
    dy: Math.abs(r.top + r.height / 2 - (nr.top + nr.height / 2)),
    sameLine: r.top < nr.bottom && r.bottom > nr.top,
    text: b.textContent.trim(),
    bg: cs.backgroundColor,
    ink: cs.color,
    radius: cs.borderRadius,
    font: cs.fontSize,
  };
}

test("the bot badge is one pill in every place a bot is named", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, robo] = await world.peers(2, { names: ["Alice", "Robo"] });
  const g = await world.guild({ name: "Workshop", members: [alice, robo] });
  const general = g.allChannels.find((c) => c.name === "general");
  await alice.rpc("MarkBot", g.id, robo.fingerprint, true);
  await waitFor(async () => (await alice.rpc("Members", g.id)).find((m) => m.fingerprint === robo.fingerprint)?.bot === true, {
    message: "Robo marked",
  });
  await robo.send(general.id, "build 412 is green");

  for (const theme of ["dark", "light"]) {
    step(theme);
    const a = await alice.open({ viewport: "desktop", colorScheme: theme });
    const { page } = a;
    await page.evaluate((t) => {
      const p = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
      p.theme = t;
      p.memberPanel = true;
      localStorage.setItem("concord.prefs", JSON.stringify(p));
    }, theme);
    await a.reload();
    await a.openChannel("general", "Workshop");
    await a.waitForMessage("build 412 is green");
    const fits = {};

    step(`${theme}: the message header`);
    fits.header = await a.messageRow("build 412 is green").evaluate(badgeFit);

    step(`${theme}: the member list`);
    const row = page.locator(".member-name", { hasText: "Robo" }).first();
    await row.waitFor();
    fits.members = await row.evaluate(badgeFit);
    await shot(a, `${theme} header and member list`);

    step(`${theme}: the profile card`);
    await a.messageRow("build 412 is green").locator("button.sender").click();
    const card = page.locator(".name-row").first();
    await card.waitFor();
    fits.profile = await card.evaluate(badgeFit);
    await page.waitForTimeout(300); // the card's entrance
    await shot(a, `${theme} profile card`);
    await page.keyboard.press("Escape");

    step(`${theme}: the @-mention picker`);
    await a.composer().click();
    await a.composer().fill("@Ro");
    const item = page.locator(".suggest-item", { hasText: "Robo" }).first();
    await item.waitFor();
    fits.mention = await item.evaluate(badgeFit);
    await page.waitForTimeout(300);
    await shot(a, `${theme} mention picker`);
    await a.composer().fill("");

    step(`${theme}: the channel access dialog`);
    await page.locator(".channel").filter({ hasText: /general/ }).first().click({ button: "right" });
    await page.locator(".cm[role=menu]").getByText("Who can see this…", { exact: true }).click();
    const dlg = a.dialog();
    await dlg.waitFor({ state: "visible" });
    await dlg.getByRole("radiogroup", { name: "Who can read" }).getByRole("radio", { name: "Everyone except…" }).click();
    await dlg.getByRole("searchbox", { name: "Search members to add" }).first().fill("Ro");
    const pick = dlg.locator(".pick", { hasText: "Robo" }).first();
    await pick.waitFor();
    fits.access = await pick.evaluate(badgeFit);
    await shot(a, `${theme} access dialog`);
    await page.keyboard.press("Escape");

    step(`${theme}: one badge, everywhere: ${JSON.stringify(fits)}`);
    const first = fits.header;
    for (const [where, f] of Object.entries(fits)) {
      assert.ok(f, `${theme}: no bot badge in the ${where}`);
      assert.equal(f.text, "Bot", `${theme}: the ${where} badge says "${f.text}"`);
      assert.ok(f.h >= 14 && f.h <= 18 && f.w <= 48, `${theme}: the ${where} badge is ${f.w}x${f.h}`);
      assert.ok(f.sameLine && f.dy <= 2.5, `${theme}: the ${where} badge sits ${f.dy}px off its name's line`);
      for (const k of ["bg", "ink", "radius", "font"]) assert.equal(f[k], first[k], `${theme}: the ${where} badge's ${k} differs from the header's`);
    }
    await a.close();
  }
});
