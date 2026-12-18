// On a phone, typing in the composer and then opening the full reaction picker
// on a message (long-press, "+") left the composer focused: the picker does not
// take the caret on touch (the keyboard would cover its grid), the sheet's
// focus restore put it back on the composer, and the keyboard stayed up typing
// into the draft behind the picker. The picker now makes the composer let go.
//
// SHOTS_OUT=<dir> also writes a Before | After pair (SHOTS_TAG=before on the
// old build, then after); the before run skips the assertions.
import path from "node:path";
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

test("phone: the reaction picker takes the caret out of the composer", async ({ world, assert, step }) => {
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Reacts", members: [alice, bashir] });
  const ch = g.allChannels[0];
  const a = await alice.open({ viewport: "phone", scale: out ? 2 : undefined });
  await a.openChannel(ch.name, "Reacts");
  await a.settled();
  const p = a.page;

  await bashir.send(ch.id, "react to this one");
  await a.waitForMessage("react to this one");

  step("typing in the composer, then the + into the full picker");
  await a.composer().tap();
  await p.keyboard.type("half a thought");
  await a.longPress(a.message("react to this one"));
  await p.getByRole("button", { name: "More reactions", exact: true }).tap();
  await p.locator(".picker .grid").waitFor();
  // Two frames: the menu's teardown restore and the picker's release both land.
  await p.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  await p.keyboard.type(" and more");

  if (out) {
    const dir = path.join(out, "pairs");
    await pairClip(p, {
      dir,
      name: "phone-reaction-picker-blur",
      tag,
      caption: "Phone: typing after opening the reaction picker no longer lands in the draft behind it",
      region: [p.locator(".picker"), a.composer()],
      mark: a.composer(),
    });
    if (tag === "after") await stitchPairs(dir, { page: p });
  }
  if (tag === "before") return;

  const focused = await p.evaluate(() => document.activeElement?.tagName || "");
  assert.notEqual(focused, "TEXTAREA", "the composer kept the caret under the picker");
  assert.equal(await a.composer().inputValue(), "half a thought", "keys typed over the picker went into the draft");

  step("closing the picker does not hand the caret back");
  await p.locator(".picker button.mini", { hasText: "✕" }).tap();
  await p.locator(".picker").waitFor({ state: "detached", timeout: 5000 });
  assert.notEqual(await p.evaluate(() => document.activeElement?.tagName || ""), "TEXTAREA", "closing refocused the composer");
  assert.deepEqual(a.errors, [], a.errors.join("\n"));
});
