// The page's address, http://<label>.localhost:<port>/ (main_web_origin.go),
// is worth keeping from whatever holds the port while Concord is down: each
// request names it in its Host header.
//
//   A tab left open while the core is down asks for it for about 15 seconds,
//   then stops and says Concord is not running. A squatter that takes the
//   port afterwards hears nothing. Opening Concord from the launcher brings
//   the tab back by itself, even under the same key.
//   A service worker script request at the address means a page that was not
//   Concord's ran there (Concord registers none): the core changes the
//   address and the key, and the launcher opens the new address.
import http from "node:http";
import fs from "node:fs";
import { test } from "../harness.mjs";

async function killCore(peer) {
  const child = peer.child;
  child.kill("SIGTERM");
  if (child.exitCode === null && child.signalCode === null) await new Promise((r) => child.once("exit", r));
  peer.child = null;
}

// The address a launcher opens, from the running core's launch socket.
function launchURL(peer) {
  return new Promise((resolve, reject) => {
    http
      .get({ socketPath: peer.launchSocket, path: "/url", headers: { Host: "launch" } }, (res) => {
        let body = "";
        res.on("data", (d) => (body += d));
        res.on("end", () => (res.statusCode === 200 ? resolve(body.trim()) : reject(new Error(`launch socket: ${res.statusCode} ${body}`))));
      })
      .on("error", reject);
  });
}

// Something else on the port, on both loopback addresses, recording every
// request and answering as a core that is not there yet.
async function squat(port) {
  const seen = [];
  const servers = [];
  for (const host of ["127.0.0.1", "::1"]) {
    const srv = http.createServer((req, res) => {
      seen.push({ url: req.url, host: req.headers.host || "" });
      res.writeHead(503);
      res.end();
    });
    await new Promise((r, j) => srv.once("error", j).listen(port, host, r));
    servers.push(srv);
  }
  return {
    seen,
    close: () => Promise.all(servers.map((s) => new Promise((r) => { s.closeAllConnections?.(); s.close(r); }))),
  };
}

test("a tab whose core is gone stops asking after about 15 s, tells a squatter nothing, and comes back from the launcher", async ({ world, assert, step, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);
  const label = new URL(alice.url).hostname.split(".")[0];

  step("the core goes; the tab gives up asking and says so");
  await killCore(alice);
  const down = a.page.getByRole("heading", { name: "Concord is not running" });
  await down.waitFor({ timeout: 30000 });
  await shot(a, "not running");

  step("a squatter takes the port: the tab sends it nothing");
  const sq = await squat(alice.port);
  await a.page.waitForTimeout(8000);
  await sq.close();
  assert.deepEqual(sq.seen, [], `the squatter heard from the tab (label ${label})`);

  step("Try again with the core still down: still not running");
  await a.page.getByRole("button", { name: "Try again" }).click();
  await a.page.getByText("Still not running.").waitFor({ timeout: 10000 });

  step("the core is back under the same key; the launcher opens a tab, and the old one comes back");
  await alice.start();
  await alice.unlock();
  const url = await launchURL(alice);
  assert.ok(url.startsWith(alice.url + "/"), `the launcher's address ${url} is not the core's ${alice.url}`);
  const p = await a.ctx.newPage();
  await p.goto(url, { waitUntil: "domcontentloaded" });
  await p.locator("nav").first().waitFor({ timeout: 30000 });
  await a.page.bringToFront();
  await down.waitFor({ state: "detached", timeout: 20000 });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);
});

test("a service worker requested at the address: the core changes the address and the key, and the launcher opens the new one", async ({ world, assert, step }) => {
  const [alice] = await world.peers(1, { names: ["Alice"] });
  const a = await alice.open({ viewport: "desktop" });
  await a.page.locator("nav").first().waitFor({ timeout: 30000 });
  const before = alice.url;
  const oldKey = alice.token;

  step("a page at the address registers a service worker (as a squatter's would have)");
  const result = await a.page.evaluate(() =>
    navigator.serviceWorker.register("/sw.js").then(
      () => "registered",
      (e) => `refused: ${e}`,
    ),
  );
  assert.match(result, /^refused/, `the worker was registered: ${result}`);

  step("the core has moved to a new address under a new key, and says so");
  const url = await launchURL(alice);
  const after = new URL(url).origin;
  assert.match(after, /^http:\/\/[a-z2-7]{26}\.localhost:\d+$/);
  assert.notEqual(after, before, "the address did not change");
  assert.equal(new URL(after).port, new URL(before).port, "the port changed");
  assert.equal((await fetch(`${before}/`)).status, 421, "the old address still serves the page");
  const r = await fetch(`${after}/rpc`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Authorization: `Bearer ${oldKey}`, Origin: after },
    body: JSON.stringify({ method: "BootID", args: [] }),
  });
  assert.equal(r.status, 401, "the old key still opens the core");
  assert.match(fs.readFileSync(alice.log, "utf8"), /a service worker was requested at the page's address/);
  await a.page.getByRole("heading", { name: "Concord has moved to a new address" }).waitFor({ timeout: 30000 });

  step("the launcher's address works");
  const p = await a.ctx.newPage();
  await p.goto(url, { waitUntil: "domcontentloaded" });
  await p.locator("nav").first().waitFor({ timeout: 30000 });
});
