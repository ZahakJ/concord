// A self-update restarts the core in place (exec, same PID, same address).
// The new image used to mint a fresh access token, so every open page was left
// holding a dead one: its event stream was refused, which an EventSource never
// retries, and the page sat on "Installing update" for good. Now the token is
// carried across the exec and a page whose stream comes back from a different
// run of the core reloads by itself.
//
// The peer runs WITHOUT a pinned token (the harness normally pins one, which
// would survive the exec in the environment and hide the bug).
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

test("an open page recovers by itself from a restart in place", async ({ world, assert, step, log, waitFor, shot }) => {
  const [bashir] = await world.peers(1, { start: false, names: ["Bashir"] });
  const tokenFile = path.join(bashir.home, "api-token");
  bashir.env = { CONCORD_API_TOKEN: "", CONCORD_API_TOKEN_FILE: tokenFile };
  await bashir.start();
  bashir.token = fs.readFileSync(tokenFile, "utf8").trim();
  await bashir.unlock();
  const b = await bashir.open({ viewport: "laptop" });

  const pid = bashir.child.pid;
  const bootBefore = await bashir.rpc("BootID").catch(() => "none");
  await b.page.evaluate(() => (window.__beforeRestart = true));

  step("the core re-executes itself, as after a self-update");
  await bashir.rpc("RestartApp");

  step("the page reloads by itself onto the restarted core, and opens with the token it held");
  await waitFor(async () => !(await b.page.evaluate(() => !!window.__beforeRestart).catch(() => true)), {
    timeout: 30000,
    message: "the open page to reload by itself",
  });
  const pass = b.page.locator('input[aria-label="Passphrase"]');
  await pass.waitFor({ timeout: 30000 });
  await shot(b, "back at the passphrase after the restart");
  await pass.fill(bashir.passphrase);
  await pass.press("Enter");
  await b.page.locator('nav[aria-label="Guilds"], nav[aria-label="Sections"]').first().waitFor({ timeout: 45000 });

  const bootAfter = await bashir.rpc("BootID");
  const tokenAfter = fs.readFileSync(tokenFile, "utf8").trim();
  log(`pid ${pid} → ${bashir.child.pid}; boot ${bootBefore} → ${bootAfter}; token kept: ${tokenAfter === bashir.token}`);
  assert.equal(bashir.child.pid, pid, "restarted in place");
  assert.notEqual(bootAfter, bootBefore, "a new run of the core");
  assert.equal(tokenAfter, bashir.token, "the token survived the exec");
});
