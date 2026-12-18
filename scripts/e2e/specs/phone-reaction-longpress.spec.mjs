// A held finger on a reaction pill asks who reacted, whatever is drawn inside
// it. On a pill showing a picture (a guild emoji, an animated Twemoji) the
// phone's own long-press on the <img> answered instead: iOS raised its image
// preview, Android its Save / Copy callout, and the who-reacted sheet never
// came. The pictures now offer no system callout and, on touch, take no hits,
// so the pill owns the press every time. Runs under BROWSER=webkit too.
import { test } from "../harness.mjs";

// A 1x1 PNG: the smallest image the guild-emoji whitelist takes.
const PNG =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

// The finger lands on the middle of the picture, where the system callout
// would have fired. Chromium gets real touches over CDP; WebKit has no CDP,
// so there the same touchstart / touchend pair is dispatched at the point.
async function holdOn(a, img, ms = 650) {
  const b = await img.boundingBox();
  if (!b) throw new Error("holdOn: the picture has no box");
  const at = { x: b.x + b.width / 2, y: b.y + b.height / 2 };
  if (a.page.context().browser().browserType().name() === "chromium") {
    const pill = img.locator("xpath=ancestor::button[1]");
    const pb = await pill.boundingBox();
    return a.longPress(pill, { ms, at: { x: at.x - pb.x, y: at.y - pb.y } });
  }
  await a.page.evaluate(
    async ({ x, y, ms }) => {
      const el = document.elementFromPoint(x, y);
      const t = new Touch({ identifier: 1, target: el, clientX: x, clientY: y });
      el.dispatchEvent(new TouchEvent("touchstart", { touches: [t], targetTouches: [t], changedTouches: [t], bubbles: true, cancelable: true }));
      await new Promise((r) => setTimeout(r, ms));
      el.dispatchEvent(new TouchEvent("touchend", { touches: [], targetTouches: [], changedTouches: [t], bubbles: true, cancelable: true }));
    },
    { ...at, ms },
  );
  await a.page.waitForTimeout(350);
}

test("phone: long-pressing a picture reaction opens who reacted, every time", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Holds", members: [alice, bashir] });
  const ch = g.allChannels[0];
  await alice.rpc("AddCustomEmoji", g.id, "tiny_star", PNG);

  const target = await bashir.send(ch.id, "hold the star :tiny_star:");
  await alice.waitForMessage(ch.id, "hold the star :tiny_star:");
  for (const e of [":tiny_star:", "🔥"]) {
    await bashir.rpc("ToggleReaction", ch.id, target.id, e, `b-${e}`);
    await waitFor(async () => (await alice.messages(ch.id)).find((m) => m.id === target.id)?.reactions?.[e]?.length === 1, {
      timeout: 20000,
      message: `${e} to reach Alice`,
    });
  }

  const a = await alice.open({ viewport: "phone" });
  await a.openChannel(ch.name, "Holds");
  await a.waitForMessage("hold the star");
  await a.settled();
  const p = a.page;
  const star = p.locator(".reaction img.cemoji").first();
  const fire = p.locator(".reaction img.remoji-img").first();
  await star.waitFor({ timeout: 15000 });
  await fire.waitFor({ timeout: 15000 });

  step("no emoji picture in a row offers the system callout");
  const styles = await p.evaluate(() =>
    [...document.querySelectorAll(".reaction img, .body img.emoji, .body img.cemoji")].map((el) => {
      const cs = getComputedStyle(el);
      return {
        cls: el.className,
        where: el.closest(".reaction") ? "pill" : "body",
        callout: cs.webkitTouchCallout ?? cs.getPropertyValue("-webkit-touch-callout"),
        events: cs.pointerEvents,
        draggable: el.draggable,
      };
    }),
  );
  assert.ok(styles.filter((s) => s.where === "pill").length >= 2, `both pill pictures found: ${JSON.stringify(styles)}`);
  assert.ok(styles.filter((s) => s.where === "body").length >= 1, `the inline picture found: ${JSON.stringify(styles)}`);
  for (const s of styles) {
    // Chromium on Linux does not implement the property and reports nothing.
    if (s.callout) assert.equal(s.callout, "none", `${s.where} ${s.cls}: callout`);
    if (s.where === "pill") {
      assert.equal(s.events, "none", `${s.where} ${s.cls}: the pill takes the touch`);
      assert.equal(s.draggable, false, `${s.where} ${s.cls}: not draggable`);
    }
  }
  // Only iOS WebKit reads -webkit-touch-callout, so neither test engine can
  // compute it. The shipped stylesheet must still carry the rule.
  const css = await p.evaluate(async () => {
    const out = [];
    for (const l of document.querySelectorAll('link[rel="stylesheet"]')) out.push(await (await fetch(l.href)).text());
    for (const s of document.querySelectorAll("style")) out.push(s.textContent);
    return out.join("\n");
  });
  for (const sel of ["\\.reaction[^{,]* img", "\\.body[^{,]* img\\.emoji", "\\.body[^{,]* img\\.cemoji"]) {
    const re = new RegExp(`${sel}[^{]*\\{[^}]*-webkit-touch-callout:\\s*none`);
    assert.ok(re.test(css), `the stylesheet turns the callout off for ${sel}`);
  }

  step("a contextmenu on the picture is the pill's, and is spent");
  const spent = await star.evaluate((img) => {
    const r = img.getBoundingClientRect();
    const hit = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2);
    const ev = new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: r.x + r.width / 2, clientY: r.y + r.height / 2 });
    hit.dispatchEvent(ev);
    return { hit: hit.tagName, inPill: !!hit.closest("button.reaction"), prevented: ev.defaultPrevented };
  });
  assert.ok(spent.hit !== "IMG" && spent.inPill, `the point under the picture belongs to the pill, not the picture (${spent.hit})`);
  assert.equal(spent.prevented, true, "the system gets no contextmenu");
  const sheet = p.getByRole("dialog", { name: "Reactions" });
  await sheet.waitFor({ timeout: 5000 });
  await p.keyboard.press("Escape");
  await sheet.waitFor({ state: "detached", timeout: 5000 });

  for (const [name, img, code] of [
    ["guild emoji", star, ":tiny_star:"],
    ["animated Twemoji", fire, ":fire:"],
  ]) {
    step(`ten holds on the ${name} pill, ten sheets`);
    for (let i = 1; i <= 10; i++) {
      await holdOn(a, img);
      await sheet.waitFor({ timeout: 5000 }).catch(() => {
        throw new Error(`hold ${i} on the ${name}: no who-reacted sheet`);
      });
      assert.equal((await sheet.locator(".cm-hero-code").textContent()).trim(), code, `hold ${i}: the sheet is about ${code}`);
      if (name === "guild emoji" && i === 1) {
        await p.waitForTimeout(400);
        await shot(a, "after-longpress");
      }
      await p.keyboard.press("Escape");
      await sheet.waitFor({ state: "detached", timeout: 5000 });
    }
  }
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
