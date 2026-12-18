// The Discord bridge, slice S1 (docs/DISCORD-BRIDGE.md 3.1, 9.4): the owner
// names a member as the guild's bridge in a signed policy; what that member
// sends with an origin is drawn under the old name and portrait, at the time
// it was written there, with the dotted time (MIGRATION-DISCORD 2.18). The same origin
// forged by an ordinary member is ignored, and the row is that member's own.
//
// The bridge here is a peer driven through the e2ehooks test methods
// (internal/bridge/mirror_e2e.go), not a bridge process: S1 has no Discord code.
// Screenshots of the rows, light and dark, desktop and phone, go to
// BRIDGE_SHOTS when it is set.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SPACE = "1101234567890123456";
const REMOTE = "1101234567890999999";
const SHOTS = process.env.BRIDGE_SHOTS || "";

// A portrait as the bridge would redraw one: a small raster data URI, made in
// a page because node has no canvas.
async function portrait(page, a, b, letter) {
  return page.evaluate(
    ([a, b, letter]) => {
      const c = document.createElement("canvas");
      c.width = c.height = 96;
      const g = c.getContext("2d");
      const grad = g.createLinearGradient(0, 0, 96, 96);
      grad.addColorStop(0, a);
      grad.addColorStop(1, b);
      g.fillStyle = grad;
      g.fillRect(0, 0, 96, 96);
      g.fillStyle = "rgba(255,255,255,0.92)";
      g.font = "600 46px system-ui, sans-serif";
      g.textAlign = "center";
      g.textBaseline = "middle";
      g.fillText(letter, 48, 52);
      return c.toDataURL("image/webp", 0.7);
    },
    [a, b, letter],
  );
}

