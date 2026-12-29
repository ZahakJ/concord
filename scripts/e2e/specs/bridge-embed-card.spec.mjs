// An embed, as the bridge writes one (docs/DISCORD-BRIDGE.md 2;
// internal/mirror/discordnet/card.go), read on a phone: the title links to its
// page with the real site beside it, no markup in it is live, and the phone
// asks no outside host for anything. The card is put under a message already
// sent by an edit, as a link's preview is.
//
// The bridge is a peer driven through the e2ehooks test methods. Shots go to
// BRIDGE_SHOTS when it is set.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const SPACE = "1101234567890123456";
const REMOTE = "1101234567890999999";
const SHOTS = process.env.BRIDGE_SHOTS || "";

const LINK = "https://garden.example/notes/Winter_(2026)/";
// What internal/mirror/discordnet/card_test.go expects of its made-up embed.
const CARD = `> [**Garden Club \\[Winter\\]**](https://garden.example/notes/Winter_%282026%29/)
> ~~Monday~~ **Tuesday** at 28 Dec 2026 17:00 UTC
> 
> Bring gloves.
> **Places**: 4/5 ★
> [Open the map](https://garden.example/map)
> [Picture](https://img.garden.example/winter.jpg)
> — via garden.example`;
const HOSTILE = `> **Free <script>window.pwned=1</script>**
> <img src=x onerror="window.pwned=1"> [click](javascript:window.pwned=1)`;

test("an embed's card is readable, and nothing in it runs or is fetched", async ({ world, assert, step, waitFor }) => {
  const [alice, bridge] = await world.peers(2, { names: ["Alice", "Bridge"] });
  const g = await world.guild({ name: "Benzene", members: [alice, bridge] });
  const general = g.allChannels.find((c) => c.name === "general").id;
  await alice.rpc("SetBridgePolicy", g.id, JSON.stringify({
    bridge: bridge.fingerprint, net: "discord", space: SPACE, spaceName: "Benzene", state: "on", auto: "ask",
    rooms: [{ channel: general, remote: REMOTE, mode: "mirror", local: false, since: Math.floor(Date.now() / 1000) - 3600 }],
  }));
  await waitFor(async () => (await bridge.rpc("BridgePolicy", g.id, "discord"))?.seq === 1, { timeout: 60000, message: "the bridge to hold the policy" });

  step("a message with a link");
  const post = (mid, text, ago) =>
    bridge.rpc("E2ESendMirrored", general, text,
      JSON.stringify({ net: "discord", mid, pid: "f5".repeat(16), name: "Notes", t: Date.now() - ago, bot: true }), `discord-${mid}`);
  await post("1300000000000000101", `look ${LINK}`, 60000);
  const a = await alice.open({ viewport: "phone" });
  const outside = [];
  a.page.on("request", (r) => {
    if (/^https?:/.test(r.url()) && !["127.0.0.1", "localhost"].includes(new URL(r.url()).hostname)) outside.push(r.url());
  });
  await a.openChannel("general", "Benzene");
  await a.waitForMessage("look");
  const shot = async (name) => {
    if (!SHOTS) return;
    fs.mkdirSync(SHOTS, { recursive: true });
    await a.page.waitForTimeout(900);
    await a.page.screenshot({ path: path.join(SHOTS, `${name}.png`) });
  };
  await shot("before");

  step("its preview arrives; a hostile card follows");
  const held = (await bridge.messages(general)).find((m) => m.content.startsWith("look "));
  await bridge.rpc("EditMessage", general, held.id, `look ${LINK}\n${CARD}`, "");
  await a.waitForMessage("Garden Club");
  await shot("after");
  await post("1300000000000000102", HOSTILE, 30000);
  await a.waitForMessage("window.pwned=1");

  const body = a.page.locator(".msg .body", { hasText: "Garden Club" }).last();
  const words = await body.innerText();
  for (const w of ["look", "Garden Club [Winter]", "garden.example", "Tuesday at 28 Dec 2026", "Bring gloves.", "Places: 4/5", "via garden.example"])
    assert.ok(words.includes(w), `"${w}" is not in the row:\n${words}`);
  assert.equal(await body.locator("a", { hasText: "Garden Club" }).getAttribute("href"), "https://garden.example/notes/Winter_%282026%29/");
  const bad = a.page.locator(".msg .body", { hasText: "window.pwned=1" }).last();
  assert.equal(await bad.locator("a, script, img[src=x]").count(), 0, "markup from the card is live");
  assert.equal(await a.page.evaluate(() => window.pwned), undefined);
  assert.deepEqual(outside, [], "the phone asked an outside host");
});
