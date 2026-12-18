// The door (docs/PERSONAL-INVITES.md 2.9) in the running app. Alice owns
// Benzene; Bashir's Mods role may admit members. The door page tells Alice
// the door cannot shut while that is so, and takes the permission out of the
// role when she asks. She shuts it, and a stranger holding an ordinary code
// is turned away. She then gives Mods the permission back: every member is
// told the door is open in effect.
//
// With SHOTS_OUT set it writes before/after pairs for the door page and the
// open-in-effect banner: Pixel (412x915) and desktop (1440), light and dark.
// SHOT_PHASE=before runs only the part a build without the door has, for the
// before shots.
import path from "node:path";
import { test } from "../harness.mjs";

const PIXEL = { width: 412, height: 915 };
const MANAGE_MEMBERS = 1;

test("the door shuts only when nobody else can admit, and says when it is open in effect", async ({ world, assert, step, waitFor }) => {
  const out = process.env.SHOTS_OUT || "";
  const before = process.env.SHOT_PHASE === "before";
  const when = before ? "before" : "after";
  const both = async (app, surface, form) => {
    if (!out) return;
    for (const theme of ["light", "dark"]) {
      await app.prefs({ theme });
      await app.page.waitForTimeout(450);
      await app.screenshot(path.join(out, `${surface}-${when}-${form}-${theme}.png`));
    }
  };

  const [alice, bashir, carol] = await world.peers(3, { names: ["Alice", "Bashir", "Carol"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bashir] });
  const mods = await alice.rpc("UpsertRole", g.id, "", "Mods", "#3a8ee0", MANAGE_MEMBERS, 1);
  await alice.rpc("AssignRole", g.id, bashir.fingerprint, mods, true);
  const general = g.allChannels.find((c) => c.name === "general");
  await bashir.send(general.id, "Kiln is warm, first batch at ten.");

  const hub = async (app, phone) => {
    if (phone) await app.openGuild("Benzene");
    else await app.openChannel("general", "Benzene");
    await app.page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
    await app.dialog().waitFor();
  };
  const doorPage = async (app, phone) => {
    await hub(app, phone);
    await app.dialog().getByRole("button", { name: /^Who can come in/ }).first().click();
    await app.dialog().getByRole("radiogroup", { name: "Who can come in" }).waitFor();
  };

  step("the guild settings, where the door lives");
  const ad = await alice.open({ viewport: "desktop" });
  const ap = await alice.open({ viewport: PIXEL, mobile: true, scale: 2 });
  if (before) {
    await hub(ad, false);
    await both(ad, "door", "desktop");
    await hub(ap, true);
    await ap.dialog().getByText("Membership", { exact: true }).first().scrollIntoViewIfNeeded();
    await both(ap, "door", "phone");
  } else {
    await doorPage(ad, false);
    await ad.dialog().getByText("Before the door can shut").waitFor();
    await both(ad, "door", "desktop");
    await doorPage(ap, true);
    await both(ap, "door", "phone");
    await ap.closeModals();

    step("the door refuses to shut while Mods can admit");
    let refused = "";
    try {
      await alice.rpc("SetGuildDoor", g.id, "invited");
    } catch (e) {
      refused = String(e.message || e);
    }
    assert.ok(/Mods/.test(refused), `shutting with Mods able to admit: ${refused || "no refusal"}`);

    step("Alice takes the permission out of Mods and shuts the door");
    await ad.dialog().getByRole("button", { name: "Take it out" }).click();
    await ad.page.getByRole("dialog").getByRole("button", { name: "Take it out" }).last().click();
    const shut = ad.dialog().getByRole("radio", { name: /^Only people this guild invited/ });
    await waitFor(async () => await shut.isEnabled(), { timeout: 20000, message: "the shut choice to enable" });
    await shut.click();
    await waitFor(async () => (await alice.rpc("GuildDoor", g.id)).door === "invited", { timeout: 20000, message: "the door to shut" });
    await waitFor(async () => (await bashir.rpc("GuildDoor", g.id)).door === "invited", { timeout: 30000, message: "Bashir to fold the door" });
    await ad.closeModals();

    step("a stranger with an ordinary code is turned away");
    const code = await alice.rpc("InviteCode", g.id);
    let turned = "";
    try {
      await carol.rpc("JoinViaInvite", code);
    } catch (e) {
      turned = String(e.message || e);
    }
    assert.ok(/invited/.test(turned), `a plain join under a shut door: ${turned || "admitted"}`);
  }

  step("the guild as Bashir sees it");
  const bd = await bashir.open({ viewport: "desktop" });
  const bp = await bashir.open({ viewport: PIXEL, mobile: true, scale: 2 });
  if (!before) {
    step("Mods get the permission back: open in effect, on every client");
    await alice.rpc("UpsertRole", g.id, mods, "Mods", "#3a8ee0", MANAGE_MEMBERS, 1);
    await waitFor(async () => (await bashir.rpc("GuildDoor", g.id)).openInEffect, { timeout: 30000, message: "Bashir to see the door open in effect" });
  }
  await bd.openChannel("general", "Benzene");
  await bp.openChannel("general", "Benzene");
  if (!before) {
    for (const app of [bd, bp]) {
      await waitFor(async () => await app.page.getByText("The door is open in effect").first().isVisible(), {
        timeout: 30000,
        message: "the open-in-effect banner",
      });
    }
  }
  await both(bd, "door-banner", "desktop");
  await both(bp, "door-banner", "phone");
});
