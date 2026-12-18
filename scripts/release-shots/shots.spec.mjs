// Not a test: the release-shot scenes, registered as e2e tests so the e2e
// runner gives each one fresh peers, a private rendezvous and a browser.
// Run through scripts/release-shots.mjs, which picks the scenes (by
// RELEASE_SHOTS_VERSION and RELEASE_SHOTS_ONLY) and encodes what they write.
import { test } from "../e2e/harness.mjs";
import { SCENES } from "./scenes.mjs";
import { makeKit } from "./kit.mjs";

const version = process.env.RELEASE_SHOTS_VERSION || "";
const only = (process.env.RELEASE_SHOTS_ONLY || "").split(",").filter(Boolean);
for (const scene of SCENES) {
  if (version && scene.version !== version) continue;
  if (only.length && !only.includes(scene.name)) continue;
  test(`${scene.version} ${scene.name}`, (t) => scene.run(makeKit(t, scene)), { timeout: 600000 });
}