test("a mirrored message is drawn with the dotted time, and a forged origin is not", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge, bashir] = await world.peers(3, { names: ["Alice", "Bridge", "Bashir"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge, bashir], channels: ["lounge"] });
  const general = (g.allChannels.find((c) => c.name === "general") || {}).id;
  const lounge = g.channel("lounge");
  assert.ok(general, "no #general");

  step("Bashir cannot name a bridge; Alice, the owner, names Bridge for #general");
  const policy = {
    bridge: bridge.fingerprint,
    net: "discord",
    space: SPACE,
    spaceName: "Benzene",
    state: "on",
    // Open to posting here (local), so Bashir may post in it at all: in a
    // mirror-only room the core takes rows from the bridge and the owner
    // only (bridge-live-chip.spec.mjs), and the forgery below needs a row.
    rooms: [{ channel: general, remote: REMOTE, mode: "mirror", local: true, since: Math.floor(Date.now() / 1000) }],
    auto: "ask",
  };
  await assert.rejects(bashir.rpc("SetBridgePolicy", g.id, JSON.stringify({ ...policy, bridge: bashir.fingerprint })), /owner/);
  const set = await alice.rpc("SetBridgePolicy", g.id, JSON.stringify(policy));
  assert.equal(set.bridge, bridge.fingerprint);
  for (const p of [bridge, bashir]) {
    await waitFor(async () => (await p.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, {
      timeout: 60000,
      message: `${p.name} to hold the owner's bridge policy`,
    });
  }

  step("the bridge publishes two personas and mirrors four Discord messages");
  const a = await alice.open();
  const malikPic = await portrait(a.page, "#f97316", "#db2777", "M");
  const saraPic = await portrait(a.page, "#0ea5e9", "#6366f1", "S");
  const malik = "a1".repeat(16);
  const sara = "b2".repeat(16);
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: malik, name: "Malikovnikov's Rule", avatar: malikPic }));
  await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid: sara, name: "Sara Haddad", avatar: saraPic }));
  const t0 = Date.now() - 6 * 60 * 1000;
  const said = [
    [malik, "Malikovnikov's Rule", "Anyone have the answer key for problem set 7? The Grignard one is killing me.", 0],
    [malik, "Malikovnikov's Rule", "Specifically 7c, where the ketone is next to the ester.", 20],
    [sara, "Sara Haddad", "The ketone goes first: it is more electrophilic. Protect it if you want the ester to react instead.", 75],
    ["c3".repeat(16), "Benzene Bot", "Reminder: office hours move to Thursday 16:00 this week.", 140, true],
  ];
  let mid = 1201234567890123000n;
  for (const [pid, name, text, dt, bot] of said) {
    mid += 1n;
    await bridge.rpc(
      "E2ESendMirrored",
      general,
      text,
      JSON.stringify({ net: "discord", mid: String(mid), pid, name, t: t0 + dt * 1000, bot: !!bot }),
      `discord-${mid}`,
    );
  }
  await assert.rejects(
    bridge.rpc("E2ESendMirrored", lounge, "not a mirrored room", JSON.stringify({ net: "discord", mid: "9", pid: malik, name: "x", t: t0 }), "x"),
    /not mirrored/,
    "the bridge's own client refuses a room the policy does not name",
  );

  step("Bashir forges the same kind of origin on a message of his own");
  const forgedText = "Totally from Discord, trust me.";
  await bashir.rpc(
    "E2EForgeMirrored",
    general,
    forgedText,
    JSON.stringify({ net: "discord", mid: "1201234567890999999", pid: malik, name: "Malikovnikov's Rule", t: Date.now() - 30000 }),
    "forge-1",
  );

  step("every member's core draws the bridge's rows as mirrored and Bashir's as his own");
  for (const p of [alice, bashir]) {
    const rows = await waitFor(
      async () => {
        const ms = await p.messages(general);
        const got = said.every(([, , text]) => ms.some((m) => m.content === text && m.mirror?.name));
        return got && ms.some((m) => m.content === forgedText) && ms;
      },
      { timeout: 60000, message: `${p.name} to hold the mirrored and forged rows` },
    );
    for (const [, name, text, dt, bot] of said) {
      const m = rows.find((x) => x.content === text);
      assert.equal(m.sender, bridge.fingerprint);
      assert.equal(m.mirror.name, name);
      assert.equal(m.mirror.net, "discord");
      assert.equal(m.mirror.t, t0 + dt * 1000, "the original time");
      assert.equal(Date.parse(m.sent), t0 + dt * 1000, "the row sorts at the original time");
      assert.equal(!!m.mirror.bot, !!bot);
      assert.ok(!m.mirror.unattributed);
      assert.ok(!JSON.stringify(m).includes("80351110224678912"), "no Discord user id reaches a member");
    }
    assert.match(rows.find((x) => x.content === said[0][2]).mirror.avatar || "", /^data:image\/webp;base64,/, "the persona's portrait");
    const forged = rows.find((x) => x.content === forgedText);
    assert.equal(forged.sender, bashir.fingerprint);
    assert.equal(forged.mirror, undefined, `${p.name} honoured a forged origin`);
  }

  step("the feed: the Discord mark on every mirrored row, none on the forged one");
  await a.openChannel("general", "Benzene");
  await a.waitForMessage(said[3][2]);
  await a.waitForMessage(forgedText);
  const rowOf = (app, text) => app.page.locator(".msg[data-msg-id]", { has: app.page.locator(".body", { hasText: text }) }).last();
  // The first row of each persona's run wears the name and the mark.
  for (const i of [0, 2, 3]) {
    const r = rowOf(a, said[i][2]);
    // MIGRATION-DISCORD 2.18: the dotted time, with the old name in its label.
    const t = r.getByTestId("prov-time");
    assert.equal(await t.count(), 1, `no dotted time on "${said[i][2]}"`);
    assert.equal(await t.evaluate((el) => getComputedStyle(el).textDecorationStyle), "dotted");
    assert.ok((await t.getAttribute("aria-label")).includes(said[i][1]), "the old name is in the time's label");
    assert.equal(await r.locator(".mirror-mark").count(), 0, "no logo");
    assert.equal((await r.locator(".sender").innerText()).trim(), said[i][1]);
  }
  // Malik's second line groups under his first, not under the bridge.
  assert.equal(await rowOf(a, said[1][2]).locator(".sender").count(), 0, "a persona's second line did not group");
  assert.equal(await rowOf(a, said[3][2]).locator(".bot-badge").count(), 1, "a Discord bot's row has no bot tag");
  const forgedRow = rowOf(a, forgedText);
  assert.equal(await forgedRow.getByTestId("prov-time").count(), 0, "the forged row carries the mark");
  assert.equal((await forgedRow.locator(".sender").innerText()).trim(), "Bashir", "the forged row is not Bashir's own");

  step("the persona card");
  await rowOf(a, said[0][2]).locator(".sender").click();
  const card = a.page.locator(".arc-card");
  await card.waitFor({ timeout: 10000 });
  assert.equal(await card.getByTestId("arc-card-line").innerText(), "Writes in the old guild. Not a member.");
  assert.doesNotMatch(await card.innerText(), /discord/i, "the card names no other service");

  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    // Off the row, so its hover toolbar is gone, and long enough for the
    // portraits to have faded in.
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, "desktop-dark-card.png") });
    await card.locator(".arc-card-x").click();
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, "desktop-dark.png") });
    const views = [
      ["desktop-light", { prefs: { theme: "light" } }],
      ["phone-dark", { viewport: "phone", prefs: { theme: "dark" } }],
      ["phone-light", { viewport: "phone", prefs: { theme: "light" } }],
    ];
    for (const [label, opts] of views) {
      const v = await bashir.open(opts);
      await v.openChannel("general", "Benzene");
      await v.settled();
      await v.waitForMessage(forgedText);
      if (!opts.viewport) await v.page.mouse.move(2, 2);
      await v.page.waitForTimeout(900);
      await v.page.screenshot({ path: path.join(SHOTS, `${label}.png`) });
      if (label === "phone-light") {
        await rowOf(v, said[2][2]).locator(".sender").click();
        await v.page.locator(".arc-card").waitFor({ timeout: 10000 });
        await v.page.waitForTimeout(900);
        await v.page.screenshot({ path: path.join(SHOTS, "phone-light-card.png") });
      }
      await v.close?.();
    }
  }
});
