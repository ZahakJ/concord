// Before | After pairs for the call fixes of 2026-12-20: the full call view's
// Minimize control, a DM call put away (the floating window now stays), and
// the floating window's faces with a chat open where the caller is not a
// member. SHOTS_OUT=<dir>; SHOTS_TAG=before on a build without the change,
// then after. Synthetic names only. Checks nothing: the behaviour has its
// own specs (voice-dm-floating-window, voice-floating-window-faces).
import { test } from "../harness.mjs";
import { pairClip, stitchPairs } from "../shots-pair.mjs";

test("call fixes 1220: shots", async ({ world, step, waitFor, sleep }) => {
  const dir = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after";
  if (!dir) return;
  const [alice, bashir, chen] = await world.peers(3, { names: ["Alice", "Bashir", "Chen"] });
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  await world.guild({ name: "Annex", members: [alice, chen] });
  await world.dm(alice, bashir);
  await world.dm(alice, chen);
  const a = await alice.open({ viewport: "desktop", watchMedia: true, scale: 2 });
  const b = await bashir.open({ viewport: "desktop", watchMedia: true });
  // The loopback world's "no call servers" notice would sit over every shot.
  await a.page.addStyleTag({ content: ".toasts { display: none !important; }" });

  step("a DM call, full view");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  const ring = b.page.locator(".ring-card:not(.invite)");
  await ring.waitFor({ timeout: 45000 });
  await ring.getByRole("button", { name: "Answer" }).click();
  await a.waitForMedia("audio");
  const stage = a.page.locator(".voice-panel");
  if (!(await stage.isVisible())) await a.page.getByRole("button", { name: /Open the call|Return to the call/ }).first().click();
  await stage.waitFor();
  await sleep(1500);
  const min = a.page.locator(".stage-head").getByRole("button", { name: "Minimize the call" });
  await pairClip(a.page, {
    dir, name: "stage-minimize-desktop", tag, region: [a.page.locator(".stage-head .sh-clock"), a.page.locator(".stage-head .sh-swap"), min], pad: 24, mark: min,
    caption: "Full call view header: the way out is a labelled Minimize button (Esc does the same), not a bare 14 px chevron.",
  });

  step("minimized in the DM");
  await min.click();
  await sleep(1500);
  await pairClip(a.page, {
    dir, name: "dm-minimized-desktop", tag, region: a.page.locator("main.chat"), mark: a.page.locator(".dock:visible"),
    caption: "A DM call put away: the floating call window now stays over the DM, as it does over a guild channel.",
  });

  step("the call's window with another chat open");
  await a.openDM("Chen");
  const dock = a.page.locator(".dock");
  await waitFor(async () => await dock.isVisible(), { timeout: 10000, message: "the floating window" });
  await sleep(1000);
  await pairClip(a.page, {
    dir, name: "dock-faces-other-chat", tag, region: dock, mark: dock.locator(".face").last(),
    caption: "Floating call window with a chat open where Bashir is not a member: his name and face, not fingerprint initials.",
  });
  if (tag === "after") await stitchPairs(dir, a.page);
}, { timeout: 300000 });
