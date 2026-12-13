// Fixed-size shots of the guild Members settings sheet for review: Pixel
// phone and a 1440 desktop, light and dark. Synthetic people only.
import { test, sleep } from "../harness.mjs";

test("shots: members sheet", async ({ world, shot }) => {
  const [alice, bashir, cora, dan] = await world.peers(4, { names: ["Alice", "Bashir", "Cora", "Dan"] });
  const g = await world.guild({ name: "Pottery", members: [alice, bashir, cora, dan] });
  const crew = await alice.rpc("UpsertRole", g.id, "", "Kiln crew", "#e0803a", 0, 1);
  await alice.rpc("AssignRole", g.id, bashir.fingerprint, crew, true);
  for (const theme of ["light", "dark"]) {
    for (const [vp, viewport] of [["phone", "phone"], ["desktop", { width: 1440, height: 900 }]]) {
      const a = await alice.open({ viewport, colorScheme: theme });
      await a.prefs({ theme });
      await a.reload();
      const { page } = a;
      if (vp === "phone") await a.openGuild("Pottery");
      else await a.openChannel("general", "Pottery");
      await page.locator("[data-place-head]").getByRole("button", { name: "Guild settings" }).first().click();
      await a.dialog().getByRole("button", { name: /^Members/ }).first().click();
      await a.dialog().getByText("Kiln crew").first().waitFor();
      await sleep(700);
      await shot(a, `members ${vp} ${theme}`);
      await a.close();
    }
  }
});
