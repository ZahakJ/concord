// While the core is down anything may bind its port. A tab that kept retrying
// with its bearer key handed the key to whatever answered first: its event
// stream redialled with ?token= in the address, and every call carried the
// Authorization header. After a failed connect the tab now holds its key and
// asks the port a key-less question (POST /hello) that only a server holding
// the key can answer; the key goes out again only to such a server.
import http from "node:http";
import { randomBytes } from "node:crypto";
import { test } from "../harness.mjs";

async function killCore(peer) {
  const child = peer.child;
  child.kill("SIGTERM");
  if (child.exitCode === null && child.signalCode === null) await new Promise((r) => child.once("exit", r));
  peer.child = null;
}

// A squatter on the core's port: notes every request, answers each with
// `status` and a JSON body.
async function squat(port, status) {
  const seen = [];
  const srv = http.createServer((req, res) => {
    let body = "";
    req.on("data", (d) => (body += d));
    req.on("end", () => {
      seen.push({ url: req.url, auth: req.headers.authorization || "", body });
      res.writeHead(status, { "Content-Type": "application/json", "Access-Control-Allow-Origin": "*" });
      res.end(status === 200 ? JSON.stringify({ proof: "0".repeat(64), result: null }) : "{}");
    });
  });
  await new Promise((r, j) => srv.once("error", j).listen(port, "127.0.0.1", r));
  return { seen, close: () => new Promise((r) => { srv.closeAllConnections?.(); srv.close(r); }) };
}

const leaked = (seen, key) => seen.filter((s) => s.auth.includes(key) || s.url.includes(key) || s.body.includes(key));

test("a squatter that answers like a core still starting never gets the key, and the tab comes back to the real one", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);

  step("the core goes; something else takes the port for a while");
  await killCore(alice);
  await a.page.waitForTimeout(800);
  const sq = await squat(alice.port, 503);
  // Things the page does by itself while it waits: a send, a channel switch.
  await a.composer().fill("written while it was gone");
  await a.composer().press("Enter");
  await a.page.waitForTimeout(8000);
  await sq.close();
  assert.ok(sq.seen.some((s) => s.url === "/hello"), `the tab never asked: ${sq.seen.map((s) => s.url).join(" ")}`);
  assert.deepEqual(leaked(sq.seen, alice.token).map((s) => s.url), [], "the squatter was sent the key");

  step("the real core is back under the same key: the tab carries on");
  await alice.start();
  await alice.unlock();
  await bob.sendRaw(dm.channelId, "after the squatter, from Bob");
  await waitFor(async () => (await alice.messages(dm.channelId)).some((m) => m.content === "after the squatter, from Bob"), {
    timeout: 90000,
    message: "Alice's core never received Bob's message",
  });
  await a.message("after the squatter, from Bob").waitFor({ state: "visible", timeout: 20000 });
  await shot(a, "back after squatter");
});

test("a squatter that answers everything fails the proof: the key stays home and the tab says so", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bob] = await world.peers(2, { names: ["Alice", "Bob"] });
  await world.guild({ name: "Workshop", members: [alice, bob] });
  const dm = await world.dm(alice, bob);
  const a = await alice.open({ viewport: "desktop" });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);
  const key = alice.token;

  step("the core goes; a squatter answering 200 to everything takes the port");
  await killCore(alice);
  await a.page.waitForTimeout(800);
  const sq = await squat(alice.port, 200);
  await a.page.getByRole("heading", { name: "Concord restarted with a new key" }).waitFor({ timeout: 20000 });
  await a.composer().fill("x").catch(() => {});
  await a.page.waitForTimeout(3000);
  await sq.close();
  assert.ok(sq.seen.some((s) => s.url === "/hello"), "the tab never asked");
  assert.deepEqual(leaked(sq.seen, key).map((s) => s.url), [], "the squatter was sent the key");
  await shot(a, "squatter refused");

  step("the real core comes back under a new key and the launcher stores it: the tab returns");
  alice.token = randomBytes(32).toString("hex");
  await alice.start();
  await alice.unlock();
  const p = await a.ctx.newPage();
  await p.goto(`${alice.url}/?t=${alice.token}`, { waitUntil: "domcontentloaded" });
  await a.page.bringToFront();
  await a.page.getByRole("heading", { name: /new key/ }).waitFor({ state: "detached", timeout: 20000 });
  await a.openDM("Bob");
  await a.waitForMessage(dm.greeting);
});
