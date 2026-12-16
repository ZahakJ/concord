// The Discord bridge's persona pictures (docs/DISCORD-BRIDGE.md 3.2): the
// bridge redraws each Discord author's picture as a small JPEG data URI on
// the persona record, and every member draws it on the author's mirrored
// rows. The bridge used to publish personas with a name alone, so every
// mirrored row showed initials while the same people's archived rows had
// their faces.
//
// The bridge is a peer driven through the e2ehooks test methods; its picture
// is the shape internal/app.PersonaPortrait makes (JPEG, 64 px). BRIDGE_BEFORE=1
// publishes the personas without one, as the old bridge did, for the before
// half of an A/B pair. Screenshots go to BRIDGE_SHOTS when it is set.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SPACE = "1101234567890123456";
const REMOTE = "1101234567890999999";
const SHOTS = process.env.BRIDGE_SHOTS || "";
const BEFORE = !!process.env.BRIDGE_BEFORE;

// A face as the bridge redraws one: 64 px JPEG.
async function face(page, a, b, letter) {
  return page.evaluate(
    ([a, b, letter]) => {
      const c = document.createElement("canvas");
      c.width = c.height = 64;
      const g = c.getContext("2d");
      const grad = g.createLinearGradient(0, 0, 64, 64);
      grad.addColorStop(0, a);
      grad.addColorStop(1, b);
      g.fillStyle = grad;
      g.fillRect(0, 0, 64, 64);
      g.fillStyle = "rgba(255,255,255,0.92)";
      g.font = "600 30px system-ui, sans-serif";
      g.textAlign = "center";
      g.textBaseline = "middle";
      g.fillText(letter, 32, 35);
      return c.toDataURL("image/jpeg", 0.82);
    },
    [a, b, letter],
  );
}

test("a mirrored author's picture from the persona record is drawn on their rows", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge] = await world.peers(2, { names: ["Alice", "Bridge"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge], channels: [] });
  const general = (g.allChannels.find((c) => c.name === "general") || {}).id;
  await alice.rpc(
    "SetBridgePolicy",
    g.id,
    JSON.stringify({
      bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
      rooms: [{ channel: general, remote: REMOTE, mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
    }),
  );
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, {
    timeout: 60000,
    message: "the bridge to hold the owner's policy",
  });

  step(BEFORE ? "personas with a name alone, as the old bridge sent them" : "personas with their redrawn pictures");
  const a = await alice.open();
  const people = [
    ["a1".repeat(16), "Malikovnikov's Rule", await face(a.page, "#f97316", "#db2777", "M")],
    ["b2".repeat(16), "Avicenna", await face(a.page, "#0ea5e9", "#6366f1", "A")],
  ];
  for (const [pid, name, pic] of people) {
    assert.ok(pic.length < 8192, "the fixture's picture is over a persona's cap");
    await bridge.rpc("E2EPublishPersona", g.id, JSON.stringify({ net: "discord", pid, name, avatar: BEFORE ? "" : pic }));
  }
  const t0 = Date.now() - 5 * 60 * 1000;
  const said = [
    [0, "Has anyone tried the new column on the HPLC yet?"],
    [1, "Yes, this morning. The peaks are much sharper."],
    [0, "Good, I'll book it for Thursday."],
  ];
  let mid = 1201234567890123000n;
  for (const [i, text] of said) {
    mid += 1n;
    const [pid, name] = people[i];
    await bridge.rpc("E2ESendMirrored", general, text, JSON.stringify({ net: "discord", mid: String(mid), pid, name, t: t0 + Number(mid % 1000n) * 20000 }), `discord-${mid}`);
  }

  step("Alice's core and feed carry the pictures");
  const rows = await waitFor(
    async () => {
      const ms = await alice.messages(general);
      return said.every(([, t]) => ms.some((m) => m.content === t && m.mirror?.name)) && ms;
    },
    { timeout: 60000, message: "Alice to hold the mirrored rows" },
  );
  for (const [i, text] of said) {
    const m = rows.find((x) => x.content === text);
    if (BEFORE) assert.ok(!m.mirror.avatar, "a picture where the old bridge sent none");
    else assert.equal(m.mirror.avatar, people[i][2], `${people[i][1]}'s picture on the row`);
  }
  await a.openChannel("general", "Benzene", { readOnly: true });
  await a.waitForMessage(said[2][1]);
  const rowOf = (text) => a.page.locator(".msg[data-msg-id]", { has: a.page.locator(".body", { hasText: text }) }).last();
  for (const i of [0, 1]) {
    const img = rowOf(said[i][1]).locator(".av-btn img");
    if (BEFORE) assert.equal(await img.count(), 0, "a face drawn with no picture sent");
    else {
      await img.waitFor({ timeout: 10000 });
      assert.match((await img.getAttribute("src")) || "", /^data:image\/jpeg;base64,/);
      await waitFor(async () => (await img.evaluate((el) => el.complete && el.naturalWidth)) === 64, {
        timeout: 10000,
        message: "the picture to load",
      });
    }
  }

  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    await a.page.mouse.move(5, 5);
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, `${BEFORE ? "before" : "after"}-desktop-dark.png`) });
  }
});
