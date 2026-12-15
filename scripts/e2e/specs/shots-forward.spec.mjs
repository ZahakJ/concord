// Before/after shots of a forwarded message: the old text forward (which still
// renders as it always did) and the forward card, on a desktop and a phone,
// light and dark. SHOTS_OUT copies them out. Synthetic names only.
import fs from "node:fs";
import path from "node:path";
import { test, sleep } from "../harness.mjs";

test("shots: forward card", async ({ world, shot }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Amina", "Bashir"] });
  const g = await world.guild({ name: "Axioms", members: [alice, bashir], channels: ["reading"] });
  const general = g.channel("general");
  const reading = g.channel("reading");
  const out = process.env.SHOTS_OUT || "";
  const tag = process.env.SHOTS_TAG || "after"; // "before": the old build, which has no card
  const save = async (a, name) => {
    await shot(a, name);
    if (out) {
      fs.mkdirSync(out, { recursive: true });
      await a.page.screenshot({ path: path.join(out, name + ".png") });
    }
  };

  await alice.send(general, "Chapter 3 closes the gap: every bounded monotone sequence converges, and the proof is two lines once you have the supremum.");
  // The old forward, exactly as earlier builds wrote it.
  await bashir.sendRaw(
    reading,
    "> ↪ Forwarded from Axioms #general · Amina\nChapter 3 closes the gap: every bounded monotone sequence converges, and the proof is two lines once you have the supremum.",
  );
  await bashir.sendRaw(reading, "worth reading before Thursday");

  for (const theme of ["light", "dark"])
    for (const vp of ["desktop", "phone"]) {
      const b = await bashir.open({ viewport: vp === "phone" ? "phone" : { width: 1280, height: 760 }, colorScheme: theme });
      await b.prefs({ theme });
      await b.reload();
      // Right after a reload the guild tile is still settling: press it, then
      // the channel.
      const goto = async (ch) => {
        await b.phoneHome();
        await b.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: "Axioms", exact: true }).first().click({ force: true });
        await sleep(800); // a phone slides the channel list in
        await b.openChannel(ch);
      };
      if (theme === "light" && vp === "desktop") {
        await goto("general");
        await b.waitForMessage("Chapter 3 closes the gap");
        await b.messageAction("Chapter 3 closes the gap", "Forward…");
        await b.dialog().locator(".dest", { hasText: "#reading" }).first().click();
        await b.dialog().waitFor({ state: "detached" }).catch(() => {});
        await b.send("the card version");
      } else {
        await goto("reading");
        await b.waitForMessage("the card version");
      }
      if (tag === "after") await b.page.locator(".fwd").last().waitFor();
      else await b.waitForMessage("the card version");
      await sleep(600);
      await save(b, `forward-${vp}-${theme}-${tag}`);
      if (tag === "after") await b.page.locator(".fwd").last().hover().catch(() => {});
      await sleep(300);
      if (vp === "desktop" && tag === "after") await save(b, `forward-${vp}-${theme}-hover`);
      await b.close();
    }
});
