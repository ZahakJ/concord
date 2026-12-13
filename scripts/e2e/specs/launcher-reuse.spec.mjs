// A second launch while Concord runs: the new process asks the running one's
// launch socket for a code, opens the window on it, and leaves at once. It
// used to start a second core on the same data directory, which then failed
// to bind the port after five seconds of retries.
import { spawn } from "node:child_process";
import { test } from "../harness.mjs";

function launchAgain(peer, world) {
  return new Promise((resolve) => {
    const started = Date.now();
    const child = spawn(peer.bin || world.bin, [], {
      cwd: peer.home,
      env: {
        PATH: process.env.PATH,
        HOME: peer.home,
        CONCORD_HOME: peer.home,
        XDG_CONFIG_HOME: `${peer.home}/xdg-config`,
        CONCORD_WEB_ADDR: `127.0.0.1:${peer.port}`,
        CONCORD_NO_OPEN: "1",
        CONCORD_DISABLE_MDNS: "1",
        XDG_RUNTIME_DIR: peer.runtimeDir(),
      },
    });
    let out = "";
    child.stdout.on("data", (d) => (out += d));
    child.stderr.on("data", (d) => (out += d));
    const kill = setTimeout(() => child.kill("SIGKILL"), 20000);
    child.on("exit", (code) => {
      clearTimeout(kill);
      resolve({ code, out, ms: Date.now() - started });
    });
  });
}

test("launching again while Concord runs opens the running one and leaves", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const a = await alice.open({ viewport: "desktop" });
  await a.page.locator("nav").first().waitFor({ timeout: 30000 });

  step("the launcher runs the binary a second time");
  const r = await launchAgain(alice, world);
  assert.equal(r.code, 0, `the second launch exited ${r.code}: ${r.out.slice(-400)}`);
  assert.match(r.out, /already running/, `no word of the running one: ${r.out.slice(-400)}`);
  assert.ok(r.ms < 3000, `the second launch took ${r.ms} ms`);

  step("the first core is untouched and still serves the page");
  assert.ok(alice.running, "the running core died");
  const res = await fetch(`${alice.url}/`);
  assert.ok(res.ok);
});
