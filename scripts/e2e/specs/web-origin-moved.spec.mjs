// The browser build serves the page at an address of its own,
// http://<label>.localhost:<port>/ (main_web_origin.go), and answers nothing
// else: the old http://127.0.0.1:<port> origin belonged to whatever held the
// port, and a process that took it while Concord was down owned the storage
// and lazy code of every tab on it. A tab still open on the old address is
// told Concord moved and sends its key nowhere; a squatter on the old address
// sees no key; the launcher opens the new address, and that works.
import http from "node:http";
import { randomBytes } from "node:crypto";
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

async function squat(port, status) {
  const seen = [];
  const srv = http.createServer((req, res) => {
    let body = "";
    req.on("data", (d) => (body += d));
    req.on("end", () => {
      seen.push({ url: req.url, host: req.headers.host || "", auth: req.headers.authorization || "", body });
      res.writeHead(status, { "Content-Type": "application/json" });
      res.end(status === 200 ? JSON.stringify({ proof: "0".repeat(64), result: null }) : "{}");
    });
  });
  await new Promise((r, j) => srv.once("error", j).listen(port, "127.0.0.1", r));
  return { seen, close: () => new Promise((r) => { srv.closeAllConnections?.(); srv.close(r); }) };
}

const leaked = (seen, keys) => seen.filter((s) => keys.some((k) => s.auth.includes(k) || s.url.includes(k) || s.body.includes(k)));

test("a tab on the old 127.0.0.1 address is told Concord moved; a squatter there sees no key; the launcher's address works", async ({ world, assert, step }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  assert.match(alice.url, /^http:\/\/[a-z2-7]{26}\.localhost:\d+$/, `the page is not at an address of its own: ${alice.url}`);

  step("before the upgrade: Alice's core on the old IP-literal origin, a tab open on it");
  await alice.stop();
  alice.env = { CONCORD_WEB_ORIGIN: "ip" };
  await alice.start();
  await alice.unlock();
  assert.equal(alice.url, alice.ipURL);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);
  const oldKey = alice.token;

  step("the upgrade: the core comes back at its own address, with a new key");
  await killCore(alice);
  alice.env = {};
  alice.token = randomBytes(32).toString("hex");
  await alice.start();
  await alice.unlock();
  assert.notEqual(alice.url, alice.ipURL);
  await a.page.getByRole("heading", { name: "Concord has moved to its own address" }).waitFor({ timeout: 30000 });
  const oldStored = await a.page.evaluate(() => localStorage.getItem("concord.apiToken"));
  assert.notEqual(oldStored, alice.token, "the old origin's storage was given the new key");
  const direct = await fetch(`${alice.ipURL}/`);
  assert.equal(direct.status, 421, "the old address still serves the page");
  assert.ok(!(await direct.text()).includes(new URL(alice.url).hostname.split(".")[0]), "the refusal names the new address");

  step("the core goes; a squatter takes the old address; the moved tab sends it nothing");
  await killCore(alice);
  const sq = await squat(alice.port, 503);
  await a.page.waitForTimeout(6000);
  await sq.close();
  assert.deepEqual(leaked(sq.seen, [oldKey, alice.token]).map((s) => s.url), [], "the squatter was sent a key");

  step("the core is back; the launcher opens its own address, and that works");
  await alice.start();
  await alice.unlock();
  const url = await launchURL(alice);
  assert.match(url, /^http:\/\/[a-z2-7]{26}\.localhost:\d+\/\?c=[0-9a-f]{32}$/, `launch socket answered ${url}`);
  assert.ok(url.startsWith(alice.url + "/"), `the launcher's address ${url} is not the core's ${alice.url}`);
  const p = await a.ctx.newPage();
  await p.goto(url, { waitUntil: "domcontentloaded" });
  await p.locator("nav").first().waitFor({ timeout: 30000 });
  assert.equal(await p.evaluate(() => localStorage.getItem("concord.apiToken")), alice.token, "the new address did not get the key");
  assert.equal(await a.page.evaluate(() => localStorage.getItem("concord.apiToken")), oldStored, "the old origin's storage changed");
});
